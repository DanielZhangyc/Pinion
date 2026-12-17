package wine

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"pinion/internal/paths"
)

const PackageDescriptorName = "runtime-package.json"
const PackageArchiveName = "finewine-runtime.tar.gz"

var ErrProvisionBusy = errors.New("FineWine 安装正在进行，请稍后重试")
var ErrPackageUnavailable = errors.New("应用未包含 FineWine 安装描述符，请使用包含运行环境的发行版")

// PackageDescriptor pins one release. The application ships this descriptor;
// a downloaded archive can never choose its own digest, ID or download URL.
type PackageDescriptor struct {
	Schema         int    `json:"schema"`
	ID             string `json:"id"`
	Archive        string `json:"archive"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	UnpackedSize   int64  `json:"unpackedSize"`
	ManifestSHA256 string `json:"manifestSha256"`
	URL            string `json:"url,omitempty"`
}

type ProvisionOptions struct {
	// InstallRoot defaults to the launcher's independent Runtime directory.
	InstallRoot string
	// ResourcesDir defaults to <app>/Contents/Resources/runtime.
	ResourcesDir  string
	LockIdleGames func(context.Context) (func() error, error)
	// RemoteTarget selects a signed remote package and bypasses bundled archives.
	RemoteTarget *ChannelTarget
}

type ProvisionProgress struct {
	Stage     string
	Completed int64
	Total     int64
}

// DefaultResourcesDir locates the package next to a macOS app executable.
func DefaultResourcesDir() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Clean(filepath.Join(filepath.Dir(executable), "..", "Resources", "runtime")), nil
}

func (options ProvisionOptions) root() (string, error) {
	root := options.InstallRoot
	if root == "" {
		layout, err := paths.Resolve()
		if err != nil {
			return "", err
		}
		root = filepath.Join(layout.Data, "Runtime")
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("FineWine 安装路径必须是绝对路径")
	}
	return root, nil
}

func (options ProvisionOptions) resolveDescriptor() (string, PackageDescriptor, error) {
	if options.RemoteTarget != nil {
		return "", options.RemoteTarget.release.Descriptor(), nil
	}
	resources := options.ResourcesDir
	if resources == "" {
		var err error
		resources, err = DefaultResourcesDir()
		if err != nil {
			return "", PackageDescriptor{}, err
		}
	}
	if !filepath.IsAbs(resources) {
		return "", PackageDescriptor{}, errors.New("FineWine 资源路径必须是绝对路径")
	}
	descriptor, err := ReadPackageDescriptor(filepath.Join(resources, PackageDescriptorName))
	if err != nil {
		return resources, PackageDescriptor{}, err
	}
	return resources, descriptor, nil
}

func lockInstall(root string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(root, ".install.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.Join(ErrProvisionBusy, lock.Close())
		}
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}

// Provision reuses an up-to-date installed runtime, installs the pinned package,
// or upgrades an older valid installation when the bundled package carries a
// strictly newer runtime ID (keeping previous version directories intact).
// It never runs Wine, prepares prefixes, downgrades a newer runtime, overwrites
// a damaged installation, or falls back from a broken bundled package to a
// network download. Callbacks run synchronously on the caller's goroutine and
// must not block.
func Provision(ctx context.Context, options ProvisionOptions, progress func(ProvisionProgress)) (result Runtime, resultErr error) {
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	root, err := options.root()
	if err != nil {
		return Runtime{}, err
	}
	report := func(stage string, done, total int64) {
		if progress != nil {
			progress(ProvisionProgress{Stage: stage, Completed: done, Total: total})
		}
	}
	report("checking", 0, 0)
	current := filepath.Join(root, "current")
	if _, err := os.Lstat(current); err == nil {
		_, descriptor, descErr := options.resolveDescriptor()
		runtime, err := inspectCurrent(ctx, root, descriptor.ID)
		if err != nil {
			return Runtime{}, err
		}
		if descErr != nil || compareNatural(descriptor.ID, runtime.ID()) <= 0 {
			report("ready", 1, 1)
			return runtime, cleanupReady(root, runtime, descriptor)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Runtime{}, err
	}
	migrate, err := migrationNeeded(root)
	if err != nil {
		return Runtime{}, err
	}
	if migrate {
		if options.LockIdleGames == nil {
			return Runtime{}, ErrProvisionBusy
		}
		release, err := options.LockIdleGames(ctx)
		if err != nil {
			return Runtime{}, err
		}
		defer func() { resultErr = errors.Join(resultErr, release()) }()
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return Runtime{}, err
	}
	if _, err := privateDirectory(root); err != nil {
		return Runtime{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return Runtime{}, err
	}
	current = filepath.Join(root, "current")
	lock, err := lockInstall(root)
	if err != nil {
		return Runtime{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	if _, err := privateDirectory(root); err != nil {
		return Runtime{}, err
	}
	resources, descriptor, descErr := options.resolveDescriptor()
	archive := filepath.Join(resources, descriptor.Archive)
	var info os.FileInfo
	if descErr == nil && options.RemoteTarget == nil {
		info, err = os.Lstat(archive)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Runtime{}, err
		}
	}
	remote := info == nil && descriptor.URL != ""
	if remote {
		if err := options.RemoteTarget.checkAuthorized(ctx, root, descriptor); err != nil {
			return Runtime{}, err
		}
	}
	needed, err := migrationNeeded(root)
	if err != nil {
		return Runtime{}, err
	}
	if needed && !migrate {
		return Runtime{}, ErrProvisionBusy
	}
	if needed {
		if err := migrateCurrent(ctx, root); err != nil {
			return Runtime{}, err
		}
	}
	// Another process can finish between the initial read and acquiring the lock.
	var active Runtime
	if _, statErr := os.Lstat(current); statErr == nil {
		active, err = inspectCurrent(ctx, root, descriptor.ID)
		if err != nil {
			return Runtime{}, err
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return Runtime{}, statErr
	}
	if err := cleanupStages(root, active.Root); err != nil {
		return Runtime{}, err
	}
	if active.ID() != "" && (descErr != nil || compareNatural(descriptor.ID, active.ID()) <= 0) {
		report("ready", 1, 1)
		return active, nil
	}
	if descErr != nil {
		return Runtime{}, descErr
	}
	version := filepath.Join(root, descriptor.ID)
	if _, err := os.Lstat(version); err == nil {
		// A crash may leave a fully validated version before current is published.
		// Revalidate it against the descriptor's pinned manifest without replacing
		// any existing file, then finish activation under the same install lock.
		runtime, err := inspectVersion(ctx, root, descriptor)
		if err != nil {
			return Runtime{}, err
		}
		if err := ctx.Err(); err != nil {
			return Runtime{}, err
		}
		activated, err := options.activate(ctx, root, descriptor, remote, "")
		if !activated {
			return Runtime{}, err
		}
		report("ready", 1, 1)
		return runtime, err
	} else if !errors.Is(err, os.ErrNotExist) {
		return Runtime{}, err
	}
	stage, err := os.MkdirTemp(root, ".install-*")
	if err != nil {
		return Runtime{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(stage)) }()
	var file *os.File
	var downloads *os.Root
	if info == nil {
		if descriptor.URL == "" {
			return Runtime{}, errors.New("应用未包含 FineWine 安装包，且未配置固定版本下载地址")
		}
		if !runtimeObjectURL(descriptor.URL, descriptor.ID, descriptor.Archive) {
			return Runtime{}, errInvalidChannel
		}
		downloads, file, err = openPart(root, descriptor, true)
		if err != nil {
			return Runtime{}, err
		}
		defer func() { resultErr = errors.Join(resultErr, downloads.Close()) }()
	} else if !info.Mode().IsRegular() {
		return Runtime{}, errors.New("FineWine 安装包必须是普通文件")
	} else {
		file, err = os.Open(archive)
		if err != nil {
			return Runtime{}, err
		}
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	if downloads != nil {
		if err := downloadPackage(ctx, descriptor, root, file, report, options.RemoteTarget); err != nil {
			return Runtime{}, err
		}
	}
	if err := verifyPackage(ctx, file, descriptor, report); err != nil {
		if downloads != nil && errors.Is(err, errPackageMismatch) {
			if removeErr := removePart(downloads, file); removeErr != nil {
				return Runtime{}, errors.Join(err, removeErr)
			}
			return Runtime{}, errors.New("FineWine 安装包校验失败，已清理损坏的下载缓存，请点击“重新准备”重新下载。")
		}
		return Runtime{}, err
	}
	if err := checkSpace(root, 0, descriptor.UnpackedSize); err != nil {
		return Runtime{}, err
	}
	payload := filepath.Join(stage, "payload")
	if err := os.Mkdir(payload, 0700); err != nil {
		return Runtime{}, err
	}
	if err := extractPackage(ctx, file, payload, descriptor.UnpackedSize, report); err != nil {
		return Runtime{}, err
	}
	runtime, err := validateInstalledPackage(ctx, payload, descriptor)
	if err != nil {
		return Runtime{}, err
	}
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	activated, err := options.activate(ctx, root, descriptor, remote, payload)
	if !activated {
		return Runtime{}, err
	}
	runtime.Root = version
	report("ready", 1, 1)
	if downloads != nil {
		err = errors.Join(err, removePart(downloads, file))
	}
	return runtime, err
}

func cleanupStages(root, active string) error {
	// Protect the runtime and any stages used by the chain of current links.
	protected := strings.Split(strings.ToLower(active), string(filepath.Separator))
	for link := filepath.Join(root, "current"); active != "" && link != active; {
		info, err := os.Lstat(link)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			break
		}
		target, err := os.Readlink(link)
		if err != nil {
			return err
		}
		protected = append(protected, strings.Split(strings.ToLower(target), string(filepath.Separator))...)
		if !filepath.IsAbs(target) {
			dir, _ := filepath.Split(link)
			target = dir + target
		}
		link = target
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		kind, suffix, _ := strings.Cut(entry.Name(), "-")
		if !entry.IsDir() || kind != ".install" && kind != ".activate" || slices.Contains(protected, entry.Name()) {
			continue
		}
		// MkdirTemp uses an unpadded decimal uint32.
		n, err := strconv.ParseUint(suffix, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != suffix {
			continue
		}
		stage := filepath.Join(root, entry.Name())
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode() != os.ModeDir|0700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
			continue
		}
		children, err := os.ReadDir(stage)
		if err != nil {
			return err
		}
		if len(children) > 1 {
			continue
		}
		if len(children) == 1 {
			child := children[0]
			if kind == ".install" && (child.Name() != "payload" || !child.IsDir()) {
				continue
			}
			if kind == ".activate" && (child.Name() != "current" || child.Type()&os.ModeSymlink == 0) {
				continue
			}
		}
		if err := os.RemoveAll(stage); err != nil {
			return err
		}
	}
	return nil
}

func cleanupReady(root string, rt Runtime, d PackageDescriptor) (resultErr error) {
	// A pre-launcher installation has no install lock or interrupted installer.
	lock, err := os.OpenFile(filepath.Join(root, ".install.lock"), os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	if _, err := privateDirectory(root); err != nil {
		return err
	}
	current, err := filepath.EvalSymlinks(filepath.Join(root, "current"))
	if err != nil {
		return err
	}
	if current != rt.Root {
		return nil
	}
	if err := cleanupStages(root, current); err != nil {
		return err
	}
	if d.ID != rt.ID() {
		return nil
	}
	downloads, file, err := openPart(root, d, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close(), downloads.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != d.Size {
		return nil
	}
	return removePart(downloads, file)
}

func (o ProvisionOptions) activate(ctx context.Context, root string, d PackageDescriptor, remote bool, payload string) (activated bool, resultErr error) {
	id := d.ID
	var receipt channelState
	if remote {
		lock, state, err := o.RemoteTarget.lockAuthorized(ctx, root, d, nil)
		if err != nil {
			return false, err
		}
		defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
		receipt = state
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if receipt.Sequence != 0 {
		if err := saveCompatibility(root, id, receipt); err != nil {
			return false, err
		}
	} else {
		dir := payload
		if dir == "" {
			dir = filepath.Join(root, id)
		}
		if err := checkCompatibility(ctx, root, Runtime{Root: dir, id: id}); err != nil {
			return false, err
		}
	}
	if payload != "" {
		version := filepath.Join(root, id)
		if err := os.Rename(payload, version); err != nil {
			return false, err
		}
		defer func() {
			if !activated {
				resultErr = errors.Join(resultErr, os.RemoveAll(version))
			}
		}()
	}
	return activatePackage(root, id)
}

func activatePackage(root, id string) (activated bool, resultErr error) {
	stage, err := os.MkdirTemp(root, ".activate-*")
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(stage)) }()
	link := filepath.Join(stage, "current")
	if err := os.Symlink(id, link); err != nil {
		return false, err
	}
	err = os.Rename(link, filepath.Join(root, "current"))
	return err == nil, err
}

func ReadPackageDescriptor(filename string) (PackageDescriptor, error) {
	file, err := os.Open(filename)
	if errors.Is(err, os.ErrNotExist) {
		return PackageDescriptor{}, fmt.Errorf("%w：%s", ErrPackageUnavailable, filename)
	}
	if err != nil {
		return PackageDescriptor{}, err
	}
	var descriptor PackageDescriptor
	decoder := json.NewDecoder(io.LimitReader(file, 64*1024))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&descriptor)
	var trailing any
	if decodeErr == nil {
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			decodeErr = errors.New("FineWine 发行描述符包含多余内容")
		}
	}
	if err := errors.Join(decodeErr, file.Close()); err != nil {
		return PackageDescriptor{}, err
	}
	if err := descriptor.validate(); err != nil {
		return PackageDescriptor{}, err
	}
	return descriptor, nil
}

func (d PackageDescriptor) validate() error {
	digest, err := hex.DecodeString(d.SHA256)
	if d.Schema != 1 || !validRuntimeID(d.ID) || d.Archive != PackageArchiveName || d.Size <= 0 || d.UnpackedSize <= 0 || err != nil || len(digest) != sha256.Size {
		return errors.New("FineWine 发行描述符的版本、文件名、大小或 SHA-256 无效")
	}
	manifestDigest, err := hex.DecodeString(d.ManifestSHA256)
	if err != nil || len(manifestDigest) != sha256.Size {
		return errors.New("FineWine 发行描述符缺少有效的完整文件清单 SHA-256")
	}
	if d.URL != "" {
		return validPackageURL(d.URL)
	}
	return nil
}

func validPackageURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("FineWine 下载地址必须是无用户凭证的 HTTPS 地址")
	}
	return nil
}

func verifyPackage(ctx context.Context, file *os.File, d PackageDescriptor, report func(string, int64, int64)) error {
	report("verifying", 0, d.Size)
	if err := ctx.Err(); err != nil {
		return err
	}
	hash := sha256.New()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != d.Size {
		return errPackageMismatch
	}
	reader := &packageReader{ctx: ctx, reader: io.NewSectionReader(file, 0, d.Size), total: d.Size, report: func(done, total int64) { report("verifying", done, total) }}
	n, err := io.Copy(hash, reader)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	info, err = file.Stat()
	if err != nil {
		return err
	}
	if n != d.Size || info.Size() != d.Size || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), d.SHA256) {
		return errPackageMismatch
	}
	return nil
}

// packageReader applies cancellation within large file copies and bounds UI
// progress events to ten per second instead of one update per buffer.
type packageReader struct {
	ctx    context.Context
	reader io.Reader
	done   int64
	total  int64
	last   time.Time
	report func(int64, int64)
}

func (r *packageReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(buffer)
	r.done += int64(n)
	if r.report != nil && (time.Since(r.last) >= 100*time.Millisecond || err != nil || r.done == r.total) {
		r.report(r.done, r.total)
		r.last = time.Now()
	}
	return n, err
}

func safePackagePath(name string) bool {
	return name != "." && path.Clean(name) == name && filepath.IsLocal(name) && !strings.Contains(name, "\\")
}

func safePackageLink(name, target string) bool {
	return target != "" && !path.IsAbs(target) && !strings.Contains(target, "\\") && filepath.IsLocal(path.Join(path.Dir(name), target))
}

func extractPackage(ctx context.Context, file *os.File, destination string, size int64, report func(string, int64, int64)) (resultErr error) {
	report("extracting", 0, size)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, compressed.Close()) }()
	root, err := os.OpenRoot(destination)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	archive := tar.NewReader(&packageReader{ctx: ctx, reader: compressed})
	seen := make(map[string]bool)
	links := make(map[string]string)
	var done int64
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(header.Name, "/")
		if !safePackagePath(name) || seen[name] {
			return fmt.Errorf("FineWine 归档路径无效或重复：%q", header.Name)
		}
		seen[name] = true
		if err := root.MkdirAll(path.Dir(name), 0755); err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if header.Size < 0 || header.Size > size-done {
				return errors.New("FineWine 归档展开大小超出发行描述符")
			}
			output, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(header.Mode)&0777)
			if err != nil {
				return err
			}
			n, copyErr := io.Copy(output, archive)
			if err := errors.Join(copyErr, output.Close()); err != nil {
				return err
			}
			done += n
			report("extracting", done, size)
		case tar.TypeSymlink:
			if !safePackageLink(name, header.Linkname) {
				return fmt.Errorf("FineWine 归档软链接越界：%s -> %s", name, header.Linkname)
			}
			links[name] = header.Linkname
		default:
			return fmt.Errorf("FineWine 归档包含不支持的条目：%s（类型 %d）", name, header.Typeflag)
		}
	}
	// Reach gzip EOF to verify its checksum, and reject extra tar payloads.
	if n, err := io.Copy(io.Discard, io.LimitReader(&packageReader{ctx: ctx, reader: compressed}, 1)); err != nil {
		return err
	} else if n != 0 {
		return errors.New("FineWine 归档包含额外的展开数据")
	}
	if done != size {
		return fmt.Errorf("FineWine 归档展开大小不符：%d，需要 %d", done, size)
	}
	// Links are created last: archive writes never traverse archive-created links.
	for name, target := range links {
		if err := root.Symlink(target, name); err != nil {
			return err
		}
	}
	for name := range links {
		if _, err := root.Stat(name); err != nil {
			return fmt.Errorf("FineWine 归档链接无效：%s：%w", name, err)
		}
	}
	return nil
}

func validatePackageRuntime(ctx context.Context, root string) (Runtime, error) {
	runtime, err := Open(ctx, root)
	if err != nil {
		return Runtime{}, err
	}
	data, err := os.ReadFile(filepath.Join(root, "runtime.json"))
	if err != nil {
		return Runtime{}, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Runtime{}, err
	}
	// Open hashes launch-critical files; installation additionally verifies every
	// file declared by the build, including future manifest additions.
	for name, digest := range m.Files {
		if err := ctx.Err(); err != nil {
			return Runtime{}, err
		}
		if err := verifyFile(filepath.Join(root, name), digest, false); err != nil {
			return Runtime{}, fmt.Errorf("FineWine 清单文件 %s：%w", name, err)
		}
	}
	for _, directory := range []string{"share/wine/mono", "share/wine/gecko", "lib/gstreamer-1.0", "lib/gstreamer-deps"} {
		entries, err := os.ReadDir(filepath.Join(root, directory))
		if err != nil {
			return Runtime{}, fmt.Errorf("FineWine 必需环境 %s：%w", directory, err)
		}
		if len(entries) == 0 {
			return Runtime{}, fmt.Errorf("FineWine 必需环境目录为空：%s", directory)
		}
	}
	return runtime, nil
}

func validateInstalledPackage(ctx context.Context, directory string, descriptor PackageDescriptor) (Runtime, error) {
	info, err := os.Lstat(directory)
	if err != nil {
		return Runtime{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Runtime{}, errors.New("FineWine 版本路径必须是普通目录")
	}
	if err := verifyFile(filepath.Join(directory, "runtime.json"), descriptor.ManifestSHA256, false); err != nil {
		return Runtime{}, fmt.Errorf("FineWine 完整文件清单与发行描述符不一致：%w", err)
	}
	runtime, err := validatePackageRuntime(ctx, directory)
	if err != nil {
		return Runtime{}, err
	}
	if runtime.id != descriptor.ID {
		return Runtime{}, errors.New("FineWine 安装包版本与发行描述符不一致")
	}
	data, err := os.ReadFile(filepath.Join(directory, "runtime.json"))
	if err != nil {
		return Runtime{}, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Runtime{}, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return Runtime{}, err
	}
	var size int64
	walkErr := filepath.WalkDir(directory, func(filename string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if filename == directory {
			return nil
		}
		name, err := filepath.Rel(directory, filename)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := root.Readlink(name)
			if err != nil {
				return err
			}
			if !safePackageLink(filepath.ToSlash(name), target) {
				return fmt.Errorf("FineWine 安装目录包含外部软链接：%s", name)
			}
			info, err = root.Stat(name)
			if err != nil {
				return err
			}
		} else if info.Mode().IsRegular() {
			size += info.Size()
		}
		if info.Mode().IsRegular() && name != "runtime.json" {
			if _, exists := m.Files[filepath.ToSlash(name)]; !exists {
				return fmt.Errorf("FineWine 安装目录包含未列入清单的文件：%s", name)
			}
		} else if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("FineWine 安装目录包含特殊文件：%s", name)
		}
		return nil
	})
	if err := errors.Join(walkErr, root.Close()); err != nil {
		return Runtime{}, err
	}
	if size != descriptor.UnpackedSize {
		return Runtime{}, errors.New("FineWine 安装目录总大小与发行描述符不一致")
	}
	return runtime, nil
}

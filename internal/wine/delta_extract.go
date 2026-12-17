package wine

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func transferDescriptor(d PackageDescriptor, delta *ChannelDelta) PackageDescriptor {
	if delta != nil {
		d.Size, d.SHA256, d.URL = delta.Size, delta.SHA256, delta.URL
	}
	return d
}

func readDeltaIndex(tr *tar.Reader, d PackageDescriptor, delta *ChannelDelta) (deltaIndex, int64, error) {
	var idx deltaIndex
	h, err := tr.Next()
	if err != nil {
		return idx, 0, err
	}
	if h.Name != deltaName || h.Typeflag != tar.TypeReg || h.Size < 1 || h.Size > deltaLimit {
		return idx, 0, errArchiveContent
	}
	raw, err := io.ReadAll(tr)
	if err != nil {
		return idx, 0, err
	}
	required := json.UnmarshalFunc(func(data []byte, item *reuseEntry) error {
		item.Size = -1
		item.Mode = os.ModeIrregular
		return json.Unmarshal(data, item, json.RejectUnknownMembers(true))
	})
	if json.Unmarshal(raw, &idx, json.RejectUnknownMembers(true), json.WithUnmarshalers(required)) != nil || idx.Schema != 1 || idx.FromID != delta.FromID || idx.FromManifestSHA256 != delta.FromManifestSHA256 || idx.ToID != d.ID || idx.ToManifestSHA256 != d.ManifestSHA256 || idx.Reuse == nil {
		return idx, 0, errArchiveContent
	}
	var total int64
	var last string
	for _, r := range idx.Reuse {
		if r.Path <= last || !safePackagePath(r.Path) || r.Path == "runtime.json" || r.Path == deltaName || r.Size < 0 || r.Size > d.UnpackedSize-total || r.Mode > 0777 {
			return idx, 0, errArchiveContent
		}
		last = r.Path
		total += r.Size
	}
	return idx, total, nil
}

func copyReuse(ctx context.Context, source, target *os.Root, r reuseEntry, digest string, progress func(int64, int64)) error {
	f, err := openSource(source, r.Path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s", errReuseMismatch, r.Path)
	}
	if err != nil {
		return err
	}
	out, err := target.OpenFile(r.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.Join(err, f.Close())
	}
	hash := sha256.New()
	reader := &packageReader{ctx: ctx, reader: io.LimitReader(f, r.Size), report: progress, total: r.Size}
	n, err := io.Copy(io.MultiWriter(out, hash), reader)
	if err == nil {
		var info os.FileInfo
		info, err = f.Stat()
		if err == nil && info.Size() != r.Size {
			err = fmt.Errorf("%w: %s", errReuseMismatch, r.Path)
		}
	}
	if err == nil {
		err = out.Chmod(r.Mode)
	}
	if err := errors.Join(err, f.Close(), out.Close()); err != nil {
		return err
	}
	if n != r.Size || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		return fmt.Errorf("%w: %s", errReuseMismatch, r.Path)
	}
	return nil
}

// rebuildPackage verifies and materializes a full or delta archive into an empty staging directory.
func rebuildPackage(ctx context.Context, file *os.File, destination string, d PackageDescriptor, source string, delta *ChannelDelta, report func(string, int64, int64)) (Runtime, error) {
	if err := verifyPackage(ctx, file, transferDescriptor(d, delta), report); err != nil {
		return Runtime{}, err
	}
	if err := checkSpace(destination, 0, d.UnpackedSize); err != nil {
		return Runtime{}, err
	}
	if err := extractPackage(ctx, file, destination, d, source, delta, report); err != nil {
		return Runtime{}, err
	}
	return validateInstalledPackage(ctx, destination, d)
}

func extractPackage(ctx context.Context, file *os.File, destination string, d PackageDescriptor, source string, delta *ChannelDelta, report func(string, int64, int64)) (resultErr error) {
	if d.UnpackedSize <= 0 || d.UnpackedSize > math.MaxInt64-(64<<20) {
		return errArchiveContent
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	raw := bufio.NewReader(file)
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return err
	}
	gz.Multistream(false)
	defer func() { resultErr = errors.Join(resultErr, gz.Close()) }()
	limit := &io.LimitedReader{R: &packageReader{ctx: ctx, reader: gz}, N: d.UnpackedSize + (64 << 20)}
	tr := tar.NewReader(limit)
	dest, err := openTree(destination)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dest.Close()) }()
	var idx deltaIndex
	var reused int64
	count := 0
	if delta != nil {
		idx, reused, err = readDeltaIndex(tr, d, delta)
		if err != nil {
			return err
		}
		count = 1 + len(idx.Reuse)
	}
	size := d.UnpackedSize - reused
	report("extracting", 0, size)
	var done int64
	seen := map[string]bool{}
	files := map[string]bool{}
	dirs := map[string]os.FileMode{".": 0700}
	links := map[string]string{}
	var dirNames []string
	register := func(name string) error {
		key := norm.NFC.String(strings.ToLower(name))
		_, parent := dirs[path.Dir(name)]
		if !utf8.ValidString(name) || !safePackagePath(name) || !parent || seen[key] || delta != nil && key == deltaName {
			return fmt.Errorf("%w: %q", errArchiveContent, name)
		}
		seen[key] = true
		return nil
	}
	phase := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		count++
		if count > memberLimit {
			return errArchiveContent
		}
		name := h.Name
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if err := register(name); err != nil {
			return err
		}
		if name == "runtime.json" && (h.Typeflag != tar.TypeReg || h.Size > manifestLimit) {
			return errArchiveContent
		}
		if delta != nil {
			order := map[byte]int{tar.TypeDir: 1, tar.TypeSymlink: 2, tar.TypeReg: 3}[h.Typeflag]
			if count == len(idx.Reuse)+2 {
				if name != "runtime.json" {
					return errArchiveContent
				}
			} else {
				if order < phase {
					return errArchiveContent
				}
				phase = order
			}
		}
		mode := os.FileMode(h.Mode) & 0777
		switch h.Typeflag {
		case tar.TypeDir:
			if err := dest.Mkdir(name, 0700); err != nil {
				return err
			}
			dirs[name] = mode
			dirNames = append(dirNames, name)
		case tar.TypeSymlink:
			if !safePackageLink(name, h.Linkname) {
				return errArchiveContent
			}
			links[name] = h.Linkname
			files[name] = true
		case tar.TypeReg:
			if h.Size < 0 || h.Size > size-done {
				return errArchiveContent
			}
			out, err := dest.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			n, err := io.Copy(out, tr)
			if err == nil {
				err = out.Chmod(mode)
			}
			if err := errors.Join(err, out.Close()); err != nil {
				return err
			}
			files[name] = true
			done += n
			report("extracting", done, size)
		default:
			return errArchiveContent
		}
	}
	if done != size || !files["runtime.json"] {
		return errArchiveContent
	}
	n, err := io.Copy(io.Discard, io.LimitReader(limit, 1))
	if err != nil {
		return err
	}
	if n != 0 || limit.N == 0 {
		return errArchiveContent
	}
	if _, err := raw.ReadByte(); err != io.EOF {
		if err != nil {
			return err
		}
		return errArchiveContent
	}
	delete(files, "runtime.json")
	m, digest, err := treeManifest(dest)
	if err != nil {
		return err
	}
	if digest != d.ManifestSHA256 || m.ID != d.ID {
		return errArchiveContent
	}
	for _, r := range idx.Reuse {
		if err := register(r.Path); err != nil {
			return err
		}
		files[r.Path] = true
	}
	if len(m.Files) != len(files) {
		return errArchiveContent
	}
	for name := range files {
		if !validDigest(m.Files[name]) {
			return errArchiveContent
		}
	}
	if delta != nil {
		src, err := openTree(source)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, src.Close()) }()
		old, digest, err := treeManifest(src)
		if err != nil {
			return err
		}
		if old.ID != idx.FromID || digest != idx.FromManifestSHA256 {
			return errUnsafeSource
		}
		for _, r := range idx.Reuse {
			if old.Files[r.Path] != m.Files[r.Path] {
				return errArchiveContent
			}
		}
		var copied int64
		report("copying", 0, reused)
		for _, r := range idx.Reuse {
			if err := copyReuse(ctx, src, dest, r, m.Files[r.Path], func(n, _ int64) { report("copying", copied+n, reused) }); err != nil {
				return err
			}
			copied += r.Size
		}
	}
	for name, target := range links {
		if err := dest.Symlink(target, name); err != nil {
			return err
		}
	}
	for name := range links {
		info, err := dest.Stat(name)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return fmt.Errorf("%w: %s: %v", errArchiveContent, name, err)
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errArchiveContent
		}
	}
	for _, name := range slices.Backward(dirNames) {
		if err := dest.Chmod(name, dirs[name]); err != nil {
			return err
		}
	}
	return nil
}

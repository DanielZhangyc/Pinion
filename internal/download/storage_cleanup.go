package download

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/ebitengine/purego"
)

const legacyReceiptFile = ".pinion-verified-volumes.json"

// Only the previous root gets this extra field in its version record.
// It binds activation to the original record, manifest inode and game
// directory. It grants no ownership of files or authority to remove packs.
type previousInstallation struct {
	Record
	Activation string `json:"activation_sha256,omitempty"`
}

func activationDigest(root *os.Root, r Record) (string, error) {
	identity, err := installationIdentity(root, r)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(struct {
		Record
		Identity installationProof
	}{r, identity})
	if err != nil {
		return "", err
	}
	return ownershipDigest(data), nil
}

// CacheCleanupResult reports verified volumes removed by MaintainCache.
type CacheCleanupResult struct {
	Removed    int
	FreedBytes int64
}

// Evidence for one completed version, held only under the installation lock.
type storageCandidate struct {
	record    Record
	parent    fileID
	files     map[string]verifiedVolume
	cacheBase string
	receipt   volumeReceipt
	volumes   map[string]*verifiedVolume
	flagged   map[string]bool
	isolated  map[int]string
	legacy    bool
	verified  installedFiles
	cutoff    int64
}

// Matches the root-level executable selected by launch.profile.
func storageExecutable(game GameID) string {
	if game == Endfield {
		return "Endfield.exe"
	}
	return "Arknights.exe"
}

func (s *storageCandidate) volumeName(i int) string {
	if name := s.isolated[i]; name != "" {
		return name
	}
	return packName(s.cacheBase, i)
}

func (s *storageCandidate) remember(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() && !singleRegular(info) {
		return ErrStorageChanged
	}
	s.files[name] = identifyVolume(info, "")
	return nil
}

// PendingCacheHint estimates candidate cache volume count and size via Lstat
// only. It never reads archives, acquires locks, or authorizes deletion.
func (m *Manager) PendingCacheHint(installed Record) (volumes int, bytes int64) {
	if _, err := distributionFor(installed.Game); err != nil || m.root == "" {
		return 0, 0
	}
	parent, err := os.OpenRoot(m.root)
	if err != nil {
		return 0, 0
	}
	defer parent.Close()
	if err := checkDirs(parent, string(installed.Game)); err != nil {
		return 0, 0
	}
	root, err := parent.OpenRoot(string(installed.Game))
	if err != nil {
		return 0, 0
	}
	defer root.Close()
	addDir := func(dir string) {
		n, size := countPackDir(root, dir)
		volumes += n
		bytes += size
	}
	addLegacyDirs := func(base string) {
		addDir(path.Join(base, "cache"))
		entries, err := readStorageDir(root, base)
		if err != nil {
			return
		}
		for _, entry := range entries {
			id, ok := strings.CutPrefix(entry.Name(), "differential-")
			if ok && validMD5(id) && entry.IsDir() {
				addDir(path.Join(base, entry.Name(), "cache"))
			}
		}
	}
	var activeBase string
	if installed.Directory != "" && validVersion(installed.Version) {
		base := recordBase(installed)
		if path.Base(base) == installed.Version || validMD5(installed.ManifestMD5) && path.Base(base) == installed.Version+"-"+installed.ManifestMD5 {
			activeBase = base
			if installed.Receipt != nil && installed.Receipt.Differential != "" {
				if validMD5(installed.Receipt.Differential) {
					addDir(path.Join(base, "differential-"+installed.Receipt.Differential, "cache"))
				}
			} else if installed.Receipt != nil {
				addDir(path.Join(base, "cache"))
			} else {
				addLegacyDirs(base)
			}
		}
	}
	entries, err := readStorageDir(root, "versions")
	if err != nil {
		return volumes, bytes
	}
	for _, entry := range entries {
		base := path.Join("versions", entry.Name())
		if !entry.IsDir() || base == activeBase {
			continue
		}
		version, suffix, qualified := strings.Cut(entry.Name(), "-")
		if !validVersion(version) || qualified && !validMD5(suffix) {
			continue
		}
		if info, err := root.Lstat(path.Join(base, "completed.json")); err != nil || !singleRegular(info) {
			continue
		}
		addLegacyDirs(base)
	}
	return volumes, bytes
}

func countPackDir(root *os.Root, dir string) (int, int64) {
	if err := checkDirs(root, dir); err != nil {
		return 0, 0
	}
	entries, err := readStorageDir(root, dir)
	if err != nil {
		return 0, 0
	}
	var volumes int
	var total int64
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), "package.zip.")
		if !ok || suffix == "" || strings.Trim(suffix, "0123456789") != "" {
			continue
		}
		info, err := root.Lstat(path.Join(dir, entry.Name()))
		if err != nil || !singleRegular(info) || info.Size() <= 0 {
			continue
		}
		volumes++
		total += info.Size()
	}
	return volumes, total
}

// MaintainCache runs once per idle installation. The caller holds
// launch.LockForUpdate. The selected installation must still be current
// after acquiring the channel's installation lock.
func (m *Manager) MaintainCache(ctx context.Context, installed Record) (res CacheCleanupResult, result error) {
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if installed.binding.Active.Inode == 0 {
		return res, ErrStorageChanged
	}
	c, err := openStorageChannel(m.root, installed.Game)
	if err != nil {
		return res, err
	}
	if c == nil {
		return res, ErrStorageChanged
	}
	defer func() { result = errors.Join(result, c.close()) }()
	active, err := loadRecord(c.root, c.game)
	if err != nil {
		return res, err
	}
	binding, err := bindInstallation(c.root, active)
	if err != nil {
		return res, err
	}
	if binding != installed.binding || binding.Parent != c.parent.inode {
		return res, ErrStorageChanged
	}
	installed.binding = uninstallBinding{}
	installed.CleanupWarning = nil
	if !reflect.DeepEqual(installed, active) {
		return res, ErrStorageChanged
	}
	versions := []Record{active}
	result = visitActivated(ctx, c, active, func(old Record, _ installedFiles) error {
		versions = append(versions, old)
		return nil
	})
	// Treat each proven group independently. One locked volume must not
	// strand other versions, but a broken active binding stops the channel.
	for i, version := range versions {
		if err := ctx.Err(); err != nil {
			return res, errors.Join(result, err)
		}
		source, err := versionStorage(ctx, c, version)
		if err != nil {
			result = errors.Join(result, err)
			if i == 0 && errors.Is(err, ErrStorageChanged) {
				break
			}
			continue
		}
		if source != nil {
			part, err := source.clean(ctx, c)
			res.Removed += part.Removed
			res.FreedBytes += part.FreedBytes
			result = errors.Join(result, err)
			if errors.Is(err, ErrStorageChanged) {
				break
			}
		}
	}
	return res, result
}

func checkVersionRecord(root *os.Root, record Record) error {
	for _, name := range []string{"completed.json", path.Join(recordBase(record), "completed.json")} {
		info, err := root.Lstat(name)
		if err != nil || !singleRegular(info) || info.Size() > metadataLimit {
			return errors.Join(ErrStorageChanged, err)
		}
	}
	version, err := versionCompleted(root, recordBase(record), Plan{Game: record.Game, Version: record.Version, ManifestMD5: record.ManifestMD5})
	if err != nil {
		return errors.Join(ErrStorageChanged, err)
	}
	if version == nil || !reflect.DeepEqual(*version, record) {
		return ErrStorageChanged
	}
	return nil
}

func (s *storageCandidate) loadReceipt(root *os.Root) (*volumeReceipt, error) {
	receipt := s.record.Receipt
	if receipt == nil {
		// Reopen a legacy group after a partial cleanup without changing either
		// launcher completion record or treating a truncated archive as complete.
		name := path.Join(recordBase(s.record), legacyReceiptFile)
		if err := s.remember(root, name); err == nil {
			if s.files[name].Size > metadataLimit {
				return nil, ErrStorageChanged
			}
			data, err := root.ReadFile(name)
			if err != nil {
				return nil, err
			}
			var saved Record
			if err := json.Unmarshal(data, &saved); err != nil {
				return nil, err
			}
			receipt = saved.Receipt
			saved.Receipt = nil
			// A verified switch back to the same directory and manifest
			// republishes completed.json with a new activation time.
			if saved.CompletedAt.IsZero() || saved.CompletedAt.After(s.record.CompletedAt) {
				return nil, ErrStorageChanged
			}
			s.cutoff = min(s.cutoff, saved.installationCutoff())
			saved.InstalledNS = s.record.InstalledNS
			saved.CompletedAt = s.record.CompletedAt
			if receipt == nil || saved != s.record {
				return nil, ErrStorageChanged
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if receipt == nil {
		return nil, nil
	}
	if len(receipt.Volumes) == 0 {
		return nil, ErrStorageChanged
	}
	if receipt.Differential != "" && (!validMD5(receipt.Differential) || volumeGroupID(receipt.Volumes) != receipt.Differential) {
		return nil, ErrStorageChanged
	}
	return receipt, nil
}

// Historical versions need independent proof of activation before use here.
func versionStorage(ctx context.Context, c *storageChannel, record Record) (*storageCandidate, error) {
	root := c.root
	base := recordBase(record)
	if record.Game != c.game {
		return nil, ErrStorageChanged
	}
	if err := checkVersionRecord(root, record); err != nil {
		return nil, err
	}
	s := &storageCandidate{record: record, parent: c.parent, files: map[string]verifiedVolume{}, cacheBase: base, volumes: map[string]*verifiedVolume{}, cutoff: record.installationCutoff()}
	for _, name := range []string{".", ".lock", ".gryph-download.json", "completed.json", "versions", base, path.Join(base, "completed.json"), path.Join(base, "manifest.md5"), path.Join(base, "game")} {
		if err := s.remember(root, name); err != nil {
			return nil, errors.Join(ErrStorageChanged, err)
		}
	}
	lock, err := c.lock.Stat()
	if err != nil {
		return nil, errors.Join(ErrStorageChanged, err)
	}
	if identifyVolume(lock, "") != s.files[".lock"] {
		return nil, ErrStorageChanged
	}
	receipt, err := s.loadReceipt(root)
	if err != nil {
		return nil, err
	}
	if receipt == nil {
		if err := s.discoverLegacy(ctx, root); err != nil {
			return nil, err
		}
	} else {
		s.receipt = volumeReceipt{Differential: receipt.Differential, Volumes: slices.Clone(receipt.Volumes)}
		if receipt.Differential != "" {
			s.cacheBase = path.Join(base, "differential-"+receipt.Differential)
		}
		if err := checkDirs(root, path.Join(s.cacheBase, "cache")); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
		if err := s.findIsolated(ctx, root); err != nil {
			return nil, err
		}
		allowStampOnly := record.Receipt == nil && s.receipt.Differential == ""
		for i := range s.receipt.Volumes {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			v := &s.receipt.Volumes[i]
			name := s.volumeName(i)
			info, err := root.Lstat(name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !singleRegular(info) || info.Size() != v.Size || v.Size <= 0 {
				continue
			}
			if info.Sys().(*syscall.Stat_t).Birthtimespec.Nano() > s.cutoff {
				continue
			}
			if v.MD5 == "" {
				// Legacy full receipts omit whole-volume MD5 for unflagged
				// volumes; retry requires an untouched inode, size, and ctime.
				if !allowStampOnly || s.isolated[i] != "" || info.ModTime().UnixNano() > s.cutoff || identifyVolume(info, "") != *v {
					continue
				}
				s.volumes[name] = v
				continue
			}
			if !validMD5(v.MD5) {
				continue
			}
			current := identifyVolume(info, v.MD5)
			if current.Device != v.Device || current.Inode != v.Inode {
				continue
			}
			// Removing an immutable flag changes ctime too. Check the digest
			// on the actual inode once, then bind removal to its new stamp.
			verified, err := verifiedFile(ctx, root, name, v.Size, v.MD5)
			if err != nil {
				if errors.Is(err, ErrChecksum) && (current.Changed != v.Changed || s.isolated[i] != "") {
					continue
				}
				return nil, err
			}
			if !singleRegular(verified) || identifyVolume(verified, v.MD5) != current {
				return nil, ErrStorageChanged
			}
			*v = current
			s.volumes[name] = v
		}
	}
	if len(s.volumes) == 0 {
		return nil, nil
	}
	exe := path.Join(base, "game", storageExecutable(c.game))
	info, err := root.Lstat(exe)
	if err != nil {
		return nil, err
	}
	if !singleRegular(info) || info.Size() == 0 {
		return nil, ErrStorageChanged
	}
	s.files[exe] = identifyVolume(info, "")
	if !s.legacy && s.receipt.Differential != "" {
		target := path.Join(base, "target-game_files")
		if err := s.remember(root, target); err != nil {
			return nil, err
		}
		if s.files[target].Size > metadataLimit {
			return nil, ErrStorageChanged
		}
		if err := verifyFile(ctx, root, target, s.files[target].Size, record.ManifestMD5); err != nil {
			return nil, err
		}
	}
	for _, dir := range []string{s.cacheBase, path.Join(s.cacheBase, "cache")} {
		if err := s.remember(root, dir); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// A crash can leave a moved volume between Rename and unlink. Probe only
// our one-level private directories. No random name authorizes deletion:
// the receipt checks above still require the original inode and full digest.
func (s *storageCandidate) findIsolated(ctx context.Context, root *os.Root) error {
	ids := make(map[fileID]int, len(s.receipt.Volumes))
	for i, v := range s.receipt.Volumes {
		ids[fileID{v.Device, v.Inode}] = i
	}
	return visitIsolated(ctx, root, path.Join(s.cacheBase, "cache"), func(full string, parent, fi os.FileInfo) error {
		i, ok := ids[idOf(fi)]
		if !ok || fi.Size() != s.receipt.Volumes[i].Size {
			return nil
		}
		if s.isolated == nil {
			s.isolated = map[int]string{}
		}
		s.isolated[i] = full
		s.files[path.Dir(full)] = identifyVolume(parent, "")
		return nil
	})
}

// Both names are generated by crypto/rand.Text in removeCheckedVolume.
func cleanupToken(name string) bool {
	return len(name) == 26 && strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

func visitIsolated(ctx context.Context, root *os.Root, dir string, visit func(string, os.FileInfo, os.FileInfo) error) error {
	entries, err := readStorageDir(root, dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		suffix, ok := strings.CutPrefix(entry.Name(), cleanupPrefix)
		if !entry.IsDir() || !ok || !cleanupToken(suffix) {
			continue
		}
		private := path.Join(dir, entry.Name())
		info, err := root.Lstat(private)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode().Perm() != 0700 {
			continue
		}
		children, err := readStorageDir(root, private)
		if err != nil {
			return err
		}
		for _, child := range children {
			if !child.Type().IsRegular() || !cleanupToken(child.Name()) {
				continue
			}
			full := path.Join(private, child.Name())
			fi, err := root.Lstat(full)
			if err != nil {
				return err
			}
			if singleRegular(fi) {
				if err := visit(full, info, fi); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func volumeGroupID(volumes []verifiedVolume) string {
	var b strings.Builder
	for _, v := range volumes {
		fmt.Fprintf(&b, "%s:%d\n", v.MD5, v.Size)
	}
	return sumMD5([]byte(b.String()))
}

func (s *storageCandidate) verifyVolumes(ctx context.Context, root *os.Root) error {
	return s.verifySelectedVolumes(ctx, root, nil)
}

func (s *storageCandidate) verifySelectedVolumes(ctx context.Context, root *os.Root, selected map[string]bool) error {
	for i := range s.receipt.Volumes {
		name := s.volumeName(i)
		v := s.volumes[name]
		if v == nil || selected != nil && !selected[name] {
			continue
		}
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			return errors.Join(err, f.Close())
		}
		if !singleRegular(info) || identifyVolume(info, v.MD5) != *v {
			return errors.Join(ErrStorageChanged, f.Close())
		}
		hash := md5.New()
		n, err := io.Copy(hash, &contextReader{ctx: ctx, r: f})
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		digest := hex.EncodeToString(hash.Sum(nil))
		if n != v.Size || v.MD5 != "" && digest != v.MD5 {
			return ErrStorageChanged
		}
		v.MD5 = digest
	}
	if selected == nil {
		if id := s.receipt.Differential; id != "" && volumeGroupID(s.receipt.Volumes) != id {
			return ErrStorageChanged
		}
	}
	return nil
}

func (s *storageCandidate) saveLegacyReceipt(root *os.Root) error {
	saved := s.record
	saved.Receipt = &s.receipt
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	return publishEvidence(root, recordBase(saved), legacyReceiptFile, data)
}

func writeMetadataTemp(dir *os.Root, name string, data []byte) (string, error) {
	tmp := name + "." + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", errors.Join(err, dir.Remove(tmp))
	}
	return tmp, nil
}

func publishEvidence(root *os.Root, base, name string, data []byte) (result error) {
	dir, err := root.OpenRoot(base)
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp, err := writeMetadataTemp(dir, name, data)
	if err != nil {
		return err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, dir.Remove(tmp))
		}
	}()
	// Darwin RENAME_EXCL publishes the complete file in one step, without
	// overwriting another writer or leaving two links after a crash.
	parent, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	var rename func(int32, string, int32, string, uint32) int32
	var errno func() *int32
	purego.RegisterLibFunc(&rename, purego.RTLD_DEFAULT, "renameatx_np")
	purego.RegisterLibFunc(&errno, purego.RTLD_DEFAULT, "__error")
	const renameExclusive = 0x4
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	code := errno()
	fd := int32(parent.Fd())
	if rename(fd, tmp, fd, name, renameExclusive) != 0 {
		return syscall.Errno(*code)
	}
	return nil
}

func (s *storageCandidate) clean(ctx context.Context, c *storageChannel) (CacheCleanupResult, error) {
	if err := s.prepareCleanup(ctx, c); err != nil {
		return CacheCleanupResult{}, err
	}
	return s.removeVolumes(ctx, c.root)
}

func (s *storageCandidate) prepareCleanup(ctx context.Context, c *storageChannel) error {
	root := c.root
	_, proofErr := loadOwnership(root, s.record)
	if proofErr != nil && !errors.Is(proofErr, os.ErrNotExist) {
		return proofErr
	}
	if s.legacy {
		if s.receipt.Differential != "" {
			if err := s.verifyVolumes(ctx, root); err != nil {
				return err
			}
		} else if len(s.flagged) != 0 {
			if err := s.verifySelectedVolumes(ctx, root, s.flagged); err != nil {
				return err
			}
		}
	} else if proofErr != nil {
		if len(s.volumes) != len(s.receipt.Volumes) || len(s.isolated) != 0 {
			if s.receipt.Differential == "" {
				return ErrStorageChanged
			}
			// The independent, digest-bound target manifest survives a
			// partially removed patch. Never infer sidecars from their names.
			s.verified = make(installedFiles)
			if err := s.checkLegacyPatch(ctx, root, nil); err != nil {
				return err
			}
		} else if err := s.checkLegacyArchive(ctx, root); err != nil {
			return err
		}
	}
	// Verifying an archive can take time. Recheck the root and every
	// recorded identity before touching the first file.
	if err := realAncestors(root.Name()); err != nil {
		return errors.Join(ErrStorageChanged, err)
	}
	parent, err := os.Lstat(path.Dir(root.Name()))
	if err != nil || idOf(parent) != s.parent {
		return errors.Join(ErrStorageChanged, err)
	}
	reopened, err := os.Lstat(root.Name())
	if err != nil || !reopened.IsDir() || identifyVolume(reopened, "") != s.files["."] {
		return errors.Join(ErrStorageChanged, err)
	}
	for name, stamp := range s.files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		info, err := root.Lstat(name)
		if err != nil || identifyVolume(info, "") != stamp {
			return errors.Join(ErrStorageChanged, err)
		}
	}
	for name, v := range s.volumes {
		info, err := root.Lstat(name)
		if err != nil || !singleRegular(info) || identifyVolume(info, v.MD5) != *v {
			return errors.Join(ErrStorageChanged, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if proofErr != nil {
		if err := s.preserveOwnership(root); err != nil {
			return err
		}
	}
	return nil
}

func (s *storageCandidate) removeVolumes(ctx context.Context, root *os.Root) (CacheCleanupResult, error) {
	dir := path.Join(s.cacheBase, "cache")
	cache, err := root.OpenRoot(dir)
	if err != nil {
		return CacheCleanupResult{}, err
	}
	info, err := cache.Lstat(".")
	if err != nil || identifyVolume(info, "") != s.files[dir] {
		return CacheCleanupResult{}, errors.Join(ErrStorageChanged, err, cache.Close())
	}
	var res CacheCleanupResult
	var failures error
	for i := range s.receipt.Volumes {
		full := s.volumeName(i)
		v := s.volumes[full]
		if v == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			failures = errors.Join(failures, err)
			break
		}
		name := strings.TrimPrefix(full, dir+"/")
		info, err := cache.Lstat(name)
		if err != nil || !singleRegular(info) || identifyVolume(info, v.MD5) != *v {
			failures = errors.Join(failures, ErrStorageChanged, err)
			break
		}
		if s.isolated[i] != "" {
			err = finishIsolatedVolume(cache, path.Base(packName(s.cacheBase, i)), name, info)
		} else {
			err = removeCheckedVolume(cache, name, info)
		}
		if err != nil {
			failures = errors.Join(failures, err)
			break
		}
		res.Removed++
		res.FreedBytes += v.Size
	}
	return res, errors.Join(failures, cache.Close())
}

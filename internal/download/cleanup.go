package download

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"
	"syscall"
)

// Keep the ownership digest small in the two frequently read records.
// Signed URLs and passwords never enter either record.
type volumeReceipt struct {
	Ownership    string            `json:"ownership_sha256,omitempty"`
	Excluded     []string          `json:"unowned,omitempty"`
	Aliases      map[string]string `json:"archive_aliases,omitempty"`
	Differential string            `json:"differential,omitempty"`
	Volumes      []verifiedVolume  `json:"volumes"`
}

type verifiedVolume struct {
	MD5     string `json:"md5"`
	Size    int64  `json:"size"`
	Device  int64  `json:"device"`
	Inode   uint64 `json:"inode"`
	Changed int64  `json:"changed_ns"`
}

func identifyVolume(info os.FileInfo, digest string) verifiedVolume {
	st := info.Sys().(*syscall.Stat_t)
	return verifiedVolume{MD5: digest, Size: info.Size(), Device: int64(st.Dev), Inode: st.Ino, Changed: st.Ctimespec.Nano()}
}

// Called under the installation lock with the in-memory receipt from this
// download only. Check ctime before moving the file, as rename may change it.
func (r *volumeReceipt) removeVerified(root *os.Root, base string) error {
	if r.Differential != "" {
		base = path.Join(base, "differential-"+r.Differential)
	}
	dir := path.Join(base, "cache")
	if err := checkDirs(root, dir); err != nil {
		return err
	}
	cache, err := root.OpenRoot(dir)
	if err != nil {
		return err
	}
	var failed error
	for i, v := range r.Volumes {
		name := path.Base(packName(base, i))
		info, err := cache.Lstat(name)
		if err == nil {
			if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || identifyVolume(info, v.MD5) != v {
				err = fmt.Errorf("%s: package identity changed", name)
			} else {
				err = removeCheckedVolume(cache, name, info)
			}
		}
		if err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return errors.Join(failed, cache.Close())
}

const cleanupPrefix = ".pinion-cleanup-"

func removeCheckedVolume(cache *os.Root, name string, checked os.FileInfo) error {
	// Never unlink a public package name. A concurrent writer may have
	// replaced it after Lstat, or may reuse it immediately after Rename.
	dir := cleanupPrefix + rand.Text()
	if err := cache.Mkdir(dir, 0700); err != nil {
		return err
	}
	isolated := path.Join(dir, rand.Text())
	if err := cache.Rename(name, isolated); err != nil {
		return errors.Join(err, cache.Remove(dir))
	}
	err := finishIsolatedVolume(cache, name, isolated, checked)
	return errors.Join(err, cache.Remove(dir))
}

func finishIsolatedVolume(cache *os.Root, name, isolated string, checked os.FileInfo) error {
	dir, entry := path.Dir(isolated), path.Base(isolated)
	if err := checkDirs(cache, dir); err != nil {
		return fmt.Errorf("%s: %w", isolated, err)
	}
	private, err := cache.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("%s: %w", isolated, err)
	}
	defer private.Close()
	moved, err := private.Lstat(entry)
	if err != nil {
		return fmt.Errorf("%s: %w", isolated, err)
	}
	// Unlike ctime, file identity, size and mtime survive a rename.
	if !moved.Mode().IsRegular() || moved.Sys().(*syscall.Stat_t).Nlink != 1 ||
		!os.SameFile(checked, moved) || moved.Size() != checked.Size() || !moved.ModTime().Equal(checked.ModTime()) {
		err = fmt.Errorf("%s: package changed during cleanup: %w", name, ErrStorageChanged)
	} else {
		err = private.Remove(entry)
		if err == nil {
			return nil
		}
	}
	// Link is exclusive and does not follow a symlink. Never rename over
	// another writer's new file. Leave the isolated entry intact on failure.
	if restoreErr := cache.Link(isolated, name); restoreErr != nil {
		return errors.Join(err, fmt.Errorf("restore %s from %s: %w", name, isolated, restoreErr))
	}
	restored, restoreErr := cache.Lstat(name)
	if restoreErr != nil || !os.SameFile(moved, restored) {
		return errors.Join(err, restoreErr, fmt.Errorf("restore changed, retained %s", isolated))
	}
	return errors.Join(err, private.Remove(entry))
}

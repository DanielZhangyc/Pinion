package download

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	ErrStorageBusy    = errors.New("installation lock busy")
	ErrStorageChanged = errors.New("download storage changed")
)

type fileID struct {
	device int64
	inode  uint64
}

func idOf(info os.FileInfo) fileID {
	st := info.Sys().(*syscall.Stat_t)
	return fileID{int64(st.Dev), st.Ino}
}

func realAncestors(name string) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return fmt.Errorf("invalid storage path %q", name)
	}
	p := "/"
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(name), "/"), "/") {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%w: not a real directory: %s", ErrStorageChanged, p)
		}
	}
	return nil
}

type storageChannel struct {
	root   *os.Root
	lock   *os.File
	game   GameID
	parent fileID
}

func (c *storageChannel) close() error { return errors.Join(c.lock.Close(), c.root.Close()) }

// Neither maintenance nor uninstall may create a lock or adopt a folder.
func openStorageChannel(directory string, game GameID) (*storageChannel, error) {
	if _, err := distributionFor(game); err != nil {
		return nil, errors.Join(ErrStorageChanged, err)
	}
	if err := realAncestors(directory); err != nil {
		return nil, err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrStorageChanged
	}
	lower := strings.ToLower(directory) + "/"
	if strings.Contains(lower, "/crossover/") || strings.Contains(lower, "/bottles/") {
		return nil, ErrStorageChanged
	}
	parent, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err := checkDirs(parent, string(game)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, errors.Join(ErrStorageChanged, err)
	}
	root, err := parent.OpenRoot(string(game))
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			root.Close()
		}
	}()
	marker, err := root.Lstat(".gryph-download.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	expected := "gryph-launcher:" + string(game) + "\n"
	if !singleRegular(marker) || marker.Size() != int64(len(expected)) {
		return nil, ErrStorageChanged
	}
	data, err := root.ReadFile(".gryph-download.json")
	if err != nil {
		return nil, err
	}
	if string(data) != expected {
		return nil, ErrStorageChanged
	}
	lock, err := root.OpenFile(".lock", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ok {
			lock.Close()
		}
	}()
	fi, err := lock.Stat()
	if err != nil {
		return nil, err
	}
	if !singleRegular(fi) {
		return nil, ErrStorageChanged
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrStorageBusy
		}
		return nil, err
	}
	ok = true
	return &storageChannel{root, lock, game, idOf(info)}, nil
}

func singleRegular(fi os.FileInfo) bool {
	return fi.Mode().IsRegular() && fi.Sys().(*syscall.Stat_t).Nlink == 1
}

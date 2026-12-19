package download

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"pinion/internal/paths"
)

var (
	ErrStorageBusy    = errors.New("installation lock busy")
	ErrStorageChanged = errors.New("download storage changed")
)

// Bytes are regular-file allocations (st_blocks), not logical lengths or
// free space on any one disk. A failed scope has only a partial subtotal.
type ChannelStorage struct {
	GameBytes, CompletedBytes, OtherBytes int64
	Version                               string
	Volumes                               int
	EstimatedBytes                        int64
	EstimateKnown                         bool
	Err                                   error
}

type StorageSnapshot struct {
	Channels                           map[GameID]ChannelStorage
	TotalBytes, RuntimeBytes, AppBytes int64
	RuntimeErr, AppErr                 error
	Partial                            bool

	directory  string
	candidates map[GameID]*storageCandidate
}

type CleanupResult struct {
	Removed, Remaining int
	Err                error
}

type fileID struct {
	device int64
	inode  uint64
}

func idOf(info os.FileInfo) fileID {
	st := info.Sys().(*syscall.Stat_t)
	return fileID{int64(st.Dev), st.Ino}
}

type allocationSet map[fileID]bool

func (seen allocationSet) bytes(info os.FileInfo) int64 {
	if !info.Mode().IsRegular() || seen[idOf(info)] {
		return 0
	}
	seen[idOf(info)] = true
	return info.Sys().(*syscall.Stat_t).Blocks * 512
}

// ScanStorage only reads known Pinion roots. Cancellation invalidates the
// snapshot. Other errors are scoped so unaffected channels remain usable.
// Skip busy channels before locking so a pending install can take its lock.
func ScanStorage(ctx context.Context, directory string, layout paths.Layout, busy ...GameID) (*StorageSnapshot, error) {
	s := &StorageSnapshot{directory: directory, Channels: map[GameID]ChannelStorage{}, candidates: map[GameID]*storageCandidate{}}
	seen := allocationSet{}
	for _, game := range []GameID{Arknights, ArknightsBilibili, Endfield} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var usage ChannelStorage
		if slices.Contains(busy, game) {
			usage.Err = ErrStorageBusy
		} else if directory != "" {
			c, err := openStorageChannel(directory, game, false)
			if c != nil {
				var candidate *storageCandidate
				usage, candidate = scanChannel(ctx, c, seen)
				usage.Err = errors.Join(usage.Err, c.close())
				if usage.Err == nil && candidate != nil {
					s.candidates[game] = candidate
				}
			} else {
				usage.Err = err
			}
		}
		s.Channels[game] = usage
		s.TotalBytes += usage.GameBytes + usage.CompletedBytes + usage.OtherBytes
		s.Partial = s.Partial || usage.Err != nil
	}
	// Explicit data roots can also contain a user's download directory. Never
	// enumerate its other children even if nested under an application subtree.
	count := func(name string, total *int64) error {
		if name == "" {
			return nil
		}
		if err := realAncestors(name); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		return filepath.WalkDir(name, func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if p == name && errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			if p == name && d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("linked application root: %s", p)
			}
			if d.IsDir() {
				if p == directory {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			*total += seen.bytes(info)
			return nil
		})
	}
	app := []string{layout.Cache, layout.Logs, layout.UserData}
	if layout.Data != "" {
		s.RuntimeErr = count(filepath.Join(layout.Data, "Runtime"), &s.RuntimeBytes)
		for _, item := range []string{"Prefixes", "Helpers", "Cache", "settings.json", "arknights-launch.lock", "arknights-bilibili-launch.lock", "endfield-launch.lock"} {
			app = append(app, filepath.Join(layout.Data, item))
		}
	}
	visited := map[string]bool{}
	for _, name := range app {
		if visited[name] {
			continue
		}
		visited[name] = true
		s.AppErr = errors.Join(s.AppErr, count(name, &s.AppBytes))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.TotalBytes += s.RuntimeBytes + s.AppBytes
	s.Partial = s.Partial || s.RuntimeErr != nil || s.AppErr != nil
	return s, nil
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

// Missing channels and directories without our ownership marker are outside
// the scan. Neither viewing nor confirming creates a lock or adopts a folder.
func openStorageChannel(directory string, game GameID, exclusive bool) (*storageChannel, error) {
	if _, err := distributionFor(game); err != nil {
		return nil, err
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
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(lock.Fd()), mode|syscall.LOCK_NB); err != nil {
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

func scanChannel(ctx context.Context, c *storageChannel, seen allocationSet) (ChannelStorage, *storageCandidate) {
	var usage ChannelStorage
	candidate, err := storageEvidence(ctx, c)
	if candidate != nil {
		usage.Version = candidate.record.Version
	}
	matched := 0
	usage.EstimateKnown = candidate != nil
	walkErr := fs.WalkDir(c.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		n := seen.bytes(info)
		parts := strings.SplitN(name, "/", 4)
		switch {
		case len(parts) == 4 && parts[0] == "versions" && parts[2] == "game":
			usage.GameBytes += n
		case candidate != nil && candidate.volumes[name] != nil:
			v := candidate.volumes[name]
			if !singleRegular(info) || identifyVolume(info, v.MD5) != *v {
				return ErrStorageChanged
			}
			matched++
			usage.CompletedBytes += n
			estimate, ok := privateBytes(c.root, name, info)
			if !ok || v.Device != c.parent.device {
				usage.EstimateKnown = false
			}
			usage.EstimatedBytes += estimate
		default:
			usage.OtherBytes += n
		}
		return nil
	})
	usage.Err = errors.Join(err, walkErr)
	if candidate != nil && matched != len(candidate.volumes) {
		usage.Err = errors.Join(usage.Err, ErrStorageChanged)
	}
	if usage.Err != nil {
		return usage, nil
	}
	usage.Volumes = matched
	return usage, candidate
}

package wine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

func migrationNeeded(root string) (bool, error) {
	info, err := os.Lstat(filepath.Join(root, "current"))
	if err == nil {
		return info.IsDir(), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	_, err = os.Lstat(filepath.Join(root, ".migrate-current"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func migrateCurrent(ctx context.Context, root string) error {
	current := filepath.Join(root, "current")
	link := filepath.Join(root, ".migrate-current")
	id, err := os.Readlink(link)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(current); err == nil {
		rt, err := openManaged(ctx, root, "current")
		if err != nil {
			return err
		}
		if id != "" && id != rt.ID() {
			return os.ErrExist
		}
		target := filepath.Join(root, rt.ID())
		if _, err := os.Lstat(target); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if id == "" {
			if err := os.Symlink(rt.ID(), link); err != nil {
				return err
			}
		}
		if err := os.Rename(current, target); err != nil {
			return err
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if !validRuntimeID(id) {
			return os.ErrInvalid
		}
		target := filepath.Join(root, id)
		info, err := os.Lstat(target)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return os.ErrInvalid
		}
		rt, err := openManaged(ctx, root, id)
		if err != nil {
			return err
		}
		if rt.ID() != id {
			return os.ErrInvalid
		}
	} else {
		return err
	}
	return os.Rename(link, current)
}

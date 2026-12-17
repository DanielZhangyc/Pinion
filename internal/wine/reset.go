package wine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

var ErrRuntimeDamaged = errors.New("damaged FineWine runtime")

const (
	DamageVersion = "S5"
	DamageCurrent = "S6"
)

type RuntimeDamageError struct {
	Kind     string
	TargetID string
	Reason   error
	Dev      int64
	Ino      uint64
	current  os.FileInfo
}

func (e *RuntimeDamageError) Error() string {
	if e.Kind == DamageCurrent {
		return fmt.Sprintf("现有 FineWine 损坏，保留原文件以便检查：%v", e.Reason)
	}
	return fmt.Sprintf("FineWine 现有版本目录与安装包不符，保留原文件：%v", e.Reason)
}
func (e *RuntimeDamageError) Unwrap() error { return ErrRuntimeDamaged }

func damage(kind, id string, info, current os.FileInfo, reason error) error {
	var errno syscall.Errno
	if errors.Is(reason, context.Canceled) || errors.Is(reason, context.DeadlineExceeded) || errors.As(reason, &errno) && errno != syscall.ENOENT && errno != syscall.ENOTDIR && errno != syscall.ELOOP {
		return reason
	}
	stat := info.Sys().(*syscall.Stat_t)
	return &RuntimeDamageError{Kind: kind, TargetID: id, Dev: int64(stat.Dev), Ino: uint64(stat.Ino), Reason: reason, current: current}
}

func inspectCurrent(ctx context.Context, root, upgradeID string) (Runtime, error) {
	current := filepath.Join(root, "current")
	entry, err := os.Lstat(current)
	if err != nil {
		return Runtime{}, err
	}
	name, info := "current", entry
	if entry.Mode()&os.ModeSymlink != 0 {
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil {
			return Runtime{}, err
		}
		resolved, err := filepath.EvalSymlinks(current)
		if err != nil {
			return Runtime{}, damage(DamageCurrent, name, entry, entry, err)
		}
		rel, err := filepath.Rel(canonical, resolved)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return Runtime{}, damage(DamageCurrent, name, entry, entry, os.ErrInvalid)
		}
		target, err := os.Readlink(current)
		if err != nil {
			return Runtime{}, err
		}
		if validRuntimeID(rel) && (target == rel || target == resolved || target == filepath.Join(root, rel)) {
			info, err = os.Lstat(resolved)
			if err != nil {
				return Runtime{}, err
			}
			if !info.IsDir() {
				return Runtime{}, damage(DamageCurrent, "current", entry, entry, os.ErrInvalid)
			}
			name = rel
		}
	}
	rt, err := Open(ctx, current)
	if err != nil {
		return Runtime{}, damage(DamageCurrent, name, info, entry, err)
	}
	if name != "current" && name != rt.ID() {
		return Runtime{}, damage(DamageCurrent, "current", entry, entry, os.ErrInvalid)
	}
	if err := checkCompatibility(ctx, root, rt); err != nil {
		if errors.Is(err, errFileDigestMismatch) {
			return Runtime{}, damage(DamageCurrent, name, info, entry, err)
		}
		// Provision needs the old path for cleanup, but will never reuse it on an upgrade.
		if errors.Is(err, ErrRuntimeIncompatible) && compareNatural(upgradeID, rt.ID()) > 0 {
			return rt, nil
		}
		return Runtime{}, err
	}
	return rt, nil
}

func inspectVersion(ctx context.Context, root string, d PackageDescriptor) (Runtime, error) {
	path := filepath.Join(root, d.ID)
	info, err := os.Lstat(path)
	if err != nil {
		return Runtime{}, err
	}
	current, err := os.Lstat(filepath.Join(root, "current"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Runtime{}, err
	}
	rt, err := validateInstalledPackage(ctx, path, d)
	if err != nil {
		return Runtime{}, damage(DamageVersion, d.ID, info, current, err)
	}
	return rt, nil
}

func sameCurrent(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b)
}

func (e *RuntimeDamageError) quarantine(root string) error {
	path := filepath.Join(root, e.TargetID)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if int64(stat.Dev) != e.Dev || uint64(stat.Ino) != e.Ino {
		return ErrProvisionBusy
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(path)
	}
	dest := filepath.Join(root, fmt.Sprintf(".damaged-%d-%s", time.Now().UnixNano(), e.TargetID))
	return os.Rename(path, dest)
}

func (options ProvisionOptions) reset(ctx context.Context, prior *RuntimeDamageError) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if options.LockIdleGames == nil {
		return ErrProvisionBusy
	}
	release, err := options.LockIdleGames(ctx)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, release()) }()
	root, err := options.root()
	if err != nil {
		return err
	}
	if _, err := managedDirectory(root); err != nil {
		return err
	}
	lock, err := lockInstall(root)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	resources, d, err := options.resolveDescriptor()
	if err != nil {
		return err
	}
	remote := options.RemoteTarget != nil
	if !remote {
		info, err := os.Lstat(filepath.Join(resources, d.Archive))
		if errors.Is(err, os.ErrNotExist) && d.URL != "" {
			remote = true
		} else if err != nil {
			return err
		} else if !info.Mode().IsRegular() {
			return os.ErrInvalid
		}
	}
	var current, version *RuntimeDamageError
	if prior.Kind == DamageCurrent {
		_, err = inspectCurrent(ctx, root, "")
		if err == nil {
			return ErrProvisionBusy
		}
		if !errors.As(err, &current) {
			return err
		}
	} else if prior.Kind != DamageVersion || prior.TargetID != d.ID {
		return ErrProvisionBusy
	}

	if current == nil || current.TargetID != d.ID {
		_, err = inspectVersion(ctx, root, d)
		if err != nil && !errors.As(err, &version) && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	fresh := current
	if fresh == nil {
		fresh = version
	}
	if fresh == nil || fresh.Dev != prior.Dev || fresh.Ino != prior.Ino || fresh.TargetID != prior.TargetID || !sameCurrent(fresh.current, prior.current) {
		return ErrProvisionBusy
	}
	if remote {
		channelLock, _, err := options.RemoteTarget.lockAuthorized(ctx, root, d, nil)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, channelLock.Close()) }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if current != nil {
		currentInfo, err := os.Lstat(filepath.Join(root, "current"))
		if err != nil {
			return err
		}
		if !os.SameFile(currentInfo, current.current) {
			return ErrProvisionBusy
		}
		if err := current.quarantine(root); err != nil {
			return err
		}
		if current.TargetID != "current" {
			if err := os.Remove(filepath.Join(root, "current")); err != nil {
				return err
			}
		}
	}
	if version != nil {
		return version.quarantine(root)
	}
	return nil
}

// ResetAndProvision retries the same source only after all reset locks are released.
func ResetAndProvision(ctx context.Context, options ProvisionOptions, prior *RuntimeDamageError, progress func(ProvisionProgress)) (Runtime, error) {
	if err := options.reset(ctx, prior); err != nil {
		return Runtime{}, err
	}
	return Provision(ctx, options, progress)
}

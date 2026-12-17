package wine

import (
	"archive/tar"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

var errObjectNotFound = errors.New("HTTP 404")
var ErrCorruptDownloadRemoved = errors.New("FineWine 安装包校验失败，已清理损坏的下载缓存，请点击“重新准备”重新下载。")

// The saved channel identifies an interrupted transfer, never a new download.
func interruptedDelta(ctx context.Context, root string, active Runtime, baseline PackageDescriptor) (bool, error) {
	channel, err := lockChannel(root)
	if err != nil {
		return false, err
	}
	_, p, err := readChannelState(root)
	if err := errors.Join(err, channel.Close()); err != nil || p.Sequence == 0 {
		return false, err
	}
	version, err := stableVersion(appVersion(ctx))
	if err != nil {
		return false, err
	}
	// A refresh can add a newer release without moving the pinned transfer.
	for _, release := range p.Releases {
		target := release.eligibleTarget(version, baseline)
		if target == nil {
			continue
		}
		delta, err := selectDelta(ctx, root, active, target, true)
		if err != nil || delta != nil {
			return delta != nil, err
		}
	}
	return false, nil
}

func selectDelta(ctx context.Context, root string, active Runtime, target *ChannelTarget, resumeOnly bool) (*ChannelDelta, error) {
	if active.ID() == "" {
		return nil, nil
	}
	var delta *ChannelDelta
	for _, candidate := range target.release.Deltas {
		if candidate.FromID == active.ID() {
			delta = &candidate
			break
		}
	}
	if delta == nil {
		return nil, nil
	}
	d := target.release.Descriptor()
	marker := filepath.Join(root, ".full-"+d.SHA256)
	if info, err := os.Lstat(marker); err == nil {
		if !info.Mode().IsRegular() {
			return nil, os.ErrPermission
		}
		return nil, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if resumeOnly {
		size, err := downloadPartSize(root, transferDescriptor(d, delta))
		if err != nil || size == 0 {
			return nil, err
		}
	}
	source, err := inspectCurrent(ctx, root, "")
	if errors.Is(err, ErrRuntimeIncompatible) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if source.ID() != delta.FromID || source.Root != active.Root || source.Root != filepath.Join(root, source.ID()) {
		return nil, errUnsafeSource
	}
	link, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil {
		return nil, err
	}
	if link != source.ID() && link != source.Root {
		return nil, errUnsafeSource
	}
	dir, err := openTree(source.Root)
	if err != nil {
		return nil, err
	}
	_, digest, err := treeManifest(dir)
	if err := errors.Join(err, dir.Close()); err != nil {
		return nil, err
	}
	if digest != delta.FromManifestSHA256 {
		return nil, nil
	}
	size, err := downloadPartSize(root, d)
	if err != nil {
		return nil, err
	}
	if size <= d.Size && d.Size-size < delta.Size {
		return nil, nil
	}
	return delta, nil
}

func downloadPartSize(root string, d PackageDescriptor) (int64, error) {
	downloads, part, err := openPart(root, d, false)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	info, err := part.Stat()
	if err := errors.Join(err, part.Close(), downloads.Close()); err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func rememberFull(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			info, statErr := os.Lstat(path)
			if statErr == nil && info.Mode().IsRegular() {
				return nil
			}
		}
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func canRetryFull(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) || errors.Is(err, os.ErrPermission) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errUnsafeSource) {
		return false
	}
	var corrupt flate.CorruptInputError
	return errors.Is(err, ErrDeltaWithdrawn) || errors.Is(err, errObjectNotFound) || errors.Is(err, errPackageMismatch) || errors.Is(err, errReuseMismatch) || errors.Is(err, errArchiveContent) || errors.Is(err, errFileDigestMismatch) || errors.Is(err, tar.ErrHeader) || errors.Is(err, gzip.ErrChecksum) || errors.Is(err, gzip.ErrHeader) || errors.As(err, &corrupt)
}

func pendingPath(version string) string {
	return filepath.Join(filepath.Dir(version), ".pending-delta-"+filepath.Base(version))
}

// Record the exact signed object before the version becomes visible. A crash
// before the rename leaves no version, so the next publication replaces it.
func publishPayload(payload, version string, delta *ChannelDelta) error {
	path := pendingPath(version)
	if delta == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		data, err := json.Marshal(delta)
		if err != nil {
			return err
		}
		tmp := filepath.Join(filepath.Dir(payload), "origin")
		if err := os.WriteFile(tmp, data, 0600); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
	}
	return os.Rename(payload, version)
}

func pendingDelta(version string) (*ChannelDelta, error) {
	file, err := os.OpenFile(pendingPath(version), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var delta ChannelDelta
	err = json.NewDecoder(io.LimitReader(file, 64<<10)).Decode(&delta)
	return &delta, errors.Join(err, file.Close())
}

func (options ProvisionOptions) installPackage(ctx context.Context, root, archive string, d PackageDescriptor, remote bool, source string, delta *ChannelDelta, report func(string, int64, int64)) (result Runtime, resultErr error) {
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	if delta != nil {
		lock, _, err := options.RemoteTarget.lockAuthorized(ctx, root, d, delta)
		if err != nil {
			return Runtime{}, err
		}
		if err := lock.Close(); err != nil {
			return Runtime{}, err
		}
	}
	stage, err := os.MkdirTemp(root, ".install-*")
	if err != nil {
		return Runtime{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(stage)) }()
	var file *os.File
	var downloads *os.Root
	if remote {
		downloads, file, err = openPart(root, transferDescriptor(d, delta), true)
		if err != nil {
			return Runtime{}, err
		}
		defer func() { resultErr = errors.Join(resultErr, downloads.Close()) }()
	} else {
		file, err = os.Open(archive)
		if err != nil {
			return Runtime{}, err
		}
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	if remote {
		if err := downloadPackage(ctx, d, root, file, report, options.RemoteTarget, delta); err != nil {
			return Runtime{}, err
		}
	}
	payload := filepath.Join(stage, "payload")
	if err := os.Mkdir(payload, 0700); err != nil {
		return Runtime{}, err
	}
	rt, err := rebuildPackage(ctx, file, payload, d, source, delta, report)
	if err != nil {
		if remote && errors.Is(err, errPackageMismatch) {
			if removeErr := removePart(downloads, file); removeErr != nil {
				return Runtime{}, errors.Join(err, removeErr)
			}
			if delta == nil {
				return Runtime{}, ErrCorruptDownloadRemoved
			}
		}
		if delta != nil && (errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)) {
			err = errors.Join(errArchiveContent, err)
		}
		return Runtime{}, err
	}
	activated, err := options.activate(ctx, root, d, remote, payload, delta)
	if !activated {
		return Runtime{}, err
	}
	rt.Root = filepath.Join(root, d.ID)
	report("ready", 1, 1)
	if remote {
		err = errors.Join(err, removePart(downloads, file))
	}
	return rt, err
}

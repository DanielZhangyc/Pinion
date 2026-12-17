package wine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var errDownloadStalled = errors.New("FineWine download stalled")
var errPackageMismatch = errors.New("FineWine 安装包大小或 SHA-256 与发行描述符不一致")

var packageClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
		DisableCompression:    true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func checkSpace(root string, remaining, unpacked int64) error {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(root, &fs); err != nil {
		return err
	}
	available := uint64(fs.Bavail) * uint64(fs.Bsize)
	required := uint64(remaining) + uint64(unpacked)
	const spare = 256 << 20
	if available < spare || available-spare < required {
		return fmt.Errorf("磁盘空间不足：准备运行环境需要约 %.1f GB，当前可用 %.1f GB。", (float64(required)+spare)/1e9, float64(available)/1e9)
	}
	return nil
}

// Older installations created Runtime with 0755. Only its owner may write.
func managedDirectory(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	mode := info.Mode()
	if mode&^os.ModePerm != os.ModeDir || mode.Perm()&0700 != 0700 || mode.Perm()&0022 != 0 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrPermission}
	}
	return info, nil
}

func privateDirectory(path string) (os.FileInfo, error) {
	info, err := managedDirectory(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm() != 0700 {
		return nil, &os.PathError{Op: "stat", Path: path, Err: os.ErrPermission}
	}
	return info, nil
}

func removePart(downloads *os.Root, file *os.File) error {
	name := filepath.Base(file.Name())
	info, err := file.Stat()
	if err != nil {
		return err
	}
	pathInfo, err := downloads.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(info, pathInfo) {
		return os.ErrPermission
	}
	return downloads.Remove(name)
}

func openPart(root string, d PackageDescriptor, create bool) (*os.Root, *os.File, error) {
	if _, err := managedDirectory(root); err != nil {
		return nil, nil, err
	}
	dir := filepath.Join(root, ".downloads")
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, nil, err
		}
	}
	expected, err := privateDirectory(dir)
	if err != nil {
		return nil, nil, err
	}
	downloads, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	actual, err := downloads.Stat(".")
	if err != nil {
		return nil, nil, errors.Join(err, downloads.Close())
	}
	if !os.SameFile(expected, actual) {
		return nil, nil, errors.Join(os.ErrPermission, downloads.Close())
	}
	name := strings.ToLower(d.SHA256) + ".tar.gz.part"
	before, err := downloads.Lstat(name)
	flags := os.O_RDWR | syscall.O_NOFOLLOW
	if create && errors.Is(err, os.ErrNotExist) {
		flags |= os.O_CREATE | os.O_EXCL
	} else if err != nil {
		return nil, nil, errors.Join(err, downloads.Close())
	} else if !before.Mode().IsRegular() {
		return nil, nil, errors.Join(os.ErrPermission, downloads.Close())
	}
	f, err := downloads.OpenFile(name, flags, 0600)
	if err != nil {
		return nil, nil, errors.Join(err, downloads.Close())
	}
	info, err := f.Stat()
	if err == nil {
		stat := info.Sys().(*syscall.Stat_t)
		if before != nil && !os.SameFile(before, info) || info.Mode() != 0600 || int(stat.Uid) != os.Geteuid() || stat.Nlink != 1 {
			err = os.ErrPermission
		}
	}
	if err != nil {
		return nil, nil, errors.Join(err, f.Close(), downloads.Close())
	}
	return downloads, f, nil
}

func downloadPackage(ctx context.Context, full PackageDescriptor, root string, file *os.File, report func(string, int64, int64), target *ChannelTarget, delta *ChannelDelta) error {
	d := transferDescriptor(full, delta)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		offset, err := file.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		if offset >= d.Size {
			if offset == d.Size {
				report("downloading", offset, d.Size)
			}
			return nil
		}
		if err := checkSpace(root, d.Size-offset, d.UnpackedSize); err != nil {
			return err
		}
		report("downloading", offset, d.Size)
		lock, _, err := target.lockAuthorized(ctx, root, full, delta)
		if err != nil {
			return err
		}
		if err := lock.Close(); err != nil {
			return err
		}
		retry, err := downloadAttempt(ctx, d, root, file, offset, report, time.Minute)
		if syncErr := file.Sync(); syncErr != nil {
			return syncErr
		}
		// The last read can fall inside the progress throttle. Publish durable
		// bytes before entering backoff, which can itself be canceled.
		if err == nil && ctx.Err() == nil {
			return nil
		}
		info, statErr := file.Stat()
		if statErr != nil {
			return statErr
		}
		report("downloading", info.Size(), d.Size)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retry && info.Size() == 0 {
			return err
		}
		if !retry || attempt == 3 {
			return fmt.Errorf("下载 FineWine 运行环境失败（%w），已保留已下载进度，可稍后继续准备。", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second << attempt):
		}
	}
}

func downloadAttempt(parent context.Context, d PackageDescriptor, root string, file *os.File, offset int64, report func(string, int64, int64), stall time.Duration) (retry bool, resultErr error) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	timer := time.AfterFunc(stall, func() { cancel(errDownloadStalled) })
	defer func() {
		timer.Stop()
		if parent.Err() != nil {
			retry, resultErr = false, parent.Err()
		} else if context.Cause(ctx) == errDownloadStalled {
			retry, resultErr = true, errDownloadStalled
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.URL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := packageClient.Do(req)
	if err != nil {
		return true, err
	}
	defer func() { resultErr = errors.Join(resultErr, resp.Body.Close()) }()
	invalid := fmt.Errorf("FineWine 下载响应无效：HTTP %d，长度 %d，需要 %d", resp.StatusCode, resp.ContentLength, d.Size-offset)
	switch resp.StatusCode {
	case http.StatusNotFound:
		return false, errors.Join(errObjectNotFound, invalid)
	case http.StatusPartialContent:
		if offset == 0 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, d.Size-1, d.Size) || resp.ContentLength != d.Size-offset {
			return false, invalid
		}
	case http.StatusOK, http.StatusRequestedRangeNotSatisfiable:
		if offset != 0 {
			if err := file.Truncate(0); err != nil {
				return false, err
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return false, err
			}
			offset = 0
			report("downloading", 0, d.Size)
			if err := checkSpace(root, d.Size, d.UnpackedSize); err != nil {
				return false, err
			}
		}
		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			return true, invalid
		}
		if resp.ContentLength >= 0 && resp.ContentLength != d.Size {
			return false, invalid
		}
	default:
		return resp.StatusCode >= 500 || resp.StatusCode == 408 || resp.StatusCode == 429, invalid
	}
	reader := io.LimitReader(resp.Body, d.Size-offset)
	buf := make([]byte, 64<<10)
	last := time.Now()
	for offset < d.Size {
		n, err := reader.Read(buf)
		if n > 0 {
			timer.Reset(stall)
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				return false, writeErr
			}
			offset += int64(n)
			if time.Since(last) >= 500*time.Millisecond || offset == d.Size {
				report("downloading", offset, d.Size)
				last = time.Now()
			}
		}
		if err == io.EOF {
			if offset < d.Size {
				return true, io.ErrUnexpectedEOF
			}
			break
		}
		if err != nil {
			return offset < d.Size, err
		}
	}
	n, err := io.ReadFull(resp.Body, buf[:1])
	if n != 0 {
		return false, invalid
	}
	if err != io.EOF {
		return false, err
	}
	return false, nil
}

package wine

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// VerifyRuntimeDescriptor is the offline gate for the lightweight application.
func VerifyRuntimeDescriptor(path string) (PackageDescriptor, error) {
	var d PackageDescriptor
	file, err := os.Open(path)
	if err != nil {
		return d, err
	}
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	if err := errors.Join(err, file.Close()); err != nil {
		return d, err
	}
	if len(data) > 65536 || json.Unmarshal(data, &d, json.RejectUnknownMembers(true)) != nil || d.validate() != nil || !validDigest(d.SHA256) || !validDigest(d.ManifestSHA256) || !runtimeObjectURL(d.URL, d.ID, d.Archive) || strings.HasSuffix(TrustedRuntimeHost, ".r2.dev") {
		return d, errors.New("invalid lightweight runtime descriptor")
	}
	return d, nil
}

func writeDescriptor(path string, d PackageDescriptor) (resultErr error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".descriptor-*")
	if err != nil {
		return err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, os.Remove(file.Name()))
		}
	}()
	body, err := json.Marshal(d)
	if err != nil {
		return errors.Join(err, file.Close())
	}
	_, err = file.Write(append(body, '\n'))
	if err := errors.Join(err, file.Chmod(0644), file.Sync(), file.Close()); err != nil {
		return err
	}
	if _, err := VerifyRuntimeDescriptor(file.Name()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// Historical archives can be supplied without their original sidecar.
func describeArchive(ctx context.Context, path, base string) (d PackageDescriptor, resultErr error) {
	info, err := os.Stat(path)
	if err != nil {
		return d, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > int64(partSize)*10000 {
		return d, errArchiveContent
	}
	hash, err := packageFileDigest(ctx, path)
	if err != nil {
		return d, err
	}
	file, err := os.Open(path)
	if err != nil {
		return d, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return d, err
	}
	defer func() { resultErr = errors.Join(resultErr, gz.Close()) }()
	tr := tar.NewReader(&packageReader{ctx: ctx, reader: gz})
	d = PackageDescriptor{Schema: 1, Archive: PackageArchiveName, Size: info.Size(), SHA256: hash}
	for count := 0; ; count++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return d, err
		}
		if count >= memberLimit {
			return d, errArchiveContent
		}
		if h.Typeflag == tar.TypeReg {
			d.UnpackedSize += h.Size
			if h.Name == "runtime.json" {
				if h.Size > manifestLimit {
					return d, errArchiveContent
				}
				data, err := io.ReadAll(tr)
				if err != nil {
					return d, err
				}
				var m manifest
				if json.Unmarshal(data, &m) != nil {
					return d, errArchiveContent
				}
				d.ID = m.ID
				d.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
			}
		}
	}
	d.URL = base + "/runtimes/" + d.ID + "/" + d.Archive
	return d, d.validate()
}

func expandArchive(ctx context.Context, path, dir string, d PackageDescriptor, source string, delta *ChannelDelta) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	_, err = rebuildPackage(ctx, file, dir, d, source, delta, func(string, int64, int64) {})
	return errors.Join(err, file.Close())
}

type treeEntry struct {
	mode    fs.FileMode
	content string
}

func archiveTree(ctx context.Context, root string, total int64) (map[string]treeEntry, error) {
	entries := make(map[string]treeEntry)
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == root {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		item := treeEntry{mode: info.Mode()}
		switch {
		case info.Mode().IsRegular():
			total -= info.Size()
			item.content, err = packageFileDigest(ctx, path)
		case info.Mode()&os.ModeSymlink != 0:
			item.content, err = os.Readlink(path)
		case !info.IsDir():
			return errArchiveContent
		}
		entries[strings.TrimPrefix(path, root+"/")] = item
		return err
	})
	if err != nil {
		return nil, err
	}
	if total != 0 {
		return nil, errPackageMismatch
	}
	return entries, nil
}

func archiveObject(file string, d PackageDescriptor, delta *ChannelDelta) r2Archive {
	h := http.Header{}
	h.Set("Content-Type", "application/gzip")
	h.Set("Cache-Control", immutableCache)
	h.Set("X-Amz-Meta-Runtime-Id", d.ID)
	if delta != nil {
		h.Set("X-Amz-Meta-From-Id", delta.FromID)
		h.Set("X-Amz-Meta-From-Manifest-Sha256", delta.FromManifestSHA256)
	}
	obj := transferDescriptor(d, delta)
	h.Set("X-Amz-Meta-Sha256", obj.SHA256)
	return r2Archive{"runtimes/" + d.ID + "/" + filepath.Base(obj.URL), file, obj.SHA256, obj.Size, h}
}

func (o PublishOptions) prepare(ctx context.Context, stage, base string) (ChannelRelease, []r2Archive, error) {
	var release ChannelRelease
	d, err := describeArchive(ctx, o.Archive, base)
	if err != nil {
		return release, nil, err
	}
	full := filepath.Join(stage, "full")
	if err := expandArchive(ctx, o.Archive, full, d, "", nil); err != nil {
		return release, nil, err
	}
	release = ChannelRelease{ID: d.ID, MinAppVersion: o.MinVersion, MaxAppVersion: &o.MaxVersion, Archive: d.Archive, Size: d.Size, SHA256: d.SHA256, UnpackedSize: d.UnpackedSize, ManifestSHA256: d.ManifestSHA256, URL: d.URL}
	objects := []r2Archive{archiveObject(o.Archive, d, nil)}
	var expected map[string]treeEntry
	seen := map[string]bool{}
	for i, path := range o.DeltaFrom {
		from, err := describeArchive(ctx, path, base)
		if err != nil {
			return release, nil, err
		}
		if seen[from.ID] || compareNatural(from.ID, d.ID) >= 0 {
			return release, nil, errInvalidChannel
		}
		seen[from.ID] = true
		source := filepath.Join(stage, "source")
		if err := expandArchive(ctx, path, source, from, "", nil); err != nil {
			return release, nil, err
		}
		out := filepath.Join(stage, fmt.Sprintf("delta-%d.tar.gz", i))
		delta, err := BuildDelta(ctx, source, full, d, out)
		if err != nil {
			return release, nil, err
		}
		if delta == nil {
			fmt.Fprintf(os.Stderr, "skip delta from %s: no size benefit or reserved path\n", from.ID)
		} else {
			actual := filepath.Join(stage, "actual")
			if err := expandArchive(ctx, out, actual, d, source, delta); err != nil {
				return release, nil, err
			}
			if expected == nil {
				expected, err = archiveTree(ctx, full, d.UnpackedSize)
				if err != nil {
					return release, nil, err
				}
			}
			got, err := archiveTree(ctx, actual, d.UnpackedSize)
			if err != nil {
				return release, nil, err
			}
			if !maps.Equal(expected, got) {
				return release, nil, errors.New("delta differs from full archive")
			}
			if err := os.RemoveAll(actual); err != nil {
				return release, nil, err
			}
			release.Deltas = append(release.Deltas, *delta)
			objects = append(objects, archiveObject(out, d, delta))
		}
		if err := os.RemoveAll(source); err != nil {
			return release, nil, err
		}
	}
	return release, objects, nil
}

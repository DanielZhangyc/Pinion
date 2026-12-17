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
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

const deltaName = ".delta.json"
const deltaLimit = 2 << 20
const manifestLimit = 20 << 20
const memberLimit = 65536

type deltaIndex struct {
	Schema             int          `json:"schema"`
	FromID             string       `json:"fromId"`
	FromManifestSHA256 string       `json:"fromManifestSha256"`
	ToID               string       `json:"toId"`
	ToManifestSHA256   string       `json:"toManifestSha256"`
	Reuse              []reuseEntry `json:"reuse"`
}
type reuseEntry struct {
	Path string      `json:"path"`
	Size int64       `json:"size"`
	Mode os.FileMode `json:"mode"`
}

var errUnsafeSource = errors.New("unsafe FineWine delta source")
var errArchiveContent = errors.New("invalid FineWine archive content")
var errReuseMismatch = errors.New("FineWine reuse file missing or changed")

func openTree(dir string) (*os.Root, error) {
	before, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errUnsafeSource
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	if !os.SameFile(before, info) {
		return nil, errors.Join(errUnsafeSource, root.Close())
	}
	return root, nil
}

func openSource(root *os.Root, name string) (file *os.File, resultErr error) {
	if !safePackagePath(name) {
		return nil, errUnsafeSource
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		before, err := root.Lstat(part)
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 {
			if !before.Mode().IsRegular() || before.Sys().(*syscall.Stat_t).Nlink != 1 {
				return nil, errUnsafeSource
			}
			file, err = root.OpenFile(part, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return nil, err
			}
			info, err := file.Stat()
			if err != nil {
				return nil, errors.Join(err, file.Close())
			}
			if !os.SameFile(before, info) || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
				return nil, errors.Join(errUnsafeSource, file.Close())
			}
			return file, nil
		}
		if !before.IsDir() {
			return nil, errUnsafeSource
		}
		child, err := root.OpenRoot(part)
		if err != nil {
			return nil, err
		}
		defer func() { resultErr = errors.Join(resultErr, child.Close()) }()
		info, err := child.Stat(".")
		if err != nil {
			return nil, err
		}
		if !os.SameFile(before, info) {
			return nil, errUnsafeSource
		}
		root = child
	}
	return nil, errUnsafeSource
}

func treeManifest(root *os.Root) (manifest, string, error) {
	var m manifest
	f, err := openSource(root, "runtime.json")
	if err != nil {
		return m, "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, manifestLimit+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return m, "", err
	}
	if len(data) > manifestLimit || json.Unmarshal(data, &m) != nil || !validRuntimeID(m.ID) || len(m.Files) == 0 {
		return m, "", errArchiveContent
	}
	return m, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// BuildDelta takes two validated full package trees and writes one candidate archive.
// A nil result omits a reserved-name collision or an archive without a size benefit.
func BuildDelta(ctx context.Context, from, to string, d PackageDescriptor, output string) (result *ChannelDelta, resultErr error) {
	source, err := openTree(from)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, source.Close()) }()
	target, err := openTree(to)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, target.Close()) }()
	if _, err := target.Lstat(deltaName); err == nil {
		return nil, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	old, oldHash, err := treeManifest(source)
	if err != nil {
		return nil, err
	}
	next, nextHash, err := treeManifest(target)
	if err != nil {
		return nil, err
	}
	if next.ID != d.ID || nextHash != d.ManifestSHA256 || compareNatural(old.ID, d.ID) >= 0 {
		return nil, errArchiveContent
	}
	index := deltaIndex{Schema: 1, FromID: old.ID, FromManifestSHA256: oldHash, ToID: d.ID, ToManifestSHA256: nextHash}
	var dirs, links, files []string
	err = fs.WalkDir(target.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." || name == "runtime.json" {
			return nil
		}
		if !safePackagePath(name) {
			return errArchiveContent
		}
		switch {
		case e.IsDir():
			dirs = append(dirs, name)
		case e.Type()&os.ModeSymlink != 0:
			links = append(links, name)
		case e.Type().IsRegular():
			if hash := next.Files[name]; hash != "" && old.Files[name] == hash {
				base, err := source.Lstat(name)
				if err != nil {
					return err
				}
				if base.Mode().IsRegular() {
					info, err := e.Info()
					if err != nil {
						return err
					}
					index.Reuse = append(index.Reuse, reuseEntry{Path: name, Size: info.Size(), Mode: info.Mode().Perm()})
					return nil
				}
			}
			files = append(files, name)
		default:
			return errArchiveContent
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(index.Reuse, func(a, b reuseEntry) int { return strings.Compare(a.Path, b.Path) })
	meta, err := json.Marshal(index)
	if err != nil {
		return nil, err
	}
	if len(meta) > deltaLimit || 2+len(dirs)+len(links)+len(files)+len(index.Reuse) > memberLimit {
		return nil, errArchiveContent
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if result == nil {
			resultErr = errors.Join(resultErr, os.Remove(output))
		}
	}()
	hash := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(out, hash))
	tw := tar.NewWriter(gz)
	write := func() error {
		if err := tw.WriteHeader(&tar.Header{Name: deltaName, Mode: 0600, Size: int64(len(meta)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := tw.Write(meta); err != nil {
			return err
		}
		for _, group := range [][]string{{"runtime.json"}, dirs, links, files} {
			for _, name := range group {
				if err := ctx.Err(); err != nil {
					return err
				}
				info, err := target.Lstat(name)
				if err != nil {
					return err
				}
				var link string
				if info.Mode()&os.ModeSymlink != 0 {
					link, err = target.Readlink(name)
					if err != nil {
						return err
					}
					if !safePackageLink(name, link) {
						return errArchiveContent
					}
				}
				h, err := tar.FileInfoHeader(info, link)
				if err != nil {
					return err
				}
				h.Name, h.Mode, h.Uid, h.Gid, h.Uname, h.Gname = name, int64(info.Mode().Perm()), 0, 0, "", ""
				// Local extraction times must not change the immutable object key.
				h.ModTime, h.AccessTime, h.ChangeTime = time.Time{}, time.Time{}, time.Time{}
				if err := tw.WriteHeader(h); err != nil {
					return err
				}
				if h.Typeflag == tar.TypeReg {
					f, err := openSource(target, name)
					if err != nil {
						return err
					}
					_, copyErr := io.Copy(tw, &packageReader{ctx: ctx, reader: f})
					if err := errors.Join(copyErr, f.Close()); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if err := errors.Join(write(), tw.Close(), gz.Close(), out.Sync(), out.Close()); err != nil {
		return nil, err
	}
	info, err := os.Stat(output)
	if err != nil {
		return nil, err
	}
	if info.Size() >= d.Size {
		return nil, nil
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	return &ChannelDelta{FromID: old.ID, FromManifestSHA256: oldHash, Size: info.Size(), SHA256: digest, URL: strings.TrimSuffix(d.URL, PackageArchiveName) + "delta-from-" + old.ID + "-" + digest + ".tar.gz"}, nil
}

package download

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
)

// Legacy records contain no pack list. Never combine partial sets or infer a
// patch source from a leftover differential-* directory alone.
func (s *storageCandidate) discoverLegacy(ctx context.Context, root *os.Root) error {
	base := recordBase(s.record)
	manifest := path.Join(base, "target-game_files")
	if err := s.remember(root, manifest); err == nil {
		if s.files[manifest].Size > metadataLimit {
			return ErrStorageChanged
		}
		data, err := root.ReadFile(manifest)
		if err != nil {
			return err
		}
		if sumMD5(data) != s.record.ManifestMD5 {
			return ErrStorageChanged
		}
		if err := checkDirs(root, path.Join(base, "cache")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := root.Lstat(packName(base, 0)); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		entries, err := readStorageDir(root, base)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			id, found := strings.CutPrefix(entry.Name(), "differential-")
			if !found || !validMD5(id) {
				continue
			}
			if !entry.IsDir() || s.receipt.Differential != "" {
				return nil
			}
			s.receipt.Differential = id
			s.cacheBase = path.Join(base, entry.Name())
		}
		if s.receipt.Differential == "" {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := path.Join(s.cacheBase, "cache")
	if err := checkDirs(root, dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	entries, err := readStorageDir(root, dir)
	if err != nil {
		return err
	}
	count := 0
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), "package.zip.")
		if ok && suffix != "" && strings.Trim(suffix, "0123456789") == "" {
			count++
		}
	}
	if count == 0 {
		return nil
	}
	s.receipt.Volumes = make([]verifiedVolume, count)
	for i := range count {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := packName(s.cacheBase, i)
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		st := identifyVolume(info, "")
		if !singleRegular(info) || info.Size() <= 0 || info.Size() > 2<<30 || info.ModTime().UnixNano() > s.cutoff ||
			info.Sys().(*syscall.Stat_t).Birthtimespec.Nano() > s.cutoff {
			return ErrStorageChanged
		}
		s.receipt.Volumes[i] = st
		s.volumes[name] = &s.receipt.Volumes[i]
	}
	s.legacy = true
	if err := s.checkLegacyArchive(ctx, root, false); err != nil {
		return err
	}
	// A patch's directory identity commits to every volume digest. Full ZIPs
	// have no group digest and are streamed in full only on confirmation.
	if s.receipt.Differential != "" {
		return s.verifyVolumes(ctx, root)
	}
	return nil
}

func readStorageDir(root *os.Root, name string) ([]os.DirEntry, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	entries, err := f.ReadDir(-1)
	return entries, errors.Join(err, f.Close())
}

func (s *storageCandidate) checkLegacyArchive(ctx context.Context, root *os.Root, deep bool) (err error) {
	if deep {
		s.verified = make(installedFiles)
	}
	a := &localArchive{root: root, base: s.cacheBase}
	var size int64
	for _, v := range s.receipt.Volumes {
		a.packs = append(a.packs, Pack{Size: v.Size})
		size += v.Size
	}
	defer func() { err = errors.Join(err, a.Close()) }()
	zr, err := zip.NewReader(a, size)
	if err != nil {
		return err
	}
	if err := checkZipBounds(ctx, a, size, zr); err != nil {
		return err
	}
	base := recordBase(s.record)
	if s.receipt.Differential != "" {
		if _, _, err := inspectPatchArchive(zr); err != nil {
			return err
		}
		return s.checkLegacyPatch(ctx, root, zr, deep)
	}
	if _, err := inspectArchive(zr); err != nil {
		return err
	}
	members := make(map[string]string, len(zr.File))
	// Bound preview I/O even for very large installations. Confirmation
	// checks every entry, including files too large for this budget.
	budget := metadataLimit
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		name, err := safeName(f.Name)
		if err != nil {
			return err
		}
		dest := path.Join(base, "game", name)
		if err := regular(root, dest); err != nil {
			return err
		}
		if err := s.remember(root, dest); err != nil {
			return err
		}
		if s.files[dest].Size != int64(f.UncompressedSize64) {
			return ErrStorageChanged
		}
		members[strings.ToLower(dest)] = dest
		if deep {
			file, err := archiveIdentity(ctx, f, name)
			if err != nil {
				return err
			}
			if err := s.verified.verify(ctx, root, base, file); err != nil {
				return err
			}
			continue
		}
		if int64(f.UncompressedSize64) <= budget {
			budget -= int64(f.UncompressedSize64)
			// Reading through EOF checks the compressed data and CRC. Independently
			// require the installed file to match the same directory entry.
			in, err := f.Open()
			if err != nil {
				return err
			}
			n, readErr := io.Copy(io.Discard, &contextReader{ctx: ctx, r: in})
			if err := errors.Join(readErr, in.Close()); err != nil {
				return err
			}
			ok, err := matchesArchiveFile(ctx, root, dest, archiveItem{name: name, size: n, crc: f.CRC32})
			if err != nil {
				return err
			}
			if !ok {
				return ErrStorageChanged
			}
		}
	}
	if s.record.Receipt != nil && s.record.Receipt.Ownership != "" {
		// The committed proof digest authenticates the exact set. An unrelated
		// pre-existing file outside that set cannot invalidate it.
		return nil
	}
	game := path.Join(base, "game")
	exe := storageExecutable(s.record.Game)
	entry := members[strings.ToLower(path.Join(game, exe))]
	if len(members) < 2 || entry == "" {
		return ErrStorageChanged
	}
	if entry != path.Join(game, exe) {
		same, err := sameMember(root, base, exe, s.files[entry])
		if err != nil {
			return err
		}
		if !same {
			return ErrStorageChanged
		}
		if deep {
			name := path.Base(entry)
			s.verified[exe] = s.verified[name]
			delete(s.verified, name)
		}
	}
	// A backup of a subset can match every archived CRC. Require the reverse
	// association too, excluding files created by the game after completion.
	return fs.WalkDir(root.FS(), game, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		member := members[strings.ToLower(name)]
		if !d.Type().IsRegular() || member == name {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if member != "" && singleRegular(info) && identifyVolume(info, "") == s.files[member] {
			return nil
		}
		if info.Sys().(*syscall.Stat_t).Birthtimespec.Nano() <= s.cutoff {
			return ErrStorageChanged
		}
		return nil
	})
}

func (s *storageCandidate) checkLegacyPatch(ctx context.Context, root *os.Root, zr *zip.Reader, deep bool) error {
	base := recordBase(s.record)
	manifest, err := root.ReadFile(path.Join(base, "target-game_files"))
	if err != nil {
		return err
	}
	if sumMD5(manifest) != s.record.ManifestMD5 {
		return ErrStorageChanged
	}
	files, err := decodeManifest(manifest)
	if err != nil {
		return err
	}
	target := make(map[string]File, len(files))
	budget := metadataLimit
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := path.Join(base, "game", f.Path)
		if err := regular(root, name); err != nil {
			return err
		}
		if err := s.remember(root, name); err != nil {
			return err
		}
		if s.files[name].Size != f.Size || !validMD5(f.MD5) {
			return ErrStorageChanged
		}
		target[f.Path] = f
		if deep || f.Size <= budget {
			budget -= f.Size
			if err := s.verified.verify(ctx, root, base, f); err != nil {
				return err
			}
		}
	}
	if _, ok := target[storageExecutable(s.record.Game)]; !ok {
		return ErrStorageChanged
	}
	if zr == nil {
		return nil
	}
	sidecars := 0
	for _, f := range zr.File {
		if f.Name != "game_files" && f.Name != "package_files" {
			continue
		}
		name := path.Join(base, "game", f.Name)
		if err := s.remember(root, name); err != nil {
			return err
		}
		if s.files[name].Size != int64(f.UncompressedSize64) || s.files[name].Size > metadataLimit {
			return ErrStorageChanged
		}
		// AE-2 intentionally omits CRC; its ciphertext is covered by the
		// differential group's per-pack MD5s.
		if f.Flags&1 == 0 || f.CRC32 != 0 {
			ok, err := matchesArchiveFile(ctx, root, name, archiveItem{size: int64(f.UncompressedSize64), crc: f.CRC32})
			if err != nil {
				return err
			}
			if !ok {
				return ErrStorageChanged
			}
		}
		if deep && f.Flags&1 == 0 {
			file, err := archiveIdentity(ctx, f, f.Name)
			if err != nil {
				return err
			}
			if err := s.verified.verify(ctx, root, base, file); err != nil {
				return err
			}
		} else if deep && s.record.Receipt != nil && s.record.Receipt.Ownership != "" {
			// Encrypted metadata cannot be decrypted offline without the ZIP
			// password. Only the committed whole-proof digest may admit it.
			info, digest, err := hashRegular(ctx, root, name, s.files[name].Size)
			if err != nil {
				return err
			}
			if singleRegular(info) {
				s.verified[f.Name] = identifyVolume(info, digest)
			}
		}
		sidecars++
	}
	if sidecars != 2 {
		return ErrStorageChanged
	}
	// The installed package_files must describe replacements from this
	// target, including the separate game_files artifact when listed.
	data, err := root.ReadFile(path.Join(base, "game/package_files"))
	if err != nil {
		return err
	}
	plain, err := decryptPatchMetadata(data)
	if err != nil {
		return err
	}
	// Match checkPackageFiles: blank lines are allowed only in package_files.
	replacements, err := parseManifestLines(plain, true)
	if err != nil {
		return err
	}
	for _, f := range replacements {
		if f.Path == "game_files" {
			if err := s.verified.verify(ctx, root, base, f); err != nil {
				return err
			}
		} else if expected, ok := target[f.Path]; !ok || f != expected {
			return ErrStorageChanged
		}
	}
	return nil
}

// archive/zip accepts prefixed archives and trailing bytes. Neither proves
// ownership of those bytes. Check both ends, every local header and the
// central directory boundary, including ZIP64 and optional data descriptors.
func checkZipBounds(ctx context.Context, r io.ReaderAt, size int64, z *zip.Reader) error {
	read := func(at int64, n int) ([]byte, error) {
		if at < 0 || at > size-int64(n) {
			return nil, zip.ErrFormat
		}
		b := make([]byte, n)
		_, err := r.ReadAt(b, at)
		return b, err
	}
	le := binary.LittleEndian
	end := size - int64(22+len(z.Comment))
	e, err := read(end, 22)
	if err != nil {
		return err
	}
	if le.Uint32(e) != 0x06054b50 || int(le.Uint16(e[20:])) != len(z.Comment) {
		return zip.ErrFormat
	}
	offset, length := int64(le.Uint32(e[16:])), int64(le.Uint32(e[12:]))
	if offset == 0xffffffff || length == 0xffffffff || le.Uint16(e[10:]) == 0xffff {
		locator, err := read(end-20, 20)
		if err != nil {
			return err
		}
		if le.Uint32(locator) != 0x07064b50 {
			return zip.ErrFormat
		}
		pos := int64(le.Uint64(locator[8:]))
		record, err := read(pos, 56)
		if err != nil {
			return err
		}
		if le.Uint32(record) != 0x06064b50 || pos+12+int64(le.Uint64(record[4:])) != end-20 {
			return zip.ErrFormat
		}
		offset, length, end = int64(le.Uint64(record[48:])), int64(le.Uint64(record[40:])), pos
	}
	if offset <= 0 || length <= 0 || length != end-offset {
		return zip.ErrFormat
	}
	var next, central int64
	// The central directory may be sorted independently of the local
	// records. Walk physical boundaries and bind each to its data offset.
	entries := make(map[int64]*zip.File, len(z.File))
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		offset, err := f.DataOffset()
		if err != nil {
			return err
		}
		entries[offset] = f
		central += int64(46 + len(f.Name) + len(f.Extra) + len(f.Comment))
	}
	for range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := read(next, 30)
		if err != nil {
			return err
		}
		n := int(le.Uint16(header[26:]))
		data := next + 30 + int64(n) + int64(le.Uint16(header[28:]))
		f := entries[data]
		if f == nil || le.Uint32(header) != 0x04034b50 || le.Uint16(header[6:]) != f.Flags || le.Uint16(header[8:]) != f.Method {
			return zip.ErrFormat
		}
		name, err := read(next+30, n)
		if err != nil {
			return err
		}
		if string(name) != f.Name || f.CompressedSize64 > uint64(size) {
			return zip.ErrFormat
		}
		next = data + int64(f.CompressedSize64)
		if f.Flags&8 != 0 {
			wide := f.CompressedSize64 >= 0xffffffff || f.UncompressedSize64 >= 0xffffffff || le.Uint32(header[18:]) == 0xffffffff
			length := 12
			if wide {
				length = 20
			}
			descriptor, err := read(next, length+4)
			if err != nil {
				return err
			}
			if le.Uint32(descriptor) == 0x08074b50 {
				descriptor = descriptor[4:]
				next += 4
			}
			compressed, unpacked := uint64(le.Uint32(descriptor[4:])), uint64(le.Uint32(descriptor[8:]))
			if wide {
				compressed, unpacked = le.Uint64(descriptor[4:]), le.Uint64(descriptor[12:])
			}
			if le.Uint32(descriptor) != f.CRC32 || compressed != f.CompressedSize64 || unpacked != f.UncompressedSize64 {
				return zip.ErrFormat
			}
			next += int64(length)
		}
	}
	if next != offset || central != length {
		return fmt.Errorf("inconsistent ZIP boundary: %w", zip.ErrFormat)
	}
	return nil
}

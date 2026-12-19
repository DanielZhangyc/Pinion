package download

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path"
	"sync/atomic"
	"syscall"
	"testing"
)

type countingReaderAt struct {
	r     io.ReaderAt
	bytes atomic.Int64
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.bytes.Add(int64(n))
	return n, err
}

func multiFileLegacyInstall(t *testing.T, m *Manager, game GameID, count int, payloadSize int) (*os.Root, string, Plan, []string) {
	t.Helper()
	root := installationRoot(t, m, game)
	var buf, manifest bytes.Buffer
	w := zip.NewWriter(&buf)
	p := Plan{Game: game, Version: "1.0"}
	names := make([]string, 0, count+1)
	add := func(name string, data []byte) {
		out, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		requireOK(t, err)
		_, err = out.Write(data)
		requireOK(t, err)
		f := File{Path: name, Size: int64(len(data)), MD5: sumMD5(data)}
		requireOK(t, json.NewEncoder(&manifest).Encode(f))
		p.Files = append(p.Files, f)
		names = append(names, name)
	}
	add(fixtureExecutable(game), []byte(string(game)+" 1.0"))
	for i := range count {
		data := bytes.Repeat([]byte{byte('a' + i%26), byte(i)}, payloadSize/2+1)[:payloadSize]
		add(fmt.Sprintf("assets/chunk_%02d.bin", i), data)
	}
	requireOK(t, w.Close())
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	requireOK(t, err)
	items, unpacked, err := inspectPatchArchive(zr)
	requireOK(t, err)
	p.ManifestMD5 = sumMD5(manifest.Bytes())
	p.ManifestBytes = int64(manifest.Len())
	p.DownloadBytes = int64(buf.Len())
	p.UnpackedBytes = unpacked
	p.archiveFiles = items
	base, err := prepareVersion(root, p)
	requireOK(t, err)
	requireOK(t, makeDirs(root, path.Join(base, "cache")))
	parts := [][]byte{buf.Bytes()[:buf.Len()/3], buf.Bytes()[buf.Len()/3 : 2*buf.Len()/3], buf.Bytes()[2*buf.Len()/3:]}
	for i, part := range parts {
		p.Packs = append(p.Packs, Pack{URL: "https://launcher.hypergryph.com/", Size: int64(len(part)), MD5: sumMD5(part)})
		requireOK(t, root.WriteFile(packName(base, i), part, 0600))
	}
	unlocks := make([]func(), len(parts))
	for i := range parts {
		unlocks[i] = protectPack(t, root, packName(base, i))
	}
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	for _, unlock := range unlocks {
		unlock()
	}
	requireOK(t, root.Remove(path.Join(base, ownershipFile)))
	legacyRecords(t, root, r)
	return root, base, p, names
}

func TestStorageLegacyFastPath(t *testing.T) {
	m := storageManager(t)
	root, base, plan, names := multiFileLegacyInstall(t, m, Endfield, 10, 32*1024)
	var totalPackBytes int64
	for _, pack := range plan.Packs {
		totalPackBytes += pack.Size
	}

	// Prove ZIP structural validation reads only headers and central directory,
	// never inflating or streaming the multi-hundred-KB archive payloads.
	a := &localArchive{root: root, base: base, packs: plan.Packs}
	defer func() { requireOK(t, a.Close()) }()
	counted := &countingReaderAt{r: a}
	zr, err := zip.NewReader(counted, totalPackBytes)
	requireOK(t, err)
	requireOK(t, checkZipBounds(t.Context(), counted, totalPackBytes, zr))
	if got := counted.bytes.Load(); got >= totalPackBytes/4 {
		t.Fatalf("ZIP bounds check read %d of %d bytes", got, totalPackBytes)
	}

	r, err := m.LoadRecord(Endfield)
	requireOK(t, err)
	vols, hintBytes := m.PendingCacheHint(r)
	if vols != len(plan.Packs) || hintBytes != totalPackBytes {
		t.Fatalf("hint=(%d,%d) want (%d,%d)", vols, hintBytes, len(plan.Packs), totalPackBytes)
	}

	res, err := m.MaintainCache(t.Context(), r)
	requireOK(t, err)
	if res.Removed != len(plan.Packs) || res.FreedBytes != totalPackBytes {
		t.Fatalf("result=%+v want (%d,%d)", res, len(plan.Packs), totalPackBytes)
	}
	for i := range plan.Packs {
		requireGone(t, root, packName(base, i))
	}
	// Normal legacy full volumes must not trigger a secondary full-volume MD5 pass.
	raw, err := root.ReadFile(path.Join(base, legacyReceiptFile))
	requireOK(t, err)
	var saved Record
	requireOK(t, json.Unmarshal(raw, &saved))
	if saved.Receipt == nil || len(saved.Receipt.Volumes) != len(plan.Packs) {
		t.Fatalf("unexpected receipt: %+v", saved.Receipt)
	}
	for i, v := range saved.Receipt.Volumes {
		if v.MD5 != "" {
			t.Fatalf("volume %d unexpectedly hashed: %q", i, v.MD5)
		}
	}
	requireProof(t, root, base, names...)
	requireOK(t, New(m.root).Uninstall(t.Context(), r))
	requireGone(t, root, "completed.json")
	requireGone(t, root, path.Join(base, "game/Endfield.exe"))
}

func TestStorageLegacyConcurrentRejection(t *testing.T) {
	for _, kind := range []string{"bad-crc", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base, plan, _ := multiFileLegacyInstall(t, m, Arknights, 8, 8*1024)
			ctx := t.Context()
			if kind == "bad-crc" {
				target := path.Join(base, "game/assets/chunk_05.bin")
				data, err := root.ReadFile(target)
				requireOK(t, err)
				data[len(data)/2] ^= 1
				requireOK(t, root.WriteFile(target, data, 0600))
			} else {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			r, err := m.LoadRecord(Arknights)
			requireOK(t, err)
			res, err := m.MaintainCache(ctx, r)
			if res.Removed != 0 || res.FreedBytes != 0 {
				t.Fatalf("unexpected removal: %+v %v", res, err)
			}
			if kind == "bad-crc" && !errors.Is(err, ErrChecksum) {
				t.Fatalf("expected ErrChecksum, got %v", err)
			}
			if kind == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatalf("expected Canceled, got %v", err)
			}
			for i := range plan.Packs {
				_, err := root.Lstat(packName(base, i))
				requireOK(t, err)
			}
		})
	}
}

func TestStorageLegacyUnflaggedResume(t *testing.T) {
	for _, mode := range []string{"untouched", "modified", "replaced", "hardlink"} {
		t.Run(mode, func(t *testing.T) {
			m := storageManager(t)
			root, base := retainedInstall(t, m, Arknights, true)
			first, second := packName(base, 0), packName(base, 1)
			info0, err := root.Lstat(first)
			requireOK(t, err)
			info1, err := root.Lstat(second)
			requireOK(t, err)
			r, err := m.LoadRecord(Arknights)
			requireOK(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res, err := m.MaintainCache(cancelAfterRemoval{ctx, cancel, root, first}, r)
			if res.Removed != 1 || res.FreedBytes != info0.Size() || !errors.Is(err, context.Canceled) {
				t.Fatalf("interrupted pass: %+v %v", res, err)
			}
			requireGone(t, root, first)

			raw, err := root.ReadFile(path.Join(base, legacyReceiptFile))
			requireOK(t, err)
			var saved Record
			requireOK(t, json.Unmarshal(raw, &saved))
			if saved.Receipt == nil || saved.Receipt.Volumes[1].MD5 != "" {
				t.Fatalf("expected stamp-only receipt for unflagged volume: %+v", saved.Receipt)
			}

			switch mode {
			case "modified":
				data, err := root.ReadFile(second)
				requireOK(t, err)
				data[0] ^= 1
				requireOK(t, root.WriteFile(second, data, 0600))
				requireOK(t, root.Chtimes(second, info1.ModTime(), info1.ModTime()))
			case "replaced":
				data, err := root.ReadFile(second)
				requireOK(t, err)
				requireOK(t, root.WriteFile("incoming", data, 0600))
				requireOK(t, root.Rename("incoming", second))
			case "hardlink":
				requireOK(t, root.Link(second, "alias"))
			}

			r, err = New(m.root).LoadRecord(Arknights)
			requireOK(t, err)
			retry, err := New(m.root).MaintainCache(t.Context(), r)
			requireOK(t, err)
			if mode == "untouched" {
				if retry.Removed != 1 || retry.FreedBytes != info1.Size() {
					t.Fatalf("retry=%+v want (1,%d)", retry, info1.Size())
				}
				requireGone(t, root, second)
				return
			}
			if retry.Removed != 0 || retry.FreedBytes != 0 {
				t.Fatalf("removed tampered volume in mode %s: %+v", mode, retry)
			}
			_, err = root.Lstat(second)
			requireOK(t, err)
		})
	}
}

// Build a minimal non-descriptor (Flags&8 == 0) stored ZIP for local header tests.
func buildStoredZip(name string, payload []byte) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	crc := crc32.ChecksumIEEE(payload)
	n := uint32(len(payload))
	local := make([]byte, 30)
	le.PutUint32(local[0:], 0x04034b50)
	le.PutUint16(local[4:], 20)
	le.PutUint32(local[14:], crc)
	le.PutUint32(local[18:], n)
	le.PutUint32(local[22:], n)
	le.PutUint16(local[26:], uint16(len(name)))
	b.Write(local)
	b.WriteString(name)
	b.Write(payload)
	cdOff := uint32(b.Len())
	cd := make([]byte, 46)
	le.PutUint32(cd[0:], 0x02014b50)
	le.PutUint16(cd[4:], 20)
	le.PutUint16(cd[6:], 20)
	le.PutUint32(cd[16:], crc)
	le.PutUint32(cd[20:], n)
	le.PutUint32(cd[24:], n)
	le.PutUint16(cd[28:], uint16(len(name)))
	b.Write(cd)
	b.WriteString(name)
	cdSize := uint32(b.Len()) - cdOff
	eocd := make([]byte, 22)
	le.PutUint32(eocd[0:], 0x06054b50)
	le.PutUint16(eocd[8:], 1)
	le.PutUint16(eocd[10:], 1)
	le.PutUint32(eocd[12:], cdSize)
	le.PutUint32(eocd[16:], cdOff)
	b.Write(eocd)
	return b.Bytes()
}

func TestCheckZipBoundsLocalHeader(t *testing.T) {
	base := buildStoredZip("Arknights.exe", []byte("arknights 1.0"))
	for _, kind := range []string{"valid", "crc", "compressed", "uncompressed"} {
		t.Run(kind, func(t *testing.T) {
			data := bytes.Clone(base)
			switch kind {
			case "crc":
				data[14] ^= 1
			case "compressed":
				data[18] ^= 1
			case "uncompressed":
				data[22] ^= 1
			}
			zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			requireOK(t, err)
			err = checkZipBounds(t.Context(), bytes.NewReader(data), int64(len(data)), zr)
			if kind == "valid" {
				requireOK(t, err)
			} else if !errors.Is(err, zip.ErrFormat) {
				t.Fatalf("expected zip.ErrFormat for %s, got %v", kind, err)
			}
		})
	}
	// Verify ZIP64 extra field parser directly for 64-bit local headers.
	le := binary.LittleEndian
	extra := make([]byte, 20)
	le.PutUint16(extra[0:], 0x0001)
	le.PutUint16(extra[2:], 16)
	le.PutUint64(extra[4:], 5<<30)
	le.PutUint64(extra[12:], 4<<30)
	uncomp, comp, ok := zip64LocalSizes(extra, 0xffffffff, 0xffffffff)
	if !ok || uncomp != 5<<30 || comp != 4<<30 {
		t.Fatalf("zip64LocalSizes=(%d,%d,%v)", uncomp, comp, ok)
	}
	if _, _, ok := zip64LocalSizes(extra[:12], 0xffffffff, 0xffffffff); ok {
		t.Fatal("accepted truncated ZIP64 extra")
	}
	if _, _, ok := zip64LocalSizes(extra, 123, 0xffffffff); ok {
		t.Fatal("accepted mismatched ZIP64 uncompressed size")
	}
}

func TestPendingCacheHint(t *testing.T) {
	m := storageManager(t)
	if v, b := m.PendingCacheHint(Record{}); v != 0 || b != 0 {
		t.Fatalf("empty record: (%d,%d)", v, b)
	}
	root, base := retainedInstall(t, m, Arknights, false)
	// Ignored entries must not inflate the hint.
	requireOK(t, root.WriteFile(packName(base, 0)+".part", []byte("partial"), 0600))
	requireOK(t, root.WriteFile(path.Join(base, "cache/notes"), []byte("note"), 0600))
	requireOK(t, root.Symlink("package.zip.001", path.Join(base, "cache/package.zip.999")))
	requireOK(t, makeDirs(root, path.Join(base, "differential-0123456789abcdef0123456789abcdef/cache")))
	requireOK(t, root.WriteFile(path.Join(base, "differential-0123456789abcdef0123456789abcdef/cache/package.zip.001"), []byte("stray"), 0600))

	var wantBytes int64
	for i := range 2 {
		info, err := root.Lstat(packName(base, i))
		requireOK(t, err)
		wantBytes += info.Size()
	}
	// Hold the channel lock exclusively to prove PendingCacheHint never blocks.
	lock, err := root.Open(".lock")
	requireOK(t, err)
	defer lock.Close()
	requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	r, err := m.LoadRecord(Arknights)
	requireOK(t, err)
	vols, gotBytes := m.PendingCacheHint(r)
	if vols != 2 || gotBytes != wantBytes {
		t.Fatalf("modern full hint=(%d,%d) want (2,%d)", vols, gotBytes, wantBytes)
	}

	// Legacy differential channel must count differential-<id>/cache packs.
	patchRoot, _, patchCache := retainedPatch(t, m, false)
	var patchBytes int64
	for i := range 2 {
		info, err := patchRoot.Lstat(packName(patchCache, i))
		requireOK(t, err)
		patchBytes += info.Size()
	}
	pr, err := m.LoadRecord(Endfield)
	requireOK(t, err)
	vols, gotBytes = m.PendingCacheHint(pr)
	if vols != 2 || gotBytes != patchBytes {
		t.Fatalf("legacy patch hint=(%d,%d) want (2,%d)", vols, gotBytes, patchBytes)
	}
}

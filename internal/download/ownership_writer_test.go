package download

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"strings"
	"syscall"
	"testing"

	"pinion/internal/paths"
)

// Use the normal read/cancellation boundaries, as in cancelAfterRemoval.
// Replace an open Go output before its writer closes, or the helper's output
// immediately on its return. Pause at that same boundary when requested.
type swapPatchOutput struct {
	context.Context
	root      *os.Root
	name      string
	swapped   bool
	err       error
	cancel    context.CancelFunc
	pauseOnly bool
	size      int64
}

func (c *swapPatchOutput) Err() error {
	if !c.swapped && c.size == 0 && c.err == nil {
		dir := path.Dir(c.name)
		var entries []os.DirEntry
		entries, c.err = readStorageDir(c.root, dir)
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), "-"+path.Base(c.name)) {
				// The helper output now exists before the child starts.
				// Exercise the boundary after it has actually written.
				if path.Base(c.name) == "2.tmp" {
					info, err := entry.Info()
					if err != nil {
						c.err = err
						break
					}
					if info.Size() == 0 {
						continue
					}
					c.size = info.Size()
				}
				c.name = path.Join(dir, entry.Name())
				if c.cancel != nil {
					c.cancel()
				}
				if c.pauseOnly {
					break
				}
				c.err = c.root.Rename("incoming", c.name)
				c.swapped = c.err == nil
				break
			}
		}
	}
	return c.Context.Err()
}

func patchList(t *testing.T, files ...File) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, f := range files {
		requireOK(t, json.NewEncoder(&buf).Encode(f))
	}
	key, err := hex.DecodeString("c0f30e1ce763bbc21cc355a34303ac50399444bff68c4a22af398c0a166ee143")
	requireOK(t, err)
	iv, err := hex.DecodeString("33467861192750649501937264608400")
	requireOK(t, err)
	block, err := aes.NewCipher(key)
	requireOK(t, err)
	pad := aes.BlockSize - buf.Len()%aes.BlockSize
	data := append(buf.Bytes(), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
	return data
}

// One uncompressed HDIFFSF20 step copies "settings" and appends '!'.
func settingsPatch() []byte {
	return append([]byte("HDIFFSF20&\x00"), 9, 8, 2, 7, 10, 0, 6, 1, 0, 0, 8, 0, 1, 0, 8, '!')
}

// One archive exercises replacement, copying the unchanged config and HDiff.
func writerPatch(t *testing.T, root *os.Root, old Record) (Plan, string) {
	t.Helper()
	file := func(name, data string) File {
		return File{Path: name, Size: int64(len(data)), MD5: sumMD5([]byte(data))}
	}
	exe := file("Endfield.exe", "endfield 2.0")
	config := file("config.ini", "settings")
	asset := file("asset.bin", "settings!")
	const patchName = "vfs_files/vfs_patch/asset.hdiff"
	pp := &patchPlan{oldVersion: old.Version, oldManifest: old.ManifestMD5, v2: true,
		manifest: patchList(t, exe, config, asset), recipes: map[string]patchRecipe{
			exe.Path:   {archive: exe.Path},
			asset.Path: {archive: patchName, source: config.Path, baseSize: config.Size, baseMD5: config.MD5},
		}}
	pp.verify.Move = []File{exe}
	pp.verify.Patch = []File{asset}
	requireOK(t, validatePatchVerify(map[string]File{exe.Path: exe, config.Path: config, asset.Path: asset}, pp))
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{exe.Path, []byte("endfield 2.0")}, {patchName, settingsPatch()}, {"package_files", patchList(t, exe)}, {"game_files", nil},
	} {
		out, err := w.Create(entry.name)
		requireOK(t, err)
		_, err = out.Write(entry.data)
		requireOK(t, err)
	}
	requireOK(t, w.Close())
	p := Plan{Game: old.Game, Version: "2.0", ManifestMD5: sumMD5(pp.manifest), ManifestBytes: int64(len(pp.manifest)), Files: []File{exe, config, asset}, DownloadBytes: int64(buf.Len()), UnpackedBytes: exe.Size + config.Size + asset.Size, Differential: true, patch: pp}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), p.DownloadBytes)
	requireOK(t, err)
	p.archiveFiles, pp.expanded, err = inspectPatchArchive(zr)
	requireOK(t, err)
	parts := [][]byte{buf.Bytes()[:buf.Len()/2], buf.Bytes()[buf.Len()/2:]}
	var volumes []verifiedVolume
	for _, data := range parts {
		p.Packs = append(p.Packs, Pack{URL: "https://launcher.hypergryph.com/", MD5: sumMD5(data), Size: int64(len(data))})
		volumes = append(volumes, verifiedVolume{MD5: sumMD5(data), Size: int64(len(data))})
	}
	pp.identity = volumeGroupID(volumes)
	requireOK(t, p.validate(true))
	base, err := prepareVersion(root, p)
	requireOK(t, err)
	cache := patchCacheBase(base, pp)
	for _, dir := range []string{path.Join(cache, "cache"), path.Join(base, "game"), path.Join(base, "patch-staging")} {
		requireOK(t, makeDirs(root, dir))
	}
	for i, data := range parts {
		requireOK(t, root.WriteFile(packName(cache, i), data, 0600))
	}
	return p, base
}

func TestOwnershipPatchWriters(t *testing.T) {
	for i, kind := range []string{"replace", "copy", "synthesize", "normal", "published", "verified", "pause", "pause-swap"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv(paths.DataRootEnvironment, t.TempDir())
			m := storageManager(t)
			root := installationRoot(t, m, Endfield)
			first, _ := localPlan(t, root, Endfield, "1.0")
			old, err := m.Install(t.Context(), first, nil)
			requireOK(t, err)
			p, base := writerPatch(t, root, old)
			lock, err := root.Open(".lock")
			requireOK(t, err)
			defer lock.Close()
			requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			cache := patchCacheBase(base, p.patch)
			receipt := &volumeReceipt{Differential: p.patch.identity, Volumes: make([]verifiedVolume, len(p.Packs))}
			for j, pack := range p.Packs {
				requireOK(t, m.fetchVolume(t.Context(), root, pack, packName(cache, j), &receipt.Volumes[j], nil))
			}
			ctx := t.Context()
			pause := kind == "pause" || kind == "pause-swap"
			if pause {
				i = 2
			}
			swap := &swapPatchOutput{Context: ctx, root: root, name: path.Join(base, "patch-staging", fmt.Sprintf("%d.tmp", i))}
			if pause {
				swap.Context, swap.cancel = context.WithCancel(ctx)
				defer swap.cancel()
				swap.pauseOnly = kind == "pause"
			}
			late := kind == "published" || kind == "verified"
			if late {
				i = 0
				swap.name = path.Join(base, "game", p.Files[0].Path)
				requireOK(t, root.WriteFile("incoming", []byte("endfield 2.0"), 0600))
			} else if kind != "normal" {
				data := []string{"endfield 2.0", "settings", "settings!"}[i]
				requireOK(t, root.WriteFile("incoming", []byte(data), 0600))
				requireOK(t, verifyFile(ctx, root, "incoming", p.Files[i].Size, p.Files[i].MD5))
				ctx = swap
			}
			r, err := applyPatch(ctx, root, p, base, old, receipt, func(stage, file string, done, total int64) {
				if kind == "published" && stage == StageExtracting && file == p.Files[0].Path || kind == "verified" && stage == StageVerifying && done == total {
					requireOK(t, root.Rename("incoming", swap.name))
					swap.swapped = true
				}
				if late && stage == StageCompleted {
					t.Error("activated replaced executable")
				}
			})
			requireOK(t, swap.err)
			if kind == "normal" {
				requireOK(t, err)
				requireOK(t, r.CleanupWarning)
				requireProof(t, installationRoot(t, New(m.root), Endfield), base, "Endfield.exe", "config.ini", "asset.bin", "game_files", "package_files")
				requireBytes(t, root, path.Join(base, "game/asset.bin"), "settings!")
				for j := range p.Packs {
					requireGone(t, root, packName(cache, j))
				}
				return
			}
			if (pause || kind == "synthesize") && swap.size != p.Files[2].Size {
				t.Fatalf("helper wrote %d bytes", swap.size)
			}
			if pause && !errors.Is(err, context.Canceled) {
				t.Fatalf("did not pause with an HDiff output: %v", err)
			}
			if !swap.pauseOnly && !swap.swapped {
				t.Fatalf("swap was not reached: %v", err)
			}
			if err == nil {
				files, readErr := loadOwnership(installationRoot(t, New(m.root), Endfield), r)
				requireOK(t, readErr)
				t.Fatalf("replacement published, proof stamp for %s: %+v", p.Files[i].Path, files[p.Files[i].Path])
			}
			if !pause && !errors.Is(err, ErrStorageChanged) {
				t.Fatal(err)
			}
			var foreign os.FileInfo
			if swap.pauseOnly {
				requireGone(t, root, swap.name)
			} else {
				requireOK(t, verifyFile(t.Context(), root, swap.name, p.Files[i].Size, p.Files[i].MD5))
				foreign, err = root.Lstat(swap.name)
				requireOK(t, err)
			}
			requireGone(t, root, path.Join(base, proofName))
			requireGone(t, root, path.Join(base, "completed.json"))
			for j, pack := range p.Packs {
				requireOK(t, verifyFile(t.Context(), root, packName(cache, j), pack.Size, pack.MD5))
			}
			current, err := New(m.root).LoadRecord(Endfield)
			requireOK(t, err)
			if current.ManifestMD5 != old.ManifestMD5 {
				t.Fatal("replaced active version")
			}
			requireOK(t, lock.Close())
			next := New(m.root)
			reopened := installationRoot(t, next, Endfield)
			retryLock, err := reopened.Open(".lock")
			requireOK(t, err)
			defer retryLock.Close()
			requireOK(t, syscall.Flock(int(retryLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			emit := func(string, string, int64, int64) {}
			legacy := path.Join(base, "patch-staging/0.tmp")
			if kind == "replace" {
				requireOK(t, reopened.WriteFile(legacy, []byte("previous"), 0600))
				requireOK(t, reopened.WriteFile(legacy+".diff", []byte("unrelated"), 0600))
				// Exercise preflight offline. A non-regular pack blocks the
				// space check and an already canceled context disallows HTTP.
				first := packName(cache, 0)
				requireOK(t, reopened.Rename(first, "saved-pack"))
				requireOK(t, reopened.Mkdir(first, 0700))
				offline, cancel := context.WithCancel(t.Context())
				cancel()
				_, err = next.installPatch(offline, reopened, p, base, current, emit)
				if err == nil || !strings.Contains(err.Error(), "is not a regular file") {
					t.Fatal(err)
				}
				requireOK(t, reopened.Remove(first))
				requireOK(t, reopened.Rename("saved-pack", first))
				if now, err := reopened.Lstat(swap.name); err != nil || !os.SameFile(now, foreign) {
					t.Fatalf("preflight removed foreign output: %v", err)
				}
				requireBytes(t, reopened, legacy, "previous")
				requireBytes(t, reopened, legacy+".diff", "unrelated")
			}
			receipt = &volumeReceipt{Differential: p.patch.identity, Volumes: make([]verifiedVolume, len(p.Packs))}
			for j, pack := range p.Packs {
				requireOK(t, next.fetchVolume(t.Context(), reopened, pack, packName(cache, j), &receipt.Volumes[j], nil))
			}
			retried, err := applyPatch(t.Context(), reopened, p, base, current, receipt, emit)
			if swap.pauseOnly {
				requireGone(t, reopened, swap.name)
			} else if now, err := reopened.Lstat(swap.name); err != nil || !os.SameFile(now, foreign) {
				t.Fatalf("retry removed foreign output: %v", err)
			} else {
				requireOK(t, verifyFile(t.Context(), reopened, swap.name, p.Files[i].Size, p.Files[i].MD5))
			}
			if late {
				if !errors.Is(err, ErrStorageChanged) {
					t.Fatalf("retry accepted replaced program: %v", err)
				}
				requireGone(t, reopened, path.Join(base, "completed.json"))
				active, err := next.LoadRecord(Endfield)
				requireOK(t, err)
				if active.ManifestMD5 != old.ManifestMD5 {
					t.Fatal("retry replaced active version")
				}
				for j, pack := range p.Packs {
					requireOK(t, verifyFile(t.Context(), reopened, packName(cache, j), pack.Size, pack.MD5))
				}
				return
			}
			requireOK(t, err)
			requireOK(t, retried.CleanupWarning)
			if kind == "replace" {
				requireBytes(t, reopened, legacy, "previous")
				requireBytes(t, reopened, legacy+".diff", "unrelated")
			}
			requireProof(t, reopened, base, "Endfield.exe", "config.ini", "asset.bin")
			for j := range p.Packs {
				requireGone(t, reopened, packName(cache, j))
			}
		})
	}
}

func TestOwnershipPatchShortWrite(t *testing.T) {
	// Reproduce an interrupted helper with a real short write. The limit
	// applies only to this test subprocess and its HDiff child.
	if os.Getenv("PINION_TEST_PATCH_LIMIT") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestOwnershipPatchShortWrite$", "-test.v")
		cmd.Env = append(os.Environ(), "PINION_TEST_PATCH_LIMIT=1")
		output, err := cmd.CombinedOutput()
		t.Logf("%s", output)
		requireOK(t, err)
		return
	}
	t.Setenv(paths.DataRootEnvironment, t.TempDir())
	layout, err := paths.Resolve()
	requireOK(t, err)
	_, err = deployHPatchHelper(layout.Data)
	requireOK(t, err)
	root := installationRoot(t, storageManager(t), Endfield)
	const name = "attempt-2.tmp"
	source, delta, output := path.Join(root.Name(), "source"), path.Join(root.Name(), "delta"), path.Join(root.Name(), name)
	requireOK(t, root.WriteFile("source", []byte("settings"), 0600))
	requireOK(t, root.WriteFile("delta", settingsPatch(), 0600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pause := &swapPatchOutput{Context: ctx, root: root, name: "2.tmp", cancel: cancel, pauseOnly: true}
	var original syscall.Rlimit
	requireOK(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &original))
	limited := original
	limited.Cur = 4
	signal.Ignore(syscall.SIGXFSZ)
	requireOK(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limited))
	var stamp verifiedVolume
	err = applyHDiff(pause, source, delta, output, 9, &stamp)
	requireOK(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &original))
	requireOK(t, pause.err)
	if !errors.Is(err, context.Canceled) || pause.size != 4 {
		t.Fatalf("expected pause with 4 of 9 bytes, got %d, %v", pause.size, err)
	}
	t.Logf("paused with %d of 9 bytes written", pause.size)
	requireGone(t, root, name)
	requireOK(t, applyHDiff(t.Context(), source, delta, output, 9, &stamp))
	requireBytes(t, root, name, "settings!")
}

func TestOwnershipVerifiedRename(t *testing.T) {
	root := installationRoot(t, storageManager(t), Endfield)
	requireOK(t, makeDirs(root, "patch-staging"))
	requireOK(t, makeDirs(root, "game"))
	const tmp = "patch-staging/0.tmp"
	const dest = "game/Endfield.exe"
	data := []byte("endfield 2.0")
	requireOK(t, root.WriteFile("source", data, 0600))
	f := File{Path: "Endfield.exe", Size: int64(len(data)), MD5: sumMD5(data)}
	var produced verifiedVolume
	requireOK(t, copyPatchBase(t.Context(), root, "source", tmp, f, &produced))
	info, err := verifiedFile(t.Context(), root, tmp, f.Size, f.MD5)
	requireOK(t, err)
	if identifyVolume(info, "") != produced {
		t.Fatal("initial output mismatch")
	}
	requireOK(t, root.WriteFile("incoming", data, 0600))
	requireOK(t, root.Rename("incoming", tmp))
	written := make(installedFiles)
	if err := written.rename(root, info, tmp, dest); !errors.Is(err, ErrStorageChanged) {
		t.Fatalf("switch after verification accepted: %v", err)
	}
	requireGone(t, root, dest)
	requireBytes(t, root, tmp, string(data))
}

func TestOwnershipSpelling(t *testing.T) {
	for _, kind := range []string{"initial", "pause", "root-retry", "proof-retry", "different-inode", "replaced-retry", "legacy",
		"reverse-initial", "reverse-pause", "reverse-root-retry", "reverse-proof-retry", "reverse-different-inode", "reverse-replaced-retry", "reverse-legacy"} {
		t.Run(kind, func(t *testing.T) {
			kind, reverse := strings.CutPrefix(kind, "reverse-")
			m := storageManager(t)
			root := installationRoot(t, m, Arknights)
			p, base := localPlan(t, root, Arknights, "1.0")
			const exe = "Arknights.exe"
			const lower = "arknights.exe"
			var archive []byte
			for i := range p.Packs {
				data, err := root.ReadFile(packName(base, i))
				requireOK(t, err)
				archive = append(archive, data...)
			}
			zipName, manifestName := lower, exe
			if reverse {
				zipName, manifestName = exe, lower
				p.Files[0].Path = lower
				a, err := json.Marshal(p.Files[0])
				requireOK(t, err)
				b, err := json.Marshal(p.Files[1])
				requireOK(t, err)
				manifest := bytes.Join([][]byte{a, b}, []byte{'\n'})
				p.ManifestMD5, p.ManifestBytes = sumMD5(manifest), int64(len(manifest))
				qualified, err := prepareVersion(root, p)
				requireOK(t, err)
				requireOK(t, root.Rename(path.Join(base, "cache"), path.Join(qualified, "cache")))
				base = qualified
			}
			archive = bytes.ReplaceAll(archive, []byte(exe), []byte(zipName))
			zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
			requireOK(t, err)
			p.archiveFiles, p.UnpackedBytes, err = inspectPatchArchive(zr)
			requireOK(t, err)
			if p.archiveFiles[0].name != zipName || p.Files[0].Path != manifestName {
				t.Fatal("missing spelling difference")
			}
			for i, pack := range p.Packs {
				data := archive[:pack.Size]
				archive = archive[pack.Size:]
				p.Packs[i].MD5 = sumMD5(data)
				requireOK(t, root.WriteFile(packName(base, i), data, 0600))
			}
			requireOK(t, root.WriteFile("case-probe", nil, 0600))
			_, err = root.Stat("CASE-PROBE")
			sensitive := errors.Is(err, os.ErrNotExist)
			if !sensitive {
				requireOK(t, err)
			}
			t.Logf("case sensitive: %v", sensitive)
			game := path.Join(base, "game")
			if sensitive {
				requireOK(t, makeDirs(root, game))
				requireOK(t, root.WriteFile(path.Join(game, manifestName), []byte("arknights 1.0"), 0600))
			}
			proof := path.Join(base, proofName)
			replaced := kind == "different-inode" || kind == "replaced-retry"
			blocked := kind == "proof-retry" || kind == "replaced-retry"
			if kind == "root-retry" {
				requireOK(t, root.Mkdir("completed.json.tmp", 0700))
			}
			if blocked {
				requireOK(t, root.Mkdir(proof, 0700))
			}
			var unlock []func()
			if kind == "legacy" {
				for i := range p.Packs {
					unlock = append(unlock, protectPack(t, root, packName(base, i)))
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r, err := m.Install(ctx, p, func(e Progress) {
				if e.Stage != StageVerifying || e.DoneBytes != 0 {
					return
				}
				if kind == "pause" {
					cancel()
				}
				if replaced {
					requireOK(t, root.Rename(path.Join(game, manifestName), "original"))
					requireOK(t, root.WriteFile(path.Join(game, manifestName), []byte("arknights 1.0"), 0600))
				}
			})
			if kind == "pause" || kind == "root-retry" {
				if err == nil || kind == "pause" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if kind == "root-retry" {
					requireOK(t, root.Remove("completed.json.tmp"))
				}
				r, err = New(m.root).Install(t.Context(), p, nil)
			}
			requireOK(t, err)
			if blocked || kind == "legacy" {
				if r.CleanupWarning == nil {
					t.Fatal("no proof warning")
				}
				requireOK(t, root.Remove(proof))
				if kind == "legacy" {
					for _, release := range unlock {
						release()
					}
					legacyRecords(t, root, r)
					r, err = New(m.root).LoadRecord(Arknights)
					requireOK(t, err)
				}
				result := scanTestStorage(t, New(m.root)).CleanChannel(t.Context(), Arknights)
				if kind == "legacy" && sensitive {
					if result.Removed != 0 {
						t.Fatal("unrelated executable accepted")
					}
					return
				}
				if result.Err != nil || result.Removed != 2 {
					t.Fatal(result)
				}
			} else {
				requireOK(t, r.CleanupWarning)
			}
			reopened := installationRoot(t, New(m.root), Arknights)
			files, err := loadOwnership(reopened, r)
			requireOK(t, err)
			if sensitive || replaced {
				if _, ok := files[manifestName]; ok {
					t.Fatal("claimed a distinct file")
				}
				if !sensitive && (files[lower].Inode != 0 || files[exe].Inode != 0) {
					t.Fatal("claimed a replacement by alias")
				}
				requireBytes(t, root, path.Join(game, manifestName), "arknights 1.0")
				if sensitive && reverse {
					requireProof(t, reopened, base, exe)
				}
				return
			}
			requireProof(t, reopened, base, exe, "config.ini")
			if kind != "root-retry" {
				for i := range p.Packs {
					requireGone(t, reopened, packName(base, i))
				}
			}
			if len(files) != 2 {
				t.Fatalf("duplicate spelling: %v", files)
			}
		})
	}
}

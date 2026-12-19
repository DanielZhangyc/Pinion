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
	"path"
	"strings"
	"syscall"
	"testing"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func installationRoot(t *testing.T, m *Manager, game GameID) *os.Root {
	t.Helper()
	root, err := m.openGame(game, true)
	requireOK(t, err)
	t.Cleanup(func() { root.Close() })
	return root
}

func localPlan(t *testing.T, root *os.Root, game GameID, version string) (Plan, string) {
	return splitPlan(t, root, game, version, nil, false)
}

func fixtureExecutable(game GameID) string {
	if game == Endfield {
		return "Endfield.exe"
	}
	return "Arknights.exe"
}

func splitPlan(t *testing.T, root *os.Root, game GameID, version string, pp *patchPlan, blankPackageLine bool) (Plan, string) {
	t.Helper()
	return splitPlanExecutable(t, root, game, version, pp, blankPackageLine, fixtureExecutable(game))
}

func splitPlanExecutable(t *testing.T, root *os.Root, game GameID, version string, pp *patchPlan, blankPackageLine bool, executable string) (Plan, string) {
	t.Helper()
	payload := []byte(string(game) + " " + version)
	file := File{Path: executable, Size: int64(len(payload)), MD5: sumMD5(payload)}
	files := []File{file}
	manifest, err := json.Marshal(file)
	requireOK(t, err)
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	out, err := w.Create(file.Path)
	requireOK(t, err)
	_, err = out.Write(payload)
	requireOK(t, err)
	if pp != nil {
		pp.recipes = map[string]patchRecipe{file.Path: {archive: file.Path}}
		// Encode the local file list in the package_files format consumed by
		// checkPackageFiles. No HTTP endpoints or publisher responses are used.
		key, err := hex.DecodeString("c0f30e1ce763bbc21cc355a34303ac50399444bff68c4a22af398c0a166ee143")
		requireOK(t, err)
		iv, err := hex.DecodeString("33467861192750649501937264608400")
		requireOK(t, err)
		block, err := aes.NewCipher(key)
		requireOK(t, err)
		encrypt := func(plain []byte) []byte {
			pad := aes.BlockSize - len(plain)%aes.BlockSize
			data := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
			return data
		}
		pp.manifest = encrypt(manifest)
		data := pp.manifest
		if blankPackageLine {
			data = encrypt(append([]byte{'\n'}, manifest...))
		}
		manifest = pp.manifest
		out, err = w.Create("package_files")
		requireOK(t, err)
		_, err = out.Write(data)
		requireOK(t, err)
		_, err = w.Create("game_files")
		requireOK(t, err)
	} else {
		config := []byte("settings")
		item := File{Path: "config.ini", Size: int64(len(config)), MD5: sumMD5(config)}
		files = append(files, item)
		line, err := json.Marshal(item)
		requireOK(t, err)
		manifest = append(append(manifest, '\n'), line...)
		out, err = w.Create(item.Path)
		requireOK(t, err)
		_, err = out.Write(config)
		requireOK(t, err)
	}
	requireOK(t, w.Close())
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	requireOK(t, err)
	items, size, err := inspectPatchArchive(zr)
	requireOK(t, err)
	p := Plan{Game: game, Version: version, ManifestMD5: sumMD5(manifest), ManifestBytes: int64(len(manifest)), Files: files, archiveFiles: items, UnpackedBytes: size, DownloadBytes: int64(buf.Len())}
	base, err := prepareVersion(root, p)
	requireOK(t, err)
	parts := [][]byte{buf.Bytes()[:buf.Len()/2], buf.Bytes()[buf.Len()/2:]}
	var identity bytes.Buffer
	for _, data := range parts {
		p.Packs = append(p.Packs, Pack{URL: "https://launcher.hypergryph.com/", Size: int64(len(data)), MD5: sumMD5(data)})
		fmt.Fprintf(&identity, "%s:%d\n", sumMD5(data), len(data))
	}
	cache := base
	if pp != nil {
		pp.identity = sumMD5(identity.Bytes())
		pp.expanded = size
		p.UnpackedBytes = file.Size
		p.patch = pp
		p.Differential = true
		cache = patchCacheBase(base, pp)
	}
	requireOK(t, p.validate(true))
	requireOK(t, makeDirs(root, path.Join(cache, "cache")))
	for i, data := range parts {
		requireOK(t, root.WriteFile(packName(cache, i), data, 0644))
	}
	return p, base
}

func requireGone(t *testing.T, root *os.Root, name string) {
	t.Helper()
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s still present or inaccessible: %v", name, err)
	}
}

func TestCleanupAfterIdentityCheck(t *testing.T) {
	m := New(t.TempDir())
	root := installationRoot(t, m, Arknights)
	p, base := localPlan(t, root, Arknights, "1.0")
	cache, err := root.OpenRoot(path.Join(base, "cache"))
	requireOK(t, err)
	defer cache.Close()
	name := path.Base(packName(base, 0))
	checked, err := cache.Lstat(name)
	requireOK(t, err)
	requireOK(t, verifyFile(t.Context(), cache, name, p.Packs[0].Size, p.Packs[0].MD5))
	// Replace the checked entry atomically before the removal step.
	replacement := string(bytes.Repeat([]byte("x"), int(checked.Size())))
	requireOK(t, cache.WriteFile("incoming", []byte(replacement), 0600))
	incoming, err := cache.Lstat("incoming")
	requireOK(t, err)
	requireOK(t, cache.Rename("incoming", name))
	if err := removeCheckedVolume(cache, name, checked); err == nil {
		t.Error("no warning for replacement after identity check")
	}
	requireBytes(t, cache, name, replacement)
	restored, err := cache.Lstat(name)
	requireOK(t, err)
	if !os.SameFile(incoming, restored) {
		t.Fatal("lost replacement inode")
	}
}

func TestCleanupRestoreConflict(t *testing.T) {
	m := New(t.TempDir())
	root := installationRoot(t, m, Arknights)
	_, base := localPlan(t, root, Arknights, "1.0")
	cache, err := root.OpenRoot(path.Join(base, "cache"))
	requireOK(t, err)
	defer cache.Close()
	name := path.Base(packName(base, 0))
	checked, err := cache.Lstat(name)
	requireOK(t, err)
	requireOK(t, cache.Mkdir("private", 0700))
	isolated := path.Join("private", name)
	requireOK(t, cache.WriteFile("incoming", []byte("replacement"), 0600))
	requireOK(t, cache.Rename("incoming", name))
	requireOK(t, cache.Rename(name, isolated))
	requireOK(t, cache.WriteFile(name, []byte("latest"), 0600))
	err = finishIsolatedVolume(cache, name, isolated, checked)
	if !errors.Is(err, os.ErrExist) || !strings.Contains(err.Error(), isolated) {
		t.Fatalf("missing retained path: %v", err)
	}
	requireBytes(t, cache, isolated, "replacement")
	requireBytes(t, cache, name, "latest")
	t.Log(err)
}

func TestCleanupPartial(t *testing.T) {
	m := New(t.TempDir())
	root := installationRoot(t, m, Endfield)
	p, base := localPlan(t, root, Endfield, "1.0")
	name := packName(base, 1)
	file := path.Join(root.Name(), name)
	const userImmutable = 0x2 // Darwin UF_IMMUTABLE
	requireOK(t, syscall.Chflags(file, userImmutable))
	defer func() { requireOK(t, syscall.Chflags(file, 0)) }()
	rec, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	if !errors.Is(rec.CleanupWarning, syscall.EPERM) {
		t.Fatalf("warning = %v", rec.CleanupWarning)
	}
	requireGone(t, root, packName(base, 0))
	loaded, err := New(m.root).LoadRecord(Endfield)
	requireOK(t, err)
	if loaded.CleanupWarning != nil || loaded.Receipt == nil || len(loaded.Receipt.Volumes) != 2 {
		t.Fatalf("invalid receipt %+v", loaded)
	}
	v := loaded.Receipt.Volumes[1]
	info, err := root.Lstat(name)
	requireOK(t, err)
	if v != identifyVolume(info, p.Packs[1].MD5) {
		t.Fatal("lost remaining identity")
	}
	requireOK(t, verifyFile(t.Context(), root, name, v.Size, v.MD5))
	t.Logf("committed %s, first removed, second retained: %v", loaded.Version, rec.CleanupWarning)
}

func TestCleanupSubstitution(t *testing.T) {
	for _, kind := range []string{"file", "link", "cache-link", "directory", "in-place", "hard-link"} {
		t.Run(kind, func(t *testing.T) {
			m := New(t.TempDir())
			root := installationRoot(t, m, Arknights)
			p, base := localPlan(t, root, Arknights, "1.0")
			name := packName(base, 0)
			data, err := root.ReadFile(name)
			requireOK(t, err)
			rec, err := m.Install(t.Context(), p, func(e Progress) {
				if e.Stage != StageVerifying || e.DoneBytes != 0 {
					return
				}
				switch kind {
				case "file":
					requireOK(t, root.Rename(name, name+".old"))
					requireOK(t, root.WriteFile(name, data, 0644))
				case "in-place":
					requireOK(t, root.WriteFile(name, bytes.Repeat([]byte("a"), len(data)), 0644))
				case "link":
					requireOK(t, root.Rename(name, name+".old"))
					requireOK(t, root.Symlink(path.Base(name)+".old", name))
				case "cache-link":
					dir := path.Dir(name)
					requireOK(t, root.Rename(dir, dir+".old"))
					requireOK(t, root.Symlink("cache.old", dir))
				case "directory":
					requireOK(t, root.Rename(name, name+".old"))
					requireOK(t, root.Mkdir(name, 0755))
				case "hard-link":
					requireOK(t, root.Link(name, name+".linked"))
				}
			})
			requireOK(t, err)
			if rec.CleanupWarning == nil {
				t.Fatal("no warning")
			}
			_, err = root.Lstat(name)
			requireOK(t, err)
			if kind == "cache-link" {
				_, err = root.Stat(packName(base, 1))
				requireOK(t, err)
			} else {
				requireGone(t, root, packName(base, 1))
			}
		})
	}
}

func TestCleanupDifferential(t *testing.T) {
	for _, game := range []GameID{Arknights, ArknightsBilibili, Endfield} {
		t.Run(string(game), func(t *testing.T) {
			m := New(t.TempDir())
			root := installationRoot(t, m, game)
			initial, _ := localPlan(t, root, game, "1.0")
			old, err := m.Install(t.Context(), initial, nil)
			requireOK(t, err)
			pp := &patchPlan{oldVersion: old.Version, oldManifest: old.ManifestMD5}
			p, base := splitPlan(t, root, game, "2.0", pp, false)
			cache := patchCacheBase(base, pp)
			for _, dir := range []string{"game", "patch-staging", "cache"} {
				requireOK(t, makeDirs(root, path.Join(base, dir)))
			}
			requireOK(t, root.WriteFile(packName(base, 0), []byte("other"), 0644))
			lock, err := root.Open(".lock")
			requireOK(t, err)
			defer lock.Close()
			requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			receipt := &volumeReceipt{Differential: pp.identity, Volumes: make([]verifiedVolume, len(p.Packs))}
			for i, pack := range p.Packs {
				requireOK(t, m.fetchVolume(t.Context(), root, pack, packName(cache, i), &receipt.Volumes[i], nil))
			}
			verified, completed := false, false
			rec, err := applyPatch(t.Context(), root, p, base, old, receipt, func(stage, file string, done, total int64) {
				if stage == StageVerifying && done == total {
					verified = true
				}
				if stage != StageCompleted {
					return
				}
				if !verified || completed {
					t.Fatal("completion out of order")
				}
				if _, err := New(m.root).Install(t.Context(), p, nil); !errors.Is(err, syscall.EWOULDBLOCK) {
					t.Fatalf("lock not held: %v", err)
				}
				completed = true
				for i := range p.Packs {
					requireGone(t, root, packName(cache, i))
				}
				data, err := root.ReadFile("completed.json")
				requireOK(t, err)
				requireBytes(t, root, path.Join(base, "completed.json"), string(data))
			})
			requireOK(t, err)
			requireOK(t, rec.CleanupWarning)
			if !completed {
				t.Fatal("no completion")
			}
			requireOK(t, lock.Close())
			loaded, err := New(m.root).LoadRecord(game)
			requireOK(t, err)
			if loaded.Version != p.Version || loaded.Receipt.Differential != pp.identity {
				t.Fatal(loaded)
			}
			requireBytes(t, root, packName(base, 0), "other")
			requireBytes(t, root, path.Join(base, "target-game_files"), string(pp.manifest))
			requireBytes(t, root, path.Join(base, "game", fixtureExecutable(game)), string(game)+" 2.0")
			next, _ := localPlan(t, root, game, "3.0")
			_, err = m.Install(t.Context(), next, nil)
			requireOK(t, err)
		})
	}
}

func requireBytes(t *testing.T, root *os.Root, name, expected string) {
	t.Helper()
	data, err := root.ReadFile(name)
	requireOK(t, err)
	if string(data) != expected {
		t.Fatalf("changed %s", name)
	}
}

func TestCleanupInstall(t *testing.T) {
	m := New(t.TempDir())
	for _, game := range []GameID{Arknights, ArknightsBilibili, Endfield} {
		t.Run(string(game), func(t *testing.T) {
			root := installationRoot(t, m, game)
			var previous string
			for _, version := range []string{"1.0", "2.0"} {
				p, base := localPlan(t, root, game, version)
				// Exercise promotion of a fully downloaded .part as well as
				// reuse of an already verified volume.
				second := packName(base, 1)
				requireOK(t, root.Rename(second, second+".part"))
				keep := []string{packName(base, 0) + ".part", packName(base, 2), path.Join(base, "cache/unknown")}
				if previous != "" {
					keep = append(keep, previous)
				}
				for _, name := range keep {
					requireOK(t, root.WriteFile(name, []byte("keep"), 0644))
				}
				completed := 0
				installed, err := m.Install(t.Context(), p, func(event Progress) {
					if event.Stage != StageCompleted {
						return
					}
					completed++
					if _, err := New(m.root).Install(t.Context(), p, nil); !errors.Is(err, syscall.EWOULDBLOCK) {
						t.Fatalf("lock not held: %v", err)
					}
					data, err := root.ReadFile("completed.json")
					requireOK(t, err)
					requireBytes(t, root, path.Join(base, "completed.json"), string(data))
					for i := range p.Packs {
						requireGone(t, root, packName(base, i))
					}
					requireOK(t, root.WriteFile(packName(base, 0), []byte("callback"), 0644))
				})
				requireOK(t, err)
				requireOK(t, installed.CleanupWarning)
				requireGone(t, root, second+".part")
				if completed != 1 {
					t.Fatalf("completed=%d", completed)
				}
				for _, name := range keep {
					requireBytes(t, root, name, "keep")
				}
				previous = packName(base, 0)
				requireBytes(t, root, previous, "callback")
				requireGone(t, root, packName(base, 1))
				rec, err := New(m.root).LoadRecord(game)
				requireOK(t, err)
				if rec.Version != version {
					t.Fatal(rec)
				}
				requireBytes(t, root, path.Join(recordBase(rec), "game", fixtureExecutable(game)), string(game)+" "+version)
			}
		})
	}
}

func TestCleanupFailureRecovery(t *testing.T) {
	for _, mode := range []string{"pause", "checksum", "version", "root"} {
		t.Run(mode, func(t *testing.T) {
			m := New(t.TempDir())
			root := installationRoot(t, m, Endfield)
			p, base := localPlan(t, root, Endfield, "1.0")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			target := path.Join(base, "completed.json.tmp")
			if mode == "root" {
				target = "completed.json.tmp"
			}
			if mode == "version" || mode == "root" {
				requireOK(t, root.Mkdir(target, 0755))
			}
			_, err := m.Install(ctx, p, func(e Progress) {
				if e.Stage == StageCompleted {
					t.Fatal("early completion")
				}
				if e.Stage == StageVerifying && e.DoneBytes == 0 {
					switch mode {
					case "pause":
						cancel()
					case "checksum":
						requireOK(t, root.WriteFile(path.Join(base, "game/Endfield.exe"), []byte("damaged"), 0644))
					}
				}
			})
			if err == nil || mode == "pause" && !errors.Is(err, context.Canceled) || mode == "checksum" && !errors.Is(err, ErrChecksum) {
				t.Fatalf("unexpected error: %v", err)
			}
			requireGone(t, root, "completed.json")
			if mode == "root" {
				_, err := root.Stat(path.Join(base, "completed.json"))
				requireOK(t, err)
			} else {
				requireGone(t, root, path.Join(base, "completed.json"))
			}
			for i, pack := range p.Packs {
				requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
			}
			if mode == "version" || mode == "root" {
				requireOK(t, root.Remove(target))
			}
			for range 2 {
				_, err = New(m.root).Install(t.Context(), p, nil)
				requireOK(t, err)
				loaded, err := New(m.root).LoadRecord(p.Game)
				requireOK(t, err)
				if loaded.Receipt == nil || len(loaded.Receipt.Volumes) != len(p.Packs) {
					t.Fatal("missing receipt on retry")
				}
				for i, pack := range p.Packs {
					if mode == "root" {
						info, err := root.Lstat(packName(base, i))
						requireOK(t, err)
						if loaded.Receipt.Volumes[i] != identifyVolume(info, pack.MD5) {
							t.Fatal("retry lost original volume identity")
						}
						requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
					} else {
						requireGone(t, root, packName(base, i))
					}
				}
			}
		})
	}
}

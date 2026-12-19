package download

import (
	"encoding/json"
	"errors"
	"os"
	"path"
	"strings"
	"syscall"
	"testing"
)

func TestStorageChanges(t *testing.T) {
	for _, kind := range []string{"root", "channel", "cache", "directory-link", "file", "file-link", "record", "marker", "version", "game", "hard-link"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base := retainedInstall(t, m, Arknights, true)
			name := packName(base, 1)
			c, s := cacheCandidate(t, m, Arknights)
			if len(s.volumes) != 2 {
				t.Fatal(s.volumes)
			}
			switch kind {
			case "root":
				old := m.root + ".old"
				requireOK(t, os.Rename(m.root, old))
				t.Cleanup(func() {
					requireOK(t, os.Rename(m.root, m.root+".new"))
					requireOK(t, os.Rename(old, m.root))
					requireOK(t, os.Remove(m.root+".new"))
				})
				requireOK(t, os.Mkdir(m.root, 0700))
				requireOK(t, os.Rename(path.Join(old, string(Arknights)), root.Name()))
				t.Cleanup(func() { requireOK(t, os.Rename(root.Name(), path.Join(old, string(Arknights)))) })
			case "channel":
				requireOK(t, os.Rename(root.Name(), root.Name()+".previous"))
				requireOK(t, os.Symlink(root.Name()+".previous", root.Name()))
			case "cache", "directory-link":
				dir := path.Dir(name)
				requireOK(t, root.Rename(dir, dir+".previous"))
				if kind == "cache" {
					requireOK(t, root.Mkdir(dir, 0700))
					for i := range 2 {
						p := packName(base, i)
						requireOK(t, root.Rename(path.Join(dir+".previous", path.Base(p)), p))
					}
				} else {
					requireOK(t, root.Symlink("cache.previous", dir))
				}
			case "record", "marker", "version", "file", "game":
				target := map[string]string{"record": "completed.json", "marker": ".gryph-download.json", "version": path.Join(base, "completed.json"), "file": name, "game": path.Join(base, "game/Arknights.exe")}[kind]
				data, err := root.ReadFile(target)
				requireOK(t, err)
				requireOK(t, root.WriteFile("incoming", data, 0600))
				requireOK(t, root.Rename("incoming", target))
			case "file-link":
				requireOK(t, root.Rename(name, name+".old"))
				requireOK(t, root.Symlink(path.Base(name)+".old", name))
			case "hard-link":
				requireOK(t, root.Link(name, name+".alias"))
			}
			res, err := s.clean(t.Context(), c)
			if !errors.Is(err, ErrStorageChanged) || res.Removed != 0 || res.FreedBytes != 0 {
				t.Fatalf("%+v %v", res, err)
			}
			for i := range 2 {
				_, err := root.Stat(packName(base, i))
				requireOK(t, err)
			}
		})
	}
}

func TestStorageLegacyExclusions(t *testing.T) {
	for _, kind := range []string{"extra", "gap", "replaced", "unrelated", "hard-link", "file-link", "record-link", "partial", "missing-game", "embedded-tail", "missing-record", "corrupt"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base := retainedInstall(t, m, Arknights, true)
			first, second := packName(base, 0), packName(base, 1)
			switch kind {
			case "extra":
				requireOK(t, root.WriteFile(packName(base, 2), []byte("not part of ZIP"), 0600))
			case "gap":
				requireOK(t, root.Rename(second, packName(base, 2)))
			case "replaced":
				data, err := root.ReadFile(first)
				requireOK(t, err)
				requireOK(t, root.WriteFile("incoming", data, 0600))
				requireOK(t, root.Rename("incoming", first))
			case "hard-link":
				requireOK(t, root.Link(first, "alias"))
			case "record-link":
				requireOK(t, root.Rename("completed.json", "old"))
				requireOK(t, root.Symlink("old", "completed.json"))
			case "file-link":
				requireOK(t, root.Rename(first, "old"))
				requireOK(t, root.Symlink("../../../old", first))
			case "partial":
				requireOK(t, root.Rename(second, second+".part"))
			case "missing-game":
				requireOK(t, root.Remove(path.Join(base, "game/Arknights.exe")))
			case "missing-record":
				requireOK(t, root.Remove(path.Join(base, "completed.json")))
			case "unrelated":
				file := path.Join(base, "game/Arknights.exe")
				data, err := root.ReadFile(file)
				requireOK(t, err)
				data[0] ^= 1
				requireOK(t, root.WriteFile(file, data, 0600))
			case "embedded-tail", "corrupt":
				info, err := root.Stat(second)
				requireOK(t, err)
				data, err := root.ReadFile(second)
				requireOK(t, err)
				if kind == "embedded-tail" {
					data = append(data, 'x')
				} else {
					data[0] ^= 1
				}
				requireOK(t, root.WriteFile(second, data, 0600))
				requireOK(t, root.Chtimes(second, info.ModTime(), info.ModTime()))
			}
			r := maintain(t, m, Arknights)
			if r.Removed != 0 || r.Err == nil {
				t.Fatalf("deleted unproven group: %+v", r)
			}
			_, err := root.Lstat(first)
			requireOK(t, err)
			requireGone(t, root, path.Join(base, legacyReceiptFile))
		})
	}
}

func retainedPatch(t *testing.T, m *Manager, blankPackageLine bool) (*os.Root, string, string) {
	t.Helper()
	root := installationRoot(t, m, Endfield)
	initial, _ := localPlan(t, root, Endfield, "1.0")
	old, err := m.Install(t.Context(), initial, nil)
	requireOK(t, err)
	pp := &patchPlan{oldVersion: old.Version, oldManifest: old.ManifestMD5}
	p, base := splitPlan(t, root, Endfield, "2.0", pp, blankPackageLine)
	cache := patchCacheBase(base, pp)
	for _, dir := range []string{"game", "patch-staging"} {
		requireOK(t, makeDirs(root, path.Join(base, dir)))
	}
	lock, err := root.Open(".lock")
	requireOK(t, err)
	defer lock.Close()
	requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	receipt := &volumeReceipt{Differential: pp.identity, Volumes: make([]verifiedVolume, len(p.Packs))}
	for i, pack := range p.Packs {
		defer protectPack(t, root, packName(cache, i))()
		requireOK(t, m.fetchVolume(t.Context(), root, pack, packName(cache, i), &receipt.Volumes[i], nil))
	}
	r, err := applyPatch(t.Context(), root, p, base, old, receipt, func(string, string, int64, int64) {})
	requireOK(t, err)
	if !errors.Is(r.CleanupWarning, syscall.EPERM) {
		t.Fatal(r.CleanupWarning)
	}
	legacyRecords(t, root, r)
	return root, base, cache
}

func TestStorageLegacyPatchInvalidLines(t *testing.T) {
	const valid = `{"path":"Endfield.exe"}`
	for _, input := range []string{
		"\n \t\r\n",
		valid + "\n\n{",
		valid + "\n\n" + `{"path":"ENDFIELD.exe"}`,
		valid + "\n\n" + `{"path":"../outside"}`,
	} {
		if _, err := parseManifestLines([]byte(input), true); err == nil {
			t.Errorf("accepted invalid package_files %q", input)
		}
	}
}

func TestStorageLegacyPatch(t *testing.T) {
	for _, kind := range []string{"complete", "blank-package-line", "wrong-group", "missing-target", "ambiguous", "partial", "wrong-game"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base, cache := retainedPatch(t, m, kind == "blank-package-line")
			switch kind {
			case "blank-package-line":
				data, err := root.ReadFile(path.Join(base, "game/package_files"))
				requireOK(t, err)
				if _, err := decodeManifest(data); err == nil {
					t.Fatal("target manifest parser accepted a blank line")
				}
			case "wrong-group":
				other := path.Join(base, "differential-"+strings.Repeat("a", 32))
				requireOK(t, root.Rename(cache, other))
				cache = other
			case "missing-target":
				requireOK(t, root.Remove(path.Join(base, "target-game_files")))
			case "ambiguous":
				requireOK(t, makeDirs(root, path.Join(base, "cache")))
				requireOK(t, root.WriteFile(packName(base, 0), []byte("other"), 0600))
			case "partial":
				requireOK(t, root.Remove(packName(cache, 1)))
			case "wrong-game":
				requireOK(t, root.WriteFile(path.Join(base, "game/Endfield.exe"), []byte("endfield 9.0"), 0600))
			}
			r := maintain(t, m, Endfield)
			if kind == "complete" || kind == "blank-package-line" {
				if r.Err != nil || r.Removed != 2 {
					t.Fatal(r)
				}
				requireGone(t, root, packName(cache, 0))
				_, err := m.LoadRecord(Endfield)
				requireOK(t, err)
			} else {
				if r.Err == nil || r.Removed != 0 {
					t.Fatal(r)
				}
				_, err := root.Lstat(packName(cache, 0))
				requireOK(t, err)
			}
		})
	}
}

func TestStorageFailedPatchThenFull(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Arknights)
	initial, _ := localPlan(t, root, Arknights, "1.0")
	old, err := m.Install(t.Context(), initial, nil)
	requireOK(t, err)
	pp := &patchPlan{oldVersion: old.Version, oldManifest: old.ManifestMD5}
	patch, base := splitPlan(t, root, Arknights, "2.0", pp, false)
	cache := patchCacheBase(base, pp)
	// Fail a real local patch before publication. Use a full ZIP of the
	// same target and the same external verification manifest for recovery.
	for _, dir := range []string{"game", "patch-staging"} {
		requireOK(t, makeDirs(root, path.Join(base, dir)))
	}
	requireOK(t, root.Mkdir(path.Join(base, "target-game_files.tmp"), 0700))
	lock, err := root.Open(".lock")
	requireOK(t, err)
	defer lock.Close()
	requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	receipt := &volumeReceipt{Differential: pp.identity, Volumes: make([]verifiedVolume, len(patch.Packs))}
	for i, pack := range patch.Packs {
		requireOK(t, m.fetchVolume(t.Context(), root, pack, packName(cache, i), &receipt.Volumes[i], nil))
	}
	if _, err := applyPatch(t.Context(), root, patch, base, old, receipt, func(string, string, int64, int64) {}); err == nil || !strings.Contains(err.Error(), "target-game_files.tmp") {
		t.Fatalf("unexpected patch result: %v", err)
	}
	requireOK(t, lock.Close())
	full, other := localPlan(t, root, Arknights, "2.0")
	full.ManifestMD5, full.ManifestBytes = patch.ManifestMD5, patch.ManifestBytes
	requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(base, "cache")))
	unlock1 := protectPack(t, root, packName(base, 0))
	unlock2 := protectPack(t, root, packName(base, 1))
	r, err := m.Install(t.Context(), full, nil)
	requireOK(t, err)
	unlock1()
	unlock2()
	legacyRecords(t, root, r)
	result := maintain(t, m, Arknights)
	if result.Err != nil || result.Removed != 2 {
		t.Fatal(result)
	}
	for i := range 2 {
		requireGone(t, root, packName(base, i))
		_, err := root.Stat(packName(cache, i))
		requireOK(t, err)
	}
}

func TestStorageReceiptProtection(t *testing.T) {
	for _, kind := range []string{"missing-game", "changed-record", "identical-replacement", "changed-content", "old-version"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			root, base := retainedInstall(t, m, Endfield, false)
			name := packName(base, 0)
			switch kind {
			case "missing-game":
				requireOK(t, root.Remove(path.Join(base, "game/Endfield.exe")))
				requireOK(t, root.Remove(path.Join(base, "game/config.ini")))
				requireOK(t, root.WriteFile(path.Join(base, "game/.DS_Store"), []byte("finder"), 0600))
			case "changed-record":
				r, err := m.LoadRecord(Endfield)
				requireOK(t, err)
				r.Receipt.Volumes[0].Size++
				data, err := json.Marshal(r)
				requireOK(t, err)
				requireOK(t, atomicWrite(root, path.Join(base, "completed.json"), data))
			case "identical-replacement", "changed-content":
				data, err := root.ReadFile(name)
				requireOK(t, err)
				if kind == "identical-replacement" {
					requireOK(t, root.WriteFile("incoming", data, 0600))
					requireOK(t, root.Rename("incoming", name))
				} else {
					data[0] ^= 1
					requireOK(t, root.WriteFile(name, data, 0600))
				}
			case "old-version":
				next, _ := localPlan(t, root, Endfield, "2.0")
				_, err := m.Install(t.Context(), next, nil)
				requireOK(t, err)
				// A version record and volume list without activation
				// proof are still recovery material.
				requireOK(t, root.Remove(path.Join(base, ownershipFile)))
			}
			result := maintain(t, m, Endfield)
			if kind == "identical-replacement" || kind == "changed-content" {
				if result.Removed != 1 || result.Err != nil {
					t.Fatal(result)
				}
				requireGone(t, root, packName(base, 1))
			} else if kind == "old-version" {
				if result.Removed != 0 || result.Err != nil {
					t.Fatal(result)
				}
				_, err := root.Stat(packName(base, 1))
				requireOK(t, err)
			} else if result.Removed != 0 || result.Err == nil {
				t.Fatal(result)
			}
			_, err := root.Stat(name)
			requireOK(t, err)
		})
	}
}

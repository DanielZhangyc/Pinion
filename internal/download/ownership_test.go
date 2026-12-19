package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"syscall"
	"testing"
)

const proofName = ".pinion-installation.json"

func requireProof(t *testing.T, root *os.Root, base string, names ...string) {
	t.Helper()
	data, err := root.ReadFile(path.Join(base, proofName))
	requireOK(t, err)
	record, err := root.ReadFile(path.Join(base, "completed.json"))
	requireOK(t, err)
	var r Record
	requireOK(t, json.Unmarshal(record, &r))
	files, err := loadOwnership(root, r)
	requireOK(t, err)
	for _, name := range names {
		if !bytes.Contains(data, []byte(`"`+name+`"`)) {
			t.Fatalf("missing %q after cleanup", name)
		}
		stamp := files[name]
		info, err := verifiedFile(t.Context(), root, path.Join(base, "game", name), stamp.Size, stamp.MD5)
		requireOK(t, err)
		if !singleRegular(info) || stamp != identifyVolume(info, stamp.MD5) {
			t.Fatalf("unverified %s", name)
		}
	}
	if bytes.Contains(data, []byte("extra.save")) {
		t.Fatal("claimed user file")
	}
}

func TestOwnershipNew(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Arknights)
	p, base := localPlan(t, root, Arknights, "1.0")
	_, err := m.Install(t.Context(), p, func(e Progress) {
		if e.Stage == StageCompleted {
			requireProof(t, root, base, "Arknights.exe", "config.ini")
		}
	})
	requireOK(t, err)
	for i := range p.Packs {
		requireGone(t, root, packName(base, i))
	}
	reread := installationRoot(t, New(m.root), Arknights)
	requireProof(t, reread, base, "Arknights.exe", "config.ini")
}

func TestOwnershipBlocked(t *testing.T) {
	t.Run("current", func(t *testing.T) { testOwnershipBlocked(t, false) })
	t.Run("after-update", func(t *testing.T) { testOwnershipBlocked(t, true) })
}

func testOwnershipBlocked(t *testing.T, update bool) {
	m := storageManager(t)
	root := installationRoot(t, m, Endfield)
	p, base := localPlan(t, root, Endfield, "1.0")
	name := path.Join(base, proofName)
	requireOK(t, root.WriteFile(name, []byte("mine"), 0600))
	foreign, err := root.Lstat(name)
	requireOK(t, err)
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	_, err = New(m.root).LoadRecord(Endfield)
	requireOK(t, err)
	requireBytes(t, root, name, "mine")
	if r.CleanupWarning == nil {
		t.Error("evidence failure not reported")
	}
	for i, pack := range p.Packs {
		requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
	}
	if update {
		next, _ := localPlan(t, root, Endfield, "2.0")
		installed, err := New(m.root).Install(t.Context(), next, nil)
		requireOK(t, err)
		if installed.ManifestMD5 != next.ManifestMD5 {
			t.Fatal("failed to update with a blocked previous proof")
		}
		if result := maintain(t, New(m.root), Endfield); result.Removed != 0 || result.Err != nil {
			t.Fatal(result)
		}
		requireBytes(t, root, name, "mine")
		for i, pack := range p.Packs {
			requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
		}
	}
	requireOK(t, root.Rename(name, "saved-proof"))
	result := maintain(t, New(m.root), Endfield)
	if result.Err != nil || result.Removed != 2 {
		t.Fatal(result)
	}
	requireProof(t, root, base, "Endfield.exe", "config.ini")
	requireBytes(t, root, "saved-proof", "mine")
	after, err := root.Lstat("saved-proof")
	requireOK(t, err)
	if !os.SameFile(foreign, after) {
		t.Fatal("replaced the foreign proof file")
	}
}

func TestOwnershipLegacy(t *testing.T) {
	for _, kind := range []string{"full", "patch", "blocked"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			var root *os.Root
			var base, cache string
			names := []string{"Endfield.exe", "config.ini"}
			if kind == "patch" {
				root, base, cache = retainedPatch(t, m, false)
				names = []string{"Endfield.exe", "game_files", "package_files"}
			} else {
				root, base = retainedInstall(t, m, Endfield, true)
				cache = base
			}
			// Remove all proof from the actual installation, including its patch base.
			requireOK(t, root.Remove(path.Join(base, proofName)))
			if kind == "patch" {
				requireOK(t, root.Remove(path.Join("versions/1.0", proofName)))
				name := "versions/1.0/completed.json"
				raw, err := root.ReadFile(name)
				requireOK(t, err)
				var previous Record
				requireOK(t, json.Unmarshal(raw, &previous))
				previous.Receipt = nil
				raw, err = json.Marshal(previous)
				requireOK(t, err)
				requireOK(t, atomicWrite(root, name, raw))
			}
			r, err := New(m.root).LoadRecord(Endfield)
			requireOK(t, err)
			if r.Receipt != nil {
				t.Fatal("legacy record carries new receipt")
			}
			proof := path.Join(base, proofName)
			requireGone(t, root, proof)
			requireGone(t, root, path.Join(base, legacyReceiptFile))
			requireOK(t, root.WriteFile(path.Join(base, "game/extra.save"), []byte("keep"), 0600))
			if kind == "blocked" {
				requireOK(t, root.Mkdir(proof, 0700))
				result := maintain(t, m, Endfield)
				if result.Err == nil || result.Removed != 0 {
					t.Fatalf("lost only archive: %+v", result)
				}
				for i := range 2 {
					_, err := root.Stat(packName(cache, i))
					requireOK(t, err)
				}
				requireOK(t, root.Remove(proof))
			}
			result := maintain(t, New(m.root), Endfield)
			if result.Err != nil || result.Removed != 2 {
				t.Fatal(result)
			}
			for i := range 2 {
				requireGone(t, root, packName(cache, i))
			}
			requireProof(t, installationRoot(t, New(m.root), Endfield), base, names...)
		})
	}
}

func TestOwnershipActivation(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Arknights)
	a, base := localPlan(t, root, Arknights, "1.0")
	_, err := m.Install(t.Context(), a, nil)
	requireOK(t, err)
	sameVersion := func(source string) (Plan, string) {
		p, other := localPlan(t, root, Arknights, source)
		p.Version = a.Version
		qualified, err := prepareVersion(root, p)
		requireOK(t, err)
		requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(qualified, "cache")))
		return p, qualified
	}
	b, pending := sameVersion("1.1")
	b.Files = b.Files[:1:1] // config.ini is ZIP-only on both attempts.
	requireOK(t, root.Mkdir("completed.json.tmp", 0700))
	if _, err = m.Install(t.Context(), b, nil); err == nil {
		t.Fatal("root commit succeeded")
	}
	requireOK(t, root.Remove("completed.json.tmp"))
	c, current := sameVersion("1.2")
	_, err = New(m.root).Install(t.Context(), c, nil)
	requireOK(t, err)
	requireGone(t, root, path.Join(pending, proofName))
	version, err := versionCompleted(root, pending, b)
	requireOK(t, err)
	if version == nil {
		t.Fatal("pending record missing")
	}
	if _, err = loadOwnership(root, *version); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unactivated version: %v", err)
	}
	_, err = root.Stat(path.Join(pending, "completed.json"))
	requireOK(t, err)
	requireProof(t, root, base, "Arknights.exe")
	requireProof(t, root, current, "Arknights.exe")
	for i, pack := range b.Packs {
		requireOK(t, verifyFile(t.Context(), root, packName(pending, i), pack.Size, pack.MD5))
	}
	_, err = New(m.root).Install(t.Context(), b, nil)
	requireOK(t, err)
	requireProof(t, root, pending, "Arknights.exe")
	for i := range b.Packs {
		_, err = root.Stat(packName(pending, i))
		requireOK(t, err)
	}
}

func TestOwnershipPatch(t *testing.T) {
	for _, mode := range []string{"new", "root-retry", "root-replaced", "root-replaced-blocked", "root-sidecar", "full-retry", "full-replaced"} {
		t.Run(mode, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Endfield)
			first, _ := localPlan(t, root, Endfield, "1.0")
			old, err := m.Install(t.Context(), first, nil)
			requireOK(t, err)
			pp := &patchPlan{oldVersion: old.Version, oldManifest: old.ManifestMD5}
			p, base := splitPlan(t, root, Endfield, "2.0", pp, true)
			cache := patchCacheBase(base, pp)
			lock, err := root.Open(".lock")
			requireOK(t, err)
			defer lock.Close()
			requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			for _, dir := range []string{"game", "patch-staging"} {
				requireOK(t, makeDirs(root, path.Join(base, dir)))
			}
			receipt := &volumeReceipt{Differential: pp.identity, Volumes: make([]verifiedVolume, len(p.Packs))}
			for i, pack := range p.Packs {
				requireOK(t, m.fetchVolume(t.Context(), root, pack, packName(cache, i), &receipt.Volumes[i], nil))
			}
			full := mode == "full-retry" || mode == "full-replaced"
			blocked := mode == "root-replaced-blocked"
			replaced := mode == "root-replaced" || mode == "full-replaced" || blocked
			exe := path.Join(base, "game/Endfield.exe")
			replace := func(name string) {
				t.Helper()
				data, err := root.ReadFile(name)
				requireOK(t, err)
				requireOK(t, root.WriteFile("incoming", data, 0600))
				requireOK(t, root.Rename("incoming", name))
			}
			if !full && mode != "new" {
				requireOK(t, root.Mkdir("completed.json.tmp", 0700))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r, err := applyPatch(ctx, root, p, base, old, receipt, func(stage, _ string, done, total int64) {
				if full && stage == StageVerifying && done == total {
					if replaced {
						replace(exe)
					} else {
						cancel()
					}
				}
			})
			requireOK(t, lock.Close())
			retry := p
			if full {
				if replaced && !errors.Is(err, ErrStorageChanged) || !replaced && !errors.Is(err, context.Canceled) {
					t.Fatalf("unexpected patch result: %v", err)
				}
				requireGone(t, root, path.Join(base, "completed.json"))
				// Same external manifest, now using the full ZIP instead of the patch.
				var other string
				retry, other = localPlan(t, root, Endfield, p.Version)
				retry.Files, retry.ManifestMD5, retry.ManifestBytes = p.Files, p.ManifestMD5, p.ManifestBytes
				requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(base, "cache")))
			} else if mode != "new" {
				if err == nil {
					t.Fatal("root commit succeeded")
				}
				requireGone(t, root, path.Join(base, proofName))
				requireOK(t, root.Remove("completed.json.tmp"))
				pending, err := versionCompleted(root, base, p)
				requireOK(t, err)
				if pending == nil {
					t.Fatal("missing pending record")
				}
				if replaced {
					replace(exe)
					if blocked {
						requireOK(t, root.WriteFile(path.Join(base, proofName), []byte("unrelated"), 0600))
					}
				} else if mode == "root-sidecar" {
					replace(path.Join(base, "game/package_files"))
				}
			}
			if mode != "new" {
				before, statErr := root.Lstat(exe)
				requireOK(t, statErr)
				r, err = New(m.root).Install(t.Context(), retry, nil)
				after, statErr := root.Lstat(exe)
				requireOK(t, statErr)
				if !os.SameFile(before, after) {
					t.Fatal("retry replaced matching executable")
				}
				requireBytes(t, root, exe, "endfield 2.0")
				active, loadErr := New(m.root).LoadRecord(Endfield)
				requireOK(t, loadErr)
				for i, pack := range p.Packs {
					requireOK(t, verifyFile(t.Context(), root, packName(cache, i), pack.Size, pack.MD5))
				}
				if replaced {
					if !errors.Is(err, ErrStorageChanged) || active.ManifestMD5 != old.ManifestMD5 {
						t.Errorf("activated conflicting program: active=%s err=%v", active.Version, err)
					}
					if blocked {
						requireBytes(t, root, path.Join(base, proofName), "unrelated")
					} else {
						requireGone(t, root, path.Join(base, proofName))
					}
					if full {
						requireGone(t, root, path.Join(base, "completed.json"))
						for i, pack := range retry.Packs {
							requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
						}
					}
					return
				}
				requireOK(t, err)
				if active.ManifestMD5 != p.ManifestMD5 {
					t.Fatal("retry did not activate target")
				}
				if mode == "root-sidecar" {
					if r.CleanupWarning == nil {
						t.Fatal("missing evidence warning")
					}
					requireGone(t, root, path.Join(base, proofName))
					return
				}
				if full {
					requireOK(t, r.CleanupWarning)
					requireProof(t, root, base, "Endfield.exe", "config.ini")
					for i := range retry.Packs {
						requireGone(t, root, packName(base, i))
					}
					return
				}
			}
			requireOK(t, err)
			requireOK(t, r.CleanupWarning)
			for i := range p.Packs {
				if mode == "new" {
					requireGone(t, root, packName(cache, i))
				} else {
					_, err := root.Stat(packName(cache, i))
					requireOK(t, err)
				}
			}
			opened := installationRoot(t, New(m.root), Endfield)
			requireProof(t, opened, base, "Endfield.exe", "game_files", "package_files")
			requireBytes(t, opened, path.Join(base, "target-game_files"), string(pp.manifest))
			requireBytes(t, opened, path.Join(base, "game/game_files"), "")
		})
	}
}

func TestOwnershipOldReceipt(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, ArknightsBilibili, false)
	r, err := m.LoadRecord(ArknightsBilibili)
	requireOK(t, err)
	r.Receipt.Ownership = ""
	data, err := json.Marshal(r)
	requireOK(t, err)
	requireOK(t, atomicWrite(root, path.Join(base, "completed.json"), data))
	requireOK(t, atomicWrite(root, "completed.json", data))
	requireOK(t, root.Remove(path.Join(base, proofName)))
	if _, err = loadOwnership(root, r); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("receipt alone accepted: %v", err)
	}
	result := maintain(t, m, r.Game)
	if result.Removed != 2 || result.Err != nil {
		t.Fatal(result)
	}
	requireProof(t, installationRoot(t, New(m.root), r.Game), base, "Arknights.exe", "config.ini")
}

func TestOwnershipLegacyReplacement(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, Endfield, true)
	requireOK(t, root.Remove(path.Join(base, proofName)))
	name := path.Join(base, "game/config.ini")
	requireOK(t, root.WriteFile("incoming", []byte("settings"), 0600))
	requireOK(t, root.Rename("incoming", name))
	result := maintain(t, m, Endfield)
	if result.Err != nil || result.Removed != 2 {
		t.Fatal(result)
	}
	r, err := m.LoadRecord(Endfield)
	requireOK(t, err)
	files, err := loadOwnership(root, r)
	requireOK(t, err)
	if _, ok := files["config.ini"]; ok {
		t.Fatal("adopted a replacement created after installation")
	}
	requireBytes(t, root, name, "settings")
}

func TestOwnershipNoAdoption(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Arknights)
	p, base := localPlan(t, root, Arknights, "1.0")
	// An archive-only artifact is still part of the verified package.
	p.Files = p.Files[:1:1]
	game := path.Join(base, "game")
	requireOK(t, makeDirs(root, game))
	requireOK(t, root.WriteFile(path.Join(game, "extra.save"), []byte("mine"), 0600))
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	requireOK(t, r.CleanupWarning)
	requireProof(t, root, base, "Arknights.exe", "config.ini")
	config := path.Join(game, "config.ini")
	requireOK(t, root.WriteFile(config, []byte("personal"), 0600))
	exe := path.Join(game, "Arknights.exe")
	requireOK(t, root.Rename(exe, exe+".orig"))
	requireOK(t, root.WriteFile(exe, []byte("arknights 1.0"), 0600))
	files, err := loadOwnership(installationRoot(t, New(m.root), r.Game), r)
	requireOK(t, err)
	if len(files) != 2 || files["config.ini"].MD5 != sumMD5([]byte("settings")) {
		t.Fatal("adopted personal files")
	}
	stamp := files["Arknights.exe"]
	info, err := verifiedFile(t.Context(), root, exe, stamp.Size, stamp.MD5)
	requireOK(t, err)
	if identifyVolume(info, stamp.MD5) == stamp {
		t.Fatal("accepted identical replacement")
	}
	// A changed proof cannot supply a path, even if it names a real file.
	proof := path.Join(base, proofName)
	data, err := root.ReadFile(proof)
	requireOK(t, err)
	requireOK(t, root.WriteFile(proof, bytes.Replace(data, []byte("config.ini"), []byte("extra.save"), 1), 0600))
	if _, err = loadOwnership(root, r); !errors.Is(err, ErrStorageChanged) {
		t.Fatal(err)
	}
	requireOK(t, root.Remove(proof))
	legacyRecords(t, root, r)
	r, err = m.LoadRecord(r.Game)
	requireOK(t, err)
	if _, err = loadOwnership(root, r); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("claimed old installation without proof", err)
	}
}

package download

import (
	"context"
	"errors"
	"os"
	"path"
	"syscall"
	"testing"
)

func TestCacheHistory(t *testing.T) {
	m := storageManager(t)
	root, first := retainedInstall(t, m, Arknights, false)
	b, pending := stageUninstallPlan(t, root, "1.0", "1.1")
	requireOK(t, root.Mkdir("completed.json.tmp", 0700))
	if _, err := m.Install(t.Context(), b, nil); err == nil {
		t.Fatal("expected root commit failure")
	}
	requireOK(t, root.Remove("completed.json.tmp"))
	c, active := stageUninstallPlan(t, root, "1.0", "1.2")
	release := protectPack(t, root, packName(active, 0))
	r, err := m.Install(t.Context(), c, nil)
	release()
	requireOK(t, err)
	if !errors.Is(r.CleanupWarning, syscall.EPERM) {
		t.Fatal(r.CleanupWarning)
	}
	result := maintain(t, New(m.root), Arknights)
	requireOK(t, result.Err)
	if result.Removed != 3 {
		t.Fatal(result)
	}
	requireGone(t, root, packName(active, 0))
	for i, pack := range b.Packs {
		requireGone(t, root, packName(first, i))
		requireOK(t, verifyFile(t.Context(), root, packName(pending, i), pack.Size, pack.MD5))
	}
	requireProof(t, root, first, "Arknights.exe")
	requireProof(t, root, active, "Arknights.exe")
	requireOK(t, New(m.root).Uninstall(t.Context(), r))
	for _, base := range []string{first, active} {
		requireGone(t, root, path.Join(base, "completed.json"))
	}
	requireBytes(t, root, path.Join(pending, "game/Arknights.exe"), "arknights 1.1")
	for i := range b.Packs {
		_, err := root.Lstat(packName(pending, i))
		if errors.Is(err, os.ErrNotExist) {
			t.Fatal("pending volume deleted")
		}
		requireOK(t, err)
	}
	_, err = New(m.root).Install(t.Context(), b, nil)
	requireOK(t, err)
}

func TestCacheHistoryLostProof(t *testing.T) {
	m := storageManager(t)
	root, first := retainedInstall(t, m, Arknights, false)
	old, err := m.LoadRecord(Arknights)
	requireOK(t, err)
	next, active := localPlan(t, root, Arknights, "2.0")
	release := protectPack(t, root, packName(active, 0))
	_, err = m.Install(t.Context(), next, nil)
	release()
	requireOK(t, err)
	// Switching with intact ownership leaves no fallback activation digest.
	// A volume receipt alone must not authorize collection after proof loss.
	requireOK(t, root.Remove(path.Join(first, ownershipFile)))
	result := maintain(t, New(m.root), Arknights)
	requireOK(t, result.Err)
	if result.Removed != 1 {
		t.Fatal(result)
	}
	requireGone(t, root, packName(active, 0))
	for i := range 2 {
		pack := old.Receipt.Volumes[i]
		requireOK(t, verifyFile(t.Context(), root, packName(first, i), pack.Size, pack.MD5))
	}
}

func TestCacheBlockedCurrent(t *testing.T) {
	for _, phase := range []string{"remove", "read"} {
		t.Run(phase, func(t *testing.T) { testCacheBlockedCurrent(t, phase) })
	}
}

func testCacheBlockedCurrent(t *testing.T, phase string) {
	m := storageManager(t)
	root, first := retainedInstall(t, m, Arknights, false)
	stale, err := m.LoadRecord(Arknights)
	requireOK(t, err)
	p, active := stageUninstallPlan(t, root, "1.0", "1.1")
	release := protectPack(t, root, packName(active, 0))
	current, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	if res, err := m.MaintainCache(t.Context(), stale); res.Removed != 0 || res.FreedBytes != 0 || !errors.Is(err, ErrStorageChanged) {
		t.Fatalf("stale activation removed %+v: %v", res, err)
	}
	want := syscall.EPERM
	if phase == "read" {
		release()
		// Failure to read the channel's active version record is different
		// from an unreadable individual volume. It must stop both groups.
		name := path.Join(active, "completed.json")
		requireOK(t, root.Chmod(name, 0))
		if res, err := m.MaintainCache(t.Context(), current); res.Removed != 0 || res.FreedBytes != 0 || !errors.Is(err, syscall.EACCES) || !errors.Is(err, ErrStorageChanged) {
			t.Fatalf("unverified active pointer removed %+v: %v", res, err)
		}
		requireOK(t, root.Chmod(name, 0600))
		requireOK(t, root.Chmod(packName(active, 0), 0))
		want = syscall.EACCES
	}
	res, err := m.MaintainCache(t.Context(), current)
	if res.Removed != 2 || res.FreedBytes <= 0 || !errors.Is(err, want) {
		t.Fatalf("independent history removed %+v: %v", res, err)
	}
	for i := range 2 {
		requireGone(t, root, packName(first, i))
	}
	release()
	if phase == "read" {
		requireOK(t, root.Chmod(packName(active, 0), 0600))
	}
	if r := maintain(t, New(m.root), Arknights); r.Err != nil || r.Removed != 1 {
		t.Fatal(r)
	}
}

func TestCacheMissingVersionRollback(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, Arknights, true)
	requireOK(t, root.Remove(path.Join(base, ownershipFile)))
	requireOK(t, root.Remove(path.Join(base, "completed.json")))
	config := path.Join(base, "game/config.ini")
	requireOK(t, root.WriteFile(config, []byte("personal"), 0600))
	b, _ := stageUninstallPlan(t, root, "1.0", "1.1")
	_, err := m.Install(t.Context(), b, nil)
	requireOK(t, err)
	// Returning to A may use a fresh directory, never the unproven
	// original as an interrupted extraction target.
	src := installationRoot(t, storageManager(t), Arknights)
	a, _ := localPlan(t, src, Arknights, "1.0")
	dest, err := prepareVersion(root, a)
	requireOK(t, err)
	for i, pack := range a.Packs {
		requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
	}
	if dest != base {
		a, _ = stageUninstallPlan(t, root, "1.0", "1.0")
	}
	_, err = New(m.root).Install(t.Context(), a, nil)
	requireOK(t, err)
	requireBytes(t, root, config, "personal")
	for i, pack := range a.Packs {
		requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
	}
}

func TestCacheInterruptedSwitch(t *testing.T) {
	for _, kind := range []string{"patch", "full", "replaced", "no-activation", "missing-version", "missing-version-retry", "directory", "uninstall", "modified-config"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			var root *os.Root
			var base, cache string
			if kind == "full" || kind == "modified-config" {
				root, base = retainedInstall(t, m, Endfield, true)
				cache = base
			} else {
				root, base, cache = retainedPatch(t, m, false)
				requireOK(t, root.Remove("versions/1.0/"+ownershipFile))
			}
			requireOK(t, root.Remove(path.Join(base, ownershipFile)))
			a, err := m.LoadRecord(Endfield)
			requireOK(t, err)
			a.InstalledNS = 0
			legacyRecords(t, root, a)
			original, err := root.ReadFile(path.Join(base, "completed.json"))
			requireOK(t, err)
			// Stop after the real archive inspection and before proof publication.
			channel, candidate := cacheCandidate(t, m, Endfield)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if res, err := candidate.clean(ctx, channel); res.Removed != 0 || !errors.Is(err, context.Canceled) {
				t.Fatal(res, err)
			}
			requireOK(t, syscall.Flock(int(channel.lock.Fd()), syscall.LOCK_UN))
			requireGone(t, root, path.Join(base, ownershipFile))
			requireGone(t, root, path.Join(base, legacyReceiptFile))
			missingVersion := kind == "missing-version" || kind == "missing-version-retry"
			if missingVersion {
				requireOK(t, root.Remove(path.Join(base, "completed.json")))
			}
			b, other := localPlan(t, root, Endfield, "2.1")
			b.Version = a.Version
			qualified, err := prepareVersion(root, b)
			requireOK(t, err)
			requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(qualified, "cache")))
			if kind == "missing-version-retry" {
				requireOK(t, root.Mkdir("completed.json.tmp", 0700))
				if _, err := m.Install(t.Context(), b, nil); err == nil {
					t.Fatal("expected failed root switch")
				}
				requireOK(t, root.Remove("completed.json.tmp"))
				stillActive, err := New(m.root).LoadRecord(Endfield)
				requireOK(t, err)
				if stillActive.ManifestMD5 != a.ManifestMD5 {
					t.Fatal("failed switch replaced the active installation")
				}
				requireGone(t, root, path.Join(base, "completed.json"))
				_, err = root.Lstat(path.Join(qualified, "completed.json"))
				requireOK(t, err)
			}
			active, err := New(m.root).Install(t.Context(), b, nil)
			requireOK(t, err)
			if active.ManifestMD5 != b.ManifestMD5 {
				t.Fatal("update did not activate the new manifest")
			}
			first, second := packName(cache, 0), packName(cache, 1)
			data, err := root.ReadFile(first)
			requireOK(t, err)
			tail, err := root.ReadFile(second)
			requireOK(t, err)
			switch kind {
			case "modified-config":
				config := path.Join(base, "game/config.ini")
				requireBytes(t, root, config, "settings")
				requireOK(t, root.WriteFile(config, []byte("personal"), 0600))
				requireOK(t, New(m.root).Uninstall(t.Context(), active))
				requireGone(t, root, "completed.json")
				requireGone(t, root, path.Join(qualified, "game/Endfield.exe"))
				requireBytes(t, root, config, "personal")
				requireBytes(t, root, first, string(data))
				requireBytes(t, root, second, string(tail))
				requireBytes(t, root, path.Join(base, "game/Endfield.exe"), "endfield 1.0")
				requireGone(t, root, path.Join(base, ownershipFile))
				return
			case "replaced":
				requireOK(t, root.WriteFile("incoming", data, 0600))
				requireOK(t, root.Rename("incoming", first))
			case "no-activation":
				requireOK(t, atomicWrite(root, path.Join(base, "completed.json"), original))
			case "directory":
				game := path.Join(base, "game")
				requireOK(t, root.Rename(game, game+".old"))
				requireOK(t, root.Mkdir(game, 0700))
				entries, err := readStorageDir(root, game+".old")
				requireOK(t, err)
				for _, entry := range entries {
					requireOK(t, root.Rename(path.Join(game+".old", entry.Name()), path.Join(game, entry.Name())))
				}
			case "uninstall":
				requireOK(t, New(m.root).Uninstall(t.Context(), active))
				requireGone(t, root, first)
				requireGone(t, root, second)
				requireGone(t, root, path.Join(base, "game/Endfield.exe"))
				return
			}
			result := maintain(t, New(m.root), Endfield)
			if kind == "no-activation" || kind == "replaced" || missingVersion || kind == "directory" {
				// The successful root retry left B's own volumes for
				// maintenance. They must be the only ones removed.
				want := 0
				if kind == "missing-version-retry" {
					want = len(b.Packs)
					for i := range b.Packs {
						requireGone(t, root, packName(qualified, i))
					}
				}
				if result.Removed != want {
					t.Errorf("removed %d, want %d: %v", result.Removed, want, result.Err)
				}
				if missingVersion {
					requireOK(t, result.Err)
					requireGone(t, root, path.Join(base, "completed.json"))
					requireOK(t, New(m.root).Uninstall(t.Context(), active))
					requireGone(t, root, path.Join(qualified, "game/Endfield.exe"))
				}
				requireBytes(t, root, first, string(data))
				requireBytes(t, root, second, string(tail))
				requireGone(t, root, path.Join(base, ownershipFile))
				return
			}
			if result.Removed != 2 || result.Err != nil {
				t.Fatal(result)
			}
			requireGone(t, root, first)
			requireGone(t, root, second)
			requireProof(t, root, base, "Endfield.exe")
			requireOK(t, New(m.root).Uninstall(t.Context(), active))
			requireGone(t, root, path.Join(base, "game/Endfield.exe"))
		})
	}
}

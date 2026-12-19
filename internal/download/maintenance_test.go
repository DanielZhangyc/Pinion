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
	if n, err := m.MaintainCache(t.Context(), stale); n != 0 || !errors.Is(err, ErrStorageChanged) {
		t.Fatalf("stale activation removed %d: %v", n, err)
	}
	want := syscall.EPERM
	if phase == "read" {
		release()
		// Failure to read the channel's active version record is different
		// from an unreadable individual volume. It must stop both groups.
		name := path.Join(active, "completed.json")
		requireOK(t, root.Chmod(name, 0))
		if n, err := m.MaintainCache(t.Context(), current); n != 0 || !errors.Is(err, syscall.EACCES) || !errors.Is(err, ErrStorageChanged) {
			t.Fatalf("unverified active pointer removed %d: %v", n, err)
		}
		requireOK(t, root.Chmod(name, 0600))
		requireOK(t, root.Chmod(packName(active, 0), 0))
		want = syscall.EACCES
	}
	n, err := m.MaintainCache(t.Context(), current)
	if n != 2 || !errors.Is(err, want) {
		t.Fatalf("independent history removed %d: %v", n, err)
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

func TestCacheInterruptedSwitch(t *testing.T) {
	for _, kind := range []string{"patch", "full", "replaced", "no-activation", "missing-version", "directory", "uninstall"} {
		t.Run(kind, func(t *testing.T) {
			m := storageManager(t)
			var root *os.Root
			var base, cache string
			if kind == "full" {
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
			if n, err := candidate.clean(ctx, channel); n != 0 || !errors.Is(err, context.Canceled) {
				t.Fatal(n, err)
			}
			requireOK(t, syscall.Flock(int(channel.lock.Fd()), syscall.LOCK_UN))
			requireGone(t, root, path.Join(base, ownershipFile))
			requireGone(t, root, path.Join(base, legacyReceiptFile))
			if kind == "missing-version" {
				requireOK(t, root.Remove(path.Join(base, "completed.json")))
			}
			b, other := localPlan(t, root, Endfield, "2.1")
			b.Version = a.Version
			qualified, err := prepareVersion(root, b)
			requireOK(t, err)
			requireOK(t, root.Rename(path.Join(other, "cache"), path.Join(qualified, "cache")))
			active, err := New(m.root).Install(t.Context(), b, nil)
			requireOK(t, err)
			first, second := packName(cache, 0), packName(cache, 1)
			data, err := root.ReadFile(first)
			requireOK(t, err)
			tail, err := root.ReadFile(second)
			requireOK(t, err)
			switch kind {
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
			if kind == "no-activation" || kind == "replaced" || kind == "missing-version" || kind == "directory" {
				if result.Removed != 0 {
					t.Fatal(result)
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

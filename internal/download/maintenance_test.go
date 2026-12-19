package download

import (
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
	n, err := m.MaintainCache(t.Context(), current)
	if n != 2 || !errors.Is(err, syscall.EPERM) {
		t.Fatalf("independent history removed %d: %v", n, err)
	}
	for i := range 2 {
		requireGone(t, root, packName(first, i))
	}
	release()
	if r := maintain(t, New(m.root), Arknights); r.Err != nil || r.Removed != 1 {
		t.Fatal(r)
	}
}

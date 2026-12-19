package download

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
)

func storageManager(t *testing.T) *Manager {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	requireOK(t, err)
	return New(dir)
}

func protectPack(t *testing.T, root *os.Root, name string) func() {
	t.Helper()
	file := path.Join(root.Name(), name)
	requireOK(t, syscall.Chflags(file, 2))
	unlock := sync.OnceFunc(func() { requireOK(t, syscall.Chflags(file, 0)) })
	t.Cleanup(unlock)
	return unlock
}

// Preserve the real installation's two records and timestamps, serializing
// only the fields that existed before volume_receipt was introduced.
func legacyRecords(t *testing.T, root *os.Root, r Record) {
	t.Helper()
	r.Receipt = nil
	data, err := json.MarshalIndent(r, "", "  ")
	requireOK(t, err)
	requireOK(t, atomicWrite(root, path.Join(recordBase(r), "completed.json"), data))
	requireOK(t, atomicWrite(root, "completed.json", data))
}

func retainedInstall(t *testing.T, m *Manager, game GameID, legacy bool) (*os.Root, string) {
	t.Helper()
	root := installationRoot(t, m, game)
	p, base := localPlan(t, root, game, "1.0")
	unlock1 := protectPack(t, root, packName(base, 0))
	unlock2 := protectPack(t, root, packName(base, 1))
	r, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	if !errors.Is(r.CleanupWarning, syscall.EPERM) {
		t.Fatal(r.CleanupWarning)
	}
	unlock1()
	unlock2()
	if legacy {
		legacyRecords(t, root, r)
	}
	return root, base
}

type maintenanceOutcome struct {
	CacheCleanupResult
	Err error
}

func maintain(t *testing.T, m *Manager, game GameID) maintenanceOutcome {
	t.Helper()
	r, err := m.LoadRecord(game)
	if err != nil {
		return maintenanceOutcome{Err: err}
	}
	res, err := m.MaintainCache(t.Context(), r)
	return maintenanceOutcome{res, err}
}

// Capture the same evidence as maintenance before a filesystem change.
func cacheCandidate(t *testing.T, m *Manager, game GameID) (*storageChannel, *storageCandidate) {
	t.Helper()
	c, err := openStorageChannel(m.root, game)
	requireOK(t, err)
	t.Cleanup(func() { requireOK(t, c.close()) })
	r, err := loadRecord(c.root, game)
	requireOK(t, err)
	s, err := versionStorage(t.Context(), c, r)
	requireOK(t, err)
	if s == nil {
		t.Fatal("no verified volumes")
	}
	return c, s
}

func TestStorageSelection(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, Arknights, true)
	other, b := retainedInstall(t, m, ArknightsBilibili, false)
	end, e := retainedInstall(t, m, Endfield, true)
	for _, name := range []string{packName(base, 0) + ".part", path.Join(base, "cache/notes")} {
		requireOK(t, root.WriteFile(name, []byte("keep"), 0600))
	}
	requireOK(t, root.Symlink("package.zip.001", path.Join(base, "cache/alias")))
	record, err := m.LoadRecord(Arknights)
	requireOK(t, err)
	requireGone(t, root, path.Join(base, legacyReceiptFile))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.MaintainCache(ctx, record); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	requireGone(t, root, path.Join(base, legacyReceiptFile))
	record.Game = GameID("../")
	if _, err := m.MaintainCache(t.Context(), record); !errors.Is(err, ErrStorageChanged) {
		t.Fatal("invalid channel", err)
	}
	for _, g := range []GameID{Arknights, ArknightsBilibili} {
		r := maintain(t, m, g)
		if r.Err != nil || r.Removed != 2 {
			t.Fatalf("%s %+v", g, r)
		}
		_, err := m.LoadRecord(g)
		requireOK(t, err)
	}
	for i := range 2 {
		requireGone(t, root, packName(base, i))
		requireGone(t, other, packName(b, i))
		_, err := end.Stat(packName(e, i))
		requireOK(t, err)
	}
	requireBytes(t, root, packName(base, 0)+".part", "keep")
	requireBytes(t, root, path.Join(base, "cache/notes"), "keep")
	if _, err := root.Lstat(path.Join(base, "cache/alias")); err != nil {
		t.Fatal(err)
	}
	if result := maintain(t, m, Arknights); result.Err != nil || result.Removed != 0 {
		t.Fatal(result)
	}
	for i := range 2 {
		_, err := end.Stat(packName(e, i))
		requireOK(t, err)
	}
}

func TestStorageLegacyResume(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, Arknights, true)
	name := packName(base, 1)
	unlock := protectPack(t, root, name)
	r := maintain(t, m, Arknights)
	if r.Removed != 1 || !errors.Is(r.Err, syscall.EPERM) {
		t.Fatalf("%+v", r)
	}
	requireGone(t, root, packName(base, 0))
	unlock()
	_, err := root.Lstat(name)
	requireOK(t, err)
	r = maintain(t, New(m.root), Arknights)
	if r.Err != nil || r.Removed != 1 {
		t.Fatal(r)
	}
	requireGone(t, root, name)
	_, err = m.LoadRecord(Arknights)
	requireOK(t, err)
}

func TestStorageRootCommitRetry(t *testing.T) {
	m := storageManager(t)
	root := installationRoot(t, m, Endfield)
	p, base := localPlan(t, root, Endfield, "2.0")
	requireOK(t, root.Mkdir("completed.json.tmp", 0755))
	if _, err := m.Install(t.Context(), p, nil); err == nil {
		t.Fatal("unexpected commit")
	}
	_, err := root.Stat(path.Join(base, "completed.json"))
	requireOK(t, err)
	if r := maintain(t, m, Endfield); !errors.Is(r.Err, os.ErrNotExist) || r.Removed != 0 {
		t.Fatal(r)
	}
	for i, pack := range p.Packs {
		requireOK(t, verifyFile(t.Context(), root, packName(base, i), pack.Size, pack.MD5))
	}
	requireOK(t, root.Remove("completed.json.tmp"))
	_, err = m.Install(t.Context(), p, nil)
	requireOK(t, err)
	r := maintain(t, m, Endfield)
	if r.Err != nil || r.Removed != 2 {
		t.Fatal(r)
	}
}

// Cancel at the first cancellation check after the first volume disappears.
type cancelAfterRemoval struct {
	context.Context
	cancel context.CancelFunc
	root   *os.Root
	name   string
}

func (c cancelAfterRemoval) Err() error {
	if _, err := c.root.Lstat(c.name); errors.Is(err, os.ErrNotExist) {
		c.cancel()
	}
	return c.Context.Err()
}

func TestStorageCancelAfterRemoval(t *testing.T) {
	for _, tc := range []struct {
		name      string
		remaining int
		wantErr   error
	}{
		{"empty tail", 0, nil},
		{"another target", 1, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := storageManager(t)
			root := installationRoot(t, m, Arknights)
			plan, base := localPlan(t, root, Arknights, "1.0")
			first, second := packName(base, 0), packName(base, 1)
			unlocks := []func(){protectPack(t, root, first)}
			if tc.remaining != 0 {
				unlocks = append(unlocks, protectPack(t, root, second))
			}
			record, err := m.Install(t.Context(), plan, nil)
			requireOK(t, err)
			if !errors.Is(record.CleanupWarning, syscall.EPERM) {
				t.Fatal(record.CleanupWarning)
			}
			for _, unlock := range unlocks {
				unlock()
			}
			if tc.remaining == 0 {
				requireGone(t, root, second)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res, err := m.MaintainCache(cancelAfterRemoval{ctx, cancel, root, first}, record)
			if res.Removed != 1 || res.FreedBytes != plan.Packs[0].Size || !errors.Is(err, tc.wantErr) {
				t.Fatalf("cleanup: %+v %v", res, err)
			}
			requireGone(t, root, first)
			if tc.remaining != 0 {
				_, err := root.Lstat(second)
				requireOK(t, err)
			}
		})
	}
}

func TestStorageOccupied(t *testing.T) {
	m := storageManager(t)
	root, _ := retainedInstall(t, m, Arknights, true)
	retainedInstall(t, m, ArknightsBilibili, false)
	lock, err := root.Open(".lock")
	requireOK(t, err)
	defer lock.Close()
	requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	if r := maintain(t, m, Arknights); !errors.Is(r.Err, ErrStorageBusy) || r.Removed != 0 {
		t.Fatal(r)
	}
	if r := maintain(t, m, ArknightsBilibili); r.Err != nil || r.Removed != 2 {
		t.Fatal(r)
	}
	requireOK(t, lock.Close())
	if r := maintain(t, m, Arknights); r.Err != nil || r.Removed != 2 {
		t.Fatal(r)
	}
}

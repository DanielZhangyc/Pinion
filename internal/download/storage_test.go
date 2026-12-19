package download

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"pinion/internal/paths"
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

func scanTestStorage(t *testing.T, m *Manager) *StorageSnapshot {
	t.Helper()
	s, err := ScanStorage(t.Context(), m.root, paths.Layout{})
	requireOK(t, err)
	return s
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
	before := scanTestStorage(t, m)
	requireGone(t, root, path.Join(base, legacyReceiptFile))
	for _, g := range []GameID{Arknights, ArknightsBilibili, Endfield} {
		u := before.Channels[g]
		if u.Err != nil || u.Volumes != 2 || u.GameBytes == 0 || u.CompletedBytes == 0 || u.OtherBytes == 0 {
			t.Fatalf("%s %+v", g, u)
		}
		t.Logf("%s %+v", g, u)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := before.CleanChannel(ctx, Arknights); !errors.Is(r.Err, context.Canceled) {
		t.Fatal(r)
	}
	if _, err := ScanStorage(ctx, m.root, paths.Layout{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	requireGone(t, root, path.Join(base, legacyReceiptFile))
	if r := before.CleanChannel(t.Context(), GameID("../")); !errors.Is(r.Err, ErrStorageChanged) {
		t.Fatal(r)
	}
	// Mutating presentation fields must not change what the backend removes.
	before.Channels[Arknights] = ChannelStorage{}
	for _, g := range []GameID{Arknights, ArknightsBilibili} {
		r := before.CleanChannel(t.Context(), g)
		if r.Err != nil || r.Removed != 2 || r.Remaining != 0 {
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
	after := scanTestStorage(t, m)
	t.Logf("total %d -> %d", before.TotalBytes, after.TotalBytes)
	if after.Partial || after.TotalBytes >= before.TotalBytes || after.Channels[Arknights].Volumes != 0 || after.Channels[Endfield].Volumes != 2 {
		t.Fatalf("%+v", after)
	}
}

func TestStorageLegacyResume(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, Arknights, true)
	name := packName(base, 1)
	unlock := protectPack(t, root, name)
	s := scanTestStorage(t, m)
	r := s.CleanChannel(t.Context(), Arknights)
	if r.Removed != 1 || r.Remaining != 1 || !errors.Is(r.Err, syscall.EPERM) {
		t.Fatalf("%+v %+v", r, s.Channels)
	}
	requireGone(t, root, packName(base, 0))
	unlock()
	again := scanTestStorage(t, New(m.root))
	if again.Channels[Arknights].Volumes != 1 {
		t.Fatal(again.Channels)
	}
	r = again.CleanChannel(t.Context(), Arknights)
	if r.Err != nil || r.Removed != 1 || r.Remaining != 0 {
		t.Fatal(r)
	}
	requireGone(t, root, name)
	_, err := m.LoadRecord(Arknights)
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
	pending := scanTestStorage(t, m)
	if pending.Channels[Endfield].Volumes != 0 {
		t.Fatal(pending.Channels)
	}
	requireOK(t, root.Remove("completed.json.tmp"))
	_, err = m.Install(t.Context(), p, nil)
	requireOK(t, err)
	ready := scanTestStorage(t, m)
	r := ready.CleanChannel(t.Context(), Endfield)
	if r.Err != nil || r.Removed != 2 {
		t.Fatal(r, ready.Channels)
	}
}

func TestStorageBusyBeforeInstallLock(t *testing.T) {
	m := storageManager(t)
	retainedInstall(t, m, Arknights, true)
	retainedInstall(t, m, ArknightsBilibili, false)
	layout := paths.Layout{Data: m.root}
	requireOK(t, os.WriteFile(path.Join(m.root, "settings.json"), []byte("{}"), 0600))

	// Plan resolution is active, but Install has not taken its exclusive lock.
	s, err := ScanStorage(t.Context(), m.root, layout, Arknights, Endfield)
	requireOK(t, err)
	for _, game := range []GameID{Arknights, Endfield} {
		u := s.Channels[game]
		if !s.Partial || !errors.Is(u.Err, ErrStorageBusy) || u.Volumes != 0 || s.candidates[game] != nil {
			t.Fatalf("active %s scanned: %+v", game, u)
		}
	}
	other := s.Channels[ArknightsBilibili]
	if other.Err != nil || other.Volumes != 2 || s.AppBytes == 0 || s.TotalBytes != s.AppBytes+other.GameBytes+other.CompletedBytes+other.OtherBytes {
		t.Fatalf("unaffected storage: %+v", s)
	}
	next, err := ScanStorage(t.Context(), m.root, layout, ArknightsBilibili)
	requireOK(t, err)
	if next.Channels[Arknights].Volumes != 2 || !errors.Is(next.Channels[ArknightsBilibili].Err, ErrStorageBusy) {
		t.Fatal(next.Channels)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if snapshot, err := ScanStorage(ctx, m.root, layout, Arknights, ArknightsBilibili, Endfield); snapshot != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(snapshot, err)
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
			s := scanTestStorage(t, m)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := s.CleanChannel(cancelAfterRemoval{ctx, cancel, root, first}, Arknights)
			if result.Removed != 1 || result.Remaining != tc.remaining || !errors.Is(result.Err, tc.wantErr) {
				t.Fatalf("cleanup: %+v", result)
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
	s := scanTestStorage(t, m)
	lock, err := root.Open(".lock")
	requireOK(t, err)
	defer lock.Close()
	requireOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	busy := scanTestStorage(t, m)
	if !busy.Partial || !errors.Is(busy.Channels[Arknights].Err, ErrStorageBusy) || busy.Channels[ArknightsBilibili].Volumes != 2 {
		t.Fatal(busy)
	}
	if r := s.CleanChannel(t.Context(), Arknights); !errors.Is(r.Err, ErrStorageBusy) || r.Remaining != 2 {
		t.Fatal(r)
	}
	if r := s.CleanChannel(t.Context(), ArknightsBilibili); r.Err != nil || r.Removed != 2 {
		t.Fatal(r)
	}
}

func TestStorageAllocation(t *testing.T) {
	m := storageManager(t)
	data := m.root
	layout := paths.Layout{Data: data, Cache: path.Join(data, "Cache"), Logs: path.Join(data, "Logs")}
	runtime := path.Join(data, "Runtime")
	requireOK(t, os.MkdirAll(runtime, 0700))
	requireOK(t, os.MkdirAll(layout.Cache, 0700))
	file := path.Join(runtime, "sparse")
	requireOK(t, os.WriteFile(file, []byte("data"), 0600))
	requireOK(t, os.Truncate(file, 1<<30))
	info, err := os.Stat(file)
	requireOK(t, err)
	allocated := info.Sys().(*syscall.Stat_t).Blocks * 512
	if allocated >= info.Size() {
		t.Fatal("file not sparse")
	}
	requireOK(t, os.Link(file, path.Join(layout.Cache, "alias")))
	requireOK(t, os.Symlink(runtime, path.Join(layout.Cache, "mapping")))
	requireOK(t, os.WriteFile(path.Join(data, "unrelated"), []byte("ignore"), 0600))
	requireOK(t, os.WriteFile(path.Join(data, "settings.json"), []byte("{}"), 0600))
	for _, dir := range []string{"", data} {
		s, err := ScanStorage(t.Context(), dir, layout)
		requireOK(t, err)
		settings, err := os.Stat(path.Join(data, "settings.json"))
		requireOK(t, err)
		if s.Partial || s.RuntimeBytes != allocated || s.AppBytes != settings.Sys().(*syscall.Stat_t).Blocks*512 || s.TotalBytes != allocated+s.AppBytes {
			t.Fatalf("%+v", s)
		}
		t.Logf("logical=%d allocated=%d total=%d", info.Size(), s.RuntimeBytes, s.TotalBytes)
	}
	requireOK(t, os.Symlink(runtime, path.Join(data, string(Endfield))))
	s, err := ScanStorage(t.Context(), data, layout)
	requireOK(t, err)
	if !s.Partial || s.Channels[Endfield].Err == nil || s.RuntimeBytes != allocated {
		t.Fatal(s)
	}
}

func TestStorageCloneEstimate(t *testing.T) {
	m := storageManager(t)
	root, base := retainedInstall(t, m, Endfield, true)
	file := path.Join(root.Name(), packName(base, 0))
	clone := path.Join(m.root, "clone")
	requireOK(t, exec.Command("cp", "-c", file, clone).Run())
	u := scanTestStorage(t, m).Channels[Endfield]
	if u.Volumes != 2 || u.Err != nil || u.EstimateKnown && u.EstimatedBytes >= u.CompletedBytes {
		t.Fatalf("%+v", u)
	}
	t.Logf("cloned volume: %+v", u)
}

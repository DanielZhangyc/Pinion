package download

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"syscall"
	"testing"
)

// Plan contains private ZIP metadata. Exercise the real installer in its own
// test package and let the controller test reopen the resulting disk state.
// An exclusive new directory prevents adopting any existing installation.
func TestStorageUIInstall(t *testing.T) {
	base := os.Getenv("PINION_TEST_STORAGE_OUTPUT")
	if base == "" {
		base = t.TempDir()
	}
	scenarios := []string{"light-small", "dark-small", "light-large", "dark-large", "locks", "checking", "leave", "collapse", "switch", "next"}
	if os.Getenv("PINION_TEST_REINSTALL") == "1" {
		scenarios = []string{"recovery"}
	}
	for _, scenario := range scenarios {
		dir := filepath.Join(base, scenario)
		requireOK(t, os.Mkdir(dir, 0700))
		m := New(filepath.Join(dir, "Downloads"))
		for _, game := range []GameID{Arknights, ArknightsBilibili, Endfield} {
			root := installationRoot(t, m, game)
			if game == Arknights {
				initial, _ := localPlan(t, root, game, "1.0")
				_, err := m.Install(t.Context(), initial, nil)
				requireOK(t, err)
			}
			p, version := localPlan(t, root, game, "2.0")
			retained := 1
			if scenario == "collapse" && game == Arknights {
				retained = 0
			}
			release := protectPack(t, root, packName(version, retained))
			record, err := m.Install(t.Context(), p, nil)
			requireOK(t, err)
			release()
			if !errors.Is(record.CleanupWarning, syscall.EPERM) {
				t.Fatal(record.CleanupWarning)
			}
			requireGone(t, root, packName(version, 1-retained))
			// CleanupWarning is intentionally transient. Pass its actual error to the
			// controller separately, without changing either completion record.
			requireOK(t, os.WriteFile(filepath.Join(dir, string(game)+".warning"), []byte(record.CleanupWarning.Error()), 0600))
			if scenario == "recovery" && game == Endfield {
				reinstallAfterConfirmation(t, m, root, record)
			}
		}
	}
}

// Only the live fixture that created this channel may reinstall it. The
// controller signals completion over stdin, never supplying a target path.
func reinstallAfterConfirmation(t *testing.T, m *Manager, root *os.Root, record Record) {
	t.Helper()
	_, err := fmt.Fprintln(os.Stdout, "installed")
	requireOK(t, err)
	var signal string
	_, err = fmt.Fscan(os.Stdin, &signal)
	requireOK(t, err)
	if signal != "reinstall" {
		t.Fatal("unexpected controller signal")
	}
	created, err := root.Stat(".")
	requireOK(t, err)
	current, err := os.Lstat(root.Name())
	requireOK(t, err)
	if !os.SameFile(created, current) {
		t.Fatal("fixture directory changed")
	}
	if _, err := m.LoadRecord(record.Game); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uninstall not complete: %v", err)
	}
	source := installationRoot(t, storageManager(t), record.Game)
	p, src := localPlan(t, source, record.Game, record.Version)
	if p.ManifestMD5 != record.ManifestMD5 {
		t.Fatal("reinstall target changed")
	}
	next, err := prepareVersion(root, p)
	requireOK(t, err)
	requireOK(t, makeDirs(root, path.Join(next, "cache")))
	for i := range p.Packs {
		data, err := source.ReadFile(packName(src, i))
		requireOK(t, err)
		f, err := root.OpenFile(packName(next, i), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		requireOK(t, err)
		_, err = f.Write(data)
		requireOK(t, errors.Join(err, f.Close()))
	}
	installed, err := m.Install(t.Context(), p, nil)
	requireOK(t, err)
	requireOK(t, installed.CleanupWarning)
}

package download

import (
	"errors"
	"os"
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
	for _, scenario := range []string{"light-small", "dark-small", "light-large", "dark-large", "locks", "checking", "leave", "collapse", "switch", "next"} {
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
		}
	}
}

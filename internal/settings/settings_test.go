package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMissingSettingsDoesNotCreateFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "settings.json")
	got, err := New(path).Load()
	if err != nil || got != (Settings{}) {
		t.Fatalf("Load() = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("Load created configuration directory: %v", err)
	}
}

func TestSaveAndLoad(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "config", "settings.json")
	store := New(path)
	if err := store.Save(Settings{DownloadDirectory: filepath.Join(root, ".")}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || got.DownloadDirectory != root {
		t.Fatalf("Load() = %+v, %v; want %q", got, err, root)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("directory validation left files: %v, %v", entries, err)
	}
	if err := store.Save(Settings{DownloadDirectory: root, ArknightsChannel: "arknights-bilibili"}); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || got != (Settings{DownloadDirectory: root, ArknightsChannel: "arknights-bilibili"}) {
		t.Fatalf("channel Load() = %+v, %v", got, err)
	}
	if err := store.Save(Settings{}); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || got != (Settings{}) {
		t.Fatalf("cleared Load() = %+v, %v", got, err)
	}
	entries, err = os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("Save left temporary files: %v, %v", entries, err)
	}
}

func TestValidateDirectory(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "  ", file, filepath.Join(root, "missing")} {
		if _, err := ValidateDirectory(path); err == nil {
			t.Errorf("ValidateDirectory(%q) succeeded", path)
		}
	}
	relative, err := filepath.Rel(mustWorkingDirectory(t), root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ValidateDirectory(relative)
	if err != nil || got != root {
		t.Fatalf("ValidateDirectory(relative) = %q, %v; want %q", got, err, root)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "preserve" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
}

func TestUnwritableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write directories without write permission")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(root, 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := ValidateDirectory(root); err == nil {
		t.Fatal("read-only directory accepted")
	}
}

func TestMalformedSettingsAreReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, data := range []string{"{", "null", " null \n", "[]", `{"download_directory":12}`} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(path).Load(); err == nil {
			t.Errorf("Load accepted malformed settings %q", data)
		}
	}
}

func TestInvalidSavePreservesSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := New(path)
	root := t.TempDir()
	if err := store.Save(Settings{DownloadDirectory: root}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Settings{DownloadDirectory: filepath.Join(root, "missing")}); err == nil {
		t.Fatal("Save accepted missing directory")
	}
	got, err := store.Load()
	if err != nil || got.DownloadDirectory != root {
		t.Fatalf("failed Save changed settings: %+v, %v", got, err)
	}
}

func TestUpdateChannelWithDisconnectedDirectory(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "settings.json"))
	root := filepath.Join(t.TempDir(), "downloads")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Settings{DownloadDirectory: root}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateArknightsChannel("arknights-bilibili"); err != nil {
		t.Fatal(err)
	}
	want := Settings{DownloadDirectory: root, ArknightsChannel: "arknights-bilibili"}
	if got, err := store.Load(); err != nil || got != want {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, want)
	}
}

func TestUpdateChannelPreservesCorruptSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	const malformed = `{"download_directory":`
	if err := os.WriteFile(path, []byte(malformed), 0600); err != nil {
		t.Fatal(err)
	}
	if err := New(path).UpdateArknightsChannel("arknights-bilibili"); err == nil {
		t.Fatal("channel write accepted corrupt settings")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != malformed {
		t.Fatalf("failed channel write changed settings: %q, %v", data, err)
	}
}

func mustWorkingDirectory(t *testing.T) string {
	t.Helper()
	path, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPerGameLaunchModeRoundtripAndDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := New(path)

	// Legacy settings.json with only download_directory defaults both games to normal play.
	legacy := []byte(`{"download_directory": "/tmp/games"}` + "\n")
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load legacy settings: %v", err)
	}
	for _, id := range []string{"arknights", "endfield"} {
		mode, err := loaded.EffectiveLaunchMode(id)
		if err != nil || mode != LaunchModeNormal {
			t.Fatalf("%s default launch mode = %q, %v; want %q", id, mode, err, LaunchModeNormal)
		}
		res, err := loaded.EffectiveScriptingResolution(id)
		if err != nil || res != DefaultScriptingResolution {
			t.Fatalf("%s default scripting resolution = %q, %v; want %q", id, res, err, DefaultScriptingResolution)
		}
	}

	// Independent per-game settings: Arknights in automation, Endfield in normal play.
	downloadDir := t.TempDir()
	updated := Settings{
		DownloadDirectory: downloadDir,
		Automation: AutomationSettings{
			Dir:         "/tmp/fw-test",
			AllowedExes: DefaultAllowedExes,
		},
	}
	if err := updated.SetGame("arknights", GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1280x720"}); err != nil {
		t.Fatal(err)
	}
	if err := updated.SetGame("endfield", GameSettings{LaunchMode: LaunchModeNormal, ScriptingResolution: "1920x1080"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(updated); err != nil {
		t.Fatal(err)
	}

	reloaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", reloaded.SchemaVersion, CurrentSchemaVersion)
	}
	if mode, _ := reloaded.EffectiveLaunchMode("arknights"); mode != LaunchModeAutomation {
		t.Fatalf("arknights mode = %q, want automation", mode)
	}
	if mode, _ := reloaded.EffectiveLaunchMode("endfield"); mode != LaunchModeNormal {
		t.Fatalf("endfield mode = %q, want normal", mode)
	}
	if res, _ := reloaded.EffectiveScriptingResolution("arknights"); res != "1280x720" {
		t.Fatalf("arknights scripting_resolution = %q, want 1280x720", res)
	}
	if res, _ := reloaded.EffectiveScriptingResolution("endfield"); res != "1920x1080" {
		t.Fatalf("endfield scripting_resolution = %q, want 1920x1080", res)
	}
	if reloaded.Automation.Dir != "/tmp/fw-test" {
		t.Fatalf("automation dir = %q, want /tmp/fw-test", reloaded.Automation.Dir)
	}
}

func TestScriptingResolutionValidation(t *testing.T) {
	for _, valid := range []struct {
		raw  string
		w, h int
	}{
		{"1280x720", 1280, 720},
		{"1920x1080", 1920, 1080},
		{"2560x1440", 2560, 1440},
		{" 1920X1080 ", 1920, 1080},
	} {
		w, h, err := ParseScriptingResolution(valid.raw)
		if err != nil || w != valid.w || h != valid.h {
			t.Errorf("ParseScriptingResolution(%q) = %dx%d, %v; want %dx%d", valid.raw, w, h, err, valid.w, valid.h)
		}
	}

	for _, invalid := range []string{
		"",
		"bad",
		"0x720",
		"800x600",
		"720x1280",
		"1600x1000",
		"1360x768",
		"2560x1600",
		"1279x720",
		"1280x719",
	} {
		if w, h, err := ParseScriptingResolution(invalid); err == nil {
			t.Errorf("ParseScriptingResolution(%q) unexpectedly succeeded (%dx%d)", invalid, w, h)
		}
	}
}

func TestInvalidLaunchModeRejectedOnSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := New(path)

	if err := store.Save(Settings{
		Games: GamesSettings{Arknights: GameSettings{LaunchMode: LaunchMode("turbo")}},
	}); err == nil {
		t.Fatal("Save accepted invalid launch_mode")
	}

	if err := store.Save(Settings{
		Games: GamesSettings{Endfield: GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1600x1000"}},
	}); err == nil {
		t.Fatal("Save accepted non-16:9 scripting_resolution")
	}

	if err := os.WriteFile(path, []byte(`{"games":{"arknights":{"launch_mode":"turbo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("Load accepted invalid launch_mode")
	}
}

func TestEnsureAutomationDirEnforcesPermissionsSymlinksAndSunPathLimit(t *testing.T) {
	shortParent, err := os.MkdirTemp("/tmp", "fw_t_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortParent) })

	// 1. Fresh directory created with 0700 and accepted.
	autoDir := filepath.Join(shortParent, "ok")
	got, err := EnsureAutomationDir(autoDir)
	if err != nil || got != autoDir {
		t.Fatalf("EnsureAutomationDir(%q) = %q, %v", autoDir, got, err)
	}
	info, err := os.Lstat(autoDir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("created automation dir mode = %v, %v; want 0700", info.Mode().Perm(), err)
	}

	// 2. Non-0700 directory rejected.
	openDir := filepath.Join(shortParent, "open")
	if err := os.Mkdir(openDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(openDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureAutomationDir(openDir); err == nil {
		t.Fatal("EnsureAutomationDir accepted 0755 directory")
	}

	// 3. Symlink directory rejected.
	symDir := filepath.Join(shortParent, "sym")
	if err := os.Symlink(autoDir, symDir); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureAutomationDir(symDir); err == nil {
		t.Fatal("EnsureAutomationDir accepted symlink directory")
	}

	// 4. Deep path exceeding macOS 104-byte sun_path limit rejected.
	deepDir := "/Users/yuchenzhang/Library/Application Support/Gryph Launcher/Prefixes/Endfield/Automation"
	if err := ValidateAutomationDirPath(deepDir); err == nil {
		t.Fatal("ValidateAutomationDirPath accepted path exceeding sun_path 104-byte limit")
	}
	if err := ValidateAutomationDirPath(DefaultAutomationDir()); err != nil {
		t.Fatalf("DefaultAutomationDir() %q failed validation: %v", DefaultAutomationDir(), err)
	}
}

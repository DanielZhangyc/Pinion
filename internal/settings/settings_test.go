package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestMissingSettingsDoesNotCreateFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "settings.json")
	store := New(path)

	got, err := store.Load()
	if err != nil || got != Default() {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, Default())
	}

	res, err := store.LoadResult()
	if err != nil {
		t.Fatalf("LoadResult() error = %v", err)
	}
	if res.Exists || res.Migrated || res.FromVersion != 0 || res.ToVersion != CurrentSchemaVersion || res.Settings != Default() || res.BackupPath != "" || len(res.UnknownFields) != 0 {
		t.Fatalf("LoadResult() = %+v; want missing default result", res)
	}

	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("Load/LoadResult created configuration directory: %v", err)
	}
}

func TestDefaultMarshalsMinimalV2(t *testing.T) {
	data, err := json.MarshalIndent(Default(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	const want = "{\n  \"schema_version\": 2\n}"
	if string(data) != want {
		t.Fatalf("Default() JSON =\n%s\nwant:\n%s", string(data), want)
	}
}

func TestSaveAndLoad(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "config", "settings.json")
	store := New(path)

	if store.Path() != path {
		t.Fatalf("Path() = %q, want %q", store.Path(), path)
	}

	if err := store.Save(Settings{Downloads: DownloadsSettings{Directory: filepath.Join(root, ".")}}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || got.SchemaVersion != CurrentSchemaVersion || got.Downloads.Directory != root {
		t.Fatalf("Load() = %+v, %v; want v%d dir %q", got, err, CurrentSchemaVersion, root)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("directory validation left files: %v, %v", entries, err)
	}

	want := Default()
	want.Downloads.Directory = root
	want.Games.ArknightsChannel = ArknightsChannelBilibili
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || got != want {
		t.Fatalf("channel Load() = %+v, %v; want %+v", got, err, want)
	}

	if err := store.Save(Settings{}); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || got != Default() {
		t.Fatalf("cleared Load() = %+v, %v; want %+v", got, err, Default())
	}
	entries, err = os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("Save left temporary files: %v, %v", entries, err)
	}
}

func TestEndfieldGraphicsDefaultsAndMigration(t *testing.T) {
	want := ResolvedEndfieldGraphics{Backend: "dxmt", FrameCap: 120, MetalFX: "off", RetinaMode: true}
	for _, tc := range []struct{ data, backup string }{
		{"", ""},
		{`{"download_directory":"/legacy"}`, ".v0.bak"},
		{`{"schema_version":1,"download_directory":"/legacy"}`, ".v1.bak"},
		{`{"schema_version":2}`, ""},
		{`{"schema_version":2,"games":{"endfield_graphics":{}}}`, ""},
	} {
		store := New(filepath.Join(t.TempDir(), "settings.json"))
		if tc.data != "" {
			if err := os.WriteFile(store.path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		prefs, err := store.Load()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := prefs.Games.EndfieldGraphics.Resolve(); err != nil || got != want {
			t.Fatalf("defaults for %q = %+v, %v", tc.data, got, err)
		}
		if tc.backup == "" {
			continue
		}
		changed := want
		changed.FrameCap = 60
		if err := store.UpdateEndfieldGraphics(changed); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(store.path + tc.backup); err != nil || string(data) != tc.data {
			t.Fatalf("backup %s = %q, %v", tc.backup, data, err)
		}
		res, err := store.LoadResult()
		if err != nil || res.FromVersion != 2 || res.Settings.Downloads.Directory != "/legacy" {
			t.Fatalf("migration = %+v, %v", res, err)
		}
		if got, err := res.Settings.Games.EndfieldGraphics.Resolve(); err != nil || got != changed {
			t.Fatalf("migrated graphics = %+v, %v", got, err)
		}
	}
}

func TestEndfieldGraphicsRoundTripAndClone(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "settings.json"))
	for _, fx := range []string{"spatial", "nvext"} {
		want := ResolvedEndfieldGraphics{
			Backend: "vulkan", FrameCap: 0, MetalFX: fx, RetinaMode: false, MetalHUD: true, WineDebug: true,
		}
		prefs := Default()
		prefs.Games.EndfieldGraphics = want.Persisted()
		if err := store.Save(prefs); err != nil {
			t.Fatal(err)
		}
		got, err := store.Load()
		if err != nil || !reflect.DeepEqual(got, prefs) {
			t.Fatalf("round trip = %+v, %v", got, err)
		}
		raw := got.Games.EndfieldGraphics
		clone := raw.Clone()
		if resolved, err := clone.Resolve(); err != nil || resolved != want {
			t.Fatalf("cloned graphics = %+v, %v", resolved, err)
		}
		clone.Backend, *clone.FrameCap, *clone.RetinaMode = "dxmt", 60, true
		if !reflect.DeepEqual(raw, prefs.Games.EndfieldGraphics) {
			t.Fatalf("clone mutated original: %+v", raw)
		}
	}
	var absent *EndfieldGraphics
	if absent.Clone() != nil || *(&EndfieldGraphics{}).Clone() != (EndfieldGraphics{}) {
		t.Fatal("Clone populated omitted settings")
	}
}

func TestInvalidEndfieldGraphicsAreIsolated(t *testing.T) {
	for _, tc := range []struct {
		field string
		bad   ResolvedEndfieldGraphics
	}{
		{"backend", ResolvedEndfieldGraphics{Backend: "opengl", MetalFX: "off"}},
		{"frame_cap", ResolvedEndfieldGraphics{Backend: "dxmt", FrameCap: -1, MetalFX: "off"}},
		{"frame_cap", ResolvedEndfieldGraphics{Backend: "dxmt", FrameCap: 90, MetalFX: "off"}},
		{"metalfx", ResolvedEndfieldGraphics{Backend: "dxmt", MetalFX: "dlss"}},
	} {
		store := New(filepath.Join(t.TempDir(), "settings.json"))
		raw := fmt.Sprintf(`{"schema_version":2,"games":{"endfield_graphics":{"backend":%q,"frame_cap":%d,"metalfx":%q,"retina_mode":false}}}`, tc.bad.Backend, tc.bad.FrameCap, tc.bad.MetalFX)
		if err := os.WriteFile(store.path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		prefs, err := store.Load()
		if err != nil || !reflect.DeepEqual(prefs.Games.EndfieldGraphics, tc.bad.Persisted()) {
			t.Fatalf("Load %s = %+v, %v", raw, prefs, err)
		}
		check := func(err error) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("expected %s error for %s, got %v", tc.field, raw, err)
			}
			if data, err := os.ReadFile(store.path); err != nil || string(data) != raw {
				t.Fatalf("invalid graphics changed file: %q, %v", data, err)
			}
		}
		_, err = prefs.Games.EndfieldGraphics.Resolve()
		check(err)
		check(store.Save(prefs))
		check(store.UpdateEndfieldGraphics(tc.bad))
	}
	for _, bad := range []ResolvedEndfieldGraphics{{Backend: "dxmt"}, {MetalFX: "off"}} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("accepted empty resolved enum: %+v", bad)
		}
	}
}

func TestEndfieldGraphicsRepairPreservesV2Settings(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "settings.json"))
	const raw = `{
		"schema_version":2,"downloads":{"directory":"/old"},"appearance":{"accent_color":"auto"},
		"games":{"arknights_channel":"arknights","arknights":{"launch_mode":"automation"},
			"arknights-bilibili":{"launch_mode":"normal"},"endfield":{"launch_mode":"normal"},
			"endfield_graphics":{"backend":"opengl","wine_debug":true}},
		"automation":{"dir":"/tmp/fw-test"}
	}`
	if err := os.WriteFile(store.path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Downloads.Directory = "/old"
	want.Appearance.AccentColor = "auto"
	want.Games.ArknightsChannel = ArknightsChannelOfficial
	want.Games.Arknights.LaunchMode = LaunchModeAutomation
	want.Games.ArknightsBilibili.LaunchMode = LaunchModeNormal
	want.Games.Endfield.LaunchMode = LaunchModeNormal
	want.Games.EndfieldGraphics = &EndfieldGraphics{Backend: "opengl", WineDebug: true}
	want.Automation.Dir = "/tmp/fw-test"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		got, err := store.Load()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("Load = %+v (%+v), %v; want %+v (%+v)", got, got.Games.EndfieldGraphics, err, want, want.Games.EndfieldGraphics)
		}
	}
	check(nil)
	want.Games.ArknightsChannel = ArknightsChannelBilibili
	check(store.UpdateArknightsChannel(want.Games.ArknightsChannel))
	want.Appearance.AccentColor = "#18d1ff"
	check(store.UpdateAccentColor(want.Appearance.AccentColor))
	want.Games.Endfield = GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1920x1080"}
	check(store.UpdateGame("endfield", want.Games.Endfield))
	root := filepath.Join(t.TempDir(), "games")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	want.Downloads.Directory = root
	check(store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
		prefs.Downloads.Directory = root
		return loadErr
	}))
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	repaired := DefaultEndfieldGraphics()
	repaired.WineDebug = true
	want.Games.EndfieldGraphics = repaired.Persisted()
	check(store.UpdateEndfieldGraphics(repaired))
}

func TestEndfieldGraphicsUpdateRefusesUnreadableSchemas(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "settings.json"))
	for _, raw := range []string{`{`, `{"schema_version":2,"games":{"endfield_graphics":{"frame_cap":"60"}}}`, `{"schema_version":3}`} {
		if err := os.WriteFile(store.path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		err := store.UpdateEndfieldGraphics(DefaultEndfieldGraphics())
		if err == nil || errors.Is(err, ErrUnsupportedVersion) != (raw == `{"schema_version":3}`) {
			t.Fatalf("UpdateEndfieldGraphics for %s = %v", raw, err)
		}
		if data, err := os.ReadFile(store.path); err != nil || string(data) != raw {
			t.Fatalf("failed update changed file: %q, %v", data, err)
		}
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
	cases := []string{
		"",
		"{",
		"null",
		" null \n",
		"[]",
		"[1, 2]",
		"123",
		`"hello"`,
		"true",
		"false",
		`{"download_directory":12}`,
		`{"schema_version":2,"downloads":{"directory":12}}`,
	}
	for _, data := range cases {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(path).Load(); err == nil {
			t.Errorf("Load accepted malformed settings %q", data)
		} else if errors.Is(err, ErrUnsupportedVersion) {
			t.Errorf("Load(%q) unexpectedly wrapped ErrUnsupportedVersion: %v", data, err)
		}
	}
}

func TestInvalidSavePreservesSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := New(path)
	root := t.TempDir()
	if err := store.Save(Settings{Downloads: DownloadsSettings{Directory: root}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Settings{Downloads: DownloadsSettings{Directory: filepath.Join(root, "missing")}}); err == nil {
		t.Fatal("Save accepted missing directory")
	}
	got, err := store.Load()
	if err != nil || got.Downloads.Directory != root {
		t.Fatalf("failed Save changed settings: %+v, %v", got, err)
	}
}

func TestSaveOverwritesMalformedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"downloads":`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	store := New(path)
	want := Default()
	want.Downloads.Directory = root
	if err := store.Save(want); err != nil {
		t.Fatalf("Save over malformed JSON failed: %v", err)
	}
	got, err := store.Load()
	if err != nil || got != want {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, want)
	}
}

func TestOfflineDiskUpdates(t *testing.T) {
	store := New(filepath.Join(t.TempDir(), "settings.json"))
	root := filepath.Join(t.TempDir(), "downloads")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	initial := Default()
	initial.Downloads.Directory = root
	initial.Automation.Dir = "/tmp/fw-offline"
	if err := store.Save(initial); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}

	if err := store.UpdateArknightsChannel(ArknightsChannelBilibili); err != nil {
		t.Fatalf("UpdateArknightsChannel offline failed: %v", err)
	}
	if err := store.UpdateAccentColor("#1F7A5A"); err != nil {
		t.Fatalf("UpdateAccentColor offline failed: %v", err)
	}
	if err := store.UpdateGame("arknights", GameSettings{
		LaunchMode:          LaunchModeAutomation,
		ScriptingResolution: " 1920X1080 ",
	}); err != nil {
		t.Fatalf("UpdateGame offline failed: %v", err)
	}
	if err := store.UpdateGame("endfield", GameSettings{
		LaunchMode:          LaunchModeNormal,
		ScriptingResolution: "2560x1440",
	}); err != nil {
		t.Fatalf("UpdateGame(endfield) offline failed: %v", err)
	}

	want := Settings{
		SchemaVersion: CurrentSchemaVersion,
		Downloads:     DownloadsSettings{Directory: root},
		Appearance:    AppearanceSettings{AccentColor: "#1f7a5a"},
		Games: GamesSettings{
			ArknightsChannel: ArknightsChannelBilibili,
			Arknights: GameSettings{
				LaunchMode:          LaunchModeAutomation,
				ScriptingResolution: "1920x1080",
			},
			Endfield: GameSettings{
				LaunchMode:          LaunchModeNormal,
				ScriptingResolution: "2560x1440",
			},
		},
		Automation: AutomationSettings{Dir: "/tmp/fw-offline"},
	}
	if got, err := store.Load(); err != nil || got != want {
		t.Fatalf("Load() = %+v, %v; want %+v", got, err, want)
	}
}

func TestUpdateChannelPreservesCorruptSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	const malformed = `{"download_directory":`
	if err := os.WriteFile(path, []byte(malformed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := New(path).UpdateArknightsChannel(ArknightsChannelBilibili); err == nil {
		t.Fatal("channel write accepted corrupt settings")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != malformed {
		t.Fatalf("failed channel write changed settings: %q, %v", data, err)
	}
}

func TestValidateArknightsChannel(t *testing.T) {
	for _, ok := range []string{"", ArknightsChannelOfficial, ArknightsChannelBilibili} {
		if err := ValidateArknightsChannel(ok); err != nil {
			t.Errorf("ValidateArknightsChannel(%q) = %v; want nil", ok, err)
		}
	}
	for _, bad := range []string{" ", " arknights ", "official", "bilibili", "endfield", "ARKNIGHTS"} {
		if err := ValidateArknightsChannel(bad); err == nil {
			t.Errorf("ValidateArknightsChannel(%q) succeeded; want error", bad)
		}
	}
	store := New(filepath.Join(t.TempDir(), "settings.json"))
	if err := store.UpdateArknightsChannel("invalid"); err == nil {
		t.Fatal("UpdateArknightsChannel accepted invalid channel")
	}
}

func TestValidateSchemaVersionField(t *testing.T) {
	for _, valid := range []int{0, CurrentSchemaVersion} {
		s := Settings{SchemaVersion: valid}
		if err := s.Validate(); err != nil {
			t.Errorf("Validate(SchemaVersion=%d) = %v; want nil", valid, err)
		}
	}
	for _, invalid := range []int{-1, 1} {
		s := Settings{SchemaVersion: invalid}
		if err := s.Validate(); !errors.Is(err, ErrInvalidSchemaVersion) {
			t.Errorf("Validate(SchemaVersion=%d) = %v; want ErrInvalidSchemaVersion", invalid, err)
		}
	}
	future := Settings{SchemaVersion: CurrentSchemaVersion + 1}
	err := future.Validate()
	var uv *UnsupportedVersionError
	if !errors.As(err, &uv) || !errors.Is(err, ErrUnsupportedVersion) || uv.Found != CurrentSchemaVersion+1 || uv.Supported != CurrentSchemaVersion {
		t.Fatalf("Validate(future) = %v; want UnsupportedVersionError(%d, %d)", err, CurrentSchemaVersion+1, CurrentSchemaVersion)
	}
}

func TestPerGameLaunchModeRoundtripAndDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := New(path)

	// Legacy v0 settings.json with only download_directory defaults all games to normal play.
	legacy := []byte(`{"download_directory": "/tmp/games"}` + "\n")
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load legacy settings: %v", err)
	}
	if loaded.Downloads.Directory != "/tmp/games" {
		t.Fatalf("Downloads.Directory = %q, want /tmp/games", loaded.Downloads.Directory)
	}
	for _, id := range []string{"arknights", "arknights-bilibili", "endfield"} {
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
		Downloads:  DownloadsSettings{Directory: downloadDir},
		Automation: AutomationSettings{Dir: "/tmp/fw-test"},
	}
	if err := updated.SetGame("arknights", GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1280x720"}); err != nil {
		t.Fatal(err)
	}
	if err := updated.SetGame("endfield", GameSettings{LaunchMode: LaunchModeNormal, ScriptingResolution: "1920x1080"}); err != nil {
		t.Fatal(err)
	}
	if updated.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("SetGame did not stamp SchemaVersion: got %d, want %d", updated.SchemaVersion, CurrentSchemaVersion)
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

	for _, payload := range []string{
		`{"games":{"arknights":{"launch_mode":"turbo"}}}`,
		`{"schema_version":1,"games":{"arknights":{"launch_mode":"turbo"}}}`,
		`{"schema_version":2,"games":{"arknights":{"launch_mode":"turbo"}}}`,
	} {
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(); err == nil {
			t.Fatalf("Load accepted invalid launch_mode in %s", payload)
		}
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

func TestAccentColorValidationAndUpdate(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"auto", "auto"},
		{" AUTO ", "auto"},
		{"#0071E3", "#0071e3"},
		{"#18D1FF", "#18d1ff"},
		{"#FFFA00", "#fffa00"},
		{" #1F7A5A ", "#1f7a5a"},
		{"#2c2c2e", "#2c2c2e"},
	} {
		got, err := NormalizeAccentColor(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("NormalizeAccentColor(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}

	for _, bad := range []string{"0071e3", "#fff", "#12345g", "#12345678", "blue"} {
		if got, err := NormalizeAccentColor(bad); err == nil {
			t.Errorf("NormalizeAccentColor(%q) unexpectedly succeeded (%q)", bad, got)
		}
	}

	store := New(filepath.Join(t.TempDir(), "settings.json"))
	root := filepath.Join(t.TempDir(), "downloads")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Settings{
		Downloads:  DownloadsSettings{Directory: root},
		Appearance: AppearanceSettings{AccentColor: "#5856D6"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || got.Appearance.AccentColor != "#5856d6" {
		t.Fatalf("Load() = %+v, %v; want accent_color=#5856d6", got, err)
	}

	// UpdateAccentColor works even when the saved download directory is offline.
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateAccentColor("#1F7A5A"); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || got.Appearance.AccentColor != "#1f7a5a" || got.Downloads.Directory != root {
		t.Fatalf("after UpdateAccentColor: %+v, %v", got, err)
	}
	if err := store.UpdateAccentColor("AUTO"); err != nil {
		t.Fatal(err)
	}
	got, err = store.Load()
	if err != nil || got.Appearance.AccentColor != AccentColorAuto {
		t.Fatalf("after UpdateAccentColor(AUTO): %+v, %v", got, err)
	}
	if err := store.UpdateAccentColor("not-a-color"); err == nil {
		t.Fatal("UpdateAccentColor accepted invalid color")
	}
}

func TestConcurrentStoreStress(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	// Start from a v0 file so even the initial backup + migration runs under concurrency.
	initialV0 := `{"download_directory":"/Volumes/Offline/Games","automation":{"dir":"/tmp/fw-stress","allowed_exes":"Arknights.exe"}}` + "\n"
	if err := os.WriteFile(path, []byte(initialV0), 0o600); err != nil {
		t.Fatal(err)
	}

	store := New(path)
	const iterations = 25
	var wg sync.WaitGroup
	errCh := make(chan error, 8*iterations)

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			ch := ArknightsChannelOfficial
			if i%2 == 1 {
				ch = ArknightsChannelBilibili
			}
			if err := store.UpdateArknightsChannel(ch); err != nil {
				errCh <- err
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			color := AccentColorAuto
			if i%2 == 1 {
				color = "#18d1ff"
			}
			if err := store.UpdateAccentColor(color); err != nil {
				errCh <- err
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			mode := LaunchModeNormal
			res := "1280x720"
			if i%2 == 1 {
				mode = LaunchModeAutomation
				res = "1920x1080"
			}
			if err := store.UpdateGame("arknights", GameSettings{LaunchMode: mode, ScriptingResolution: res}); err != nil {
				errCh <- err
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			if err := store.UpdateGame("endfield", GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "2560x1440"}); err != nil {
				errCh <- err
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			if _, err := store.Load(); err != nil {
				errCh <- err
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent store error: %v", err)
	}

	final, err := store.LoadResult()
	if err != nil {
		t.Fatalf("final LoadResult error: %v", err)
	}
	if !final.Exists || final.FromVersion != CurrentSchemaVersion || final.Migrated {
		t.Fatalf("unexpected final LoadResult: %+v", final)
	}
	if final.Settings.Downloads.Directory != "/Volumes/Offline/Games" {
		t.Fatalf("Downloads.Directory lost: %q", final.Settings.Downloads.Directory)
	}
	if final.Settings.Automation.Dir != "/tmp/fw-stress" {
		t.Fatalf("Automation.Dir lost: %q", final.Settings.Automation.Dir)
	}
	if final.Settings.Games.Endfield != (GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "2560x1440"}) {
		t.Fatalf("Endfield settings lost: %+v", final.Settings.Games.Endfield)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "allowed_exes") {
		t.Fatalf("migrated file still contains allowed_exes:\n%s", raw)
	}
	bakData, err := os.ReadFile(path + ".v0.bak")
	if err != nil || string(bakData) != initialV0 {
		t.Fatalf("v0 backup mismatch: %q, %v", bakData, err)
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

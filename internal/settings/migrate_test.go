package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGoldenFixturesLoadAndMigrate(t *testing.T) {
	cases := []struct {
		name            string
		raw             string
		wantFromVersion int
		wantMigrated    bool
		wantUnknown     []string
		wantSettings    Settings
	}{
		{
			name:            "v0.1.x flat download_directory only",
			raw:             `{"download_directory": "/Volumes/SSD/Games"}` + "\n",
			wantFromVersion: 0,
			wantMigrated:    true,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Volumes/SSD/Games"},
			},
		},
		{
			name:            "PR #2 download_directory and arknights_channel",
			raw:             `{"download_directory": "/Volumes/SSD/Games", "arknights_channel": "arknights-bilibili"}`,
			wantFromVersion: 0,
			wantMigrated:    true,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Volumes/SSD/Games"},
				Games:         GamesSettings{ArknightsChannel: ArknightsChannelBilibili},
			},
		},
		{
			name: "v0.2.x unversioned with games and automation allowed_exes",
			raw: `{
				"download_directory": "/Users/example/Games",
				"arknights_channel": "arknights",
				"games": {
					"arknights": {"launch_mode": "automation", "scripting_resolution": " 1920X1080 "},
					"arknights-bilibili": {"launch_mode": "normal"},
					"endfield": {"launch_mode": "normal", "scripting_resolution": "2560x1440"}
				},
				"automation": {
					"dir": " /tmp/fw-501/ ",
					"allowed_exes": "Arknights.exe,Endfield.exe"
				}
			}`,
			wantFromVersion: 0,
			wantMigrated:    true,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Users/example/Games"},
				Games: GamesSettings{
					ArknightsChannel:  ArknightsChannelOfficial,
					Arknights:         GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1920x1080"},
					ArknightsBilibili: GameSettings{LaunchMode: LaunchModeNormal},
					Endfield:          GameSettings{LaunchMode: LaunchModeNormal, ScriptingResolution: "2560x1440"},
				},
				Automation: AutomationSettings{Dir: "/tmp/fw-501"},
			},
		},
		{
			name: "v0.2.x explicit schema_version 1 with allowed_exes",
			raw: `{
				"schema_version": 1,
				"download_directory": "/Users/example/Games",
				"arknights_channel": "arknights-bilibili",
				"games": {
					"arknights": {"launch_mode": "automation", "scripting_resolution": "1280x720"},
					"endfield": {"launch_mode": "normal", "scripting_resolution": "1920x1080"}
				},
				"automation": {
					"dir": "/tmp/fw-501",
					"allowed_exes": "Arknights.exe,Endfield.exe"
				}
			}`,
			wantFromVersion: 1,
			wantMigrated:    true,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Users/example/Games"},
				Games: GamesSettings{
					ArknightsChannel: ArknightsChannelBilibili,
					Arknights:        GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1280x720"},
					Endfield:         GameSettings{LaunchMode: LaunchModeNormal, ScriptingResolution: "1920x1080"},
				},
				Automation: AutomationSettings{Dir: "/tmp/fw-501"},
			},
		},
		{
			name: "0.3.0-dev unversioned with accent_color",
			raw: `{
				"download_directory": "/Users/example/Games",
				"arknights_channel": "arknights",
				"accent_color": " #18D1FF "
			}`,
			wantFromVersion: 0,
			wantMigrated:    true,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Users/example/Games"},
				Appearance:    AppearanceSettings{AccentColor: "#18d1ff"},
				Games:         GamesSettings{ArknightsChannel: ArknightsChannelOfficial},
			},
		},
		{
			name: "0.3.0-dev v1 with accent_color auto",
			raw: `{
				"schema_version": 1,
				"download_directory": "/Users/example/Games",
				"accent_color": " AUTO ",
				"automation": {"allowed_exes": "Arknights.exe,Endfield.exe"}
			}`,
			wantFromVersion: 1,
			wantMigrated:    true,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Users/example/Games"},
				Appearance:    AppearanceSettings{AccentColor: AccentColorAuto},
			},
		},
		{
			name: "explicit schema_version 0",
			raw: `{
				"schema_version": 0,
				"download_directory": "/Users/example/Games",
				"arknights_channel": " arknights-bilibili ",
				"accent_color": "#FFFA00"
			}`,
			wantFromVersion: 0,
			wantMigrated:    true,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Users/example/Games"},
				Appearance:    AppearanceSettings{AccentColor: "#fffa00"},
				Games:         GamesSettings{ArknightsChannel: ArknightsChannelBilibili},
			},
		},
		{
			name: "canonical v2 fixture",
			raw: `{
				"schema_version": 2,
				"downloads": {"directory": "/Users/example/Games"},
				"appearance": {"accent_color": "auto"},
				"games": {
					"arknights_channel": "arknights-bilibili",
					"arknights": {"launch_mode": "automation", "scripting_resolution": "1280x720"},
					"arknights-bilibili": {"launch_mode": "normal"},
					"endfield": {"launch_mode": "normal", "scripting_resolution": "1920x1080"}
				},
				"automation": {"dir": "/tmp/fw-501"}
			}`,
			wantFromVersion: 2,
			wantMigrated:    false,
			wantSettings: Settings{
				SchemaVersion: CurrentSchemaVersion,
				Downloads:     DownloadsSettings{Directory: "/Users/example/Games"},
				Appearance:    AppearanceSettings{AccentColor: AccentColorAuto},
				Games: GamesSettings{
					ArknightsChannel:  ArknightsChannelBilibili,
					Arknights:         GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1280x720"},
					ArknightsBilibili: GameSettings{LaunchMode: LaunchModeNormal},
					Endfield:          GameSettings{LaunchMode: LaunchModeNormal, ScriptingResolution: "1920x1080"},
				},
				Automation: AutomationSettings{Dir: "/tmp/fw-501"},
			},
		},
		{
			name:            "minimal v2 fixture",
			raw:             `{"schema_version": 2}`,
			wantFromVersion: 2,
			wantMigrated:    false,
			wantSettings:    Default(),
		},
		{
			name:            "empty JSON object is v0",
			raw:             `{}`,
			wantFromVersion: 0,
			wantMigrated:    true,
			wantSettings:    Default(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			store := New(path)

			// LoadResult is strictly read-only.
			res, err := store.LoadResult()
			if err != nil {
				t.Fatalf("LoadResult() error = %v", err)
			}
			if !res.Exists || res.FromVersion != tc.wantFromVersion || res.ToVersion != CurrentSchemaVersion || res.Migrated != tc.wantMigrated {
				t.Fatalf("LoadResult() metadata = %+v; want exists=true from=%d to=%d migrated=%v", res, tc.wantFromVersion, CurrentSchemaVersion, tc.wantMigrated)
			}
			if res.BackupPath != "" {
				t.Fatalf("LoadResult() unexpectedly set BackupPath = %q", res.BackupPath)
			}
			if !reflect.DeepEqual(res.UnknownFields, tc.wantUnknown) {
				t.Fatalf("LoadResult().UnknownFields = %v; want %v", res.UnknownFields, tc.wantUnknown)
			}
			if res.Settings != tc.wantSettings {
				t.Fatalf("LoadResult().Settings =\n%+v\nwant:\n%+v", res.Settings, tc.wantSettings)
			}

			// Verify strictly read-only: on-disk bytes unchanged and no backups created.
			diskBytes, err := os.ReadFile(path)
			if err != nil || string(diskBytes) != tc.raw {
				t.Fatalf("LoadResult modified settings.json on disk")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
				t.Fatalf("LoadResult created extra files: %v, %v", entries, err)
			}

			// Explicit Migrate persists v2 and backs up when from < CurrentSchemaVersion.
			mres, err := store.Migrate()
			if err != nil {
				t.Fatalf("Migrate() error = %v", err)
			}
			if mres.Settings != tc.wantSettings || mres.Migrated != tc.wantMigrated || mres.FromVersion != tc.wantFromVersion {
				t.Fatalf("Migrate() = %+v; want migrated=%v from=%d", mres, tc.wantMigrated, tc.wantFromVersion)
			}
			if tc.wantMigrated {
				if mres.BackupPath == "" {
					t.Fatal("Migrate() returned empty BackupPath for migrated config")
				}
				bak, err := os.ReadFile(mres.BackupPath)
				if err != nil || string(bak) != tc.raw {
					t.Fatalf("backup content mismatch: got %q, err=%v", bak, err)
				}
				newDisk, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(newDisk), "allowed_exes") {
					t.Fatalf("migrated v2 JSON still contains allowed_exes:\n%s", newDisk)
				}
				// Reload migrated v2 file.
				reloaded, err := store.LoadResult()
				if err != nil {
					t.Fatalf("reload after Migrate: %v", err)
				}
				if reloaded.FromVersion != CurrentSchemaVersion || reloaded.Migrated || reloaded.Settings != tc.wantSettings {
					t.Fatalf("reload after Migrate = %+v; want v%d unmigrated %+v", reloaded, CurrentSchemaVersion, tc.wantSettings)
				}
			} else if mres.BackupPath != "" {
				t.Fatalf("Migrate() created backup %q for already-current v2 file", mres.BackupPath)
			}
		})
	}
}

func TestV0InvalidChannelCoercionVsV1AndV2StrictValidation(t *testing.T) {
	// v0 coerces invalid arknights_channel to "".
	for _, raw := range []string{
		`{"download_directory":"/tmp/g","arknights_channel":"invalid-channel"}`,
		`{"schema_version":0,"download_directory":"/tmp/g","arknights_channel":"endfield"}`,
	} {
		res, err := decodeAndMigrate([]byte(raw))
		if err != nil {
			t.Fatalf("v0 decodeAndMigrate(%s) failed: %v", raw, err)
		}
		if res.Settings.Games.ArknightsChannel != "" {
			t.Fatalf("v0 arknights_channel = %q; want coerced empty string", res.Settings.Games.ArknightsChannel)
		}
		if res.Settings.Downloads.Directory != "/tmp/g" {
			t.Fatalf("v0 download_directory = %q; want /tmp/g", res.Settings.Downloads.Directory)
		}
	}

	// v0 still fails fast on invalid non-channel fields.
	for _, badV0 := range []string{
		`{"accent_color":"not-hex"}`,
		`{"games":{"arknights":{"launch_mode":"turbo"}}}`,
		`{"games":{"endfield":{"scripting_resolution":"800x600"}}}`,
		`{"automation":{"dir":"relative/path"}}`,
	} {
		if _, err := decodeAndMigrate([]byte(badV0)); err == nil {
			t.Errorf("v0 decodeAndMigrate accepted invalid payload %s", badV0)
		}
	}

	// v1 strictly rejects invalid arknights_channel (no coercion, no whitespace trimming).
	for _, badV1 := range []string{
		`{"schema_version":1,"arknights_channel":"invalid-channel"}`,
		`{"schema_version":1,"arknights_channel":" arknights "}`,
		`{"schema_version":1,"arknights_channel":"endfield"}`,
	} {
		if _, err := decodeAndMigrate([]byte(badV1)); err == nil {
			t.Errorf("v1 decodeAndMigrate accepted invalid arknights_channel: %s", badV1)
		}
	}

	// v2 strictly rejects invalid arknights_channel.
	for _, badV2 := range []string{
		`{"schema_version":2,"games":{"arknights_channel":"invalid-channel"}}`,
		`{"schema_version":2,"games":{"arknights_channel":" arknights "}}`,
	} {
		if _, err := decodeAndMigrate([]byte(badV2)); err == nil {
			t.Errorf("v2 decodeAndMigrate accepted invalid arknights_channel: %s", badV2)
		}
	}
}

func TestAllowedExesPreservedInV1AndDroppedInV2(t *testing.T) {
	v0 := []byte(`{"download_directory":"/tmp/g","automation":{"dir":"/tmp/fw-1","allowed_exes":"Arknights.exe,Endfield.exe"}}`)
	v1Bytes, err := migrateV0ToV1(v0)
	if err != nil {
		t.Fatalf("migrateV0ToV1 error: %v", err)
	}
	var v1 schemaV1
	if err := json.Unmarshal(v1Bytes, &v1); err != nil {
		t.Fatalf("unmarshal v1: %v", err)
	}
	if v1.SchemaVersion != 1 || v1.Automation.AllowedExes != "Arknights.exe,Endfield.exe" {
		t.Fatalf("v1 = %+v; want schema_version=1 and allowed_exes preserved", v1)
	}

	v2Bytes, err := migrateV1ToV2(v1Bytes)
	if err != nil {
		t.Fatalf("migrateV1ToV2 error: %v", err)
	}
	if strings.Contains(string(v2Bytes), "allowed_exes") {
		t.Fatalf("v2 JSON still contains allowed_exes: %s", v2Bytes)
	}

	// When v1 only had automation.allowed_exes and empty dir, automation section disappears completely in v2.
	onlyAllowed := []byte(`{"schema_version":1,"automation":{"allowed_exes":"Arknights.exe"}}`)
	v2Only, err := migrateV1ToV2(onlyAllowed)
	if err != nil {
		t.Fatalf("migrateV1ToV2(onlyAllowed) error: %v", err)
	}
	if string(v2Only) != `{"schema_version":2}` {
		t.Fatalf("v2Only = %s; want {\"schema_version\":2}", v2Only)
	}
}

func TestUnknownTopLevelFieldsSortedAndNestedUnknownTolerated(t *testing.T) {
	// Top-level unknown fields in v0 are collected and sorted; nested unknowns are tolerated silently.
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	rawV0 := `{
		"zebra": 1,
		"alpha": {"nested": true},
		"middle": "x",
		"download_directory": "/tmp/g",
		"games": {
			"arknights": {"launch_mode": "automation", "future_nested": 42}
		},
		"automation": {
			"dir": "/tmp/fw-9",
			"allowed_exes": "Arknights.exe",
			"extra_auto": true
		}
	}`
	if err := os.WriteFile(path, []byte(rawV0), 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(path)

	res, err := store.LoadResult()
	if err != nil {
		t.Fatalf("LoadResult v0 error: %v", err)
	}
	wantUnknown := []string{"alpha", "middle", "zebra"}
	if !reflect.DeepEqual(res.UnknownFields, wantUnknown) {
		t.Fatalf("UnknownFields = %v; want %v", res.UnknownFields, wantUnknown)
	}

	// Migrate drops top-level and nested unknown fields on canonical write, while preserving raw backup.
	mres, err := store.Migrate()
	if err != nil {
		t.Fatalf("Migrate error: %v", err)
	}
	if !reflect.DeepEqual(mres.UnknownFields, wantUnknown) {
		t.Fatalf("Migrate UnknownFields = %v; want %v", mres.UnknownFields, wantUnknown)
	}
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, dropped := range []string{"zebra", "alpha", "middle", "future_nested", "extra_auto", "allowed_exes"} {
		if strings.Contains(string(disk), dropped) {
			t.Errorf("migrated canonical v2 still contains %q:\n%s", dropped, disk)
		}
	}
	after, err := store.LoadResult()
	if err != nil {
		t.Fatal(err)
	}
	if len(after.UnknownFields) != 0 {
		t.Fatalf("post-migration UnknownFields = %v; want empty", after.UnknownFields)
	}

	// Hand-edited v2 with both top-level unknown keys and nested unknown keys (including stray allowed_exes).
	rawV2 := `{
		"schema_version": 2,
		"download_directory": "/legacy-top-level",
		"extra_z": 1,
		"extra_a": 2,
		"downloads": {"directory": "/tmp/g", "unknown_dl": true},
		"appearance": {"accent_color": "auto", "unknown_app": 1},
		"games": {
			"arknights_channel": "arknights",
			"unknown_game": {"launch_mode": "normal"},
			"arknights": {"launch_mode": "normal", "unknown_opt": "abc"}
		},
		"automation": {"dir": "/tmp/fw-9", "allowed_exes": "Stray.exe"}
	}`
	if err := os.WriteFile(path, []byte(rawV2), 0o600); err != nil {
		t.Fatal(err)
	}
	resV2, err := store.LoadResult()
	if err != nil {
		t.Fatalf("LoadResult v2 with unknowns error: %v", err)
	}
	wantV2Unknown := []string{"download_directory", "extra_a", "extra_z"}
	if !reflect.DeepEqual(resV2.UnknownFields, wantV2Unknown) {
		t.Fatalf("v2 UnknownFields = %v; want %v", resV2.UnknownFields, wantV2Unknown)
	}
	if resV2.Settings.Downloads.Directory != "/tmp/g" || resV2.Settings.Automation.Dir != "/tmp/fw-9" {
		t.Fatalf("v2 settings mismatch: %+v", resV2.Settings)
	}

	// Canonical Save drops unknown top-level and nested keys.
	if err := store.UpdateAccentColor("#18d1ff"); err != nil {
		t.Fatal(err)
	}
	canonical, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, dropped := range []string{"download_directory", "extra_a", "extra_z", "unknown_dl", "unknown_app", "unknown_game", "unknown_opt", "allowed_exes"} {
		if strings.Contains(string(canonical), dropped) {
			t.Errorf("canonical v2 after Save still contains %q:\n%s", dropped, canonical)
		}
	}
}

func TestSyntheticMultiHopMigrationV0ToV3(t *testing.T) {
	type schemaV3 struct {
		SchemaVersion int    `json:"schema_version"`
		Directory     string `json:"directory,omitempty"`
		Channel       string `json:"channel,omitempty"`
		Accent        string `json:"accent,omitempty"`
		AutoDir       string `json:"auto_dir,omitempty"`
		HopMarker     string `json:"hop_marker"`
	}
	migrateV2ToV3 := func(raw []byte) ([]byte, error) {
		var v2 Settings
		if err := json.Unmarshal(raw, &v2); err != nil {
			return nil, err
		}
		v3 := schemaV3{
			SchemaVersion: 3,
			Directory:     v2.Downloads.Directory,
			Channel:       v2.Games.ArknightsChannel,
			Accent:        v2.Appearance.AccentColor,
			AutoDir:       v2.Automation.Dir,
			HopMarker:     "v0->v1->v2->v3",
		}
		return json.Marshal(v3)
	}
	steps := append(append([]migrationStep(nil), migrations...), migrationStep{
		from:    2,
		to:      3,
		migrate: migrateV2ToV3,
	})

	// Multi-hop v0 -> v1 -> v2 -> v3.
	v0 := []byte(`{"download_directory":"/tmp/g","arknights_channel":"arknights-bilibili","accent_color":"AUTO","automation":{"dir":"/tmp/fw-3","allowed_exes":"Drop.exe"},"extra_v0":1}`)
	out, from, unknown, err := migrateBytes(v0, 3, steps)
	if err != nil {
		t.Fatalf("migrateBytes v0->v3 error: %v", err)
	}
	if from != 0 {
		t.Fatalf("fromVersion = %d; want 0", from)
	}
	if !reflect.DeepEqual(unknown, []string{"extra_v0"}) {
		t.Fatalf("unknown = %v; want [extra_v0]", unknown)
	}
	var got schemaV3
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal v3: %v", err)
	}
	want := schemaV3{
		SchemaVersion: 3,
		Directory:     "/tmp/g",
		Channel:       ArknightsChannelBilibili,
		Accent:        AccentColorAuto,
		AutoDir:       "/tmp/fw-3",
		HopMarker:     "v0->v1->v2->v3",
	}
	if got != want {
		t.Fatalf("v3 = %+v; want %+v", got, want)
	}

	// Synthetic v3 input with targetVersion = 3 is safe (knownTopLevelKeys(3) does not panic or emit spurious unknowns).
	outV3, fromV3, unknownV3, err := migrateBytes(out, 3, steps)
	if err != nil {
		t.Fatalf("migrateBytes v3->v3 error: %v", err)
	}
	if fromV3 != 3 || len(unknownV3) != 0 || !bytes.Equal(outV3, out) {
		t.Fatalf("v3->v3 got from=%d unknown=%v out=%s", fromV3, unknownV3, outV3)
	}

	// v4 exceeds synthetic targetVersion = 3.
	_, _, _, err = migrateBytes([]byte(`{"schema_version":4}`), 3, steps)
	var uv *UnsupportedVersionError
	if !errors.As(err, &uv) || uv.Found != 4 || uv.Supported != 3 {
		t.Fatalf("v4 err = %v; want UnsupportedVersionError(4, 3)", err)
	}

	// Broken step chain (gap from 1 to 2) returns an error.
	gapped := []migrationStep{
		{from: 0, to: 1, migrate: migrateV0ToV1},
		{from: 2, to: 3, migrate: migrateV2ToV3},
	}
	if _, _, _, err := migrateBytes(v0, 3, gapped); err == nil {
		t.Fatal("migrateBytes accepted gapped migration chain")
	}
}

func TestMigrationRegistryContiguity(t *testing.T) {
	if err := validateMigrationRegistry(migrations, MinSupportedSchemaVersion, CurrentSchemaVersion); err != nil {
		t.Fatalf("production migration registry invalid: %v", err)
	}

	noop := func(b []byte) ([]byte, error) { return b, nil }
	badRegistries := []struct {
		name  string
		steps []migrationStep
	}{
		{
			name:  "empty registry",
			steps: nil,
		},
		{
			name:  "starts at v1",
			steps: []migrationStep{{from: 1, to: 2, migrate: noop}},
		},
		{
			name:  "non-sequential jump",
			steps: []migrationStep{{from: 0, to: 2, migrate: noop}},
		},
		{
			name: "nil handler",
			steps: []migrationStep{
				{from: 0, to: 1, migrate: nil},
				{from: 1, to: 2, migrate: noop},
			},
		},
		{
			name: "ends short of target",
			steps: []migrationStep{
				{from: 0, to: 1, migrate: noop},
			},
		},
	}
	for _, tc := range badRegistries {
		if err := validateMigrationRegistry(tc.steps, MinSupportedSchemaVersion, CurrentSchemaVersion); err == nil {
			t.Errorf("validateMigrationRegistry accepted %s", tc.name)
		}
	}
}

func TestMigrateIdempotencyAndMissingNoOp(t *testing.T) {
	// Missing file: Migrate touches nothing.
	missingDir := filepath.Join(t.TempDir(), "nonexistent")
	missingStore := New(filepath.Join(missingDir, "settings.json"))
	res, err := missingStore.Migrate()
	if err != nil {
		t.Fatalf("Migrate(missing) error: %v", err)
	}
	if res.Exists || res.Migrated || res.BackupPath != "" || res.Settings != Default() {
		t.Fatalf("Migrate(missing) = %+v", res)
	}
	if _, err := os.Stat(missingDir); !os.IsNotExist(err) {
		t.Fatalf("Migrate(missing) created directory: %v", err)
	}

	// Existing v0 file: first Migrate upgrades & creates backup; second Migrate is a strict no-op.
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"download_directory":"/tmp/g"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(path)

	first, err := store.Migrate()
	if err != nil {
		t.Fatalf("first Migrate error: %v", err)
	}
	if !first.Exists || !first.Migrated || first.FromVersion != 0 || first.ToVersion != CurrentSchemaVersion || first.BackupPath == "" {
		t.Fatalf("first Migrate = %+v", first)
	}

	stat1, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	entries1, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	second, err := store.Migrate()
	if err != nil {
		t.Fatalf("second Migrate error: %v", err)
	}
	if !second.Exists || second.Migrated || second.FromVersion != CurrentSchemaVersion || second.ToVersion != CurrentSchemaVersion || second.BackupPath != "" {
		t.Fatalf("second Migrate = %+v; want idempotent no-op", second)
	}

	stat2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !stat1.ModTime().Equal(stat2.ModTime()) || stat1.Size() != stat2.Size() {
		t.Fatalf("second Migrate modified settings.json on disk")
	}
	entries2, err := os.ReadDir(dir)
	if err != nil || len(entries2) != len(entries1) {
		t.Fatalf("second Migrate changed directory entries: before=%d after=%d err=%v", len(entries1), len(entries2), err)
	}
}

func TestBackupExactBytesPermissionsNoClobberAndCollisions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	fixedTime := time.Date(2026, 12, 9, 18, 30, 45, 0, time.UTC)

	store := New(path)
	store.now = func() time.Time { return fixedTime }

	// 1. First migration creates settings.json.v0.bak with exact raw bytes and 0600 mode.
	raw1 := []byte("{\n  \"download_directory\": \"/tmp/one\",\n  \"custom_note\": \"keep in backup\"\n}\n")
	if err := os.WriteFile(path, raw1, 0o600); err != nil {
		t.Fatal(err)
	}
	res1, err := store.Migrate()
	if err != nil {
		t.Fatalf("first Migrate error: %v", err)
	}
	wantPrimary := path + ".v0.bak"
	if res1.BackupPath != wantPrimary {
		t.Fatalf("BackupPath = %q; want %q", res1.BackupPath, wantPrimary)
	}
	info, err := os.Lstat(res1.BackupPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %04o; want 0600", info.Mode().Perm())
	}
	got1, err := os.ReadFile(res1.BackupPath)
	if err != nil || !bytes.Equal(got1, raw1) {
		t.Fatalf("backup1 bytes mismatch: %q", got1)
	}

	// 2. Re-migrating identical v0 bytes reuses settings.json.v0.bak idempotently without creating a duplicate.
	if err := os.WriteFile(path, raw1, 0o600); err != nil {
		t.Fatal(err)
	}
	resReuse, err := store.Migrate()
	if err != nil {
		t.Fatalf("idempotent reuse Migrate error: %v", err)
	}
	if resReuse.BackupPath != wantPrimary {
		t.Fatalf("reuse BackupPath = %q; want %q", resReuse.BackupPath, wantPrimary)
	}

	// 3. Different v0 bytes do NOT clobber settings.json.v0.bak; allocate timestamped backup.
	raw2 := []byte(`{"download_directory":"/tmp/two"}` + "\n")
	if err := os.WriteFile(path, raw2, 0o600); err != nil {
		t.Fatal(err)
	}
	res2, err := store.Migrate()
	if err != nil {
		t.Fatalf("second distinct Migrate error: %v", err)
	}
	wantTS := path + ".v0.20261209-183045.bak"
	if res2.BackupPath != wantTS {
		t.Fatalf("res2 BackupPath = %q; want %q", res2.BackupPath, wantTS)
	}
	if got, err := os.ReadFile(wantPrimary); err != nil || !bytes.Equal(got, raw1) {
		t.Fatalf("primary backup was clobbered: %q, %v", got, err)
	}
	if got, err := os.ReadFile(wantTS); err != nil || !bytes.Equal(got, raw2) {
		t.Fatalf("timestamp backup bytes mismatch: %q, %v", got, err)
	}

	// 4. Same-second collision appends -1 and -2 without clobbering.
	raw3 := []byte(`{"download_directory":"/tmp/three"}` + "\n")
	if err := os.WriteFile(path, raw3, 0o600); err != nil {
		t.Fatal(err)
	}
	res3, err := store.Migrate()
	if err != nil {
		t.Fatalf("same-second collision #1 error: %v", err)
	}
	wantTS1 := path + ".v0.20261209-183045-1.bak"
	if res3.BackupPath != wantTS1 {
		t.Fatalf("res3 BackupPath = %q; want %q", res3.BackupPath, wantTS1)
	}

	raw4 := []byte(`{"download_directory":"/tmp/four"}` + "\n")
	if err := os.WriteFile(path, raw4, 0o600); err != nil {
		t.Fatal(err)
	}
	res4, err := store.Migrate()
	if err != nil {
		t.Fatalf("same-second collision #2 error: %v", err)
	}
	wantTS2 := path + ".v0.20261209-183045-2.bak"
	if res4.BackupPath != wantTS2 {
		t.Fatalf("res4 BackupPath = %q; want %q", res4.BackupPath, wantTS2)
	}

	// Verify all backups exist with exact original bytes and 0600 mode, and no temp files remain.
	expected := map[string][]byte{
		filepath.Base(wantPrimary): raw1,
		filepath.Base(wantTS):      raw2,
		filepath.Base(wantTS1):     raw3,
		filepath.Base(wantTS2):     raw4,
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(expected)+1 {
		t.Fatalf("unexpected directory entries (%d): %v", len(entries), entries)
	}
	for name, wantBytes := range expected {
		full := filepath.Join(dir, name)
		fi, err := os.Lstat(full)
		if err != nil {
			t.Fatalf("missing backup %s: %v", name, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("backup %s mode = %04o; want 0600", name, fi.Mode().Perm())
		}
		gotBytes, err := os.ReadFile(full)
		if err != nil || !bytes.Equal(gotBytes, wantBytes) {
			t.Errorf("backup %s content mismatch", name)
		}
	}
}

func TestAbortOnBackupFailureLeavesFileUntouched(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	rawV0 := []byte(`{"download_directory":"/tmp/g"}` + "\n")
	if err := os.WriteFile(path, rawV0, 0o600); err != nil {
		t.Fatal(err)
	}

	// Make parent directory read-only so backup creation fails.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(dir, 0o700)
	})

	store := New(path)
	if _, err := store.Migrate(); err == nil {
		t.Fatal("Migrate succeeded despite read-only directory")
	}
	if err := store.Save(Default()); err == nil {
		t.Fatal("Save succeeded despite read-only directory")
	}
	if err := store.UpdateAccentColor(AccentColorAuto); err == nil {
		t.Fatal("UpdateAccentColor succeeded despite read-only directory")
	}
	if err := store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
		prefs.Appearance.AccentColor = AccentColorAuto
		return nil
	}); err == nil {
		t.Fatal("UpdateOrRecover succeeded despite read-only directory")
	}

	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, rawV0) {
		t.Fatalf("settings.json altered after backup failure: %q, %v", got, err)
	}
}

func TestBackupOnFirstWriteFallbackWithoutMigrate(t *testing.T) {
	cases := []struct {
		name string
		op   func(t *testing.T, s *Store, validDir string) error
	}{
		{
			name: "Save",
			op: func(t *testing.T, s *Store, validDir string) error {
				cfg := Default()
				cfg.Downloads.Directory = validDir
				return s.Save(cfg)
			},
		},
		{
			name: "Update",
			op: func(t *testing.T, s *Store, _ string) error {
				return s.Update(func(prefs *Settings) error {
					prefs.Appearance.AccentColor = "#18d1ff"
					return nil
				})
			},
		},
		{
			name: "UpdateOrRecover",
			op: func(t *testing.T, s *Store, _ string) error {
				return s.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
					if loadErr != nil {
						t.Fatalf("unexpected loadErr on valid v1: %v", loadErr)
					}
					prefs.Appearance.AccentColor = AccentColorAuto
					return nil
				})
			},
		},
		{
			name: "UpdateArknightsChannel",
			op: func(t *testing.T, s *Store, _ string) error {
				return s.UpdateArknightsChannel(ArknightsChannelBilibili)
			},
		},
		{
			name: "UpdateAccentColor",
			op: func(t *testing.T, s *Store, _ string) error {
				return s.UpdateAccentColor("#fffa00")
			},
		},
		{
			name: "UpdateGame",
			op: func(t *testing.T, s *Store, _ string) error {
				return s.UpdateGame("arknights", GameSettings{LaunchMode: LaunchModeAutomation, ScriptingResolution: "1920x1080"})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			validDir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			rawV1 := []byte(`{"schema_version":1,"download_directory":"/Volumes/Offline/G","automation":{"allowed_exes":"Old.exe"}}` + "\n")
			if err := os.WriteFile(path, rawV1, 0o600); err != nil {
				t.Fatal(err)
			}

			store := New(path)
			if err := tc.op(t, store, validDir); err != nil {
				t.Fatalf("%s error: %v", tc.name, err)
			}

			bakPath := path + ".v1.bak"
			bak, err := os.ReadFile(bakPath)
			if err != nil || !bytes.Equal(bak, rawV1) {
				t.Fatalf("%s did not create exact v1 backup: %q, %v", tc.name, bak, err)
			}
			fi, err := os.Lstat(bakPath)
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s backup mode = %v, %v; want 0600", tc.name, fi.Mode().Perm(), err)
			}
			res, err := store.LoadResult()
			if err != nil || res.FromVersion != CurrentSchemaVersion || res.Migrated {
				t.Fatalf("after %s LoadResult = %+v, %v", tc.name, res, err)
			}
		})
	}
}

func TestErrNoChangeSkipsWriteAndBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	rawV0 := []byte(`{"download_directory":"/tmp/g"}` + "\n")
	if err := os.WriteFile(path, rawV0, 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(path)

	if err := store.Update(func(prefs *Settings) error {
		return ErrNoChange
	}); err != nil {
		t.Fatalf("Update(ErrNoChange) error: %v", err)
	}
	if err := store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
		return ErrNoChange
	}); err != nil {
		t.Fatalf("UpdateOrRecover(ErrNoChange) error: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, rawV0) {
		t.Fatalf("ErrNoChange modified settings.json: %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("ErrNoChange created backup or temp files: %v, %v", entries, err)
	}
}

func TestInvalidSchemaVersionTokensRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := New(path)

	invalidTokens := []string{
		`{"schema_version": null}`,
		`{"schema_version": "1"}`,
		`{"schema_version": "2"}`,
		`{"schema_version": ""}`,
		`{"schema_version": 1.0}`,
		`{"schema_version": 1.5}`,
		`{"schema_version": 2.0}`,
		`{"schema_version": 1e1}`,
		`{"schema_version": 1E0}`,
		`{"schema_version": true}`,
		`{"schema_version": false}`,
		`{"schema_version": {}}`,
		`{"schema_version": []}`,
		`{"schema_version": -1}`,
		`{"schema_version": -0}`,
		`{"schema_version": 99999999999999999999999999999}`,
	}
	for _, raw := range invalidTokens {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := store.Load()
		if !errors.Is(err, ErrInvalidSchemaVersion) {
			t.Errorf("Load(%s) err = %v; want ErrInvalidSchemaVersion", raw, err)
		}
		if errors.Is(err, ErrUnsupportedVersion) {
			t.Errorf("Load(%s) unexpectedly matched ErrUnsupportedVersion: %v", raw, err)
		}
	}
}

func TestFutureVersionRejectedAcrossAllOperations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	futureRaw := []byte("{\n  \"schema_version\": 99,\n  \"future_section\": {\"enabled\": true}\n}\n")
	if err := os.WriteFile(path, futureRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(path)

	assertUnsupported := func(t *testing.T, name string, err error) {
		t.Helper()
		var uv *UnsupportedVersionError
		if !errors.As(err, &uv) || !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("%s error = %v; want *UnsupportedVersionError wrapping ErrUnsupportedVersion", name, err)
		}
		if uv.Found != 99 || uv.Supported != CurrentSchemaVersion {
			t.Fatalf("%s UnsupportedVersionError = {Found:%d, Supported:%d}; want {99, %d}", name, uv.Found, uv.Supported, CurrentSchemaVersion)
		}
	}

	_, err := store.Load()
	assertUnsupported(t, "Load", err)

	_, err = store.LoadResult()
	assertUnsupported(t, "LoadResult", err)

	_, err = store.Migrate()
	assertUnsupported(t, "Migrate", err)

	err = store.Save(Default())
	assertUnsupported(t, "Save", err)

	updateCalled := false
	err = store.Update(func(prefs *Settings) error {
		updateCalled = true
		return nil
	})
	assertUnsupported(t, "Update", err)
	if updateCalled {
		t.Fatal("Update invoked callback on future schema_version")
	}

	recoverCalled := false
	err = store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
		recoverCalled = true
		return nil
	})
	assertUnsupported(t, "UpdateOrRecover", err)
	if recoverCalled {
		t.Fatal("UpdateOrRecover invoked callback on future schema_version")
	}

	assertUnsupported(t, "UpdateArknightsChannel", store.UpdateArknightsChannel(ArknightsChannelOfficial))
	assertUnsupported(t, "UpdateAccentColor", store.UpdateAccentColor(AccentColorAuto))
	assertUnsupported(t, "UpdateGame", store.UpdateGame("arknights", GameSettings{LaunchMode: LaunchModeAutomation}))

	// File must be byte-for-byte untouched and no backups created.
	disk, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(disk, futureRaw) {
		t.Fatalf("future-version file was altered: %q, %v", disk, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("future-version rejection created extra files: %v, %v", entries, err)
	}
}

func TestUpdateOrRecoverRecoversNonFutureErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "malformed JSON", raw: `{"downloads":`},
		{name: "JSON null", raw: `null`},
		{name: "invalid schema_version", raw: `{"schema_version":"bad"}`},
		{name: "invalid field value", raw: `{"schema_version":2,"games":{"arknights":{"launch_mode":"turbo"}}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			store := New(path)
			var sawErr error
			if err := store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
				sawErr = loadErr
				if *prefs != Default() {
					t.Fatalf("recovery prefs = %+v; want Default()", *prefs)
				}
				prefs.Downloads.Directory = "/tmp/recovered"
				prefs.Appearance.AccentColor = AccentColorAuto
				return nil
			}); err != nil {
				t.Fatalf("UpdateOrRecover(%s) error: %v", tc.name, err)
			}
			if sawErr == nil {
				t.Fatalf("UpdateOrRecover(%s) passed nil loadErr; want non-nil", tc.name)
			}
			got, err := store.Load()
			if err != nil {
				t.Fatalf("Load after recovery error: %v", err)
			}
			want := Default()
			want.Downloads.Directory = "/tmp/recovered"
			want.Appearance.AccentColor = AccentColorAuto
			if got != want {
				t.Fatalf("recovered settings = %+v; want %+v", got, want)
			}
		})
	}
}

func TestFailedMutationsOnLegacyFileDoNotWriteBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	rawV0 := []byte(`{"download_directory":"/tmp/g"}` + "\n")
	if err := os.WriteFile(path, rawV0, 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(path)

	// Invalid Save (missing directory) must not create backup or touch v0 file.
	if err := store.Save(Settings{Downloads: DownloadsSettings{Directory: filepath.Join(dir, "missing")}}); err == nil {
		t.Fatal("Save accepted missing directory")
	}
	// Invalid Save (invalid schema_version) must not create backup.
	if err := store.Save(Settings{SchemaVersion: 1}); !errors.Is(err, ErrInvalidSchemaVersion) {
		t.Fatalf("Save(v1) err = %v; want ErrInvalidSchemaVersion", err)
	}
	// Failed Update callback must not create backup.
	sentinel := errors.New("abort update")
	if err := store.Update(func(prefs *Settings) error {
		prefs.Appearance.AccentColor = AccentColorAuto
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("Update err = %v; want %v", err, sentinel)
	}
	// Update setting invalid field must not create backup.
	if err := store.Update(func(prefs *Settings) error {
		prefs.Games.ArknightsChannel = "invalid"
		return nil
	}); err == nil {
		t.Fatal("Update accepted invalid arknights_channel")
	}
	// Failed UpdateGame must not create backup.
	if err := store.UpdateGame("unknown-game", GameSettings{LaunchMode: LaunchModeNormal}); err == nil {
		t.Fatal("UpdateGame accepted unknown game")
	}
	// Nil callbacks rejected cleanly.
	if err := store.Update(nil); err == nil {
		t.Fatal("Update(nil) succeeded")
	}
	if err := store.UpdateOrRecover(nil); err == nil {
		t.Fatal("UpdateOrRecover(nil) succeeded")
	}

	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, rawV0) {
		t.Fatalf("legacy settings.json altered after failed mutations: %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("failed mutations left backup/temp files: %v, %v", entries, err)
	}
}

func TestUpdateOrRecoverMissingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	path := filepath.Join(dir, "settings.json")
	store := New(path)

	// ErrNoChange on missing file must not create directory or file.
	if err := store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
		if loadErr != nil || *prefs != Default() {
			t.Fatalf("missing file args = (%+v, %v); want (Default, nil)", *prefs, loadErr)
		}
		return ErrNoChange
	}); err != nil {
		t.Fatalf("UpdateOrRecover(missing, ErrNoChange) error: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("ErrNoChange created directory: %v", err)
	}

	// Writing on missing file creates canonical v2 settings.json.
	if err := store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
		if loadErr != nil || *prefs != Default() {
			t.Fatalf("missing file args = (%+v, %v); want (Default, nil)", *prefs, loadErr)
		}
		prefs.Games.ArknightsChannel = ArknightsChannelOfficial
		return nil
	}); err != nil {
		t.Fatalf("UpdateOrRecover(missing) error: %v", err)
	}
	got, err := store.Load()
	if err != nil || got.SchemaVersion != CurrentSchemaVersion || got.Games.ArknightsChannel != ArknightsChannelOfficial {
		t.Fatalf("Load() = %+v, %v", got, err)
	}
}

func TestWriteExclusiveBackupNoClobberAndPerms(t *testing.T) {
	target := filepath.Join(t.TempDir(), "settings.json.v0.bak")
	raw := []byte(`{"download_directory":"/tmp/g"}` + "\n")
	if err := writeExclusiveBackup(target, raw); err != nil {
		t.Fatalf("writeExclusiveBackup error: %v", err)
	}
	fi, err := os.Lstat(target)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("exclusive backup mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	if err := writeExclusiveBackup(target, []byte("overwrite")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second writeExclusiveBackup err = %v; want os.ErrExist", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("exclusive backup modified: %q, %v", got, err)
	}
}

func TestUnreadableSettingsAbortsUpdateOrRecoverAndSave(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode 0000 files")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := []byte("{\n  \"schema_version\": 99,\n  \"preserve\": true\n}\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(path, 0o600)
	})

	store := New(path)
	called := false
	if err := store.UpdateOrRecover(func(prefs *Settings, loadErr error) error {
		called = true
		prefs.Appearance.AccentColor = AccentColorAuto
		return nil
	}); err == nil {
		t.Fatal("UpdateOrRecover succeeded on unreadable settings.json")
	}
	if called {
		t.Fatal("UpdateOrRecover invoked callback on unreadable settings.json")
	}

	if err := store.Save(Default()); err == nil {
		t.Fatal("Save succeeded on unreadable settings.json")
	}

	// Verify file was not replaced and no backup/temp files were created.
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("unreadable file rejection left extra entries: %v, %v", entries, err)
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().Perm() != 0o000 {
		t.Fatalf("settings.json mode changed from 0000 to %v (err=%v)", fi.Mode().Perm(), err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("unreadable settings.json bytes altered: %q, %v", got, err)
	}
}

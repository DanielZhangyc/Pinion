package launch

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"pinion/internal/download"
	"pinion/internal/settings"
)

func TestResolveUnityCLIArgsAndValidation(t *testing.T) {
	if args, err := ResolveUnityCLIArgs(Options{Mode: settings.LaunchModeNormal, ScriptingResolution: "1280x720"}); err != nil || len(args) != 0 {
		t.Fatalf("normal play CLI args = %v, %v; want empty", args, err)
	}
	if args, err := ResolveUnityCLIArgs(Options{}); err != nil || len(args) != 0 {
		t.Fatalf("default mode CLI args = %v, %v; want empty", args, err)
	}

	for _, tc := range []struct {
		res  string
		want []string
	}{
		{"", []string{"-screen-fullscreen", "0", "-screen-width", "1280", "-screen-height", "720"}},
		{"1280x720", []string{"-screen-fullscreen", "0", "-screen-width", "1280", "-screen-height", "720"}},
		{"1920x1080", []string{"-screen-fullscreen", "0", "-screen-width", "1920", "-screen-height", "1080"}},
		{"2560x1440", []string{"-screen-fullscreen", "0", "-screen-width", "2560", "-screen-height", "1440"}},
	} {
		got, err := ResolveUnityCLIArgs(Options{Mode: settings.LaunchModeAutomation, ScriptingResolution: tc.res})
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ResolveUnityCLIArgs(%q) = %v, %v; want %v", tc.res, got, err, tc.want)
		}
	}

	for _, bad := range []string{"1600x1000", "1360x768", "800x600", "720x1280", "0x720", "invalid_res"} {
		if args, err := ResolveUnityCLIArgs(Options{Mode: settings.LaunchModeAutomation, ScriptingResolution: bad}); err == nil {
			t.Errorf("ResolveUnityCLIArgs(%q) unexpectedly succeeded: %v", bad, args)
		}
	}

	if _, err := ResolveUnityCLIArgs(Options{Mode: settings.LaunchMode("turbo")}); err == nil {
		t.Fatal("ResolveUnityCLIArgs accepted invalid launch mode")
	}
}

func TestEndfieldScriptingGraphicsArgs(t *testing.T) {
	for _, tc := range []struct{ backend, argument string }{{"dxmt", "-force-d3d11"}, {"vulkan", "-force-vulkan"}} {
		prefs := settings.Default()
		prefs.Games.Endfield = settings.GameSettings{LaunchMode: settings.LaunchModeAutomation, ScriptingResolution: "1920x1080"}
		prefs.Games.EndfieldGraphics = &settings.EndfieldGraphics{Backend: tc.backend}
		opts, err := OptionsFromSettings(prefs, download.Endfield)
		if err != nil {
			t.Fatal(err)
		}
		p, _, err := resolveLaunchConfig(download.Endfield, opts)
		if err != nil {
			t.Fatal(err)
		}
		screen, err := ResolveUnityCLIArgs(opts)
		if err != nil {
			t.Fatal(err)
		}
		const parent = `C:\Games.exe`
		args, err := endfieldBootstrapArgs(parent, p.argument, screen)
		want := []string{parent, endfieldWindowsExecutable, endfieldWindowsDirectory, tc.argument,
			"-screen-fullscreen", "0", "-screen-width", "1920", "-screen-height", "1080"}
		if err != nil || !reflect.DeepEqual(args, want) {
			t.Fatalf("%s bootstrap args = %v, %v; want %v", tc.backend, args, err, want)
		}
	}
}

func TestScreenmanagerPreservesDisabledRetina(t *testing.T) {
	for _, scenario := range []string{"exit", "pending snapshot from earlier launch"} {
		t.Run(scenario, func(t *testing.T) {
			prefix := t.TempDir()
			path := filepath.Join(prefix, "user.reg")
			initial := `WINE REGISTRY Version 2

[Software\\Wine\\Mac Driver] 1700000100
"RetinaMode"="n"

[Software\\HyperGryph\\Endfield] 1700000200
"Screenmanager Resolution Width_h182942802"=dword:00000780
`
			if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			check := func(width uint32) {
				t.Helper()
				reg, err := loadWineRegistryFile(path)
				if err != nil {
					t.Fatal(err)
				}
				mac := reg.getSection(`Software\Wine\Mac Driver`, false)
				if mac == nil || mac.values["RetinaMode"] == nil || mac.values["RetinaMode"].rawLine != `"RetinaMode"="n"` {
					t.Fatalf("RetinaMode changed: %+v", mac)
				}
				if got := reg.getSection(EndfieldRegistryKey, false).values[defaultWidthKey].dword; got != width {
					t.Fatalf("width = %d, want %d", got, width)
				}
			}
			if _, err := PrepareScriptingScreenmanager(prefix, EndfieldRegistryKey, "1280x720"); err != nil {
				t.Fatal(err)
			}
			check(1280)
			if scenario != "exit" {
				if _, err := PrepareScriptingScreenmanager(prefix, EndfieldRegistryKey, "2560x1440"); err != nil {
					t.Fatal(err)
				}
				check(2560)
			}
			if restored, err := RestorePendingScreenmanager(prefix); err != nil || !restored {
				t.Fatalf("restore = %t, %v", restored, err)
			}
			check(1920)
		})
	}
}

func TestResolveAutomationEnvPerGameScoping(t *testing.T) {
	shortParent, err := os.MkdirTemp("/tmp", "fw_l_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortParent) })
	autoDir := filepath.Join(shortParent, "sock")

	if env, err := ResolveAutomationEnv(Options{Mode: settings.LaunchModeNormal, AutomationDir: autoDir}, download.Endfield); err != nil || len(env) != 0 {
		t.Fatalf("normal play env = %v, %v; want empty", env, err)
	}

	arkEnv, err := ResolveAutomationEnv(Options{Mode: settings.LaunchModeAutomation, AutomationDir: autoDir}, download.Arknights)
	if err != nil {
		t.Fatal(err)
	}
	wantArk := []string{"FINEWINE_AUTOMATION_DIR=" + autoDir, "FINEWINE_AUTOMATION_EXES=Arknights.exe"}
	if !reflect.DeepEqual(arkEnv, wantArk) {
		t.Fatalf("arknights env = %v, want %v", arkEnv, wantArk)
	}

	endEnv, err := ResolveAutomationEnv(Options{Mode: settings.LaunchModeAutomation, AutomationDir: autoDir}, download.Endfield)
	if err != nil {
		t.Fatal(err)
	}
	wantEnd := []string{"FINEWINE_AUTOMATION_DIR=" + autoDir, "FINEWINE_AUTOMATION_EXES=Endfield.exe"}
	if !reflect.DeepEqual(endEnv, wantEnd) {
		t.Fatalf("endfield env = %v, want %v", endEnv, wantEnd)
	}

	// Reject symlink and non-0700 automation directories.
	openDir := filepath.Join(shortParent, "open")
	if err := os.Mkdir(openDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(openDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveAutomationEnv(Options{Mode: settings.LaunchModeAutomation, AutomationDir: openDir}, download.Arknights); err == nil {
		t.Fatal("ResolveAutomationEnv accepted 0755 dir")
	}
}

func TestScreenmanagerSnapshotApplyRestorePreservesHashesDefaultsAndRetina(t *testing.T) {
	prefix := t.TempDir()
	userReg := filepath.Join(prefix, "user.reg")
	initial := strings.Join([]string{
		"WINE REGISTRY Version 2",
		";; All keys relative to \\\\User\\\\S-1-5-21-0-0-0-1000",
		"",
		"#arch=win64",
		"",
		"[Software\\\\Wine\\\\Mac Driver] 1700000100",
		"#time=1da987654321000",
		`"RetinaMode"="y"`,
		"",
		"[Software\\\\HyperGryph\\\\Arknights] 1700000200",
		`"Screenmanager Is Fullscreen mode_h3981298716"=dword:00000001`,
		`"Screenmanager Resolution Width_h182942802"=dword:00000780`,
		`"Screenmanager Resolution Height_h2627697771"=dword:000004b0`,
		"",
		"[Software\\\\HyperGryph\\\\Endfield] 1700000456",
		`"Screenmanager Is Fullscreen mode_h3981298716"=dword:00000001`,
		`"Screenmanager Resolution Width Default"=dword:00000780`,
		`"Screenmanager Resolution Width Default_h999999"=dword:00000780`,
		`"Screenmanager Resolution Width_h777777777"=dword:00000a00`,
		`"Screenmanager Resolution Height Default"=dword:00000438`,
		`"Screenmanager Resolution Height Default_h888888"=dword:00000438`,
		`"Screenmanager Resolution Height_h888888888"=dword:00000640`,
		`"CustomHex"=hex:01,02,\`,
		`  03,04`,
		"",
	}, "\n")
	if err := os.WriteFile(userReg, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Reject non-16:9 / drift presets BEFORE touching user.reg.
	for _, bad := range []string{"1600x1000", "1360x768", "800x600", "720x1280"} {
		if _, err := PrepareScriptingScreenmanager(prefix, EndfieldRegistryKey, bad); err == nil {
			t.Fatalf("PrepareScriptingScreenmanager accepted invalid resolution %q", bad)
		}
	}
	if _, err := os.Lstat(snapshotPathForPrefix(prefix)); !os.IsNotExist(err) {
		t.Fatal("invalid resolution created a snapshot file")
	}

	// First Scripting launch: snapshots 2560x1600 fullscreen=1 and applies 1280x720 windowed.
	snapPath, err := PrepareScriptingScreenmanager(prefix, EndfieldRegistryKey, "1280x720")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := loadWineRegistryFile(userReg)
	if err != nil {
		t.Fatal(err)
	}
	endSec := reg.getSection(EndfieldRegistryKey, false)
	if endSec == nil {
		t.Fatal("Endfield section missing")
	}
	if got := endSec.values["Screenmanager Resolution Width_h777777777"].dword; got != 1280 {
		t.Fatalf("custom hash width = %d, want 1280", got)
	}
	if got := endSec.values["Screenmanager Resolution Height_h888888888"].dword; got != 720 {
		t.Fatalf("custom hash height = %d, want 720", got)
	}
	if got := endSec.values["Screenmanager Is Fullscreen mode_h3981298716"].dword; got != 0 {
		t.Fatalf("fullscreen = %d, want 0", got)
	}
	// Default / Default_h* keys must NEVER be altered.
	if got := endSec.values["Screenmanager Resolution Width Default"].dword; got != 1920 {
		t.Fatalf("Default width clobbered: %d", got)
	}
	if got := endSec.values["Screenmanager Resolution Width Default_h999999"].dword; got != 1920 {
		t.Fatalf("Default_h width clobbered: %d", got)
	}
	// Per-game isolation: Arknights must remain untouched (1920x1200 fullscreen=1).
	arkSec := reg.getSection(ArknightsRegistryKey, false)
	if arkSec.values["Screenmanager Resolution Width_h182942802"].dword != 1920 ||
		arkSec.values["Screenmanager Resolution Height_h2627697771"].dword != 1200 ||
		arkSec.values["Screenmanager Is Fullscreen mode_h3981298716"].dword != 1 {
		t.Fatalf("Arknights registry mutated by Endfield scripting prep")
	}
	// Mac Driver RetinaMode must remain untouched.
	macSec := reg.getSection(`Software\Wine\Mac Driver`, false)
	if macSec == nil || !strings.Contains(macSec.values["RetinaMode"].rawLine, `"y"`) {
		t.Fatalf("RetinaMode altered: %+v", macSec)
	}
	// Multiline hex value preserved.
	if !strings.Contains(endSec.values["CustomHex"].rawLine, "03,04") {
		t.Fatalf("multiline hex value corrupted: %q", endSec.values["CustomHex"].rawLine)
	}

	// Consecutive Scripting launch (simulating Pinion closed before exit) must
	// preserve the original 2560x1600 Normal Play snapshot while switching to 1920x1080.
	if _, err := PrepareScriptingScreenmanager(prefix, EndfieldRegistryKey, "1920x1080"); err != nil {
		t.Fatal(err)
	}
	reg2, err := loadWineRegistryFile(userReg)
	if err != nil {
		t.Fatal(err)
	}
	if got := reg2.getSection(EndfieldRegistryKey, false).values["Screenmanager Resolution Width_h777777777"].dword; got != 1920 {
		t.Fatalf("second scripting width = %d, want 1920", got)
	}

	// Restore recovers original 2560x1600 fullscreen=1 and cleans up snapshot file.
	restored, err := RestorePendingScreenmanager(prefix)
	if err != nil || !restored {
		t.Fatalf("RestorePendingScreenmanager = %v, %v; want true, nil", restored, err)
	}
	if _, err := os.Lstat(snapPath); !os.IsNotExist(err) {
		t.Fatalf("snapshot file not removed after restore: %v", err)
	}
	reg3, err := loadWineRegistryFile(userReg)
	if err != nil {
		t.Fatal(err)
	}
	restoredEnd := reg3.getSection(EndfieldRegistryKey, false)
	if restoredEnd.values["Screenmanager Resolution Width_h777777777"].dword != 2560 ||
		restoredEnd.values["Screenmanager Resolution Height_h888888888"].dword != 1600 ||
		restoredEnd.values["Screenmanager Is Fullscreen mode_h3981298716"].dword != 1 {
		t.Fatalf("Normal Play resolution not restored: %+v", restoredEnd.values)
	}
	rawOut, err := os.ReadFile(userReg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawOut), "\r\n") || strings.HasPrefix(string(rawOut), "\ufeff") {
		t.Fatal("user.reg output must be pure UTF-8 LF without BOM")
	}
}

func TestScreenmanagerMissingSectionAndTamperDetectionAndBOMRejection(t *testing.T) {
	prefix := t.TempDir()
	userReg := filepath.Join(prefix, "user.reg")
	minimal := "WINE REGISTRY Version 2\n\n#arch=win64\n\n[Software\\\\Wine\\\\Mac Driver] 1700000100\n\"RetinaMode\"=\"y\"\n"
	if err := os.WriteFile(userReg, []byte(minimal), 0o600); err != nil {
		t.Fatal(err)
	}

	// Missing game section -> created for scripting -> cleanly removed on restore.
	snapPath, err := PrepareScriptingScreenmanager(prefix, EndfieldRegistryKey, "1280x720")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := loadWineRegistryFile(userReg)
	if err != nil || reg.getSection(EndfieldRegistryKey, false) == nil {
		t.Fatalf("expected Endfield section during scripting: %v", err)
	}

	// Tampering with snapshot must be detected without modifying user.reg.
	origSnap, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(origSnap), `"section_existed": false`, `"section_existed": true`, 1)
	if err := os.WriteFile(snapPath, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestorePendingScreenmanager(prefix); err == nil {
		t.Fatal("tampered snapshot was accepted")
	}
	// Restore valid snapshot bytes -> clean removal succeeds.
	if err := os.WriteFile(snapPath, origSnap, 0o600); err != nil {
		t.Fatal(err)
	}
	if restored, err := RestorePendingScreenmanager(prefix); err != nil || !restored {
		t.Fatalf("valid restore failed: %v, %v", restored, err)
	}
	regAfter, err := loadWineRegistryFile(userReg)
	if err != nil {
		t.Fatal(err)
	}
	if regAfter.getSection(EndfieldRegistryKey, false) != nil {
		t.Fatal("missing section was not removed on restore")
	}

	// BOM and invalid header rejection.
	for _, bad := range [][]byte{
		{0xff, 0xfe, 'W', 0, 'I', 0},
		{0xfe, 0xff, 0, 'W', 0, 'I'},
		append([]byte{0xef, 0xbb, 0xbf}, []byte(minimal)...),
		[]byte("INVALID HEADER\n"),
	} {
		if _, err := parseWineRegistry(bad); err == nil {
			t.Errorf("parseWineRegistry accepted malformed payload %x", bad[:min(len(bad), 8)])
		}
	}
}

func TestEndfieldModernUnityAndVideoPlayerPrefsSnapshotRestore(t *testing.T) {
	prefix := t.TempDir()
	userReg := filepath.Join(prefix, "user.reg")
	initial := strings.Join([]string{
		"WINE REGISTRY Version 2",
		";; All keys relative to \\\\User\\\\S-1-5-21-0-0-0-1000",
		"",
		"#arch=win64",
		"",
		"[Software\\\\Wine\\\\Mac Driver] 1700000100",
		`"RetinaMode"="y"`,
		"",
		"[Software\\\\Hypergryph\\\\Endfield] 1700000456",
		`"Screenmanager Fullscreen mode_h3630240806"=dword:00000001`,
		`"Screenmanager Resolution Width_h182942802"=dword:00000bd0`,
		`"Screenmanager Resolution Height_h2627697771"=dword:000007ac`,
		`"Screenmanager Resolution Window Width_h2524650974"=dword:00000bd0`,
		`"Screenmanager Resolution Window Height_h1684712807"=dword:000007ac`,
		`"Screenmanager Resolution Use Native_h1405027254"=dword:00000001`,
		`"video_full_screen_h1998742411"=dword:00000001`,
		`"video_resolution_width_h583690364"=dword:00000780`,
		`"video_resolution_height_h2517654917"=dword:00000438`,
		`"UnrelatedSetting"=dword:0000002a`,
		"",
	}, "\n")
	if err := os.WriteFile(userReg, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := PrepareScriptingScreenmanager(prefix, EndfieldRegistryKey, "1280x720"); err != nil {
		t.Fatal(err)
	}

	reg, err := loadWineRegistryFile(userReg)
	if err != nil {
		t.Fatal(err)
	}
	sec := reg.getSection(EndfieldRegistryKey, false)
	if sec == nil {
		t.Fatal("Endfield section missing")
	}
	for key, want := range map[string]uint32{
		"Screenmanager Fullscreen mode_h3630240806":          3, // UnityEngine.FullScreenMode.Windowed
		"Screenmanager Resolution Width_h182942802":          1280,
		"Screenmanager Resolution Height_h2627697771":        720,
		"Screenmanager Resolution Window Width_h2524650974":  1280,
		"Screenmanager Resolution Window Height_h1684712807": 720,
		"Screenmanager Resolution Use Native_h1405027254":    0,
		"video_full_screen_h1998742411":                      0,
		"video_resolution_width_h583690364":                  1280,
		"video_resolution_height_h2517654917":                720,
		"UnrelatedSetting":                                   42,
	} {
		entry, ok := sec.values[key]
		if !ok || !entry.isDword || entry.dword != want {
			t.Fatalf("during scripting: %s = %+v, want %d", key, entry, want)
		}
	}

	restored, err := RestorePendingScreenmanager(prefix)
	if err != nil || !restored {
		t.Fatalf("RestorePendingScreenmanager = %v, %v; want true, nil", restored, err)
	}

	regAfter, err := loadWineRegistryFile(userReg)
	if err != nil {
		t.Fatal(err)
	}
	secAfter := regAfter.getSection(EndfieldRegistryKey, false)
	if secAfter == nil {
		t.Fatal("Endfield section missing after restore")
	}
	for key, want := range map[string]uint32{
		"Screenmanager Fullscreen mode_h3630240806":          1,
		"Screenmanager Resolution Width_h182942802":          3024,
		"Screenmanager Resolution Height_h2627697771":        1964,
		"Screenmanager Resolution Window Width_h2524650974":  3024,
		"Screenmanager Resolution Window Height_h1684712807": 1964,
		"Screenmanager Resolution Use Native_h1405027254":    1,
		"video_full_screen_h1998742411":                      1,
		"video_resolution_width_h583690364":                  1920,
		"video_resolution_height_h2517654917":                1080,
		"UnrelatedSetting":                                   42,
	} {
		entry, ok := secAfter.values[key]
		if !ok || !entry.isDword || entry.dword != want {
			t.Fatalf("after restore: %s = %+v, want %d", key, entry, want)
		}
	}
	if _, leaked := secAfter.values[defaultFullscreenKey]; leaked {
		t.Fatalf("temporary fallback key %s was not removed on restore", defaultFullscreenKey)
	}
}

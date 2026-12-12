package wine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pinion/internal/paths"
)

func writeFakeRuntime(t *testing.T, root, id string, withIPC bool) string {
	t.Helper()
	dir := filepath.Join(root, id)
	required := []string{
		"bin/wine", "bin/wineserver", "lib/libMoltenVK.dylib", "libexec/gst-plugin-scanner",
		"lib/wine/x86_64-unix/wine",
		"lib/wine/x86_64-unix/ntdll.so", "lib/wine/x86_64-unix/winemac.so", "lib/wine/x86_64-unix/winevulkan.so",
		"lib/wine/x86_64-windows/ntdll.dll", "lib/wine/x86_64-windows/kernel32.dll", "lib/wine/x86_64-windows/wineboot.exe",
		"lib/wine/x86_64-windows/reg.exe", "lib/wine/x86_64-windows/cmd.exe",
		"lib/wine/x86_64-windows/winevulkan.dll", "lib/wine/x86_64-windows/ntoskrnl.exe", "lib/wine/x86_64-windows/lsass.exe",
		"lib/wine/x86_64-windows/wineusb.sys", "lib/wine/x86_64-unix/wineusb.so",
		"lib/wine/x86_64-unix/winemetal.so", "lib/wine/x86_64-windows/d3d10core.dll",
		"lib/wine/x86_64-windows/d3d11.dll", "lib/wine/x86_64-windows/dxgi.dll", "lib/wine/x86_64-windows/winemetal.dll",
	}
	files := make(map[string]string, len(required))
	for _, rel := range required {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		payload := []byte("stub-" + id + "-" + rel)
		if rel == "lib/wine/x86_64-unix/winemac.so" {
			if withIPC {
				payload = []byte("\xcf\xfa\xed\xfe\x00FINEWINE_AUTOMATION_DIR\x00FINEWINE_AUTOMATION_EXES\x00")
			} else {
				payload = []byte("\xcf\xfa\xed\xfe\x00pre-ipc-winemac-driver")
			}
		}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(rel, "bin/") || strings.HasPrefix(rel, "libexec/") || rel == "lib/wine/x86_64-unix/wine" {
			mode = 0o755
		}
		if err := os.WriteFile(full, payload, mode); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(payload)
		files[rel] = hex.EncodeToString(sum[:])
	}
	for _, sub := range []string{"share/wine", "share/wine/nls", "lib/gstreamer-deps", "lib/gstreamer-1.0"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := manifest{
		Schema:       1,
		ID:           id,
		Architecture: "x86_64",
		Backends:     []string{"dxmt", "vulkan"},
		Files:        files,
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runtime.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEnvironmentScrubsInheritedAutomationVars(t *testing.T) {
	t.Setenv("FINEWINE_AUTOMATION_DIR", "/tmp/leaked")
	t.Setenv("FINEWINE_AUTOMATION_EXES", "Endfield.exe")
	t.Setenv("FINEWINE_PREFILL_DIAGNOSTICS", "1")

	rt := Runtime{Root: "/tmp/runtime-r5", id: "finewine-26.3-1.2.5-r5"}
	opts := LaunchOptions{Backend: "vulkan", WineDebug: true}
	normalCmd, err := rt.Command("/tmp/prefix", "/tmp/game/Endfield.exe", []string{"-force-vulkan"}, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range normalCmd.Env {
		if strings.HasPrefix(kv, "FINEWINE_") {
			t.Fatalf("normal Command leaked automation env: %s", kv)
		}
	}

	scriptCmd, err := rt.CommandWithEnv("/tmp/prefix", "/tmp/game/Endfield.exe", nil, []string{
		"FINEWINE_AUTOMATION_DIR=/tmp/fw-501",
		"FINEWINE_AUTOMATION_EXES=Endfield.exe",
	}, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	foundDir, foundExes := false, false
	for _, kv := range scriptCmd.Env {
		if kv == "FINEWINE_AUTOMATION_DIR=/tmp/leaked" || strings.HasPrefix(kv, "FINEWINE_PREFILL_") {
			t.Fatalf("CommandWithEnv leaked inherited env: %s", kv)
		}
		if kv == "FINEWINE_AUTOMATION_DIR=/tmp/fw-501" {
			foundDir = true
		}
		if kv == "FINEWINE_AUTOMATION_EXES=Endfield.exe" {
			foundExes = true
		}
	}
	if !foundDir || !foundExes {
		t.Fatalf("CommandWithEnv missing automation vars: dir=%v exes=%v", foundDir, foundExes)
	}
}

func TestDiscoverAutomationResolvesSiblingR5BesideCurrentR4(t *testing.T) {
	dataRoot := t.TempDir()
	runtimeRoot := filepath.Join(dataRoot, "Runtime")
	t.Setenv(paths.DataRootEnvironment, dataRoot)
	t.Setenv(AutomationRuntimeEnvironment, "")

	writeFakeRuntime(t, runtimeRoot, "finewine-26.3-1.2.5-r4", false)
	writeFakeRuntime(t, runtimeRoot, "finewine-26.3-1.2.5-r5", true)
	if err := os.Symlink("finewine-26.3-1.2.5-r4", filepath.Join(runtimeRoot, "current")); err != nil {
		t.Fatal(err)
	}

	// Normal Play Discover still returns r4 (current).
	normalRT, err := Discover(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if normalRT.ID() != "finewine-26.3-1.2.5-r4" {
		t.Fatalf("Discover() = %q, want r4", normalRT.ID())
	}

	// Automation Discover automatically finds coexisting r5.
	autoRT, err := DiscoverAutomation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if autoRT.ID() != "finewine-26.3-1.2.5-r5" {
		t.Fatalf("DiscoverAutomation() = %q, want r5", autoRT.ID())
	}

	// Natural revision sorting picks r10 over r5 when both are IPC-capable.
	writeFakeRuntime(t, runtimeRoot, "finewine-26.3-1.2.5-r10", true)
	autoRT, err = DiscoverAutomation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if autoRT.ID() != "finewine-26.3-1.2.5-r10" {
		t.Fatalf("DiscoverAutomation() = %q, want r10", autoRT.ID())
	}
}

func TestDiscoverAutomationRejectsPreIPCRuntimeOnly(t *testing.T) {
	dataRoot := t.TempDir()
	runtimeRoot := filepath.Join(dataRoot, "Runtime")
	t.Setenv(paths.DataRootEnvironment, dataRoot)
	t.Setenv(AutomationRuntimeEnvironment, "")

	r4Dir := writeFakeRuntime(t, runtimeRoot, "finewine-26.3-1.2.5-r4", false)
	if err := os.Symlink("finewine-26.3-1.2.5-r4", filepath.Join(runtimeRoot, "current")); err != nil {
		t.Fatal(err)
	}

	if _, err := DiscoverAutomation(t.Context()); !errors.Is(err, ErrAutomationRuntimeUnavailable) {
		t.Fatalf("DiscoverAutomation() error = %v, want ErrAutomationRuntimeUnavailable", err)
	}

	// Explicit override pointing to pre-IPC runtime must also be rejected.
	t.Setenv(AutomationRuntimeEnvironment, r4Dir)
	if _, err := DiscoverAutomation(t.Context()); !errors.Is(err, ErrAutomationRuntimeUnavailable) {
		t.Fatalf("DiscoverAutomation(pre-IPC override) error = %v, want ErrAutomationRuntimeUnavailable", err)
	}

	// Explicit override pointing to valid IPC runtime succeeds.
	r5Dir := writeFakeRuntime(t, t.TempDir(), "finewine-26.3-1.2.5-r5", true)
	t.Setenv(AutomationRuntimeEnvironment, r5Dir)
	got, err := DiscoverAutomation(t.Context())
	if err != nil || got.ID() != "finewine-26.3-1.2.5-r5" {
		t.Fatalf("DiscoverAutomation(r5 override) = %q, %v; want r5", got.ID(), err)
	}
}

package wine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func installInspector(t *testing.T, r Runtime, script string) {
	t.Helper()
	dir := filepath.Join(r.Root, "libexec")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gst-inspect-1.0"), []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareGStreamerRegistry(t *testing.T) {
	r, prefix := readyPrefix(t, "dxmt", "y")
	registry := filepath.Join(prefix, ".gryph-gstreamer-registry-x86_64.bin")
	const script = `echo "$# $*"
echo "$WINEPREFIX"
echo "$GST_PLUGIN_SCANNER_1_0"
echo "$GST_PLUGIN_PATH_1_0"
printf '\000%s/plugin.dylib\000' "$GST_PLUGIN_SYSTEM_PATH_1_0" > "$GST_REGISTRY_1_0"
`
	prepare := func(warm bool) {
		t.Helper()
		var output strings.Builder
		if err := r.Prepare(t.Context(), prefix, LaunchOptions{Backend: "dxmt"}, &output); err != nil {
			t.Fatal(err)
		}
		plugins := filepath.Join(r.Root, "lib", "gstreamer-1.0")
		want := ""
		if warm {
			want = "2 --gst-disable-registry-fork --version\n" + prefix + "\n" + r.Root + "/libexec/gst-plugin-scanner\n" + plugins + "\n"
		}
		if output.String() != want || prefixFile(t, prefix, filepath.Base(registry)) != "\x00"+plugins+"/plugin.dylib\x00" {
			t.Fatalf("unexpected inspector output %q or registry for %s", output.String(), plugins)
		}
	}
	installInspector(t, r, script)
	prepare(true)
	prepare(false)
	r.Root = t.TempDir()
	installInspector(t, r, script)
	prepare(true)
	if err := os.Truncate(registry, 0); err != nil {
		t.Fatal(err)
	}
	prepare(true)
}

func TestPrepareGStreamerFailure(t *testing.T) {
	r, prefix := readyPrefix(t, "dxmt", "y")
	check := func(want string) {
		t.Helper()
		var output strings.Builder
		if err := r.Prepare(t.Context(), prefix, LaunchOptions{Backend: "dxmt"}, &output); err != nil || !strings.Contains(output.String(), want) {
			t.Fatalf("expected logged %q, got %q, err = %v", want, output.String(), err)
		}
	}
	check("gst-inspect-1.0")
	installInspector(t, r, "exit 7")
	check("exit status 7")
}

type cancelOnOutput struct{ cancel context.CancelFunc }

func (w cancelOnOutput) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestPrepareGStreamerCancellation(t *testing.T) {
	r, prefix := readyPrefix(t, "dxmt", "y")
	installInspector(t, r, "echo started\nwhile :; do :; done")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := r.Prepare(ctx, prefix, LaunchOptions{Backend: "dxmt"}, &cancelOnOutput{cancel})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func readyPrefix(t *testing.T, backend, retina string) (Runtime, string) {
	t.Helper()
	r := Runtime{Root: t.TempDir(), id: "r4"}
	prefix := t.TempDir()
	profile := prefixProfile{Schema: 2, Ready: true, RuntimeID: r.id, Backend: backend, RetinaMode: retina}
	if err := writeProfile(filepath.Join(prefix, "gryph-prefix.json"), profile); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"system.reg", "user.reg", "drive_c/user.txt", "drive_c/windows/system32/cmd.exe",
		"drive_c/windows/system32/reg.exe", "drive_c/windows/system32/ntdll.dll",
		"drive_c/windows/system32/drivers/wineusb.sys", "drive_c/windows/inf/wineusb.inf",
	} {
		path := filepath.Join(prefix, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(prefix, "dosdevices"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(prefix, "dosdevices/z:")); err != nil {
		t.Fatal(err)
	}
	return r, prefix
}

func prefixFile(t *testing.T, prefix, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(prefix, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLegacyReadyWithBusyServer(t *testing.T) {
	// POSIX record locks are visible only to other processes.
	if prefix := os.Getenv("PINION_TEST_BUSY_PREFIX"); prefix != "" {
		wineServerRoot = filepath.Join(prefix, "servers")
		if err := idlePrefix(prefix); err != ErrPrefixBusy {
			t.Fatalf("server lock is not held: %v", err)
		}
		r := Runtime{Root: t.TempDir(), id: "r4"}
		if err := r.Prepare(t.Context(), prefix, LaunchOptions{Backend: "dxmt"}, nil); err != nil {
			t.Fatal(err)
		}
		for _, opts := range []LaunchOptions{{Backend: "vulkan"}, {Backend: "dxmt", RetinaMode: new(false)}} {
			if err := r.Prepare(t.Context(), prefix, opts, nil); err != ErrPrefixBusy {
				t.Fatalf("busy graphics migration: %v", err)
			}
		}
		return
	}
	_, prefix := readyPrefix(t, "dxmt", "")
	before := prefixFile(t, prefix, "gryph-prefix.json")
	marker := filepath.Join(prefix, "gryph-prefix.json")
	original, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	var stat syscall.Stat_t
	if err := syscall.Stat(prefix, &stat); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(prefix, "servers", fmt.Sprintf("server-%x-%x", uint64(stat.Dev), uint64(stat.Ino)))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Len: 1}
	if err := syscall.FcntlFlock(file.Fd(), syscall.F_SETLK, &lock); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLegacyReadyWithBusyServer$")
	cmd.Env = append(os.Environ(), "PINION_TEST_BUSY_PREFIX="+prefix)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("legacy fast path: %v\n%s", err, out)
	}
	after, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(original, after) || prefixFile(t, prefix, "gryph-prefix.json") != before {
		t.Fatal("legacy ready marker changed")
	}
}

func TestBackendMigration(t *testing.T) {
	r, prefix := readyPrefix(t, "vulkan", "")
	for _, backend := range []string{"dxmt", "vulkan"} {
		if err := r.Prepare(t.Context(), prefix, LaunchOptions{Backend: backend}, nil); err != nil {
			t.Fatal(err)
		}
		var got prefixProfile
		if err := json.Unmarshal([]byte(prefixFile(t, prefix, "gryph-prefix.json")), &got); err != nil {
			t.Fatal(err)
		}
		want := prefixProfile{Schema: 2, Ready: true, RuntimeID: r.id, Backend: backend, RetinaMode: "y"}
		if got != want {
			t.Fatalf("marker = %+v, want %+v", got, want)
		}
		for _, name := range []string{"drive_c/user.txt", "system.reg", "user.reg"} {
			if prefixFile(t, prefix, name) != name {
				t.Fatalf("migration changed %s", name)
			}
		}
	}
}

func TestMigrationRefusals(t *testing.T) {
	r, prefix := readyPrefix(t, "vulkan", "y")
	before := prefixFile(t, prefix, "gryph-prefix.json")
	lock, err := os.Create(filepath.Join(prefix, ".gryph-prepare.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(errors.Join(err, lock.Close()))
	}
	opts := LaunchOptions{Backend: "dxmt"}
	err = r.Prepare(t.Context(), prefix, opts, nil)
	if closeErr := lock.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != ErrPrefixBusy || prefixFile(t, prefix, "gryph-prefix.json") != before || prefixFile(t, prefix, "user.reg") != "user.reg" {
		t.Fatalf("busy migration: %v", err)
	}
	for _, name := range []string{"dosdevices/z:", "system.reg"} {
		if err := os.Remove(filepath.Join(prefix, name)); err != nil {
			t.Fatal(err)
		}
		if err := r.Prepare(t.Context(), prefix, opts, nil); !errors.Is(err, os.ErrNotExist) || prefixFile(t, prefix, "gryph-prefix.json") != before {
			t.Fatalf("missing %s migration: %v", name, err)
		}
	}
	if err := idlePrefix(filepath.Join(prefix, "missing")); err != syscall.ENOENT {
		t.Fatalf("idlePrefix stat error = %v", err)
	}
}

func TestCorruptPrefixGraphics(t *testing.T) {
	for _, tc := range []struct{ backend, retina string }{{"", "y"}, {"opengl", "n"}, {"dxmt", "x"}} {
		r, prefix := readyPrefix(t, tc.backend, tc.retina)
		before := prefixFile(t, prefix, "gryph-prefix.json")
		err := r.Prepare(t.Context(), prefix, LaunchOptions{Backend: "dxmt"}, nil)
		if err == nil || errors.Is(err, os.ErrNotExist) || prefixFile(t, prefix, "gryph-prefix.json") != before {
			t.Fatalf("corrupt marker %s: %v", before, err)
		}
	}
}

func TestRetinaMigration(t *testing.T) {
	for _, desired := range []string{"n", "y"} {
		current := "y"
		if desired == "y" {
			current = "n"
		}
		commands := prepareCommands(false, false, desired)
		want := []string{"reg.exe", "add", `HKCU\Software\Wine\Mac Driver`, "/v", "RetinaMode", "/t", "REG_SZ", "/d", desired, "/f"}
		if len(commands) != 1 || !slices.Equal(commands[0], want) {
			t.Fatalf("Retina migration commands = %v", commands)
		}
		found := false
		for _, query := range expectedRegistry(desired) {
			if query.name == "RetinaMode" && query.key == want[2] && query.expected == desired {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing RetinaMode verification for %s", desired)
		}
		r, prefix := readyPrefix(t, "dxmt", current)
		var pending prefixProfile
		if err := json.Unmarshal([]byte(prefixFile(t, prefix, "gryph-prefix.json")), &pending); err != nil {
			t.Fatal(err)
		}
		pending.RetinaPending = true
		for _, target := range []string{desired, desired, current} {
			opts := LaunchOptions{Backend: "dxmt", RetinaMode: new(target == "y")}
			err := r.Prepare(t.Context(), prefix, opts, nil)
			if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "reg.exe") {
				t.Fatalf("expected missing Wine during reg.exe: %v", err)
			}
			var got prefixProfile
			if err := json.Unmarshal([]byte(prefixFile(t, prefix, "gryph-prefix.json")), &got); err != nil {
				t.Fatal(err)
			}
			if got != pending || prefixFile(t, prefix, "drive_c/user.txt") != "drive_c/user.txt" {
				t.Fatalf("failed Retina change: marker %+v, want %+v and preserved user files", got, pending)
			}
		}
	}
}

func TestInterruptedRuntimeUpgradeWithRetina(t *testing.T) {
	old, prefix := readyPrefix(t, "vulkan", "y")
	next := Runtime{Root: t.TempDir(), id: "r5"}
	opts := LaunchOptions{Backend: "dxmt", RetinaMode: new(false)}
	want := prefixProfile{Schema: 2, Backend: "vulkan", RetinaMode: "y", RuntimeID: old.id, PendingRuntimeID: next.id}
	for range 2 {
		err := next.Prepare(t.Context(), prefix, opts, nil)
		if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "wineboot.exe") {
			t.Fatalf("expected missing Wine during upgrade: %v", err)
		}
		var pending prefixProfile
		if err := json.Unmarshal([]byte(prefixFile(t, prefix, "gryph-prefix.json")), &pending); err != nil {
			t.Fatal(err)
		}
		if pending != want {
			t.Fatalf("interrupted upgrade marker = %+v, want %+v", pending, want)
		}
		if err := old.Prepare(t.Context(), prefix, LaunchOptions{Backend: "vulkan"}, nil); err == nil || !strings.Contains(err.Error(), next.id) {
			t.Fatalf("expected refusal requiring r5: %v", err)
		}
	}
	commands := prepareCommands(true, true, "n")
	if !slices.Equal(commands[0], []string{"wineboot.exe", "--update"}) || !slices.Equal(commands[len(commands)-1], prepareCommands(false, false, "n")[0]) {
		t.Fatalf("upgrade must update and apply RetinaMode=n: %v", commands)
	}
}

func TestResumeThroughPendingRuntime(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PINION_DATA_ROOT", root)
	_, prefix := readyPrefix(t, "dxmt", "y")
	marker := filepath.Join(prefix, "gryph-prefix.json")
	if err := writeProfile(marker, prefixProfile{Schema: 2, RuntimeID: "r1", PendingRuntimeID: "r2", Backend: "dxmt"}); err != nil {
		t.Fatal(err)
	}
	before := prefixFile(t, prefix, "gryph-prefix.json")
	managed := filepath.Join(root, "Runtime")
	next := Runtime{Root: filepath.Join(managed, "r3"), id: "r3"}
	lock, err := os.Create(filepath.Join(root, "arknights-launch.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	opts := LaunchOptions{Backend: "dxmt", GameLock: lock}
	refused := func() {
		err := next.Prepare(t.Context(), prefix, opts, nil)
		if err == nil || !strings.Contains(err.Error(), "请先恢复 r2") || prefixFile(t, prefix, "gryph-prefix.json") != before {
			t.Fatalf("pending marker: %v", err)
		}
	}
	refused()
	outside := writeFakeRuntime(t, t.TempDir(), "r2", false)
	if err := os.Mkdir(managed, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(managed, "r2")
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	refused()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"r2", "r3"} {
		dir := writeFakeRuntime(t, managed, id, false)
		var m manifest
		if err := json.Unmarshal([]byte(prefixFile(t, dir, "runtime.json")), &m); err != nil {
			t.Fatal(err)
		}
		for rel, script := range map[string]string{
			"bin/wineserver": "#!/bin/sh\nexit 0\n",
			"bin/wine": `#!/bin/sh
if [ "$1" = wineboot.exe ]; then echo ` + id + ` >> "$WINEPREFIX/order"; fi
if [ "$2" = query ]; then
case "$5" in Version) value=win11;; RetinaMode) value=y;; *) value=builtin;; esac
echo "$5 REG_SZ $value"
fi
`,
		} {
			if err := os.WriteFile(filepath.Join(dir, rel), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			m.Files[rel] = fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "runtime.json"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := next.Prepare(t.Context(), prefix, LaunchOptions{Backend: "dxmt"}, nil); err == nil || prefixFile(t, prefix, "gryph-prefix.json") != before {
		t.Fatal("probe resumed pending migration")
	}
	key := testChannel(t)
	r := testRelease("r2")
	r.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(prefixFile(t, dir, "runtime.json"))))
	if _, err := acceptChannel(t.Context(), managed, testEnvelope(t, key, 1, r)); err != nil {
		t.Fatal(err)
	}
	state, _, err := readChannelState(managed)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveCompatibility(managed, "r2", state); err != nil {
		t.Fatal(err)
	}
	if err := next.Prepare(WithAppVersion(t.Context(), "0.3.2"), prefix, opts, nil); err == nil || prefixFile(t, prefix, "gryph-prefix.json") != before {
		t.Fatal("incompatible pending upgraded")
	}
	if err := next.Prepare(WithAppVersion(t.Context(), "0.4.0"), prefix, opts, nil); err != nil {
		t.Fatal(err)
	}
	var final prefixProfile
	if err := json.Unmarshal([]byte(prefixFile(t, prefix, "gryph-prefix.json")), &final); err != nil {
		t.Fatal(err)
	}
	if !final.Ready || final.RuntimeID != "r3" || final.PendingRuntimeID != "" || prefixFile(t, prefix, "order") != "r2\nr3\n" || prefixFile(t, prefix, "drive_c/user.txt") != "drive_c/user.txt" {
		t.Fatal(final)
	}
}

func TestLaunchEnvironment(t *testing.T) {
	for _, key := range []string{"AWS_TEST_VAR", "R2_TEST_VAR"} {
		t.Setenv(key, "external")
		if slices.Contains((Runtime{}).baseEnvironment(t.TempDir(), ""), key+"=external") {
			t.Errorf("%s leaked", key)
		}
	}
	for _, key := range []string{"DXMT_CONFIG", "DXMT_ENABLE_NVEXT", "DXMT_EXTERNAL", "MTL_HUD_ENABLED", "MTL_EXTERNAL", "MVK_EXTERNAL", "WINEDEBUG"} {
		t.Setenv(key, "external")
	}
	r := Runtime{Root: t.TempDir()}
	prefix := t.TempDir()
	check := func(env, want []string) {
		t.Helper()
		var got []string
		for _, entry := range env {
			if strings.HasPrefix(entry, "DXMT_") || strings.HasPrefix(entry, "MTL_") || strings.HasPrefix(entry, "MVK_") || strings.HasPrefix(entry, "WINEDEBUG=") {
				got = append(got, entry)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("env = %v, want %v", got, want)
		}
		for _, entry := range []string{"WINEPREFIX=" + prefix, "WINEMSYNC=1", "ROSETTA_ADVERTISE_AVX=1"} {
			if !slices.Contains(env, entry) {
				t.Fatalf("missing %s", entry)
			}
		}
	}
	check(r.baseEnvironment(prefix, "err+all,fixme-all"), []string{"WINEDEBUG=err+all,fixme-all"})
	for _, tc := range []struct {
		opts LaunchOptions
		want []string
	}{
		{LaunchOptions{Backend: "dxmt", FrameCap: 120, MetalFX: "off"}, []string{"DXMT_CONFIG=d3d11.preferredMaxFrameRate=120", "WINEDEBUG=-all"}},
		{LaunchOptions{Backend: "dxmt"}, []string{"WINEDEBUG=-all"}},
		{LaunchOptions{Backend: "dxmt", FrameCap: 60, MetalFX: "spatial", MetalHUD: true}, []string{"DXMT_CONFIG=d3d11.preferredMaxFrameRate=60", "DXMT_METALFX_SPATIAL_SWAPCHAIN=1", "MTL_HUD_ENABLED=1", "WINEDEBUG=-all"}},
		{LaunchOptions{Backend: "dxmt", MetalFX: "nvext", WineDebug: true}, []string{"DXMT_ENABLE_NVEXT=1", "WINEDEBUG=err+all,fixme-all"}},
		{LaunchOptions{Backend: "vulkan", FrameCap: 120, MetalFX: "spatial", MetalHUD: true}, []string{"MTL_HUD_ENABLED=1", "WINEDEBUG=-all"}},
		{LaunchOptions{Backend: "vulkan", MetalFX: "nvext"}, []string{"WINEDEBUG=-all"}},
	} {
		cmd, err := r.Command(prefix, "game.exe", nil, tc.opts, nil)
		if err != nil {
			t.Fatal(err)
		}
		check(cmd.Env, tc.want)
	}
}

func TestInvalidLaunchOptions(t *testing.T) {
	r := Runtime{Root: t.TempDir(), id: "test"}
	prefix := filepath.Join(t.TempDir(), "missing")
	for _, opts := range []LaunchOptions{
		{}, {Backend: "opengl"}, {Backend: "dxmt", FrameCap: -1}, {Backend: "vulkan", FrameCap: 90},
		{Backend: "dxmt", MetalFX: "dlss"}, {Backend: "vulkan", MetalFX: "other"},
	} {
		if _, err := r.Command(prefix, "game.exe", nil, opts, nil); err == nil {
			t.Errorf("Command accepted %+v", opts)
		}
		if err := r.Prepare(t.Context(), prefix, opts, nil); err == nil {
			t.Errorf("Prepare accepted %+v", opts)
		}
	}
	if _, err := os.Stat(prefix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid options touched prefix: %v", err)
	}
}

func TestLaunchLogSummary(t *testing.T) {
	opts := LaunchOptions{Backend: "dxmt", FrameCap: 120}
	if got := opts.LogSummary("-force-d3d11"); got != "backend=dxmt arg=-force-d3d11 frame_cap=120 metalfx=off retina=y metal_hud=false winedebug=-all" {
		t.Fatal(got)
	}
	opts = LaunchOptions{Backend: "vulkan", FrameCap: 120, MetalFX: "spatial", RetinaMode: new(false), MetalHUD: true, WineDebug: true}
	if got := opts.LogSummary("-force-vulkan"); got != "backend=vulkan arg=-force-vulkan frame_cap=0 metalfx=off retina=n metal_hud=true winedebug=err+all,fixme-all" {
		t.Fatal(got)
	}
}

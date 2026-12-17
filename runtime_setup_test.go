package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/paths"
	"pinion/internal/wine"
)

func TestMandatorySelectionAfterDamageOrPause(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	t.Setenv(paths.DataRootEnvironment, root)
	digest := strings.Repeat("1", 64)
	d := wine.PackageDescriptor{Schema: 1, ID: "r3", Archive: wine.PackageArchiveName, Size: 100, UnpackedSize: 200, SHA256: digest, ManifestSHA256: digest}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, wine.PackageDescriptorName), data, 0600); err != nil {
		t.Fatal(err)
	}
	// An invalid app version guarantees that no request leaves the test.
	r := runtimeSetup{version: "invalid"}
	opts := wine.ProvisionOptions{ResourcesDir: dir}
	if err := r.mandatoryTarget(t.Context(), &opts); err != nil || opts.RemoteTarget != nil || opts.ChannelError == nil {
		t.Fatal("cold fallback", opts, err)
	}
	t.Run("pinned", func(t *testing.T) {
		pinned := &wine.ChannelTarget{}
		opts := wine.ProvisionOptions{ResourcesDir: dir, RemoteTarget: pinned}
		if err := r.mandatoryTarget(t.Context(), &opts); err == nil || opts.RemoteTarget != pinned {
			t.Fatal("lost signed target after failed check", opts, err)
		}
	})
	t.Run("offline after competing install", func(t *testing.T) {
		base := t.TempDir()
		t.Setenv(paths.DataRootEnvironment, base)
		root := filepath.Join(base, "Runtime")
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		lock, err := os.OpenFile(filepath.Join(root, ".install.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		pinned := &wine.ChannelTarget{}
		opts := wine.ProvisionOptions{ResourcesDir: dir, RemoteTarget: pinned}
		got, err := wine.Provision(t.Context(), opts, nil)
		if closeErr := lock.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if !errors.Is(err, wine.ErrProvisionBusy) {
			t.Fatal(err)
		}
		setup := runtimeSetup{screen: app.New(), version: r.version, target: pinned}
		setup.finish(false, nil, got, runtimeProgress{}, err)
		if setup.target != pinned {
			t.Fatal("lost signed target on busy lock")
		}

		writeSetupRuntime(t, root, d.ID)
		if current, err := wine.Discover(t.Context()); err != nil || current.ID() != d.ID {
			t.Fatal(current, err)
		}
		opts.RemoteTarget = setup.target
		err = setup.mandatoryTarget(t.Context(), &opts)
		if err != nil || opts.RemoteTarget != nil {
			t.Fatalf("ready local runtime still requires channel: %v %v", opts.RemoteTarget, err)
		}
		if got, err := wine.Provision(t.Context(), opts, nil); err != nil || got.ID() != d.ID {
			t.Fatal(got, err)
		}
	})
	t.Run("damage", func(t *testing.T) {
		if err := os.Mkdir(filepath.Join(root, "Runtime"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("missing", filepath.Join(root, "Runtime", "current")); err != nil {
			t.Fatal(err)
		}
		opts := wine.ProvisionOptions{ResourcesDir: dir}
		if err := r.mandatoryTarget(t.Context(), &opts); err != nil {
			t.Fatal("damage short-circuited channel selection", err)
		}
		if _, err := wine.Provision(t.Context(), opts, nil); !errors.Is(err, wine.ErrRuntimeDamaged) {
			t.Fatal(err)
		}
	})
}

func writeSetupRuntime(t *testing.T, root, id string) {
	t.Helper()
	version := filepath.Join(root, id)
	files := make(map[string]string)
	for _, name := range []string{
		"bin/wine", "bin/wineserver", "lib/libMoltenVK.dylib", "libexec/gst-plugin-scanner",
		"lib/wine/x86_64-unix/wine", "lib/wine/x86_64-unix/ntdll.so", "lib/wine/x86_64-unix/winemac.so",
		"lib/wine/x86_64-unix/winevulkan.so", "lib/wine/x86_64-unix/wineusb.so", "lib/wine/x86_64-unix/winemetal.so",
		"lib/wine/x86_64-windows/ntdll.dll", "lib/wine/x86_64-windows/kernel32.dll", "lib/wine/x86_64-windows/wineboot.exe",
		"lib/wine/x86_64-windows/reg.exe", "lib/wine/x86_64-windows/cmd.exe", "lib/wine/x86_64-windows/winevulkan.dll",
		"lib/wine/x86_64-windows/ntoskrnl.exe", "lib/wine/x86_64-windows/lsass.exe", "lib/wine/x86_64-windows/wineusb.sys",
		"lib/wine/x86_64-windows/d3d10core.dll", "lib/wine/x86_64-windows/d3d11.dll", "lib/wine/x86_64-windows/dxgi.dll",
		"lib/wine/x86_64-windows/winemetal.dll",
		"share/wine/mono/mono", "share/wine/gecko/gecko", "lib/gstreamer-deps/deps", "lib/gstreamer-1.0/gst",
	} {
		path := filepath.Join(version, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0700); err != nil {
			t.Fatal(err)
		}
		files[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
	}
	if err := os.MkdirAll(filepath.Join(version, "share/wine/nls"), 0700); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]any{"schema": 1, "id": id, "architecture": "x86_64", "backends": []string{"dxmt", "vulkan"}, "files": files})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(version, "runtime.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(id, filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
}

func TestOptionalCurrentDamageDisablesLaunch(t *testing.T) {
	r := runtimeSetup{screen: app.New(), ctx: t.Context(), target: &wine.ChannelTarget{}}
	r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
	r.publishUpdate(app.RuntimeUpdateState{Stage: "starting", ID: "r4"})
	damage := &wine.RuntimeDamageError{Kind: wine.DamageCurrent, TargetID: "r3", Reason: os.ErrInvalid}
	r.finish(true, nil, wine.Runtime{}, runtimeProgress{}, damage)
	if r.screen.RuntimeReady() || !r.state.Damaged || r.remote.Stage != "" || r.target == nil {
		t.Fatal("S6 must block launch and keep the reinstall target", r.state, r.remote)
	}
	r.finish(false, damage, wine.Runtime{}, runtimeProgress{state: app.RuntimeState{Stage: "downloading"}}, context.Canceled)
	if r.screen.RuntimeReady() || r.state.Stage != "paused" {
		t.Fatal(r.state)
	}
}

func TestIncompatibleUpdateReleasesTarget(t *testing.T) {
	r := runtimeSetup{screen: app.New(), ctx: t.Context(), target: &wine.ChannelTarget{}}
	r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
	r.publishUpdate(app.RuntimeUpdateState{Stage: "starting", ID: "r4"})
	r.finish(true, nil, wine.Runtime{}, runtimeProgress{}, wine.ErrRuntimeIncompatible)
	if r.target != nil || r.remote.Stage != "withdrawn" || !r.screen.RuntimeReady() {
		t.Fatal(r.remote)
	}
}

func TestPauseAgainDuringPreflight(t *testing.T) {
	for _, optional := range []bool{false, true} {
		r := runtimeSetup{screen: app.New(), ctx: t.Context(), target: &wine.ChannelTarget{}}
		if optional {
			r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
			r.publishUpdate(app.RuntimeUpdateState{Stage: "downloading", ID: "r4"})
		}
		r.finish(optional, nil, wine.Runtime{}, runtimeProgress{downloaded: 7, total: 100}, context.Canceled)
		r.show(optional, app.RuntimeState{Stage: "pausing"})
		r.finish(optional, nil, wine.Runtime{}, runtimeProgress{}, context.Canceled)
		done, total := r.state.DoneBytes, r.state.TotalBytes
		if optional {
			done, total = r.remote.DoneBytes, r.remote.TotalBytes
		}
		if done != 7 || total != 100 {
			t.Errorf("optional=%t: %d/%d", optional, done, total)
		}
		r.finish(optional, nil, wine.Runtime{}, runtimeProgress{total: 400}, context.Canceled)
		r.finish(optional, nil, wine.Runtime{}, runtimeProgress{}, context.Canceled)
		if optional && (r.remote.DoneBytes != 0 || r.remote.TotalBytes != 400) || !optional && (r.state.DoneBytes != 0 || r.state.TotalBytes != 400) {
			t.Fatal("old delta bytes carried into full download")
		}
		r.target = &wine.ChannelTarget{}
		r.finish(optional, nil, wine.Runtime{}, runtimeProgress{}, context.Canceled)
		if r.remote.TotalBytes != 0 || r.state.TotalBytes != 0 {
			t.Fatal("old progress carried into new target")
		}
	}
}

func TestRuntimePauseAfterFailedResume(t *testing.T) {
	for _, optional := range []bool{false, true} {
		t.Run(fmt.Sprintf("optional=%t", optional), func(t *testing.T) {
			pinned := &wine.ChannelTarget{}
			r := runtimeSetup{screen: app.New(), ctx: t.Context(), target: pinned}
			if optional {
				r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
				r.publishUpdate(app.RuntimeUpdateState{Stage: "starting", ID: "r4"})
			}
			pause := func(done, total int64) {
				t.Helper()
				r.finish(optional, nil, wine.Runtime{}, runtimeProgress{}, context.Canceled)
				stage, n, size := r.state.Stage, r.state.DoneBytes, r.state.TotalBytes
				if optional {
					stage, n, size = r.remote.Stage, r.remote.DoneBytes, r.remote.TotalBytes
				}
				if stage != "paused" || n != done || size != total || r.target != pinned {
					t.Errorf("pause after retry: %s %d/%d, want %d/%d", stage, n, size, done, total)
				}
			}
			r.finish(optional, nil, wine.Runtime{}, runtimeProgress{downloaded: 7, total: 100}, context.Canceled)
			for _, done := range []int64{7, 13} {
				var progress runtimeProgress
				progress.accept(wine.ProvisionProgress{Stage: "downloading", Completed: done, Total: 100}, time.Now())
				r.finish(optional, nil, wine.Runtime{}, progress, errors.New("HTTP 404"))
				pause(done, 100)
				r.finish(optional, nil, wine.Runtime{}, runtimeProgress{}, wine.ErrChannelRollback)
				pause(done, 100)
			}
			r.finish(optional, nil, wine.Runtime{}, runtimeProgress{downloaded: 100, total: 100}, wine.ErrCorruptDownloadRemoved)
			pause(0, 0)
			r.finish(optional, nil, wine.Runtime{}, runtimeProgress{downloaded: 7, total: 100}, context.Canceled)
			r.finish(optional, nil, wine.Runtime{}, runtimeProgress{}, wine.ErrCorruptDownloadRemoved)
			pause(0, 0)
		})
	}
}

func TestRuntimeResetFailureReleasesInvalidTarget(t *testing.T) {
	for _, optional := range []bool{false, true} {
		for _, cause := range []error{wine.ErrReleaseWithdrawn, wine.ErrRuntimeIncompatible} {
			r := runtimeSetup{screen: app.New(), ctx: t.Context(), target: &wine.ChannelTarget{}}
			prior := &wine.RuntimeDamageError{Kind: wine.DamageCurrent, TargetID: "r4", Reason: os.ErrInvalid}
			if optional {
				prior.Kind = wine.DamageVersion
				r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
			}
			r.finish(optional, prior, wine.Runtime{}, runtimeProgress{}, cause)
			want := "无法重置损坏的运行环境：" + cause.Error()
			if r.target != nil || r.damage != nil || r.screen.RuntimeReady() != optional {
				t.Fatalf("invalid target retained or readiness changed: %v %v", r.state, r.remote)
			}
			if optional {
				if r.remote.Stage != "withdrawn" || r.remote.Error != want {
					t.Errorf("optional reset: %v, want %q", r.remote, want)
				}
			} else if r.state.Stage != "failed" || r.state.Error != want {
				t.Errorf("mandatory reset: %v, want %q", r.state, want)
			}
		}
	}
}

func TestRuntimeProgressAndPause(t *testing.T) {
	var p runtimeProgress
	now := time.Now()
	frame := func(stage string, n, total int64, want bool) {
		t.Helper()
		v := wine.ProvisionProgress{Stage: stage, Completed: n, Total: total}
		if stage == "fallback" {
			v.Message = "fallback reason"
		}
		if p.accept(v, now) != want {
			t.Fatalf("frame %s %d/%d", stage, n, total)
		}
	}
	frame("downloading", 0, 10, true)
	frame("downloading", 7, 10, false)
	r := runtimeSetup{screen: app.New(), ctx: t.Context()}
	r.finish(false, nil, wine.Runtime{}, p, context.Canceled)
	if r.state.Stage != "paused" || r.state.DoneBytes != 7 || r.state.TotalBytes != 10 {
		t.Fatal(r.state)
	}
	frame("downloading", 10, 10, true)
	frame("extracting", 0, 40, true)
	frame("copying", 1, 80, true)
	frame("copying", 80, 80, true)
	frame("fallback", 0, 100, true)
	frame("downloading", 0, 100, true)
	frame("downloading", 22, 100, false)
	frame("verifying", 5, 100, true)
	r.finish(false, nil, wine.Runtime{}, p, context.Canceled)
	if r.state.DoneBytes != 22 || r.state.TotalBytes != 100 || r.state.Message != "fallback reason" {
		t.Fatal(r.state)
	}
}

func TestRuntimeMutualExclusion(t *testing.T) {
	r := runtimeSetup{screen: app.New(), ctx: t.Context()}
	r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
	r.target = &wine.ChannelTarget{}
	r.publishUpdate(app.RuntimeUpdateState{Stage: "available", ID: "r4"})
	cache, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.cancel = cancel
	r.screen.SetRuntimeRepair(app.RuntimeRepairState{Stage: "repairing"})
	r.updateAction()
	r.act()
	r.start()
	if cache.Err() != nil || r.remote.Stage != "available" || r.state.Stage != "ready" {
		t.Fatal(r.remote, r.state)
	}
	r.screen.SetRuntimeRepair(app.RuntimeRepairState{})
	for _, stage := range []string{"starting", "resetting", "copying", "paused", "failed"} {
		r.publishUpdate(app.RuntimeUpdateState{Stage: stage, ID: "r4"})
		r.checked(r.checkGeneration, nil, errors.New("late"))
		if r.remote.Stage != stage || r.remote.ID != "r4" || r.target == nil {
			t.Fatal(stage)
		}
		if r.remote.Busy() {
			r.repair()
			r.publishUpdate(app.RuntimeUpdateState{Stage: "paused", ID: "r4"})
			if !r.screen.RuntimeRepairAvailable() {
				t.Fatal("concurrent repair started")
			}
		}
	}
	r.publishUpdate(app.RuntimeUpdateState{Stage: "checking"})
	r.checkGeneration = 3
	r.checked(2, nil, nil)
	if r.remote.Stage != "checking" {
		t.Fatal("old check accepted")
	}
	r.checked(3, nil, nil)
	if r.remote.Stage != "current" {
		t.Fatal("latest check dropped")
	}
}

func TestOptionalRuntimeFailure(t *testing.T) {
	r := runtimeSetup{screen: app.New(), ctx: t.Context()}
	r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
	r.publishUpdate(app.RuntimeUpdateState{Stage: "copying", ID: "r4"})
	r.finish(true, nil, wine.Runtime{}, runtimeProgress{downloaded: 14, total: 20}, context.Canceled)
	if !r.screen.RuntimeReady() || r.remote.Stage != "paused" || r.remote.DoneBytes != 14 || r.remote.ID != "r4" {
		t.Fatal(r.remote)
	}
	r.finish(true, nil, wine.Runtime{}, runtimeProgress{}, wine.ErrCorruptDownloadRemoved)
	if !r.screen.RuntimeReady() || r.remote.Error != "运行环境更新包校验失败，已清理损坏的下载缓存，请点击“重试更新”重新下载。" {
		t.Fatal(r.remote)
	}
	r.finish(true, nil, wine.Runtime{}, runtimeProgress{}, &wine.RuntimeDamageError{Kind: wine.DamageVersion, TargetID: "r4", Reason: os.ErrInvalid})
	if !r.remote.Damaged || !r.screen.RuntimeReady() {
		t.Fatal(r.remote)
	}
	r.finish(true, r.damage, wine.Runtime{}, runtimeProgress{}, wine.ErrReleaseWithdrawn)
	if r.remote.Stage != "withdrawn" || r.remote.Damaged || r.state.ID != "r3" || !r.screen.RuntimeReady() {
		t.Fatal(r.remote)
	}
}

func TestRuntimeDamageAndRetry(t *testing.T) {
	root := t.TempDir()
	t.Setenv(paths.DataRootEnvironment, root)
	if err := os.Mkdir(filepath.Join(root, "Runtime"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(root, "Runtime", "current")); err != nil {
		t.Fatal(err)
	}
	_, err := wine.Discover(t.Context())
	if !errors.Is(err, wine.ErrRuntimeDamaged) {
		t.Fatal(err)
	}
	r := runtimeSetup{screen: app.New(), ctx: t.Context()}
	r.finish(false, nil, wine.Runtime{}, runtimeProgress{}, err)
	if !r.state.Damaged || r.damage == nil {
		t.Fatal(r.state)
	}
	r.screen.SetDownload("endfield", app.DownloadState{Stage: "downloading"})
	r.reset()
	if r.state.Error != resetBlocked || r.cancel != nil {
		t.Fatal(r.state)
	}
	r.finish(false, r.damage, wine.Runtime{}, runtimeProgress{}, wine.ErrProvisionBusy)
	if !r.state.Damaged || r.state.Error != resetBlocked {
		t.Fatal(r.state)
	}
	r.finish(false, r.damage, wine.Runtime{}, runtimeProgress{state: app.RuntimeState{Stage: "checking"}}, wine.ErrCorruptDownloadRemoved)
	if r.state.Damaged || r.state.Error != wine.ErrCorruptDownloadRemoved.Error() {
		t.Fatal(r.state)
	}
}

func TestRuntimeDrainWithoutWindow(t *testing.T) {
	r := runtimeSetup{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	r.workers.Go(func() { <-ctx.Done(); close(done) })
	cancel()
	r.waitForWorkers(time.Second)
	select {
	case <-done:
	default:
		t.Fatal("worker still active")
	}
	block := make(chan struct{})
	r.workers.Go(func() { <-block })
	r.waitForWorkers(time.Millisecond)
	close(block)
	r.workers.Wait()
}

func TestActivatedBeforeCleanupError(t *testing.T) {
	r := runtimeSetup{screen: app.New(), ctx: t.Context()}
	r.publish(app.RuntimeState{Stage: "ready", ID: "r3"})
	r.publishUpdate(app.RuntimeUpdateState{Stage: "extracting", ID: "r4"})
	probed := false
	r.onReady = func() {
		probed = r.state.ID == "r4" && r.state.Stage == "ready" && r.state.Error == "" && r.screen.RuntimeReady()
	}
	r.activated("r4", os.ErrPermission)
	if !probed || r.state.Error == "" || !r.screen.RuntimeReady() {
		t.Fatal(r.state)
	}
}

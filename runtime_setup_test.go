package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/paths"
	"pinion/internal/wine"
)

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

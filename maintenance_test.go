package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"
	"pinion/internal/launch"
	"pinion/internal/settings"
	"pinion/internal/wine"

	"github.com/egoist/mygo"
)

func TestMaintenance(t *testing.T) {
	const offline = "http://127.0.0.1:0"
	t.Setenv("HTTPS_PROXY", offline)
	t.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")
	runControllerTest(t, func(t *testing.T, window *mygo.Window, art *app.Artwork) {
		req, err := http.NewRequest(http.MethodPost, "https://launcher.hypergryph.com/", nil)
		storageOK(t, err)
		proxy, err := http.ProxyFromEnvironment(req)
		storageOK(t, err)
		if proxy == nil || proxy.String() != offline {
			t.Fatal("offline proxy required")
		}
		for _, tc := range []struct{ scenario, action string }{
			{"light-small", "normal"}, {"dark-small", "automation"}, {"light-large", "update"},
			{"dark-large", "uninstall"}, {"switch", "switch"}, {"leave", "exit"},
			{"checking", "pause"}, {"locks", "retry"}, {"next", "discovery"}, {"collapse", "pending"},
		} {
			t.Run(tc.action, func(t *testing.T) {
				v := newStorageView(t, window, art, tc.scenario, 860, 560, false)
				v.d.choosing = false
				switch tc.action {
				case "retry":
					v.retryCache(t)
				case "discovery":
					v.discoverCache(t)
				case "pending":
					v.pendingCache(t)
				default:
					v.foregroundPriority(t, tc.action)
				}
			})
		}
	})
}

func TestCacheForeground(t *testing.T) {
	runControllerTest(t, func(t *testing.T, window *mygo.Window, art *app.Artwork) {
		for _, tc := range []struct{ scenario, action string }{
			{"light-small", "repair"}, {"dark-small", "reset"}, {"switch", "resolve"}, {"light-large", "order"},
		} {
			t.Run(tc.action, func(t *testing.T) {
				v := newStorageView(t, window, art, tc.scenario, 860, 560, false)
				v.d.choosing = false
				if tc.action == "order" {
					v.orderCache(t)
					return
				}
				v.foregroundPriority(t, tc.action)
			})
		}
	})
}

func (v *storageView) retryCache(t *testing.T) {
	d := v.d
	now := time.Now()
	one, two := cachePack(d.directory, download.Arknights), cachePack(d.directory, download.Endfield)
	for _, name := range []string{one, two} {
		storageOK(t, syscall.Chflags(name, 2))
		t.Cleanup(func() { _ = syscall.Chflags(name, 0) })
	}
	v.idleCleanup(t, now)
	storageOK(t, syscall.Chflags(one, 0))
	v.idleCleanup(t, now.Add(time.Minute))
	_, err := os.Stat(one)
	storageOK(t, err)
	v.idleCleanup(t, now.Add(6*time.Minute))
	if _, err := os.Stat(one); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed removal did not retry", err)
	}
	storageOK(t, syscall.Chflags(two, 0))
	// Two unsuccessful deep passes exhaust this installation's budget.
	mygo.RunOnMain(func() {
		d.maintainCaches(now.Add(time.Hour))
		if d.maintenance != nil {
			t.Error("idle rechecked completed or exhausted installation")
		}
	})
	_, err = os.Stat(two)
	storageOK(t, err)
	// A fresh completion on the same version has its own maintenance pass.
	job := d.jobs["endfield"]
	record := storageInstallRecord(t, d.directory, download.Endfield)
	mygo.RunOnMain(func() {
		d.nextToken++
		job.token = d.nextToken
		d.finish("endfield", job.token, nil, record, false)
	})
	v.awaitController(t, func() bool {
		return job.installed == record && job.cache.done && job.checkCancel == nil && d.maintenance == nil
	})
	if _, err := os.Stat(two); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("same-version completion did not clean", err)
	}
}

func (v *storageView) discoverCache(t *testing.T) {
	d := v.d
	dir := d.directory
	// A foreground preparation already in progress takes precedence.
	l := launches{screen: d.screen, games: map[string]*gameLaunch{"arknights": {}}}
	if _, ok := l.prepareLaunch("arknights"); !ok {
		t.Fatal("could not prepare launch")
	}
	mygo.RunOnMain(func() { d.setDirectory(dir) })
	v.awaitController(t, func() bool {
		for _, job := range d.jobs {
			if job.state.Stage != "completed" || job.checkCancel != nil {
				return false
			}
		}
		return d.maintenance == nil
	})
	_, err := os.Stat(cachePack(dir, download.Arknights))
	storageOK(t, err)
	for _, id := range []download.GameID{download.ArknightsBilibili, download.Endfield} {
		if _, err := os.Stat(cachePack(dir, id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(id, err)
		}
	}
	mygo.RunOnMain(func() {
		l.games["arknights"].finish("arknights", false, context.Canceled)
		l.publish("arknights")
		d.idle()
	})
	v.awaitController(t, func() bool { return d.maintenance == nil })
	if _, err := os.Stat(cachePack(dir, download.Arknights)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("not cleaned after launch ended", err)
	}
}

func (v *storageView) orderCache(t *testing.T) {
	d := v.d
	// Mark Bilibili done and inflate Arknights's pending cache hint above
	// Endfield so the smaller channel is scheduled first despite launchGames order.
	d.jobs[string(download.ArknightsBilibili)].cache.done = true
	extra := filepath.Join(filepath.Dir(cachePack(d.directory, download.Arknights)), "package.zip.003")
	storageOK(t, os.WriteFile(extra, make([]byte, 4096), 0600))
	mgr := download.New(d.directory)
	_, arkBytes := mgr.PendingCacheHint(d.jobs[string(download.Arknights)].installed)
	_, endBytes := mgr.PendingCacheHint(d.jobs[string(download.Endfield)].installed)
	if endBytes <= 0 || endBytes >= arkBytes {
		t.Fatalf("expected endfield (%d) < arknights (%d)", endBytes, arkBytes)
	}
	var first string
	mygo.RunOnMain(func() {
		d.maintainCaches(time.Now())
		if d.maintenance != nil {
			first = d.maintenance.game
		}
	})
	if first != string(download.Endfield) {
		t.Fatalf("expected smaller channel endfield first, got %q", first)
	}
	v.awaitController(t, func() bool {
		return d.maintenance == nil && d.jobs[string(download.Endfield)].cache.done && d.jobs[string(download.Arknights)].cache.done
	})
	for _, id := range []download.GameID{download.Endfield, download.Arknights} {
		if _, err := os.Stat(cachePack(d.directory, id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s pack not cleaned: %v", id, err)
		}
	}
	_, err := os.Stat(extra)
	storageOK(t, err)
}

func (v *storageView) pendingCache(t *testing.T) {
	d := v.d
	name := cachePack(d.directory, download.Endfield)
	storageOK(t, syscall.Chflags(name, 2))
	t.Cleanup(func() { _ = syscall.Chflags(name, 0) })
	lock, err := launch.LockForUpdate(download.Endfield, d.directory)
	storageOK(t, err)
	manager := download.New(d.directory)
	err = manager.Uninstall(t.Context(), d.jobs["endfield"].installed)
	storageOK(t, lock.Close())
	storageOK(t, syscall.Chflags(name, 0))
	if !errors.Is(err, download.ErrUninstallPending) {
		t.Fatal(err)
	}
	r, err := manager.LoadRecord(download.Endfield)
	if !errors.Is(err, download.ErrUninstallPending) {
		t.Fatal(err)
	}
	d.applyRecord("endfield", d.jobs["endfield"], r, err)
	v.idleCleanup(t, time.Now())
	_, err = os.Stat(name)
	storageOK(t, err)
	if d.screen.GameLaunchable("endfield") || !d.jobs["endfield"].uninstallPending {
		t.Fatal("maintenance lost uninstall recovery")
	}
}

// Stop at the first context checkpoint inside the actual installation
// lock. An independent descriptor observes it without altering its owner.
type heldCache struct {
	context.Context
	lock    *os.File
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (g *heldCache) Err() error {
	if err := syscall.Flock(int(g.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		if err := syscall.Flock(int(g.lock.Fd()), syscall.LOCK_UN); err != nil {
			return err
		}
	} else if errors.Is(err, syscall.EWOULDBLOCK) {
		g.once.Do(func() { close(g.entered); <-g.resume })
	} else {
		return err
	}
	return g.Context.Err()
}

// Signal when the launch worker has entered its cancellable lock wait.
type launchWait struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (w *launchWait) Done() <-chan struct{} {
	w.once.Do(func() { close(w.waiting) })
	return w.Context.Done()
}

func (v *storageView) foregroundPriority(t *testing.T, action string) {
	d := v.d
	dir := d.directory
	game := "arknights"
	if action == "uninstall" {
		game = d.screen.SelectedGame()
	}
	job := d.jobs[game]
	file, err := os.Open(filepath.Join(dir, game, ".lock"))
	storageOK(t, err)
	defer file.Close()
	parent, exit := context.WithCancel(t.Context())
	defer exit()
	d.ctx = parent
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	gate := &heldCache{Context: ctx, lock: file, entered: make(chan struct{}), resume: make(chan struct{})}
	resume := sync.OnceFunc(func() { close(gate.resume) })
	defer resume()
	work := &cacheWork{game: game, directory: dir, job: job, token: job.token, installed: job.installed, cancel: cancel, released: make(chan struct{})}
	d.maintenance = work
	go d.runMaintenance(gate, work, time.Now())
	select {
	case <-gate.entered:
	case <-work.released:
		t.Fatal("worker missed installation lock")
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not acquire locks")
	}
	if lock, err := launch.LockForUpdate(download.GameID(game), dir); lock != nil || !errors.Is(err, launch.ErrAlreadyRunning) {
		t.Fatal("outer lock not held", err)
	}
	var l *launches
	switch action {
	case "repair", "reset":
		// A second, independent channel lock prevents either operation from
		// ever reaching the runtime, including on a failing implementation.
		external, err := launch.LockForUpdate(download.ArknightsBilibili, dir)
		storageOK(t, err)
		defer external.Close()
		r := &runtimeSetup{window: d.window, screen: d.screen, ctx: parent, pauseMaintenance: d.pauseMaintenance}
		mygo.RunOnMain(func() {
			r.publish(app.RuntimeState{Stage: "ready"})
			if action == "repair" {
				r.repair()
			} else {
				r.damage = &wine.RuntimeDamageError{TargetID: "r4"}
				r.reset()
			}
			if r.cancel == nil || d.screen.RuntimeReady() || !d.cachePaused {
				t.Error("runtime operation not accepted")
			}
		})
		if ctx.Err() == nil {
			r.workers.Wait()
			t.Fatal("runtime action left maintenance holding the launch lock")
		}
		resume()
		r.workers.Wait()
		v.awaitController(t, func() bool { return d.maintenance == nil && r.cancel == nil })
		if d.cachePaused {
			t.Fatal("maintenance did not resume")
		}
		if action == "reset" && r.remote.Error != resetBlocked {
			t.Fatal("external lock bypassed", r.remote)
		}
		if _, err := launch.LockForUpdate(download.ArknightsBilibili, dir); !errors.Is(err, launch.ErrAlreadyRunning) {
			t.Fatal("external lock lost", err)
		}
		storageOK(t, external.Close())
		release, err := lockIdleGames(parent)
		storageOK(t, err)
		storageOK(t, release())
		storageOK(t, syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
		_, err = os.Stat(cachePack(dir, download.Arknights))
		storageOK(t, err)
		return
	case "resolve":
		// Observe the actual worker wait independently of the action's
		// cancellation. No request can pass this invalid marker.
		marker := filepath.Join(dir, game, ".gryph-download.json")
		storageOK(t, os.WriteFile(marker, []byte("invalid"), 0600))
		child, stop := context.WithCancel(parent)
		defer stop()
		wait := &launchWait{Context: child, waiting: make(chan struct{})}
		job.cancel = stop
		job.state.Stage, job.state.Updating = "checking", true
		go d.run(wait, stop, game, dir, job.token, true, true, false, job.offer, d.yieldCache(game))
		select {
		case <-wait.waiting:
		case <-child.Done():
			t.Fatal("resolution ran before maintenance released the locks")
		case <-time.After(10 * time.Second):
			t.Fatal("resolution never reached the lock wait")
		}
	case "normal", "automation":
		name := filepath.Join(t.TempDir(), "settings.json")
		storageOK(t, os.WriteFile(name, []byte(`{"schema_version":99}`), 0600))
		store := settings.New(name)
		_, expected := store.Load()
		if expected == nil {
			t.Fatal("unsafe launch fixture")
		}
		wait := &launchWait{Context: parent, waiting: make(chan struct{})}
		l = &launches{window: d.window, screen: d.screen, store: store, ctx: wait, games: map[string]*gameLaunch{game: {}}, yieldCache: d.yieldCache}
		mygo.RunOnMain(func() {
			d.screen.SetLaunchMode(game, app.LaunchModeState{Mode: action})
			l.start(game)
		})
		select {
		case <-wait.waiting:
		case <-time.After(10 * time.Second):
			t.Fatal("launch did not wait for maintenance")
		}
		if !d.screen.GameBusy(game) {
			t.Fatal("launch left preparation before locks were released")
		}
		defer func() {
			if !strings.Contains(l.games[game].state.Error, expected.Error()) {
				t.Error("launch did not reach isolated settings", l.games[game].state)
			}
		}()
	case "uninstall":
		mygo.RunOnMain(func() { d.prepareUninstall(game)() })
	case "update", "pause":
		// Resolution stops locally on the invalid marker, before HTTP.
		marker := filepath.Join(dir, game, ".gryph-download.json")
		storageOK(t, os.WriteFile(marker, []byte("invalid"), 0600))
		mygo.RunOnMain(func() {
			job.state.Stage = "ready"
			d.act(game)
			if action == "pause" {
				d.act(game)
			}
		})
	case "switch":
		next := t.TempDir()
		mygo.RunOnMain(func() { d.setDirectory(next) })
	case "exit":
		exit()
	}
	if ctx.Err() == nil {
		t.Fatal("foreground action failed to cancel maintenance")
	}
	select {
	case <-work.released:
		t.Fatal("worker released before checkpoint")
	default:
	}
	resume()
	select {
	case <-work.released:
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not release locks")
	}
	if action != "exit" {
		v.awaitController(t, func() bool {
			for _, j := range d.jobs {
				if j.state.Stage == "loading-record" {
					return false
				}
			}
			return d.maintenance == nil && job.cancel == nil && job.uninstallCancel == nil && (l == nil || !l.games[game].active)
		})
	}
	lock, err := launch.LockForUpdate(download.GameID(game), dir)
	storageOK(t, err)
	storageOK(t, lock.Close())
	storageOK(t, syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	if action == "uninstall" {
		if _, err := download.New(dir).LoadRecord(download.GameID(game)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("uninstall blocked by maintenance", err)
		}
		return
	}
	_, err = os.Stat(cachePack(dir, download.GameID(game)))
	storageOK(t, err)
	if action == "switch" && (d.directory == dir || d.jobs[game] == job || d.jobs[game].cache.done) {
		t.Fatal("stale maintenance after directory change")
	}
	if (action == "update" || action == "resolve") && !strings.Contains(job.state.Error, "ownership marker mismatch") {
		t.Fatal(job.state)
	}
	if action == "pause" && job.state.Stage != "paused" {
		t.Fatal(job.state)
	}
}

func TestManualCache(t *testing.T) {
	runControllerTest(t, func(t *testing.T, window *mygo.Window, art *app.Artwork) {
		for _, tc := range []struct{ scenario, action string }{
			{"light-small", "multi-order"},
			{"dark-small", "busy-skip"},
			{"light-large", "takeover"},
			{"dark-large", "yield-launch"},
			{"locks", "yield-switch"},
			{"checking", "exhausted-and-error"},
		} {
			t.Run(tc.action, func(t *testing.T) {
				v := newStorageView(t, window, art, tc.scenario, 860, 560, false)
				v.d.choosing = false
				v.d.screen.OnCleanCache(v.d.cleanCaches)
				v.d.screen.SetDownloadDirectory(v.d.directory, false, nil)
				v.click(t, "设置")
				switch tc.action {
				case "multi-order":
					v.manualMultiOrder(t)
				case "busy-skip":
					v.manualBusySkip(t)
				case "takeover":
					v.manualTakeover(t)
				case "yield-launch":
					v.manualYieldLaunch(t)
				case "yield-switch":
					v.manualYieldSwitch(t)
				case "exhausted-and-error":
					v.manualExhaustedAndError(t)
				}
			})
		}
	})
}

func (v *storageView) refreshUI() {
	mygo.RunOnMain(func() { v.Frame() })
}

func (v *storageView) manualMultiOrder(t *testing.T) {
	d := v.d
	var totalBytes int64
	for _, id := range []download.GameID{download.Endfield, download.ArknightsBilibili, download.Arknights} {
		info, err := os.Stat(cachePack(d.directory, id))
		storageOK(t, err)
		totalBytes += info.Size()
	}
	// Make hint sizes strictly endfield < arknights-bilibili < arknights.
	extraBili := filepath.Join(filepath.Dir(cachePack(d.directory, download.ArknightsBilibili)), "package.zip.003")
	extraArk := filepath.Join(filepath.Dir(cachePack(d.directory, download.Arknights)), "package.zip.003")
	storageOK(t, os.WriteFile(extraBili, make([]byte, 2048), 0600))
	storageOK(t, os.WriteFile(extraArk, make([]byte, 4096), 0600))

	var first string
	var rest []string
	mygo.RunOnMain(func() {
		d.cleanCaches()
		if d.maintenance != nil {
			first = d.maintenance.game
		}
		if d.manual != nil {
			rest = slices.Clone(d.manual.queue)
		}
	})
	if first != string(download.Endfield) || !slices.Equal(rest, []string{string(download.ArknightsBilibili), string(download.Arknights)}) {
		t.Fatalf("order first=%q rest=%v", first, rest)
	}
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	v.refreshUI()
	wantText := fmt.Sprintf("已清理 3 个缓存文件，释放 %d B", totalBytes)
	v.need(t, wantText)
	for _, id := range []download.GameID{download.Endfield, download.ArknightsBilibili, download.Arknights} {
		if _, err := os.Stat(cachePack(d.directory, id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s pack not cleaned: %v", id, err)
		}
	}
	for _, extra := range []string{extraBili, extraArk} {
		_, err := os.Stat(extra)
		storageOK(t, err)
	}

	// Clicking again when already clean reports zero removed and not skipped.
	mygo.RunOnMain(func() { d.cleanCaches() })
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	v.refreshUI()
	v.need(t, "暂无可清理的下载缓存")
}

func (v *storageView) manualBusySkip(t *testing.T) {
	d := v.d
	endInfo, err := os.Stat(cachePack(d.directory, download.Endfield))
	storageOK(t, err)
	extLock, err := launch.LockForUpdate(download.Arknights, d.directory)
	storageOK(t, err)
	defer extLock.Close()
	d.jobs[string(download.ArknightsBilibili)].cancel = func() {}

	mygo.RunOnMain(func() { d.cleanCaches() })
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	v.refreshUI()
	v.need(t, fmt.Sprintf("已清理 1 个文件，释放 %d B，部分渠道正忙已跳过", endInfo.Size()))
	if _, err := os.Stat(cachePack(d.directory, download.Endfield)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("endfield pack not cleaned: %v", err)
	}
	for _, id := range []download.GameID{download.Arknights, download.ArknightsBilibili} {
		_, err := os.Stat(cachePack(d.directory, id))
		storageOK(t, err)
	}

	// While runtime maintenance is paused, manual click finishes immediately as SkippedBusy.
	mygo.RunOnMain(func() {
		d.cachePaused = true
		d.cleanCaches()
		if d.manual != nil || d.maintenance != nil {
			t.Error("manual cleanup hung while cachePaused")
		}
		d.cachePaused = false
	})
	v.refreshUI()
	v.need(t, "暂无可清理缓存，部分渠道正忙已跳过")
}

func (v *storageView) manualTakeover(t *testing.T) {
	d := v.d
	dir := d.directory
	game := string(download.Arknights)
	job := d.jobs[game]
	file, err := os.Open(filepath.Join(dir, game, ".lock"))
	storageOK(t, err)
	defer file.Close()
	parent, exit := context.WithCancel(t.Context())
	defer exit()
	d.ctx = parent
	bgCtx, bgCancel := context.WithCancel(parent)
	defer bgCancel()
	gate := &heldCache{Context: bgCtx, lock: file, entered: make(chan struct{}), resume: make(chan struct{})}
	resume := sync.OnceFunc(func() { close(gate.resume) })
	defer resume()
	bgWork := &cacheWork{game: game, directory: dir, job: job, token: job.token, installed: job.installed, cancel: bgCancel, released: make(chan struct{})}
	d.maintenance = bgWork
	go d.runMaintenance(gate, bgWork, time.Now())
	select {
	case <-gate.entered:
	case <-bgWork.released:
		t.Fatal("background worker missed lock")
	case <-time.After(10 * time.Second):
		t.Fatal("background worker did not enter lock")
	}

	mygo.RunOnMain(func() {
		d.cleanCaches()
		firstRun := d.manual
		if firstRun == nil || d.maintenance != bgWork {
			t.Errorf("expected smooth handoff using single slot: manual=%v work=%v", firstRun, d.maintenance)
		}
		// Duplicate click while running is ignored.
		d.cleanCaches()
		if d.manual != firstRun {
			t.Error("duplicate cleanCaches replaced active run")
		}
	})
	if bgCtx.Err() == nil {
		t.Fatal("manual click did not cancel running background worker")
	}
	resume()
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	v.refreshUI()
	if !v.HasText("已清理 3 个缓存文件") {
		t.Fatalf("expected 3 cleaned files after handoff, texts=%v", v.Texts())
	}
	for _, id := range []download.GameID{download.Endfield, download.ArknightsBilibili, download.Arknights} {
		if _, err := os.Stat(cachePack(dir, id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s pack left after takeover: %v", id, err)
		}
	}
}

func (v *storageView) manualYieldLaunch(t *testing.T) {
	d := v.d
	dir := d.directory
	game := string(download.Arknights)
	job := d.jobs[game]
	endInfo, err := os.Stat(cachePack(dir, download.Endfield))
	storageOK(t, err)
	file, err := os.Open(filepath.Join(dir, game, ".lock"))
	storageOK(t, err)
	defer file.Close()
	parent, exit := context.WithCancel(t.Context())
	defer exit()
	d.ctx = parent
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	gate := &heldCache{Context: ctx, lock: file, entered: make(chan struct{}), resume: make(chan struct{})}
	resume := sync.OnceFunc(func() { close(gate.resume) })
	defer resume()
	run := &manualCacheRun{directory: dir, generation: d.generation, queue: []string{string(download.Endfield)}}
	work := &cacheWork{game: game, directory: dir, job: job, token: job.token, installed: job.installed, manual: run, cancel: cancel, released: make(chan struct{})}
	d.manual = run
	d.maintenance = work
	d.screen.SetCacheCleanup(app.CacheCleanupState{Stage: app.CacheCleanupRunning})
	go d.runMaintenance(gate, work, time.Now())
	select {
	case <-gate.entered:
	case <-work.released:
		t.Fatal("manual worker missed lock")
	case <-time.After(10 * time.Second):
		t.Fatal("manual worker did not enter lock")
	}

	name := filepath.Join(t.TempDir(), "settings.json")
	storageOK(t, os.WriteFile(name, []byte(`{"schema_version":99}`), 0600))
	store := settings.New(name)
	_, expected := store.Load()
	if expected == nil {
		t.Fatal("unsafe launch fixture")
	}
	wait := &launchWait{Context: parent, waiting: make(chan struct{})}
	l := &launches{window: d.window, screen: d.screen, store: store, ctx: wait, games: map[string]*gameLaunch{game: {}}, yieldCache: d.yieldCache}
	mygo.RunOnMain(func() { l.start(game) })
	select {
	case <-wait.waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("launch did not wait for manual cleanup")
	}
	if ctx.Err() == nil {
		t.Fatal("launch did not cancel manual cleanup")
	}
	resume()
	select {
	case <-work.released:
	case <-time.After(10 * time.Second):
		t.Fatal("manual worker did not release lock")
	}
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil && !l.games[game].active })
	if !strings.Contains(l.games[game].state.Error, expected.Error()) {
		t.Fatalf("launch did not proceed to isolated settings: %+v", l.games[game].state)
	}
	_, err = os.Stat(cachePack(dir, download.Arknights))
	storageOK(t, err)
	if _, err := os.Stat(cachePack(dir, download.Endfield)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remaining idle channel not cleaned after yield: %v", err)
	}
	v.refreshUI()
	v.need(t, fmt.Sprintf("已清理 1 个文件，释放 %d B，部分渠道正忙已跳过", endInfo.Size()))
}

func (v *storageView) manualYieldSwitch(t *testing.T) {
	d := v.d
	dir := d.directory
	game := string(download.Arknights)
	job := d.jobs[game]
	file, err := os.Open(filepath.Join(dir, game, ".lock"))
	storageOK(t, err)
	defer file.Close()
	parent, exit := context.WithCancel(t.Context())
	defer exit()
	d.ctx = parent
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	gate := &heldCache{Context: ctx, lock: file, entered: make(chan struct{}), resume: make(chan struct{})}
	resume := sync.OnceFunc(func() { close(gate.resume) })
	defer resume()
	run := &manualCacheRun{directory: dir, generation: d.generation, queue: []string{string(download.Endfield)}}
	work := &cacheWork{game: game, directory: dir, job: job, token: job.token, installed: job.installed, manual: run, cancel: cancel, released: make(chan struct{})}
	d.manual = run
	d.maintenance = work
	d.screen.SetCacheCleanup(app.CacheCleanupState{Stage: app.CacheCleanupRunning})
	go d.runMaintenance(gate, work, time.Now())
	select {
	case <-gate.entered:
	case <-work.released:
		t.Fatal("manual worker missed lock")
	case <-time.After(10 * time.Second):
		t.Fatal("manual worker did not enter lock")
	}

	next := t.TempDir()
	mygo.RunOnMain(func() {
		d.setDirectory(next)
		if d.manual != nil {
			t.Error("setDirectory did not clear active manual run")
		}
	})
	if ctx.Err() == nil {
		t.Fatal("setDirectory did not cancel manual cleanup")
	}
	resume()
	select {
	case <-work.released:
	case <-time.After(10 * time.Second):
		t.Fatal("manual worker did not release lock on switch")
	}
	v.awaitController(t, func() bool {
		for _, j := range d.jobs {
			if j.state.Stage == "loading-record" {
				return false
			}
		}
		return d.maintenance == nil && d.manual == nil
	})
	lock, err := launch.LockForUpdate(download.Arknights, dir)
	storageOK(t, err)
	storageOK(t, lock.Close())
	_, err = os.Stat(cachePack(dir, download.Arknights))
	storageOK(t, err)
	v.refreshUI()
	v.need(t, "清理安装和更新遗留的下载缓存，不影响游戏与存档")
}

func (v *storageView) manualExhaustedAndError(t *testing.T) {
	d := v.d
	// Exhaust background retry budget on every channel.
	for _, job := range d.jobs {
		job.cache.done = true
		job.cache.failed = true
		job.cache.next = time.Now().Add(time.Hour)
	}
	endPack := cachePack(d.directory, download.Endfield)
	storageOK(t, syscall.Chflags(endPack, 2))
	t.Cleanup(func() { _ = syscall.Chflags(endPack, 0) })

	var okBytes int64
	for _, id := range []download.GameID{download.Arknights, download.ArknightsBilibili} {
		info, err := os.Stat(cachePack(d.directory, id))
		storageOK(t, err)
		okBytes += info.Size()
	}
	endInfo, err := os.Stat(endPack)
	storageOK(t, err)

	mygo.RunOnMain(func() { d.cleanCaches() })
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	v.refreshUI()
	v.need(t, fmt.Sprintf("已清理 2 个文件，释放 %d B，部分清理失败", okBytes))
	_, err = os.Stat(endPack)
	storageOK(t, err)

	// Unlock endfield and retry manually: ignores exhausted background state and succeeds.
	storageOK(t, syscall.Chflags(endPack, 0))
	mygo.RunOnMain(func() { d.cleanCaches() })
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	v.refreshUI()
	v.need(t, fmt.Sprintf("已清理 1 个缓存文件，释放 %d B", endInfo.Size()))
	if _, err := os.Stat(endPack); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("endfield pack not cleaned on manual retry: %v", err)
	}
	endJob := d.jobs[string(download.Endfield)]
	if !endJob.cache.done || endJob.cache.failed {
		t.Fatalf("unexpected cache schedule after manual recovery: %+v", endJob.cache)
	}
}

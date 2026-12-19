package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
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

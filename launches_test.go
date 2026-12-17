package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"pinion/internal/app"
	"pinion/internal/gamewatch"
	"pinion/internal/launch"
	"pinion/internal/paths"
	"pinion/internal/settings"
	"pinion/internal/wine"
)

func TestLateAutomationRuntimeProbe(t *testing.T) {
	l := launches{screen: new(app.App), probeGeneration: 2}
	current := app.AutomationRuntimeState{ID: "r4", Available: true}
	expected := new(app.App)
	expected.SetAutomationRuntime(current)
	l.publishAutomationRuntime(2, current)
	l.publishAutomationRuntime(1, app.AutomationRuntimeState{Error: "previous runtime unavailable"})
	if !reflect.DeepEqual(l.screen, expected) {
		t.Fatal("late probe replaced current automation runtime")
	}
}

func TestLockIdleGames(t *testing.T) {
	root := t.TempDir()
	t.Setenv(paths.DataRootEnvironment, root)
	lock, err := os.Create(filepath.Join(root, string(launchGames[2].id)+"-launch.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := lockIdleGames(t.Context()); !errors.Is(err, launch.ErrAlreadyRunning) {
		t.Fatalf("third lock: %v", err)
	}
	runtimeRoot := filepath.Join(root, "Runtime")
	if err := os.Mkdir(runtimeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(runtimeRoot, "current")
	if err := os.Symlink("missing", current); err != nil {
		t.Fatal(err)
	}
	opts := wine.ProvisionOptions{LockIdleGames: lockIdleGames, ResourcesDir: t.TempDir()}
	_, err = wine.Provision(t.Context(), opts, nil)
	var damage *wine.RuntimeDamageError
	if !errors.As(err, &damage) {
		t.Fatal(err)
	}
	if _, err := wine.ResetAndProvision(t.Context(), opts, damage, nil); !errors.Is(err, launch.ErrAlreadyRunning) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(runtimeRoot); err != nil || len(entries) != 1 || entries[0].Name() != "current" {
		t.Fatal(entries, err)
	}
	if target, err := os.Readlink(current); err != nil || target != "missing" {
		t.Fatal(target, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Prefixes")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	release, err := lockIdleGames(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, game := range launchGames {
		if _, err := launch.LockForUpdate(game.id, ""); !errors.Is(err, launch.ErrAlreadyRunning) || !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Errorf("%s: %v", game.id, err)
		}
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchGraphicsSnapshot(t *testing.T) {
	root := t.TempDir()
	t.Setenv(paths.DataRootEnvironment, root)
	for _, game := range []string{"arknights", "endfield"} {
		lock, err := os.Create(filepath.Join(root, game+"-launch.lock"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := lock.Close(); err != nil {
				t.Error(err)
			}
		})
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, initial string
		editFirst     bool
	}{
		{"edit-before-launch", "dxmt", true},
		{"repair-before-launch", "bad", true},
		{"edit-after-launch", "dxmt", false},
		{"repair-after-launch", "bad", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := settings.New(filepath.Join(t.TempDir(), "settings.json"))
			if err := store.Update(func(p *settings.Settings) error {
				p.Games.EndfieldGraphics = &settings.EndfieldGraphics{Backend: tc.initial, FrameCap: new(60)}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			screen := app.New()
			d := &downloads{screen: screen, store: store, jobs: make(map[string]*downloadJob)}
			prefs, err := d.loadSettings()
			if err != nil {
				t.Fatal(err)
			}
			d.applyLoadedSettings(nil, nil, prefs, nil)
			l := &launches{store: store, screen: screen, graphicsSnapshot: d.graphicsSnapshot, games: map[string]*gameLaunch{"arknights": {}, "endfield": {}}}
			screen.SetRuntime(app.RuntimeState{Stage: "ready"})
			screen.SetDownload("endfield", app.DownloadState{Stage: "completed"})
			screen.SetDownload("arknights", app.DownloadState{Stage: "completed"})
			prepare := func(game string) launchRequest {
				t.Helper()
				req, ok := l.prepareLaunch(game)
				if !ok || !screen.GameBusy(game) {
					t.Fatal("launch did not enter preparing")
				}
				return req
			}
			check := func(req launchRequest, backend string) {
				t.Helper()
				dir, opts, loadErr := l.loadLaunchSettings(req)
				if backend == "bad" {
					if loadErr == nil || !strings.Contains(loadErr.Error(), "games.endfield_graphics.backend") {
						t.Fatalf("invalid frozen settings accepted: %v", loadErr)
					}
					opts.EndfieldGraphics = req.graphics
				} else if loadErr != nil {
					t.Fatal(loadErr)
				} else if backend == "" {
					if opts.EndfieldGraphics != nil {
						t.Fatal("Arknights inherited Endfield settings")
					}
				} else if opts.EndfieldGraphics == nil || opts.EndfieldGraphics.Backend != backend {
					t.Fatalf("graphics = %+v, want %s", opts.EndfieldGraphics, backend)
				}
				session, startErr := launch.StartWithOptions(t.Context(), req.game, dir, opts, nil)
				if session != nil {
					t.Fatal("launch passed isolated lock")
				}
				if backend == "bad" {
					if startErr == nil || !strings.Contains(startErr.Error(), "games.endfield_graphics.backend") {
						t.Fatalf("invalid launch reached lock: %v", startErr)
					}
				} else if !errors.Is(startErr, launch.ErrAlreadyRunning) {
					t.Fatalf("valid launch did not reach lock: %v", startErr)
				}
				l.games[string(req.game)].finish(string(req.game), false, startErr)
				l.publish(string(req.game))
			}
			check(prepare("arknights"), "")
			next := screen.EndfieldGraphics()
			next.Backend = "vulkan"
			if tc.editFirst {
				d.stageGraphics(next)
				check(prepare("endfield"), "vulkan")
			} else {
				inFlight := prepare("endfield")
				if err := d.saveGraphics(d.stageGraphics(next)); err != nil {
					t.Fatal(err)
				}
				check(inFlight, tc.initial)
				check(prepare("endfield"), "vulkan")
			}
		})
	}
}

func TestLaunchObservationWaitsForMainProcessAndCleanup(t *testing.T) {
	const game = "arknights-bilibili"
	t.Run("helper never establishes startup", func(t *testing.T) {
		g := gameLaunch{state: app.LaunchState{Stage: "preparing"}, active: true}
		// launch.Running reports false for a helper-only snapshot; see the
		// real child process cases in TestDistributionProcessAttribution.
		g.observe(false, "")
		if g.observed || g.state.Stage != "preparing" {
			t.Fatalf("launch was treated as running: %+v", g)
		}
		g.finish(game, false, nil)
		if g.active || g.state.Stage != "failed" || g.state.Error == "" {
			t.Fatalf("launch without a main process did not fail: %+v", g)
		}
	})
	t.Run("cleanup after main exits", func(t *testing.T) {
		g := gameLaunch{state: app.LaunchState{Stage: "preparing"}, active: true}
		g.observe(true, "")
		g.observe(false, "scan failed")
		if g.state.Stage != "running" {
			t.Fatalf("scan failure changed running state: %+v", g)
		}
		g.observe(false, "")
		if g.state.Stage != "stopping" || !g.active {
			t.Fatalf("main process exit skipped cleanup state: %+v", g)
		}
		g.finish(game, false, nil)
		if g.active || g.state.Stage != "exited" || g.state.Error != "" {
			t.Fatalf("cleanup did not finish the launch: %+v", g)
		}
	})
}

func TestLaunchObservationIsolation(t *testing.T) {
	games := map[string]*gameLaunch{}
	for _, game := range launchGames {
		games[string(game.id)] = &gameLaunch{state: app.LaunchState{Stage: "preparing"}, active: true}
	}
	// Use actual kernel process observations; these tests do not start games.
	snapshot := gamewatch.Capture()
	for _, game := range launchGames {
		running, err := snapshot.Running(game.executable)
		if err != nil {
			t.Fatal(err)
		}
		g := games[string(game.id)]
		before := map[string]gameLaunch{}
		for id, other := range games {
			before[id] = *other
		}
		g.observe(running, "")
		for id, other := range games {
			if id != string(game.id) && *other != before[id] {
				t.Fatal("observing one game changed another game's launch state")
			}
		}
		if running && (g.state.Stage != "running" || !g.observed) {
			t.Fatal("an observed live game must be shown as running")
		}
		unchanged := g.state
		g.observe(running, "")
		if g.state != unchanged {
			t.Fatal("an unchanged process snapshot changed presentation state")
		}
	}
}

func TestLaunchSetModeOfflineDiskPreservesOtherSections(t *testing.T) {
	offlineDir := filepath.Join(t.TempDir(), "offline-volume", "Games")
	if _, err := os.Stat(offlineDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected offline directory %q to not exist, got err=%v", offlineDir, err)
	}

	initial := settings.Settings{
		SchemaVersion: settings.CurrentSchemaVersion,
		Downloads:     settings.DownloadsSettings{Directory: offlineDir},
		Appearance:    settings.AppearanceSettings{AccentColor: "#1f7a5a"},
		Games: settings.GamesSettings{
			ArknightsChannel: settings.ArknightsChannelBilibili,
			Endfield: settings.GameSettings{
				LaunchMode:          settings.LaunchModeAutomation,
				ScriptingResolution: "1920x1080",
			},
		},
		Automation: settings.AutomationSettings{Dir: "/tmp/fw-501"},
	}
	raw, err := json.MarshalIndent(initial, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	store := settings.New(path)
	l := &launches{
		store: store,
		games: map[string]*gameLaunch{
			"arknights":          {},
			"arknights-bilibili": {},
			"endfield":           {},
		},
	}

	if err := l.saveMode("arknights", string(settings.LaunchModeAutomation), "2560x1440"); err != nil {
		t.Fatalf("saveMode() with offline download directory failed: %v", err)
	}
	if got := l.downloadRoot(); got != offlineDir {
		t.Fatalf("downloadRoot() = %q; want %q", got, offlineDir)
	}

	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := initial
	want.Games.Arknights = settings.GameSettings{
		LaunchMode:          settings.LaunchModeAutomation,
		ScriptingResolution: "2560x1440",
	}
	if got != want {
		t.Fatalf("settings after offline setMode =\n%+v\nwant:\n%+v", got, want)
	}

	t.Run("future version refused without overwrite", func(t *testing.T) {
		futurePath := filepath.Join(t.TempDir(), "settings.json")
		futureRaw := []byte("{\n  \"schema_version\": 99,\n  \"games\": {}\n}\n")
		if err := os.WriteFile(futurePath, futureRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		fl := &launches{
			store: settings.New(futurePath),
			games: map[string]*gameLaunch{"arknights": {}},
		}
		err := fl.saveMode("arknights", string(settings.LaunchModeAutomation), "1280x720")
		if !errors.Is(err, settings.ErrUnsupportedVersion) {
			t.Fatalf("saveMode() on future version err = %v; want ErrUnsupportedVersion", err)
		}
		after, err := os.ReadFile(futurePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, futureRaw) {
			t.Fatalf("future-version settings.json was overwritten: got %q, want %q", after, futureRaw)
		}
	})
}

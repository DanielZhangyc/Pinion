package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"pinion/internal/app"
	"pinion/internal/gamewatch"
	"pinion/internal/settings"
)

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

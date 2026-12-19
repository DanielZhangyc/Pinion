package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"
	"pinion/internal/gamewatch"
	"pinion/internal/launch"
	"pinion/internal/paths"
	"pinion/internal/settings"
	"pinion/internal/wine"

	"github.com/egoist/mygo"
)

// All fields except the immutable services/context belong to the UI thread.
// store is goroutine-safe and shared across controllers.
type launches struct {
	probeGeneration  uint64
	window           *mygo.Window
	screen           *app.App
	ctx              context.Context
	store            *settings.Store
	games            map[string]*gameLaunch
	onGames          func(bool, error)
	graphicsSnapshot func() (*settings.EndfieldGraphics, bool)
	yieldCache       func(string) <-chan struct{}
}

type gameLaunch struct {
	state    app.LaunchState
	active   bool
	observed bool
}

var launchGames = []struct {
	id         download.GameID
	title      string
	executable string
}{
	{download.Arknights, "明日方舟", "Arknights.exe"},
	{download.ArknightsBilibili, "明日方舟（B 服）", "Arknights.exe"},
	{download.Endfield, "明日方舟：终末地", "Endfield.exe"},
}

func lockIdleGames(ctx context.Context) (func() error, error) {
	layout, err := paths.Resolve()
	if err != nil {
		return nil, err
	}
	var locks []*os.File
	release := func() error {
		var result error
		for _, lock := range locks {
			result = errors.Join(result, lock.Close())
		}
		return result
	}
	for _, game := range launchGames {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(err, release())
		}
		// Lock all launch paths before inspecting Wine, independent of unrelated game processes.
		lock, err := os.OpenFile(filepath.Join(layout.Data, string(game.id)+"-launch.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return nil, errors.Join(err, release())
		}
		locks = append(locks, lock)
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, errors.Join(launch.ErrAlreadyRunning, err, release())
			}
			return nil, errors.Join(err, release())
		}
	}
	for _, name := range []string{"Arknights", "ArknightsBilibili", "Endfield"} {
		prefix := filepath.Join(layout.Data, "Prefixes", name)
		info, err := os.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errors.Join(err, release())
		}
		if !info.IsDir() {
			return nil, errors.Join(os.ErrInvalid, release())
		}
		if err := wine.CheckPrefixIdle(prefix); err != nil {
			return nil, errors.Join(err, release())
		}
	}
	return release, nil
}

func startLaunches(window *mygo.Window, screen *app.App, store *settings.Store, onGames func(bool, error), graphicsSnapshot func() (*settings.EndfieldGraphics, bool), yieldCache func(string) <-chan struct{}) (*launches, error) {
	if store == nil {
		return nil, errors.New("settings store is nil")
	}
	ctx, cancel := context.WithCancel(wine.WithAppVersion(context.Background(), mygo.App.Version()))
	l := &launches{window: window, screen: screen, ctx: ctx, store: store, games: make(map[string]*gameLaunch), onGames: onGames, graphicsSnapshot: graphicsSnapshot, yieldCache: yieldCache}
	for _, game := range launchGames {
		l.games[string(game.id)] = &gameLaunch{}
	}
	window.OnClosed(cancel)
	screen.OnLaunch(l.start)
	screen.OnLaunchFailureCleared(func(game string, state app.LaunchState) {
		l.games[game].state = state
	})
	screen.OnLaunchModeChange(l.setMode)
	screen.OnOpenLaunchLog(l.openLog)
	window.OnFocus(l.probeAutomationRuntime)
	go l.loadInitialModes()
	l.probeAutomationRuntime()
	go l.monitor()
	return l, nil
}

func (l *launches) loadInitialModes() {
	prefs, err := l.store.Load()
	if err != nil {
		log.Printf("load launch mode settings: %v", err)
		return
	}
	l.update(func() {
		for _, game := range launchGames {
			id := string(game.id)
			mode, modeErr := prefs.EffectiveLaunchMode(id)
			res, resErr := prefs.EffectiveScriptingResolution(id)
			if modeErr != nil || resErr != nil {
				continue
			}
			l.screen.SetLaunchMode(id, app.LaunchModeState{
				Mode:       string(mode),
				Resolution: res,
			})
		}
	})
}

func (l *launches) probeAutomationRuntime() {
	l.probeGeneration++
	go l.loadAutomationRuntime(l.probeGeneration)
}

func (l *launches) loadAutomationRuntime(generation uint64) {
	ctx, cancel := context.WithTimeout(l.ctx, 15*time.Second)
	defer cancel()
	prefs, err := l.store.Load()
	if err != nil {
		log.Printf("load automation settings: %v", err)
	}
	dir := prefs.EffectiveAutomationDir()

	rt, err := wine.DiscoverAutomation(ctx)
	if ctx.Err() != nil {
		return
	}
	state := app.AutomationRuntimeState{Dir: dir}
	if err != nil {
		state.Error = err.Error()
	} else {
		state.Available = true
		state.ID = rt.ID()
	}
	l.update(func() { l.publishAutomationRuntime(generation, state) })
}

func (l *launches) publishAutomationRuntime(generation uint64, state app.AutomationRuntimeState) {
	if generation == l.probeGeneration {
		l.screen.SetAutomationRuntime(state)
	}
}

func (l *launches) saveMode(game, mode, resolution string) error {
	return l.store.UpdateGame(game, settings.GameSettings{
		LaunchMode:          settings.LaunchMode(mode),
		ScriptingResolution: resolution,
	})
}

func (l *launches) setMode(game, mode, resolution string) {
	if _, ok := l.games[game]; !ok {
		return
	}
	go func() {
		err := l.saveMode(game, mode, resolution)
		if err != nil {
			log.Printf("save launch mode %s (%s %s): %v", game, mode, resolution, err)
			msg := err.Error()
			if formatted, ok := formatUnsupportedVersionError(err); ok {
				msg = formatted.Error()
			}
			l.update(func() {
				cur := l.screen.LaunchMode(game)
				cur.Error = msg
				l.screen.SetLaunchMode(game, cur)
			})
			return
		}
		if mode == string(settings.LaunchModeAutomation) {
			l.update(l.probeAutomationRuntime)
		}
	}()
}

func (l *launches) update(fn func()) {
	l.window.Update(func() {
		if l.ctx.Err() == nil && !l.window.IsDestroyed() {
			fn()
		}
	})
}

func (l *launches) publish(game string) { l.screen.SetLaunch(game, l.games[game].state) }

// downloadRoot is empty when settings cannot be read, so detection falls back
// to matching each executable anywhere.
func (l *launches) downloadRoot() string {
	prefs, err := l.store.Load()
	if err != nil {
		return ""
	}
	return prefs.Downloads.Directory
}

func launchTitle(game string) string {
	for _, candidate := range launchGames {
		if string(candidate.id) == game {
			return candidate.title
		}
	}
	return game
}

type launchRequest struct {
	game        download.GameID
	mode        app.LaunchModeState
	graphics    *settings.EndfieldGraphics
	hasSnapshot bool
}

func (l *launches) prepareLaunch(game string) (launchRequest, bool) {
	g, ok := l.games[game]
	if !ok || g.active || g.state.Stage == "running" || !l.screen.RuntimeReady() || !l.screen.GameLaunchable(game) {
		return launchRequest{}, false
	}
	req := launchRequest{game: download.GameID(game), mode: l.screen.LaunchMode(game)}
	if req.game == download.Endfield {
		req.graphics, req.hasSnapshot = l.graphicsSnapshot()
	}
	g.active = true
	g.observed = false
	g.state = app.LaunchState{Stage: "preparing"}
	l.publish(game)
	return req, true
}

func (l *launches) loadLaunchSettings(req launchRequest) (string, launch.Options, error) {
	prefs, err := l.store.Load()
	if err != nil {
		return "", launch.Options{}, err
	}
	if req.hasSnapshot {
		prefs.Games.EndfieldGraphics = req.graphics
	}
	opts, err := launch.OptionsFromSettings(prefs, req.game)
	if err != nil {
		return "", launch.Options{}, err
	}
	if req.mode.Mode != "" {
		opts.Mode = settings.LaunchMode(req.mode.Mode)
	}
	if req.mode.Resolution != "" {
		opts.ScriptingResolution = req.mode.Resolution
	}
	return prefs.Downloads.Directory, opts, nil
}

func (l *launches) start(game string) {
	req, ok := l.prepareLaunch(game)
	if !ok {
		return
	}
	g := l.games[game]
	released := l.yieldCache(game)
	go func() {
		if err := waitForCache(l.ctx, released); err != nil {
			l.finish(game, err)
			return
		}
		directory, opts, err := l.loadLaunchSettings(req)
		if err != nil {
			l.finish(game, err)
			return
		}
		ctx, cancel := context.WithTimeout(l.ctx, 15*time.Minute)
		defer cancel()
		session, err := launch.StartWithOptions(ctx, req.game, directory, opts, func(path string) {
			l.update(func() { g.state.LogPath = path; l.publish(game) })
		})
		if err != nil {
			l.finish(game, err)
			return
		}
		// The monitor confirms the PE process separately. The Wine wrapper being
		// alive does not by itself establish a running game.
		l.finish(game, session.Wait())
	}()
}

func (l *launches) finish(game string, err error) {
	if err != nil {
		log.Printf("launch %s: %v", game, err)
	}
	// The cross-process lock can be held during preparation, before a PE
	// process exists. Only an actual process observation establishes running.
	var alreadyRunning bool
	if errors.Is(err, launch.ErrAlreadyRunning) {
		for _, candidate := range launchGames {
			if string(candidate.id) == game {
				var detectionErr error
				alreadyRunning, detectionErr = launch.Running(gamewatch.Capture(candidate.executable), candidate.id, l.downloadRoot())
				if detectionErr != nil {
					err = errors.Join(err, detectionErr)
				}
				break
			}
		}
	}
	l.update(func() {
		g := l.games[game]
		g.finish(game, alreadyRunning, err)
		l.publish(game)
	})
}

func (g *gameLaunch) finish(game string, alreadyRunning bool, err error) {
	g.active = false
	if errors.Is(err, launch.ErrAlreadyRunning) {
		if alreadyRunning {
			g.state.Stage, g.state.Error, g.observed = "running", "", true
		} else {
			g.state.Stage, g.state.Error = "failed", fmt.Sprintf("%s正在其他启动器中启动或运行，请稍后重试。%v", launchTitle(game), err)
		}
	} else if err != nil {
		g.state.Stage, g.state.Error = "failed", fmt.Sprintf("%s无法启动或异常退出：%v", launchTitle(game), err)
	} else if !g.observed {
		g.state.Stage, g.state.Error = "failed", launchTitle(game)+"在启动过程中退出，请查看日志。"
	} else {
		g.state.Stage, g.state.Error = "exited", ""
	}
}

// Also reattaches presentation after restarting the launcher while the game
// stays open. No game is automatically started or terminated by this monitor.
func (l *launches) monitor() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	type observation struct {
		running bool
		message string
	}
	previous := make(map[string]observation)
	var previousOverall observation
	var initialized bool
	for {
		if l.ctx.Err() != nil {
			return
		}
		snapshot := gamewatch.Capture()
		if l.ctx.Err() != nil {
			return
		}
		root := l.downloadRoot()
		running, err := snapshot.Running()
		overall := observation{running: running}
		if err != nil {
			overall.message = err.Error()
		}
		if !initialized || previousOverall != overall {
			l.onGames(running, err)
			previousOverall, initialized = overall, true
		}
		for _, game := range launchGames {
			id := string(game.id)
			running, err := launch.Running(snapshot, game.id, root)
			next := observation{running: running}
			if err != nil {
				next.message = err.Error()
			}
			last, exists := previous[id]
			if exists && last == next {
				continue
			}
			previous[id] = next
			if !exists && next == (observation{}) {
				// With no prior observation, an idle game has no UI state to publish.
				// Later transitions to idle still need to report the exit.
				continue
			}
			l.update(func() {
				g := l.games[id]
				before := g.state
				if next.message != g.state.DetectionError && next.message != "" {
					log.Printf("detect %s: %s", id, next.message)
				}
				g.observe(next.running, next.message)
				if before != g.state {
					l.publish(id)
				}
			})
		}
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (g *gameLaunch) observe(running bool, detectionError string) {
	g.state.DetectionError = detectionError
	if detectionError != "" {
		// A failed snapshot cannot establish that the game has exited.
		return
	}
	if running {
		g.observed = true
		g.state.Stage, g.state.Error = "running", ""
	} else if g.active && g.observed {
		g.state.Stage = "stopping"
	} else if !g.active && g.state.Stage == "running" {
		g.state.Stage = "exited"
	}
}

func (l *launches) openLog(game string) {
	g, ok := l.games[game]
	if !ok || g.state.LogPath == "" {
		return
	}
	path := g.state.LogPath
	go func() {
		if err := mygo.Shell.OpenPath(path); err != nil {
			l.update(func() {
				g.state.Error = fmt.Sprintf("无法打开%s日志目录：%v", launchTitle(game), err)
				l.publish(game)
			})
		}
	}()
}

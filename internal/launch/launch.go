// Package launch adapts installed games to the Wine runtime.
package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"pinion/internal/download"
	"pinion/internal/gamewatch"
	"pinion/internal/paths"
	"pinion/internal/settings"
	"pinion/internal/wine"
)

// Options configures a single game launch as Normal Play or Automation/Scripting Mode.
type Options struct {
	Mode                settings.LaunchMode
	ScriptingResolution string
	AutomationDir       string
	EndfieldGraphics    *settings.EndfieldGraphics
}

type Session struct {
	LogPath              string
	command              *exec.Cmd
	log, lock            *os.File
	runtime              wine.Runtime
	prefix               string
	restoreScreenmanager bool
}

var ErrAlreadyRunning = errors.New("游戏正在启动或运行")

type gameProfile struct {
	id          download.GameID
	title       string
	executable  string
	prefix      string
	backend     string
	graphics    string
	argument    string
	registryKey string
}

func profile(game download.GameID) (gameProfile, error) {
	switch game {
	case download.Arknights:
		return gameProfile{game, "明日方舟", "Arknights.exe", "Arknights", "dxmt", "DXMT / D3D11", "-force-d3d11", ArknightsRegistryKey}, nil
	case download.ArknightsBilibili:
		// A separate prefix keeps Bilibili account data apart from the official client.
		return gameProfile{game, "明日方舟（B 服）", "Arknights.exe", "ArknightsBilibili", "dxmt", "DXMT / D3D11", "-force-d3d11", ArknightsRegistryKey}, nil
	case download.Endfield:
		return gameProfile{game, "明日方舟：终末地", "Endfield.exe", "Endfield", "vulkan", "Vulkan", "-force-vulkan", EndfieldRegistryKey}, nil
	default:
		return gameProfile{}, fmt.Errorf("不支持启动的游戏：%q", game)
	}
}

// OptionsFromSettings resolves per-game launch options from persisted settings.
func OptionsFromSettings(prefs settings.Settings, game download.GameID) (Options, error) {
	mode, err := prefs.EffectiveLaunchMode(string(game))
	if err != nil {
		return Options{}, err
	}
	res, err := prefs.EffectiveScriptingResolution(string(game))
	if err != nil {
		return Options{}, err
	}
	opts := Options{
		Mode:                mode,
		ScriptingResolution: res,
		AutomationDir:       prefs.EffectiveAutomationDir(),
	}
	if game == download.Endfield {
		opts.EndfieldGraphics = prefs.Games.EndfieldGraphics.Clone()
		if _, err := opts.EndfieldGraphics.Resolve(); err != nil {
			return Options{}, err
		}
	}
	return opts, nil
}

func resolveLaunchConfig(game download.GameID, opts Options) (gameProfile, wine.LaunchOptions, error) {
	p, err := profile(game)
	if err != nil {
		return gameProfile{}, wine.LaunchOptions{}, err
	}
	if game != download.Endfield {
		return p, wine.LaunchOptions{Backend: p.backend, RetinaMode: new(true), WineDebug: true}, nil
	}
	graphics, err := opts.EndfieldGraphics.Resolve()
	if err != nil {
		return gameProfile{}, wine.LaunchOptions{}, err
	}
	p.backend = graphics.Backend
	if p.backend == settings.EndfieldBackendDXMT {
		p.graphics, p.argument = "DXMT / D3D11", "-force-d3d11"
	}
	wineOpts := wine.LaunchOptions{
		Backend:    graphics.Backend,
		FrameCap:   graphics.FrameCap,
		MetalFX:    graphics.MetalFX,
		RetinaMode: &graphics.RetinaMode,
		MetalHUD:   graphics.MetalHUD,
		WineDebug:  graphics.WineDebug,
	}
	return p, wineOpts, wineOpts.Validate()
}

func formatLaunchHeader(mode settings.LaunchMode, rt wine.Runtime, prefix, executable, version string, p gameProfile, wineOpts wine.LaunchOptions) string {
	return fmt.Sprintf("Started: %s\nMode: %s\nRuntime: %s (%s)\nPrefix: %s\nGame: %s\nVersion: %s\nGraphics: %s\nOptions: %s\n",
		time.Now().Format(time.RFC3339), mode, rt.Root, rt.ID(), prefix, executable, version, p.graphics, wineOpts.LogSummary(p.argument))
}

// ResolveUnityCLIArgs returns Unity screen CLI flags for Automation/Scripting
// Mode, or nil for Normal Play so native fullscreen/resolution is untouched.
func ResolveUnityCLIArgs(opts Options) ([]string, error) {
	mode := opts.Mode
	if mode == "" {
		mode = settings.LaunchModeNormal
	}
	if err := settings.ValidateLaunchMode(mode); err != nil {
		return nil, err
	}
	if mode == settings.LaunchModeNormal {
		return nil, nil
	}
	res := strings.TrimSpace(opts.ScriptingResolution)
	if res == "" {
		res = settings.DefaultScriptingResolution
	}
	w, h, err := settings.ParseScriptingResolution(res)
	if err != nil {
		return nil, err
	}
	return []string{
		"-screen-fullscreen", "0",
		"-screen-width", strconv.Itoa(w),
		"-screen-height", strconv.Itoa(h),
	}, nil
}

// ResolveAutomationEnv validates/prepares FINEWINE_AUTOMATION_DIR (0700, owned,
// non-symlink, sun_path < 104) and returns per-game IPC environment overrides.
// In Normal Play it returns nil so winemac.drv remains completely dormant.
func ResolveAutomationEnv(opts Options, game download.GameID) ([]string, error) {
	p, err := profile(game)
	if err != nil {
		return nil, err
	}
	mode := opts.Mode
	if mode == "" {
		mode = settings.LaunchModeNormal
	}
	if err := settings.ValidateLaunchMode(mode); err != nil {
		return nil, err
	}
	if mode == settings.LaunchModeNormal {
		return nil, nil
	}
	autoDir, err := settings.EnsureAutomationDir(opts.AutomationDir)
	if err != nil {
		return nil, err
	}
	return []string{
		"FINEWINE_AUTOMATION_DIR=" + autoDir,
		"FINEWINE_AUTOMATION_EXES=" + p.executable,
	}, nil
}

// StartArknights uses the completed installation record, not a guessed version
// path. No game payload, account data, or existing CrossOver bottle is copied.
func StartArknights(ctx context.Context, downloadRoot string, logReady func(string)) (*Session, error) {
	return Start(ctx, download.Arknights, downloadRoot, logReady)
}

// StartEndfield uses Normal Play and recommended Vulkan defaults. To honor saved
// preferences, pass the result of OptionsFromSettings to StartWithOptions.
func StartEndfield(ctx context.Context, downloadRoot string, logReady func(string)) (*Session, error) {
	return Start(ctx, download.Endfield, downloadRoot, logReady)
}

var games = []download.GameID{download.Arknights, download.ArknightsBilibili, download.Endfield}

// LockForUpdate excludes launches and other updates for this game across
// processes. The caller must keep the returned file open throughout installing
// and publishing the completed record, and close it on every exit path.
// A fresh process scan after locking also detects games started outside Pinion.
// An empty downloadRoot treats the executable running anywhere as this game.
func LockForUpdate(game download.GameID, downloadRoot string) (*os.File, error) {
	p, err := profile(game)
	if err != nil {
		return nil, err
	}
	return lockIdleGame(p, downloadRoot)
}

// Running reports whether the main game executable runs from this distribution
// or an unknown location. Helpers do not establish a running game, and
// distributions sharing an executable exclude each other's installations.
func Running(snapshot gamewatch.Snapshot, game download.GameID, downloadRoot string) (bool, error) {
	p, err := profile(game)
	if err != nil {
		return false, err
	}
	return running(snapshot, p, resolveDownloadRoot(downloadRoot))
}

func resolveDownloadRoot(downloadRoot string) string {
	// Installation records and launched program paths use the resolved root.
	if filepath.IsAbs(downloadRoot) {
		if resolved, err := filepath.EvalSymlinks(downloadRoot); err == nil {
			return resolved
		}
	}
	return downloadRoot
}

func running(snapshot gamewatch.Snapshot, p gameProfile, downloadRoot string) (bool, error) {
	if !filepath.IsAbs(downloadRoot) {
		return snapshot.Running(p.executable)
	}
	var others []string
	for _, game := range games {
		if other, err := profile(game); err == nil && game != p.id && strings.EqualFold(other.executable, p.executable) {
			others = append(others, filepath.Join(downloadRoot, string(game)))
		}
	}
	return snapshot.RunningOutside(p.executable, others...)
}

// busy also protects files used by SDK and browser helpers after the main
// executable exits. An uncertain scan must keep updates and launches blocked.
func busy(snapshot gamewatch.Snapshot, p gameProfile, downloadRoot string) (bool, error) {
	downloadRoot = resolveDownloadRoot(downloadRoot)
	main, mainErr := running(snapshot, p, downloadRoot)
	if main || !filepath.IsAbs(downloadRoot) {
		return main, mainErr
	}
	inside, insideErr := snapshot.RunningIn(filepath.Join(downloadRoot, string(p.id)))
	if inside {
		return true, nil
	}
	if mainErr != nil {
		return false, mainErr
	}
	return false, insideErr
}

func lockIdleGame(p gameProfile, downloadRoot string) (*os.File, error) {
	layout, err := paths.Resolve()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(layout.Data, 0700); err != nil {
		return nil, err
	}
	lock, err := acquireLock(filepath.Join(layout.Data, string(p.id)+"-launch.lock"))
	if err != nil {
		return nil, fmt.Errorf("%s：%w", p.title, err)
	}
	occupied, err := busy(gamewatch.Capture(p.executable), p, downloadRoot)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("检查游戏进程：%w", err), lock.Close())
	}
	if occupied {
		return nil, errors.Join(fmt.Errorf("%s：%w", p.title, ErrAlreadyRunning), lock.Close())
	}
	return lock, nil
}

// Start uses Normal Play and recommended defaults. To honor saved
// preferences, pass the result of OptionsFromSettings to StartWithOptions.
func Start(ctx context.Context, game download.GameID, downloadRoot string, logReady func(string)) (*Session, error) {
	return StartWithOptions(ctx, game, downloadRoot, Options{Mode: settings.LaunchModeNormal}, logReady)
}

// StartWithOptions launches a game in either Normal Play or Automation/Scripting Mode.
// Closing the launcher never terminates the started Wine process.
func StartWithOptions(ctx context.Context, game download.GameID, downloadRoot string, opts Options, logReady func(string)) (_ *Session, resultErr error) {
	p, wineOpts, err := resolveLaunchConfig(game, opts)
	if err != nil {
		return nil, err
	}
	mode := opts.Mode
	if mode == "" {
		mode = settings.LaunchModeNormal
	}
	opts.Mode = mode
	if err := settings.ValidateLaunchMode(mode); err != nil {
		return nil, err
	}
	screenArgs, err := ResolveUnityCLIArgs(opts)
	if err != nil {
		return nil, err
	}
	scriptingRes := strings.TrimSpace(opts.ScriptingResolution)
	if mode == settings.LaunchModeAutomation && scriptingRes == "" {
		scriptingRes = settings.DefaultScriptingResolution
	}
	layout, err := paths.Resolve()
	if err != nil {
		return nil, err
	}
	root := layout.Data
	lock, err := lockIdleGame(p, downloadRoot)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, lock.Close())
		}
	}()
	if downloadRoot == "" {
		return nil, errors.New("请先选择游戏下载目录。")
	}
	record, err := download.New(downloadRoot).LoadRecord(p.id)
	if err != nil {
		return nil, fmt.Errorf("读取%s安装记录：%w", p.title, err)
	}
	executable := filepath.Join(record.Directory, p.executable)
	info, err := os.Stat(executable)
	if err != nil {
		return nil, fmt.Errorf("找不到%s游戏文件：%w", p.title, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是普通文件。", p.executable)
	}
	logs := filepath.Join(layout.Logs, string(p.id))
	if err := os.MkdirAll(logs, 0700); err != nil {
		return nil, err
	}
	logPath, err := os.MkdirTemp(logs, time.Now().Format("20060102-150405")+"-")
	if err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(filepath.Join(logPath, "wine.log"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			_, writeErr := fmt.Fprintf(logFile, "\nLaunch failed: %v\n", resultErr)
			resultErr = errors.Join(resultErr, writeErr, logFile.Close())
		}
	}()
	if logReady != nil {
		logReady(logPath)
	}
	var rt wine.Runtime
	var autoEnv []string
	if mode == settings.LaunchModeAutomation {
		autoEnv, err = ResolveAutomationEnv(opts, game)
		if err != nil {
			return nil, err
		}
		rt, err = wine.DiscoverAutomation(ctx)
		if err != nil {
			return nil, err
		}
	} else {
		rt, err = wine.Discover(ctx)
		if err != nil {
			return nil, err
		}
	}
	prefix := filepath.Join(root, "Prefixes", p.prefix)
	if _, err := logFile.WriteString(formatLaunchHeader(mode, rt, prefix, executable, record.Version, p, wineOpts)); err != nil {
		return nil, err
	}
	if mode == settings.LaunchModeAutomation {
		if _, err := fmt.Fprintf(logFile, "Automation: resolution=%s %s\n", scriptingRes, strings.Join(autoEnv, " ")); err != nil {
			return nil, err
		}
	}
	wineOpts.GameLock = lock
	if err := rt.Prepare(ctx, prefix, wineOpts, logFile); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var restoreScreenmanager bool
	if mode == settings.LaunchModeAutomation {
		if _, err := PrepareScriptingScreenmanager(prefix, p.registryKey, scriptingRes); err != nil {
			return nil, fmt.Errorf("准备 MAA 窗口分辨率失败：%w", err)
		}
		restoreScreenmanager = true
		defer func() {
			if resultErr != nil && restoreScreenmanager {
				if _, restoreErr := RestorePendingScreenmanager(prefix); restoreErr != nil {
					resultErr = errors.Join(resultErr, fmt.Errorf("恢复原分辨率配置失败：%w", restoreErr))
				}
			}
		}()
	} else {
		restored, err := RestorePendingScreenmanager(prefix)
		if err != nil {
			return nil, fmt.Errorf("恢复正常游玩分辨率配置失败：%w", err)
		}
		if restored {
			_, _ = fmt.Fprintln(logFile, "Screenmanager: restored pending Normal Play snapshot before launch")
		}
	}

	entry := executable
	args := []string{p.argument}
	if game == download.Endfield {
		parent, err := prepareEndfieldParent(ctx, root, prefix, record.Directory, logFile)
		if err != nil {
			return nil, err
		}
		entry, err = deployEndfieldBootstrap(root)
		if err != nil {
			return nil, fmt.Errorf("准备终末地启动组件：%w", err)
		}
		args, err = endfieldBootstrapArgs(parent, p.argument, screenArgs)
		if err != nil {
			return nil, err
		}
		if _, err := fmt.Fprintf(logFile, "Bootstrap: version=%s sha256=%s\nBootstrap path: %s\nOfficial parent: %s\nMapped game: %s\n", bootstrapVersion, bootstrapIdentity(), entry, parent, endfieldWindowsExecutable); err != nil {
			return nil, err
		}
		if err := logEndfieldPlayerLogs(prefix, logFile); err != nil {
			return nil, err
		}
	} else {
		args = append(args, screenArgs...)
		unityLog := "Z:" + strings.ReplaceAll(filepath.Join(logPath, "unity.log"), "/", "\\")
		args = append(args, "-logFile", unityLog)
	}
	var cmd *exec.Cmd
	if mode == settings.LaunchModeAutomation {
		cmd, err = rt.CommandWithEnv(prefix, entry, args, autoEnv, wineOpts, logFile)
	} else {
		cmd, err = rt.Command(prefix, entry, args, wineOpts, logFile)
	}
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动%s失败：%w", p.title, err)
	}
	return &Session{LogPath: logPath, command: cmd, log: logFile, lock: lock, runtime: rt, prefix: prefix, restoreScreenmanager: restoreScreenmanager}, nil
}

func acquireLock(path string) (*os.File, error) {
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.Join(ErrAlreadyRunning, err, lock.Close())
		}
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}

// Wait must be called exactly once, even when the launcher window closes.
func (s *Session) Wait() error {
	err := s.command.Wait()
	// SDK/browser children can outlive the main PE process. Hold their log and
	// the game lock until Wine confirms the entire prefix has become idle.
	waitErr := s.runtime.Wait(context.Background(), s.prefix, s.log)
	var restoreErr error
	if s.restoreScreenmanager {
		var restored bool
		restored, restoreErr = RestorePendingScreenmanager(s.prefix)
		if restored && restoreErr == nil {
			_, _ = fmt.Fprintln(s.log, "Screenmanager: restored Normal Play resolution snapshot after exit")
		}
	}
	result := errors.Join(err, waitErr, restoreErr)
	_, logErr := fmt.Fprintf(s.log, "\nExited: %s\nResult: %v\n", time.Now().Format(time.RFC3339), result)
	return errors.Join(result, logErr, s.log.Close(), s.lock.Close())
}

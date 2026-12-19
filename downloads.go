package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"
	"pinion/internal/launch"
	"pinion/internal/settings"

	"github.com/egoist/mygo"
)

// These models are confined to the UI thread. Workers capture immutable job
// inputs and publish their results with Window.Update.
type downloadJob struct {
	state            app.DownloadState
	cancel           context.CancelFunc
	token            uint64
	started          bool
	installed        download.Record
	checkCancel      context.CancelFunc
	checkedAt        time.Time
	update           app.GameUpdateState
	latest           *download.VersionInfo
	offer            downloadOffer
	forceFull        bool
	uninstallCancel  context.CancelFunc
	uninstallPending bool
	cache            cacheSchedule
}

// A refreshed binding can have a new version-record inode even though the
// active installation is unchanged. CleanupWarning is not serialized.
func (job *downloadJob) sameInstallation(current download.Record) bool {
	old := job.installed
	return current.Game == old.Game && current.Directory == old.Directory && current.Version == old.Version &&
		current.ManifestMD5 == old.ManifestMD5 && current.InstalledNS == old.InstalledNS && current.CompletedAt.Equal(old.CompletedAt)
}

// Signed URLs may refresh while the download choice and its cost stay fixed.
type downloadOffer struct {
	version, manifest  string
	differential       bool
	download, required int64
}

// Each UI selection publishes a new immutable request before starting work.
// Pointer identity distinguishes repeated selections of the same channel.
type channelSave struct {
	game string
}

type accentSave struct {
	hex string
}

// The worker records the merged values under d.saving before notifying the UI.
type graphicsSave struct {
	graphics  settings.ResolvedEndfieldGraphics
	persisted bool
}

// Only the JSON file controls WineDebug. Merge it inside the store transaction.
func (req *graphicsSave) panelGraphics(prefs *settings.Settings) settings.ResolvedEndfieldGraphics {
	next := req.graphics
	if current := prefs.Games.EndfieldGraphics; current != nil {
		next.WineDebug = current.WineDebug
	}
	return next
}

type directorySave struct {
	channel   *channelSave
	graphics  *graphicsSave
	recovered bool
}

type downloads struct {
	window         *mygo.Window
	screen         *app.App
	store          *settings.Store
	ctx            context.Context
	directory      string
	choosing       bool
	generation     uint64
	nextToken      uint64
	jobs           map[string]*downloadJob
	maintenance    *cacheWork
	manual         *manualCacheRun
	cachePaused    bool
	activeGraphics *settings.EndfieldGraphics
	graphicsLoaded bool
	// saving serializes downloads-side preference writes so latest-selection guards stay ordered.
	saving   sync.Mutex
	channel  atomic.Pointer[channelSave]
	accent   atomic.Pointer[accentSave]
	graphics atomic.Pointer[graphicsSave]
}

func startDownloads(window *mygo.Window, screen *app.App, store *settings.Store) (*downloads, error) {
	if store == nil {
		return nil, errors.New("settings store is nil")
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &downloads{window: window, screen: screen, store: store, ctx: ctx, jobs: make(map[string]*downloadJob), choosing: true}
	window.OnClosed(cancel)
	screen.OnChooseDirectory(d.chooseDirectory)
	screen.OnDownload(d.act)
	screen.OnFullUpdate(d.fullUpdate)
	screen.OnOpenDownload(d.openDirectory)
	screen.OnUninstall(d.prepareUninstall)
	screen.OnCleanCache(d.cleanCaches)
	screen.OnSelectChannel(d.selectChannel)
	screen.OnAccentColorChange(d.selectAccentColor)
	screen.OnChangeEndfieldGraphics(d.changeEndfieldGraphics)
	screen.SetEndfieldGraphics(app.DefaultEndfieldGraphicsState(), true, nil)
	window.OnFocus(func() { d.update(d.idle) })
	screen.SetDownloadDirectory("", true, nil)
	initialChannel := d.channel.Load()
	initialAccent := d.accent.Load()
	go func() {
		prefs, err := d.loadSettings()
		d.update(func() {
			d.applyLoadedSettings(initialChannel, initialAccent, prefs, err)
		})
	}()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.update(d.idle)
			}
		}
	}()
	return d, nil
}

func (d *downloads) graphicsSnapshot() (*settings.EndfieldGraphics, bool) {
	return d.activeGraphics.Clone(), d.graphicsLoaded
}

func (d *downloads) update(fn func()) {
	d.window.Update(func() {
		if !d.window.IsDestroyed() && d.ctx.Err() == nil {
			fn()
		}
	})
}

func (d *downloads) setDirectory(directory string) {
	d.resetManualCache()
	d.yieldCache("")
	for _, job := range d.jobs {
		if job.uninstallCancel != nil {
			job.uninstallCancel()
		}
		if job.checkCancel != nil {
			job.checkCancel()
		}
	}
	d.directory = directory
	d.generation++
	generation := d.generation
	d.screen.SetDownloadDirectory(directory, false, nil)
	for _, game := range []download.GameID{download.Arknights, download.ArknightsBilibili, download.Endfield} {
		key := string(game)
		job := &downloadJob{}
		if directory != "" {
			job.state.Stage = "loading-record"
		}
		d.jobs[key] = job
		d.screen.SetUninstallState(key, app.UninstallIdle)
		d.screen.SetDownload(key, job.state)
		d.screen.SetGameUpdate(key, app.GameUpdateState{})
		if directory == "" {
			continue
		}
		go func() {
			record, err := download.New(directory).LoadRecord(game)
			d.update(func() {
				if d.generation != generation || job.token != 0 {
					return
				}
				d.applyRecord(key, job, record, err)
				if err == nil {
					d.checkGameUpdate(key)
					d.maintainCaches(time.Now())
				}
			})
		}()
	}
}

func (d *downloads) applyRecord(game string, job *downloadJob, record download.Record, err error) {
	*job = downloadJob{token: job.token}
	switch {
	case errors.Is(err, download.ErrUninstallPending):
		job.installed = record
		job.uninstallPending = true
		job.state.Stage = "failed"
	case err == nil && record.Version != "":
		job.installed = record
		job.state = app.DownloadState{Stage: "completed", Version: record.Version, Directory: record.Directory}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		job.state = app.DownloadState{Stage: "failed", Error: fmt.Sprintf("无法读取下载记录：%v", err)}
	}
	d.screen.SetGameUpdate(game, job.update)
	d.screen.SetDownload(game, job.state)
	if job.uninstallPending {
		d.screen.SetUninstallState(game, app.UninstallPartialFailed)
	}
}

func (d *downloads) chooseDirectory() {
	if d.choosing {
		return
	}
	for _, job := range d.jobs {
		if job.uninstallCancel != nil {
			return
		}
		if job.cancel != nil {
			d.screen.SetDownloadDirectory(d.directory, false, errors.New("请先暂停下载，再更改目录。"))
			return
		}
	}
	d.choosing = true
	d.resetManualCache()
	d.yieldCache("")
	d.screen.SetDownloadDirectory(d.directory, true, nil)
	previous := d.directory
	go func() {
		var saved *directorySave
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: d.window, Title: "选择游戏下载目录", ButtonLabel: "选择目录",
			DefaultPath: previous, Directory: true, CreateDirectories: true,
		})
		directory := previous
		if err == nil && len(paths) > 0 && d.ctx.Err() == nil {
			directory, err = settings.ValidateDirectory(paths[0])
			if err == nil {
				saved, err = d.saveDirectory(directory)
			}
		}
		d.update(func() {
			d.choosing = false
			if err != nil {
				log.Printf("choose download directory: %v", err)
				d.screen.SetDownloadDirectory(previous, false, formatSaveDirectoryError(err))
				return
			}
			if len(paths) == 0 {
				d.screen.SetDownloadDirectory(previous, false, nil)
				return
			}
			d.setDirectory(directory)
			d.directorySaved(saved)
		})
	}()
}

func formatUnsupportedVersionError(err error) (error, bool) {
	var unsupported *settings.UnsupportedVersionError
	if errors.As(err, &unsupported) {
		return fmt.Errorf("配置文件版本过新（v%d，当前仅支持 v%d），请升级 Pinion 后再修改设置", unsupported.Found, unsupported.Supported), true
	}
	return nil, false
}

func formatLoadSettingsError(err error) error {
	if msg, ok := formatUnsupportedVersionError(err); ok {
		return msg
	}
	return fmt.Errorf("无法读取下载目录设置，请重新选择目录：%w", err)
}

func formatSaveDirectoryError(err error) error {
	if msg, ok := formatUnsupportedVersionError(err); ok {
		return msg
	}
	return fmt.Errorf("目录未保存，请选择可写入的文件夹：%w", err)
}

func (d *downloads) applyLoadedSettings(initialChannel *channelSave, initialAccent *accentSave, prefs settings.Settings, err error) {
	d.choosing = false
	if err != nil {
		log.Printf("load download settings: %v", err)
		message := formatLoadSettingsError(err)
		d.screen.SetDownloadDirectory("", false, message)
		d.screen.SetEndfieldGraphics(app.DefaultEndfieldGraphicsState(), false, message)
		return
	}
	d.restoreChannel(initialChannel, prefs.Games.ArknightsChannel)
	d.restoreAccentColor(initialAccent, prefs.Appearance.AccentColor)
	resolved, graphicsErr := prefs.Games.EndfieldGraphics.Resolve()
	if graphicsErr != nil {
		log.Printf("load Endfield graphics: %v", graphicsErr)
		d.activeGraphics = prefs.Games.EndfieldGraphics.Clone()
	} else {
		d.activeGraphics = resolved.Persisted()
	}
	d.graphicsLoaded = true
	d.screen.SetEndfieldGraphics(app.EndfieldGraphicsState(resolved), false, graphicsErr)
	d.setDirectory(prefs.Downloads.Directory)
}

func (d *downloads) loadSettings() (settings.Settings, error) {
	d.saving.Lock()
	defer d.saving.Unlock()
	return d.store.Load()
}

func (d *downloads) restoreChannel(initial *channelSave, game string) {
	if d.channel.Load() == initial {
		d.screen.SetArknightsChannel(game)
	}
}

func (d *downloads) restoreAccentColor(initial *accentSave, hex string) {
	if d.accent.Load() == initial && hex != "" {
		d.screen.SetAccentColor(hex)
	}
}

// Only explicitly choosing a directory recovers unreadable settings. Preserve
// the latest UI choice even if its earlier save failed on the damaged file.
// Future-version configs are never overwritten.
func (d *downloads) saveDirectory(directory string) (*directorySave, error) {
	if directory != "" {
		validated, err := settings.ValidateDirectory(directory)
		if err != nil {
			return nil, err
		}
		directory = validated
	}
	d.saving.Lock()
	defer d.saving.Unlock()
	saved := &directorySave{}
	var graphicsReq *graphicsSave
	err := d.store.UpdateOrRecover(func(prefs *settings.Settings, loadErr error) error {
		saved.recovered = loadErr != nil
		prefs.Downloads.Directory = directory
		saved.channel = d.channel.Load()
		if saved.channel != nil {
			prefs.Games.ArknightsChannel = saved.channel.game
		}
		if accentReq := d.accent.Load(); accentReq != nil {
			prefs.Appearance.AccentColor = accentReq.hex
		}
		graphicsReq = d.graphics.Load()
		if graphicsReq != nil && (saved.recovered || !graphicsReq.persisted) {
			next := graphicsReq.panelGraphics(prefs)
			if err := next.Validate(); err != nil {
				return err
			}
			prefs.Games.EndfieldGraphics = next.Persisted()
			saved.graphics = &graphicsSave{graphics: next, persisted: true}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Retire earlier save results still queued for delivery to the UI.
	if req := saved.channel; req != nil {
		saved.channel = new(*req)
		d.channel.CompareAndSwap(req, saved.channel)
	}
	if saved.graphics != nil {
		d.graphics.CompareAndSwap(graphicsReq, saved.graphics)
	}
	return saved, nil
}

func (d *downloads) directorySaved(saved *directorySave) {
	if saved.channel != nil {
		d.channelSaved(saved.channel, nil)
	}
	if saved.graphics != nil {
		d.graphicsSaved(saved.graphics, nil)
	} else if saved.recovered && d.graphics.Load() == nil {
		d.activeGraphics = settings.DefaultEndfieldGraphics().Persisted()
		d.graphicsLoaded = true
		d.screen.SetEndfieldGraphics(app.DefaultEndfieldGraphicsState(), false, nil)
	}
}

func (d *downloads) stageGraphics(state app.EndfieldGraphicsState) *graphicsSave {
	req := &graphicsSave{graphics: settings.ResolvedEndfieldGraphics(state)}
	d.activeGraphics = req.graphics.Persisted()
	d.graphicsLoaded = true
	d.graphics.Store(req)
	d.screen.SetEndfieldGraphicsSaveError(nil)
	return req
}

func (d *downloads) changeEndfieldGraphics(state app.EndfieldGraphicsState) {
	req := d.stageGraphics(state)
	go func() {
		err := d.saveGraphics(req)
		d.update(func() { d.graphicsSaved(req, err) })
	}()
}

func (d *downloads) saveGraphics(req *graphicsSave) error {
	d.saving.Lock()
	defer d.saving.Unlock()
	if d.graphics.Load() != req || req.persisted {
		return nil
	}
	if err := req.graphics.Validate(); err != nil {
		return err
	}
	var next settings.ResolvedEndfieldGraphics
	if err := d.store.Update(func(prefs *settings.Settings) error {
		next = req.panelGraphics(prefs)
		prefs.Games.EndfieldGraphics = next.Persisted()
		return nil
	}); err != nil {
		return err
	}
	req.graphics, req.persisted = next, true
	return nil
}

func (d *downloads) graphicsSaved(req *graphicsSave, err error) {
	if d.graphics.Load() != req {
		return
	}
	if err != nil {
		log.Printf("save Endfield graphics: %v", err)
		if formatted, ok := formatUnsupportedVersionError(err); ok {
			err = formatted
		}
	} else {
		d.activeGraphics = req.graphics.Persisted()
		d.screen.SetEndfieldGraphics(app.EndfieldGraphicsState(req.graphics), false, nil)
	}
	d.screen.SetEndfieldGraphicsSaveError(err)
}

func (d *downloads) saveChannel(request *channelSave) error {
	d.saving.Lock()
	defer d.saving.Unlock()
	if d.channel.Load() != request {
		return nil
	}
	return d.store.UpdateArknightsChannel(request.game)
}

func (d *downloads) channelSaved(request *channelSave, err error) {
	if d.channel.Load() != request {
		return
	}
	d.screen.SetChannelSaveError(err)
	if err != nil {
		log.Printf("save Arknights channel: %v", err)
	}
}

// selectChannel remembers the Arknights channel; running jobs are unaffected.
func (d *downloads) selectChannel(game string) {
	request := &channelSave{game: game}
	d.channel.Store(request)
	d.screen.SetChannelSaveError(nil)
	go func() {
		err := d.saveChannel(request)
		d.update(func() { d.channelSaved(request, err) })
	}()
}

func (d *downloads) saveAccentColor(request *accentSave) error {
	d.saving.Lock()
	defer d.saving.Unlock()
	if d.accent.Load() != request {
		return nil
	}
	return d.store.UpdateAccentColor(request.hex)
}

func (d *downloads) selectAccentColor(hex string) {
	request := &accentSave{hex: hex}
	d.accent.Store(request)
	go func() {
		if err := d.saveAccentColor(request); err != nil {
			log.Printf("save accent color %s: %v", hex, err)
		}
	}()
}

func (d *downloads) fullUpdate(game string) {
	job := d.jobs[game]
	if job == nil || job.uninstallCancel != nil || job.cancel != nil || job.installed.Version == "" || !job.state.Differential || (job.state.Stage != "ready" && job.state.Stage != "failed") || d.choosing || d.screen.GameBusy(game) {
		return
	}
	job.forceFull = true
	job.started = false
	job.offer = downloadOffer{}
	d.act(game)
}

func (d *downloads) act(game string) {
	job := d.jobs[game]
	if job == nil || job.uninstallCancel != nil || job.uninstallPending || job.state.Stage == "loading-record" || d.directory == "" || d.choosing {
		return
	}
	if job.cancel != nil {
		job.state.Stage = "pausing"
		d.screen.SetDownload(game, job.state)
		job.cancel()
		return
	}
	updating := job.installed.Version != ""
	if updating && d.screen.GameBusy(game) {
		job.update.ActionError = "请先退出游戏，再安装更新。"
		d.screen.SetGameUpdate(game, job.update)
		return
	}
	if job.state.Stage == "completed" && (job.latest == nil || !job.latest.UpdateAvailable(job.installed)) {
		return
	}
	for key, other := range d.jobs {
		if key != game && other.cancel != nil {
			message := "另一款游戏正在下载，请先暂停后再试。"
			if job.state.Stage == "completed" {
				job.update.ActionError = message
				d.screen.SetGameUpdate(game, job.update)
			} else {
				job.state.Error = message
				d.screen.SetDownload(game, job.state)
			}
			return
		}
	}
	install := job.state.Stage == "ready" || job.started
	job.update.ActionError = ""
	job.started = install
	directory := d.directory
	ctx, cancel := context.WithCancel(d.ctx)
	job.cancel = cancel
	if job.checkCancel != nil {
		job.checkCancel()
		job.checkCancel = nil
	}
	d.nextToken++
	job.token = d.nextToken
	token := job.token
	job.state.Stage, job.state.Error, job.state.BytesPerSecond = "checking", "", 0
	job.state.Updating = updating
	d.screen.SetDownload(game, job.state)
	go d.run(ctx, cancel, game, directory, token, install, updating, job.forceFull, job.offer, d.yieldCache(game))
}

func (d *downloads) run(ctx context.Context, cancel context.CancelFunc, game, directory string, token uint64, install, updating, forceFull bool, accepted downloadOffer, released <-chan struct{}) {
	defer cancel()
	if err := waitForCache(ctx, released); err != nil {
		d.finish(game, token, err, download.Record{}, false)
		return
	}
	if _, err := settings.ValidateDirectory(directory); err != nil {
		d.finish(game, token, err, download.Record{}, false)
		return
	}
	manager := download.New(directory)
	var plan download.Plan
	var err error
	if updating && !forceFull {
		plan, err = manager.ResolveUpdate(ctx, download.GameID(game))
	} else {
		plan, err = manager.Resolve(ctx, download.GameID(game))
	}
	if err != nil {
		d.finish(game, token, err, download.Record{}, plan.Differential)
		return
	}
	offer := downloadOffer{plan.Version, plan.ManifestMD5, plan.Differential, plan.DownloadBytes, plan.RequiredBytes}
	if !install || offer != accepted {
		d.update(func() {
			job := d.jobs[game]
			if job.token != token {
				return
			}
			job.cancel = nil
			if job.state.Stage == "pausing" {
				job.state.Stage = "paused"
			} else {
				job.offer = offer
				job.started = false
				job.state = app.DownloadState{Stage: "ready", Version: plan.Version, Directory: directory, TotalBytes: plan.DownloadBytes, RequiredBytes: plan.RequiredBytes, Updating: updating, Differential: plan.Differential}
			}
			d.screen.SetDownload(game, job.state)
		})
		return
	}
	lock, err := launch.LockForUpdate(download.GameID(game), directory)
	if err != nil {
		d.finish(game, token, fmt.Errorf("无法开始安装，请确认游戏已退出：%w", err), download.Record{}, plan.Differential)
		return
	}
	var lastUpdate, speedStart time.Time
	var previousStage, previousFile string
	var speedStartBytes int64
	var speed float64
	record, err := manager.Install(ctx, plan, func(progress download.Progress) {
		now := time.Now()
		stage := string(progress.Stage)
		// The first event for each package includes any bytes already on disk.
		// Reset the speed baseline there so cache reuse is not network traffic.
		if stage != previousStage || progress.File != previousFile {
			speedStart, speedStartBytes, speed = now, progress.DoneBytes, 0
		} else if elapsed := now.Sub(speedStart).Seconds(); elapsed >= 1 {
			speed = float64(progress.DoneBytes-speedStartBytes) / elapsed
			speedStart, speedStartBytes = now, progress.DoneBytes
		}
		// Each update rebuilds the native window. Bound progress redraws even
		// when extraction or verification advances through many small files;
		// phase changes and the final total still appear immediately.
		if stage == previousStage && now.Sub(lastUpdate) < 500*time.Millisecond && progress.DoneBytes != progress.TotalBytes {
			return
		}
		lastUpdate, previousStage, previousFile = now, stage, progress.File
		state := app.DownloadState{Stage: stage, Version: plan.Version, Directory: directory, File: progress.File, DoneBytes: progress.DoneBytes, TotalBytes: progress.TotalBytes, BytesPerSecond: max(0, speed), Updating: updating, Differential: plan.Differential}
		d.publishProgress(game, token, state)
	})
	// Even an interrupted update can atomically replace the old version's
	// completed.json. Bind the next confirmation to the surviving record.
	if err != nil && (updating || errors.Is(err, download.ErrUninstallPending)) {
		var readErr error
		record, readErr = manager.LoadRecord(download.GameID(game))
		if readErr != nil {
			log.Printf("reload %s after install: %v", game, errors.Join(err, readErr, lock.Close()))
			d.update(func() {
				job := d.jobs[game]
				if job.token == token {
					d.applyRecord(game, job, record, readErr)
				}
			})
			return
		}
	}
	d.finish(game, token, errors.Join(err, lock.Close()), record, plan.Differential)
}

func (d *downloads) publishProgress(game string, token uint64, state app.DownloadState) {
	mygo.RunOnMain(func() {
		if d.window.IsDestroyed() || d.ctx.Err() != nil {
			return
		}
		apply := func() {
			job := d.jobs[game]
			if job.token == token && job.cancel != nil && job.state.Stage != "pausing" {
				job.state = state
				d.screen.SetDownload(game, state)
			}
		}
		if d.screen.SelectedGame() == game {
			d.update(apply)
		} else {
			// Keep the model current on the UI thread without rebuilding an
			// unrelated page. Navigation will render the latest progress.
			apply()
		}
	})
}

func (d *downloads) finish(game string, token uint64, err error, record download.Record, differential bool) {
	d.update(func() {
		job := d.jobs[game]
		if job.token != token {
			return
		}
		job.cancel = nil
		if err != nil && job.state.Updating && record.Version != "" {
			if job.sameInstallation(record) {
				record.CleanupWarning = job.installed.CleanupWarning
			}
			job.installed = record
		}
		job.state.BytesPerSecond = 0
		job.state.Differential = differential
		switch {
		case errors.Is(err, context.Canceled):
			job.state.Stage, job.state.Error = "paused", ""
		case err != nil:
			log.Printf("download %s: %v", game, err)
			job.state.Stage, job.state.Error = "failed", err.Error()
		default:
			if record.CleanupWarning != nil {
				log.Printf("cleanup %s: %v", game, record.CleanupWarning)
			}
			job.state = app.DownloadState{Stage: "completed", Version: record.Version, Directory: record.Directory}
			job.installed = record
			job.started = false
			job.cache = cacheSchedule{}
			job.offer = downloadOffer{}
			job.forceFull = false
			job.latest = nil
			job.update = app.GameUpdateState{}
			d.screen.SetGameUpdate(game, job.update)
		}
		d.screen.SetDownload(game, job.state)
		if err == nil {
			d.checkGameUpdate(game)
			d.maintainCaches(time.Now())
		}
	})
}

// Failures retry automatically; a successful check stays quiet for 30 minutes.
func (d *downloads) checkGameUpdates() {
	for game, job := range d.jobs {
		interval := 30 * time.Minute
		if job.update.Error != "" {
			interval = time.Minute
		}
		if time.Since(job.checkedAt) >= interval {
			d.checkGameUpdate(game)
		}
	}
}

func (d *downloads) checkGameUpdate(game string) {
	job := d.jobs[game]
	if d.ctx.Err() != nil || d.choosing || job == nil || job.uninstallCancel != nil || job.state.Stage != "completed" || job.checkCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(d.ctx)
	job.checkCancel = cancel
	job.checkedAt = time.Now()
	installed := job.installed
	token := job.token
	if job.update.Stage != "available" {
		job.update = app.GameUpdateState{Stage: "checking", InstalledVersion: installed.Version}
	}
	d.screen.SetGameUpdate(game, job.update)
	go func() {
		defer cancel()
		latest, err := download.New("").LatestVersion(ctx, download.GameID(game))
		d.update(func() {
			if d.jobs[game] != job || job.token != token || job.state.Stage != "completed" || job.installed != installed {
				return
			}
			job.checkCancel = nil
			state := app.GameUpdateState{Stage: "current", InstalledVersion: installed.Version, LatestVersion: latest.Version}
			if err != nil {
				log.Printf("check game update %s: %v", game, err)
				state.Stage, state.Error = "failed", err.Error()
				if job.latest != nil && job.latest.UpdateAvailable(installed) {
					state.Stage, state.LatestVersion = "available", job.latest.Version
				}
			} else if latest.UpdateAvailable(installed) {
				state.Stage = "available"
			}
			if err == nil {
				job.latest = &latest
			}
			job.update = state
			d.screen.SetGameUpdate(game, state)
		})
	}()
}

func (d *downloads) openDirectory(game string) {
	job := d.jobs[game]
	if job == nil || job.uninstallCancel != nil || job.state.Stage != "completed" {
		return
	}
	directory := job.state.Directory
	token := job.token
	go func() {
		err := mygo.Shell.OpenPath(directory)
		if err != nil {
			d.update(func() {
				if job == d.jobs[game] && job.token == token {
					job.state.Error = fmt.Sprintf("无法打开游戏目录：%v", err)
					d.screen.SetDownload(game, job.state)
				}
			})
		}
	}()
}

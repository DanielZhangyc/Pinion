package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"
	"pinion/internal/launch"
)

// Per installation, not per focus event or update check. Lock contention
// does not consume the single retry for a failed verification or removal.
type cacheSchedule struct {
	done, failed bool
	next         time.Time
}

type manualCacheRun struct {
	directory   string
	generation  uint64
	queue       []string
	removed     int
	freedBytes  int64
	skippedBusy bool
	firstErr    error
}

type cacheWork struct {
	game      string
	directory string
	job       *downloadJob
	token     uint64
	installed download.Record
	manual    *manualCacheRun
	cancel    context.CancelFunc
	released  chan struct{}
}

func (d *downloads) idle() {
	d.checkGameUpdates()
	d.maintainCaches(time.Now())
}

func (d *downloads) resetManualCache() {
	d.manual = nil
	d.screen.SetCacheCleanup(app.CacheCleanupState{})
}

func (d *downloads) cleanCaches() {
	if d.manual != nil || d.directory == "" || d.choosing || d.ctx.Err() != nil {
		return
	}
	if d.cachePaused {
		d.screen.SetCacheCleanup(app.CacheCleanupState{Stage: app.CacheCleanupDone, SkippedBusy: true})
		return
	}
	type candidate struct {
		game    string
		volumes int
		bytes   int64
	}
	manager := download.New(d.directory)
	var list []candidate
	skippedBusy := false
	for _, channel := range launchGames {
		game := string(channel.id)
		job := d.jobs[game]
		if job == nil {
			continue
		}
		if job.cancel != nil || job.uninstallCancel != nil || job.uninstallPending ||
			d.screen.GameBusy(game) || job.state.Stage == "loading-record" {
			skippedBusy = true
			continue
		}
		if job.state.Stage != "completed" {
			continue
		}
		volumes, bytes := manager.PendingCacheHint(job.installed)
		list = append(list, candidate{game: game, volumes: volumes, bytes: bytes})
	}
	if len(list) == 0 {
		d.screen.SetCacheCleanup(app.CacheCleanupState{Stage: app.CacheCleanupDone, SkippedBusy: skippedBusy})
		return
	}
	slices.SortStableFunc(list, func(a, b candidate) int {
		if c := cmp.Compare(a.bytes, b.bytes); c != 0 {
			return c
		}
		return cmp.Compare(a.volumes, b.volumes)
	})
	queue := make([]string, len(list))
	for i, c := range list {
		queue[i] = c.game
	}
	d.manual = &manualCacheRun{
		directory:   d.directory,
		generation:  d.generation,
		queue:       queue,
		skippedBusy: skippedBusy,
	}
	d.screen.SetCacheCleanup(app.CacheCleanupState{Stage: app.CacheCleanupRunning})
	if d.maintenance != nil {
		// Hand off from background maintenance through the single UI-thread slot.
		d.maintenance.cancel()
		return
	}
	d.maintainCaches(time.Now())
}

// One worker at a time, with all scheduling decisions on the UI thread.
func (d *downloads) maintainCaches(now time.Time) {
	if d.maintenance != nil || d.choosing || d.directory == "" || d.ctx.Err() != nil {
		return
	}
	if d.manual != nil {
		d.dispatchManual(now)
		return
	}
	if d.cachePaused {
		return
	}
	manager := download.New(d.directory)
	var best *downloadJob
	var bestGame string
	var bestVolumes int
	var bestBytes int64
	for _, channel := range launchGames {
		game := string(channel.id)
		job := d.jobs[game]
		if job == nil || job.state.Stage != "completed" || job.cancel != nil ||
			job.uninstallCancel != nil || job.uninstallPending || job.cache.done ||
			now.Before(job.cache.next) || d.screen.GameBusy(game) {
			continue
		}
		volumes, bytes := manager.PendingCacheHint(job.installed)
		if best == nil || bytes < bestBytes || bytes == bestBytes && volumes < bestVolumes {
			best, bestGame, bestVolumes, bestBytes = job, game, volumes, bytes
		}
	}
	if best == nil {
		return
	}
	ctx, cancel := context.WithCancel(d.ctx)
	work := &cacheWork{game: bestGame, directory: d.directory, job: best, token: best.token,
		installed: best.installed, cancel: cancel, released: make(chan struct{})}
	d.maintenance = work
	go d.runMaintenance(ctx, work, now)
}

func (d *downloads) dispatchManual(now time.Time) {
	run := d.manual
	if run == nil {
		return
	}
	if d.cachePaused {
		run.skippedBusy = true
		d.finishManual()
		return
	}
	for len(run.queue) > 0 {
		game := run.queue[0]
		run.queue = run.queue[1:]
		job := d.jobs[game]
		if job == nil {
			continue
		}
		if job.cancel != nil || job.uninstallCancel != nil || job.uninstallPending ||
			d.screen.GameBusy(game) || job.state.Stage == "loading-record" {
			run.skippedBusy = true
			continue
		}
		if job.state.Stage != "completed" {
			continue
		}
		ctx, cancel := context.WithCancel(d.ctx)
		work := &cacheWork{
			game:      game,
			directory: d.directory,
			job:       job,
			token:     job.token,
			installed: job.installed,
			manual:    run,
			cancel:    cancel,
			released:  make(chan struct{}),
		}
		d.maintenance = work
		go d.runMaintenance(ctx, work, now)
		return
	}
	d.finishManual()
}

func (d *downloads) finishManual() {
	run := d.manual
	if run == nil {
		return
	}
	d.manual = nil
	state := app.CacheCleanupState{
		Stage:       app.CacheCleanupDone,
		Removed:     run.removed,
		FreedBytes:  run.freedBytes,
		SkippedBusy: run.skippedBusy,
	}
	if run.firstErr != nil {
		state.Stage = app.CacheCleanupFailed
		state.Error = run.firstErr.Error()
	}
	d.screen.SetCacheCleanup(state)
}

func (d *downloads) runMaintenance(ctx context.Context, work *cacheWork, now time.Time) {
	var res download.CacheCleanupResult
	lock, err := launch.LockForUpdate(work.installed.Game, work.directory)
	if err == nil {
		res, err = download.New(work.directory).MaintainCache(ctx, work.installed)
		err = errors.Join(err, lock.Close())
	}
	// Foreground workers need only the locks, never a UI round trip.
	close(work.released)
	d.update(func() {
		defer work.cancel()
		d.maintenance = nil
		job := d.jobs[work.game]
		sameJob := job == work.job && job.token == work.token
		if ctx.Err() == nil && sameJob {
			switch {
			case err == nil:
				job.cache.done = true
				job.cache.failed = false
			case errors.Is(err, launch.ErrAlreadyRunning), errors.Is(err, download.ErrStorageBusy):
				job.cache.next = now.Add(time.Minute)
			default:
				log.Printf("cache maintenance %s: %v", work.game, err)
				job.cache.done = job.cache.failed
				job.cache.failed = true
				job.cache.next = now.Add(5 * time.Minute)
			}
		}
		if run := work.manual; run != nil && d.manual == run && d.directory == run.directory && d.generation == run.generation {
			run.removed += res.Removed
			run.freedBytes += res.FreedBytes
			switch {
			case ctx.Err() != nil:
				run.skippedBusy = true
			case err == nil:
			case errors.Is(err, launch.ErrAlreadyRunning), errors.Is(err, download.ErrStorageBusy):
				run.skippedBusy = true
			default:
				if !sameJob {
					log.Printf("cache maintenance %s: %v", work.game, err)
				}
				if run.firstErr == nil {
					run.firstErr = err
				}
			}
		}
		d.maintainCaches(now)
	})
}

// Runtime actions take all three launch locks. Keep other channels from
// starting between cancellation and acquisition. Both calls run on the UI
// thread, and runtimeSetup already serializes these actions.
func (d *downloads) pauseMaintenance() (<-chan struct{}, func()) {
	d.cachePaused = true
	return d.yieldCache(""), func() {
		d.cachePaused = false
		d.maintainCaches(time.Now())
	}
}

// Called on the UI thread. An empty game cancels any channel.
func (d *downloads) yieldCache(game string) <-chan struct{} {
	if work := d.maintenance; work != nil && (game == "" || work.game == game) {
		work.job.cache.next = time.Now().Add(time.Minute)
		work.cancel()
		return work.released
	}
	return nil
}

func waitForCache(ctx context.Context, released <-chan struct{}) error {
	if released != nil {
		select {
		case <-released:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

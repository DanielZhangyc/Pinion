package main

import (
	"context"
	"errors"
	"log"
	"time"

	"pinion/internal/download"
	"pinion/internal/launch"
)

// Per installation, not per focus event or update check. Lock contention
// does not consume the single retry for a failed verification or removal.
type cacheSchedule struct {
	done, failed bool
	next         time.Time
}

type cacheWork struct {
	game      string
	directory string
	job       *downloadJob
	token     uint64
	installed download.Record
	cancel    context.CancelFunc
	released  chan struct{}
}

func (d *downloads) idle() {
	d.checkGameUpdates()
	d.maintainCaches(time.Now())
}

// One worker at a time, with all scheduling decisions on the UI thread.
func (d *downloads) maintainCaches(now time.Time) {
	if d.cachePaused || d.maintenance != nil || d.choosing || d.directory == "" || d.ctx.Err() != nil {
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

func (d *downloads) runMaintenance(ctx context.Context, work *cacheWork, now time.Time) {
	lock, err := launch.LockForUpdate(work.installed.Game, work.directory)
	if err == nil {
		_, err = download.New(work.directory).MaintainCache(ctx, work.installed)
		err = errors.Join(err, lock.Close())
	}
	// Foreground workers need only the locks, never a UI round trip.
	close(work.released)
	d.update(func() {
		defer work.cancel()
		d.maintenance = nil
		job := d.jobs[work.game]
		if ctx.Err() == nil && job == work.job && job.token == work.token {
			switch {
			case err == nil:
				job.cache.done = true
			case errors.Is(err, launch.ErrAlreadyRunning), errors.Is(err, download.ErrStorageBusy):
				job.cache.next = now.Add(time.Minute)
			default:
				log.Printf("cache maintenance %s: %v", work.game, err)
				job.cache.done = job.cache.failed
				job.cache.failed = true
				job.cache.next = now.Add(5 * time.Minute)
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

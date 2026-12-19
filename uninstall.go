package main

import (
	"context"
	"errors"
	"log"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"
	"pinion/internal/launch"
)

// Capture the backend's installation identity before showing the confirmation.
// The visible version can belong to a pending update.
func (d *downloads) prepareUninstall(game string) func() {
	job := d.jobs[game]
	if job == nil || job.installed.Game != download.GameID(game) || d.directory == "" {
		return nil
	}
	directory, generation := d.directory, d.generation
	confirmed, token := job.installed, job.token
	return func() {
		if d.ctx.Err() != nil || d.generation != generation || d.directory != directory ||
			d.jobs[game] != job || job.token != token || d.screen.SelectedGame() != game {
			return
		}
		if job.installed != confirmed {
			d.screen.SetUninstallState(game, app.UninstallTargetChanged)
			return
		}
		if d.choosing || job.cancel != nil || job.uninstallCancel != nil || d.screen.GameBusy(game) {
			d.screen.SetUninstallState(game, app.UninstallBusy)
			return
		}
		if job.checkCancel != nil {
			job.checkCancel()
			job.checkCancel = nil
			job.checkedAt = time.Time{}
			if job.update.Stage == "checking" {
				job.update = app.GameUpdateState{}
				d.screen.SetGameUpdate(game, job.update)
			}
		}
		d.nextToken++
		job.token = d.nextToken
		ctx, cancel := context.WithCancel(d.ctx)
		job.uninstallCancel = cancel
		d.screen.SetUninstallState(game, app.UninstallRunning)
		d.screen.SetDownload(game, app.DownloadState{Stage: "uninstalling"})
		go d.uninstall(ctx, cancel, directory, confirmed, job, job.token, generation, d.yieldCache(game))
	}
}

func (d *downloads) uninstall(ctx context.Context, cancel context.CancelFunc, directory string, confirmed download.Record, job *downloadJob, token, generation uint64, released <-chan struct{}) {
	if err := waitForCache(ctx, released); err != nil {
		cancel()
		return
	}
	game := string(confirmed.Game)
	manager := download.New(directory)
	lock, err := launch.LockForUpdate(confirmed.Game, directory)
	if err == nil {
		err = errors.Join(manager.Uninstall(ctx, confirmed), lock.Close())
	}
	var current download.Record
	var readErr error
	state := app.UninstallIdle
	if err != nil {
		log.Printf("uninstall %s: %v", game, err)
		switch {
		case errors.Is(err, download.ErrUninstallPending):
			current, readErr = confirmed, err
		case errors.Is(err, launch.ErrAlreadyRunning), errors.Is(err, download.ErrStorageBusy):
			state = app.UninstallBusy
		default:
			switch {
			case errors.Is(err, download.ErrUninstallUnsafe):
				state = app.UninstallUnsafeTarget
			case errors.Is(err, download.ErrStorageChanged):
				state = app.UninstallTargetChanged
			default:
				state = app.UninstallFailed
			}
			// Never use the refreshed record to retry without another confirmation.
			current, readErr = manager.LoadRecord(confirmed.Game)
		}
	}
	d.update(func() {
		defer cancel()
		if ctx.Err() != nil || d.generation != generation || d.jobs[game] != job || job.token != token {
			return
		}
		job.uninstallCancel = nil
		if err == nil {
			d.screen.ClearLaunchFailure(game)
		}
		if state == app.UninstallBusy {
			d.screen.SetDownload(game, job.state)
			if job.uninstallPending {
				d.screen.SetUninstallState(game, app.UninstallPartialFailed)
			}
		} else if readErr == nil && !job.uninstallPending && job.sameInstallation(current) {
			// A rejected uninstall must not discard the update offer or progress.
			current.CleanupWarning = job.installed.CleanupWarning
			job.installed = current
			d.screen.SetDownload(game, job.state)
		} else {
			d.applyRecord(game, job, current, readErr)
			if job.uninstallPending {
				return
			}
		}
		d.screen.SetUninstallState(game, state)
	})
}

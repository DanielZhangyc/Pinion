package main

import (
	"context"
	"errors"
	"log"

	"pinion/internal/download"
	"pinion/internal/launch"
	"pinion/internal/paths"
)

// A nil snapshot requests a read-only scan. Only a confirmed selection
// supplies the original snapshot, never file names from the view.
func (d *downloads) storage(snapshot *download.StorageSnapshot, games []download.GameID) context.CancelFunc {
	ctx, cancel := context.WithCancel(d.ctx)
	directory, generation := d.directory, d.generation
	// An accepted update may still be resolving its plan without the install lock.
	var busy []download.GameID
	clearWarning := make(map[download.GameID]func())
	for key, job := range d.jobs {
		game := download.GameID(key)
		if job.cancel != nil || d.screen.GameBusy(key) {
			busy = append(busy, game)
		}
		if directory == "" || job.state.CleanupWarning == "" {
			continue
		}
		token, version := job.token, job.state.Version
		if snapshot != nil && snapshot.Channels[game].Volumes > 0 && snapshot.Channels[game].Version != version {
			continue
		}
		// Run only on the UI thread, against the installation that raised the warning.
		clearWarning[game] = func() {
			if d.generation != generation || d.jobs[key] != job || job.token != token {
				return
			}
			if job.state.Version == version && job.state.CleanupWarning != "" {
				job.state.CleanupWarning = ""
				d.screen.SetDownload(key, job.state)
			}
		}
	}
	go func() {
		results := make(map[download.GameID]download.CleanupResult)
		for _, game := range games {
			if ctx.Err() != nil {
				return
			}
			lock, err := launch.LockForUpdate(game, directory)
			var result download.CleanupResult
			if err != nil {
				result = download.CleanupResult{Remaining: snapshot.Channels[game].Volumes, Err: errors.Join(download.ErrStorageBusy, err)}
			} else {
				result = snapshot.CleanChannel(ctx, game)
				result.Err = errors.Join(result.Err, lock.Close())
			}
			if result.Err != nil && ctx.Err() == nil {
				log.Printf("clean %s: %v", game, result.Err)
			}
			results[game] = result
			if errors.Is(result.Err, download.ErrStorageBusy) {
				// Keep both lock conflicts unavailable until a fresh scan.
				busy = append(busy, game)
			}
			if clear := clearWarning[game]; clear != nil && result.Err == nil && result.Remaining == 0 {
				// A committed deletion outlives the panel, but not a new installation.
				d.update(clear)
			}
		}
		if ctx.Err() != nil {
			return
		}
		layout, err := paths.Resolve()
		var next *download.StorageSnapshot
		if err == nil {
			next, err = download.ScanStorage(ctx, directory, layout, busy...)
		}
		d.update(func() {
			defer cancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("scan storage: %v", err)
			} else {
				// A moved or replaced last volume leaves no candidate version.
				for game, clear := range clearWarning {
					if usage := next.Channels[game]; usage.Err == nil && usage.Volumes == 0 {
						clear()
					}
				}
			}
			d.screen.SetStorage(next, results)
		})
	}()
	return cancel
}

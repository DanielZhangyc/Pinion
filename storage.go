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
	warnings := make(map[download.GameID]uint64)
	for key, job := range d.jobs {
		game := download.GameID(key)
		if job.cancel != nil || d.screen.GameBusy(key) {
			busy = append(busy, game)
		}
		if snapshot != nil && job.state.CleanupWarning != "" && job.state.Version == snapshot.Channels[game].Version {
			warnings[game] = job.token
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
			if token, ok := warnings[game]; ok && result.Err == nil && result.Remaining == 0 {
				// A committed deletion outlives the panel, but not a new installation.
				d.update(func() {
					job := d.jobs[string(game)]
					if d.generation == generation && job.token == token {
						job.state.CleanupWarning = ""
						d.screen.SetDownload(string(game), job.state)
					}
				})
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
			}
			d.screen.SetStorage(next, results)
		})
	}()
	return cancel
}

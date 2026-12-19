package main

import (
	"log"
	"os"

	"pinion/internal/app"
	"pinion/internal/paths"
	"pinion/internal/settings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	layout, err := paths.Resolve()
	if err != nil {
		log.Fatal(err)
	}
	if layout.UserData != "" {
		if err := os.MkdirAll(layout.UserData, 0700); err != nil {
			log.Fatal(err)
		}
		mygo.App.SetPath(mygo.PathUserData, layout.UserData)
		mygo.App.SetPath(mygo.PathCache, layout.Cache)
		mygo.App.SetPath(mygo.PathLogs, layout.Logs)
	}
	screen := app.New()
	mygo.Theme.SetSource(mygo.ThemeSystem)
	mygo.App.WhenReady(func() {
		window := mygo.NewWindow(mygo.WindowOptions{
			Title:         "Pinion",
			Width:         1080,
			Height:        700,
			MinWidth:      860,
			MinHeight:     560,
			StateKey:      "main",
			TitleBarStyle: mygo.TitleBarHidden,
			Transparent:   true,
			Content:       ui.View(screen.View),
		})
		startUpdateChecks(window, screen)
		settingsPath, err := settings.DefaultPath()
		if err != nil {
			log.Fatal(err)
		}
		store := settings.New(settingsPath)
		if res, err := store.Migrate(); err != nil {
			log.Printf("migrate settings: %v", err)
		} else {
			if res.Migrated {
				log.Printf("migrated settings v%d -> v%d (backup: %s)", res.FromVersion, res.ToVersion, res.BackupPath)
			}
			if len(res.UnknownFields) > 0 {
				log.Printf("settings unknown top-level fields: %v", res.UnknownFields)
			}
		}
		downloadCtrl, err := startDownloads(window, screen, store)
		if err != nil {
			log.Fatal(err)
		}
		backgrounds, err := startBackgrounds(window, screen)
		if err != nil {
			log.Fatal(err)
		}
		launchCtrl, err := startLaunches(window, screen, store, backgrounds.observeGames, downloadCtrl.graphicsSnapshot, downloadCtrl.yieldCache)
		if err != nil {
			log.Fatal(err)
		}
		if err := startRuntimeSetup(window, screen, launchCtrl.probeAutomationRuntime, downloadCtrl.pauseMaintenance); err != nil {
			log.Fatal(err)
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

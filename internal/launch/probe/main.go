// The probe exercises the same installation record, runtime and lifecycle as the UI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"pinion/internal/download"
	"pinion/internal/launch"
	"pinion/internal/settings"
)

func run() error {
	game := flag.String("game", "", "game to launch: arknights, arknights-bilibili or endfield")
	root := flag.String("download-root", "", "absolute path to the configured game download directory")
	mode := flag.String("mode", string(settings.LaunchModeNormal), "launch mode: normal or automation")
	resolution := flag.String("resolution", settings.DefaultScriptingResolution, "16:9 windowed resolution for automation mode (e.g. 1280x720, 1920x1080)")
	automationDir := flag.String("automation-dir", "", "optional 0700 FINEWINE_AUTOMATION_DIR override (defaults to /tmp/fw-<uid>)")
	flag.Parse()
	if !filepath.IsAbs(*root) || flag.NArg() != 0 {
		return errors.New("provide -game and an absolute -download-root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	opts := launch.Options{
		Mode:                settings.LaunchMode(*mode),
		ScriptingResolution: *resolution,
		AutomationDir:       *automationDir,
	}
	session, err := launch.StartWithOptions(ctx, download.GameID(*game), *root, opts, func(path string) {
		fmt.Printf("Game logs: %s\n", path)
	})
	if err != nil {
		return err
	}
	// The startup timeout must not limit an interactive game session.
	return session.Wait()
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestUninstallStateTransitions(t *testing.T) {
	// The native test runs in a new process. Set its proxy before the first
	// update check, including when the default test suite runs without env flags.
	const offline = "http://127.0.0.1:0"
	t.Setenv("HTTPS_PROXY", offline)
	t.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")
	runControllerTest(t, func(t *testing.T, window *mygo.Window, art *app.Artwork) {
		req, err := http.NewRequest(http.MethodPost, "https://launcher.hypergryph.com/", nil)
		storageOK(t, err)
		proxy, err := http.ProxyFromEnvironment(req)
		storageOK(t, err)
		if proxy == nil || proxy.String() != offline {
			t.Fatal("offline proxy required")
		}
		for _, stage := range []string{"paused", "failed"} {
			t.Run(stage, func(t *testing.T) {
				v := newStorageView(t, window, art, "checking", 860, 560, false)
				job := v.d.jobs["arknights"]
				warning := job.installed.CleanupWarning
				base := filepath.Dir(job.installed.Directory)
				// Install rewrites the version record before beginning an update.
				// Give finish a real fresh binding to the same installation.
				name := filepath.Join(base, "completed.json")
				data, err := os.ReadFile(name)
				storageOK(t, err)
				storageOK(t, os.WriteFile(name+".new", data, 0600))
				storageOK(t, os.Rename(name+".new", name))
				fresh, err := download.New(v.d.directory).LoadRecord(download.Arknights)
				storageOK(t, err)
				job.state.Updating = true
				cause := context.Canceled
				if stage == "failed" {
					cause = syscall.ENOSPC
				}
				v.d.finish("arknights", job.token, cause, fresh, false)
				mygo.RunOnMain(func() {})
				_, err = os.Stat(filepath.Join(base, "cache", "package.zip.002"))
				storageOK(t, err)
				fresh.CleanupWarning = warning
				if job.state.Stage != stage || !reflect.DeepEqual(job.installed, fresh) {
					t.Fatalf("%s: refreshed record warning=%v, expected %v", job.state.Stage, job.installed.CleanupWarning, warning)
				}
			})
		}
		t.Run("busy", func(t *testing.T) {
			v := newStorageView(t, window, art, "locks", 860, 560, false)
			d := v.d
			d.ctx = t.Context()
			d.choosing = false
			d.screen.OnUninstall(d.prepareUninstall)
			const game = "endfield"
			job := d.jobs[game]
			file, err := os.Open(filepath.Join(d.directory, game, ".lock"))
			storageOK(t, err)
			defer file.Close()
			storageOK(t, syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			v.uninstallMenu(t)
			v.click(t, "卸载游戏")
			// Deliver both actions in one UI turn. No check result can race
			// ahead of the confirmation, even on a fast loopback failure.
			var first time.Time
			mygo.RunOnMain(func() {
				d.checkGameUpdate(game)
				first = job.checkedAt
				err = v.Click("确认卸载")
			})
			storageOK(t, err)
			v.awaitController(t, func() bool { return v.HasText("游戏运行中或正在下载更新，暂不可卸载") })
			storageOK(t, file.Close())
			v.click(t, "取消")
			mygo.RunOnMain(func() {
				d.checkGameUpdates()
				if first.IsZero() || !job.checkedAt.After(first) {
					t.Errorf("cancelled update check suppressed retry: %v -> %v", first, job.checkedAt)
				}
			})
		})
		t.Run("unsafe", func(t *testing.T) {
			v := newStorageView(t, window, art, "next", 860, 560, false)
			d := v.d
			d.choosing = false
			d.screen.OnUninstall(d.prepareUninstall)
			const game = "arknights"
			v.click(t, "明日方舟")
			job := d.jobs[game]
			latest := &download.VersionInfo{Version: job.installed.Version, ManifestMD5: job.installed.ManifestMD5}
			// Use the fixture's actual earlier version as an unproven install.
			root := filepath.Join(d.directory, game)
			base := filepath.Join(root, "versions", "1.0")
			data, err := os.ReadFile(filepath.Join(base, "completed.json"))
			storageOK(t, err)
			storageOK(t, os.WriteFile(filepath.Join(root, "completed.json"), data, 0600))
			storageOK(t, os.Remove(filepath.Join(base, ".pinion-installation.json")))
			record, err := download.New(d.directory).LoadRecord(download.Arknights)
			storageOK(t, err)
			d.applyRecord(game, job, record, nil)
			job.latest = latest
			job.update = app.GameUpdateState{Stage: "available", InstalledVersion: record.Version, LatestVersion: latest.Version}
			d.screen.SetGameUpdate(game, job.update)
			v.Frame()
			v.need(t, "更新游戏")
			v.uninstallMenu(t)
			v.click(t, "卸载游戏")
			v.click(t, "确认卸载")
			v.awaitController(t, func() bool { return v.HasText("无法确认目录归属，已取消卸载") })
			v.click(t, "取消")
			if !v.HasText("更新游戏") || job.latest == nil || *job.latest != *latest {
				t.Fatalf("lost update offer: %+v %v", job.update, v.Texts())
			}
		})
		t.Run("reinstall", func(t *testing.T) {
			dir, reinstall := recoveryInstall(t)
			screen := app.New()
			screen.SetArtwork(art)
			screen.SetRuntime(app.RuntimeState{Stage: "ready"})
			d := &downloads{window: window, screen: screen, ctx: t.Context(), choosing: true, jobs: make(map[string]*downloadJob)}
			screen.OnUninstall(d.prepareUninstall)
			const game = "endfield"
			mode := app.LaunchModeState{Mode: "normal", Resolution: "1920x1080"}
			screen.SetLaunchMode(game, mode)
			screen.SetLaunch(game, app.LaunchState{Stage: "failed", Error: "previous", LogPath: filepath.Join(dir, "previous.log")})
			v := &storageView{d: d, w: 860, h: 560}
			mygo.RunOnMain(func() {
				d.setDirectory(dir)
				v.Tester = ui.NewTester(screen.View, v.w, v.h)
			})
			v.awaitController(t, func() bool {
				for _, job := range d.jobs {
					if job.state.Stage == "loading-record" {
						return false
					}
				}
				d.choosing = false
				return true
			})
			v.need(t, "启动失败")
			v.uninstallMenu(t)
			v.click(t, "卸载游戏")
			v.click(t, "确认卸载")
			v.awaitController(t, func() bool { return v.HasText("下载游戏") })
			if _, err := download.New(dir).LoadRecord(download.Endfield); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			reinstall()
			record, err := download.New(dir).LoadRecord(download.Endfield)
			storageOK(t, err)
			d.choosing = true
			d.finish(game, d.jobs[game].token, nil, record, false)
			v.awaitController(t, func() bool { return screen.GameLaunchable(game) })
			if v.HasText("启动失败") || v.HasText("重试") || !v.HasText("启动游戏") {
				t.Errorf("stale launch failure: %v", v.Texts())
			}
			if screen.LaunchMode(game) != mode {
				t.Error("launch preferences changed")
			}
			v.uninstallMenu(t)
			v.need(t, "查看启动日志")
		})
	})
}

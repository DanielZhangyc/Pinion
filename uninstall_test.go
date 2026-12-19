package main

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestUninstallController(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			runControllerTest(t, func(t *testing.T, _ *mygo.Window, art *app.Artwork) {
				t.Run("small", func(t *testing.T) {
					testUninstall(t, art, theme+"-small", 860, 560, theme == "dark")
				})
				t.Run("large", func(t *testing.T) {
					testUninstall(t, art, theme+"-large", 1080, 700, theme == "dark")
				})
			})
		})
	}
}

func (v *storageView) uninstallMenu(t *testing.T) {
	t.Helper()
	card := v.box(t, "游戏启动卡片")
	v.Move(card.X+24, card.Y+24)
	v.Advance(300 * time.Millisecond)
	v.click(t, "更多选项")
	v.click(t, "目录与日志")
	v.visible(t, "卸载游戏")
}

func (v *storageView) uninstallShot(t *testing.T, state string) {
	t.Helper()
	if os.Getenv("PINION_UNINSTALL_SHOTS") != "1" {
		return
	}
	out := filepath.Join(".local", "uninstall-review", "revision-1", v.name)
	storageOK(t, os.MkdirAll(out, 0700))
	f, err := os.OpenFile(filepath.Join(out, state+".png"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	storageOK(t, err)
	storageOK(t, errors.Join(png.Encode(f, v.Image()), f.Close()))
}

func TestUninstallPartialFailure(t *testing.T) {
	runControllerTest(t, func(t *testing.T, _ *mygo.Window, art *app.Artwork) {
		dir := filepath.Join(os.Getenv("PINION_TEST_STORAGE_OUTPUT"), "light-small", "Downloads")
		record, err := download.New(dir).LoadRecord(download.Endfield)
		storageOK(t, err)
		screen := app.New()
		screen.SetArtwork(art)
		screen.SetRuntime(app.RuntimeState{Stage: "ready"})
		screen.SetDownloadDirectory(dir, false, nil)
		const game = "endfield"
		failed := app.DownloadState{Stage: "failed"}
		var prepared, confirmed []string
		screen.OnUninstall(func(id string) func() {
			prepared = append(prepared, id)
			return func() {
				confirmed = append(confirmed, id)
				screen.SetDownload(id, failed)
				screen.SetUninstallState(id, app.UninstallPartialFailed)
			}
		})
		screen.SetDownload(game, failed)
		v := &storageView{Tester: ui.NewTester(screen.View, 860, 560), w: 860, h: 560, name: "light-small"}
		v.SetDark(false)
		v.Advance(400 * time.Millisecond)
		v.uninstallMenu(t)
		v.click(t, "卸载游戏")
		if len(prepared) != 0 || screen.GameLaunchable(game) {
			t.Fatal("ordinary failed download enabled uninstall or launch", prepared)
		}
		v.ClickAt(12, 12)
		screen.SetDownload(game, app.DownloadState{Stage: "completed", Version: record.Version, Directory: record.Directory})
		v.Frame()
		v.uninstallMenu(t)
		v.click(t, "卸载游戏")
		v.click(t, "确认卸载")
		check := func(n int) {
			t.Helper()
			if len(prepared) != n || prepared[n-1] != game || len(confirmed) != 1 || confirmed[0] != game || screen.GameLaunchable(game) || screen.GameBusy(game) {
				t.Fatalf("prepared=%v confirmed=%v launchable=%v busy=%v", prepared, confirmed, screen.GameLaunchable(game), screen.GameBusy(game))
			}
		}
		check(1)
		if !v.HasText("部分文件未移除，请重试") {
			t.Errorf("missing partial failure: %v", v.Texts())
		}
		v.uninstallShot(t, "partial-failure")
		v.click(t, "重试")
		check(2)
		v.visible(t, "确认卸载")
		v.uninstallShot(t, "retry-confirm")
		v.click(t, "取消")
		check(2)
		v.need(t, "部分文件未移除，请重试")
		v.uninstallShot(t, "retry-card")
		v.uninstallMenu(t)
		v.click(t, "卸载游戏")
		check(3)
		v.visible(t, "确认卸载")
		v.click(t, "取消")
		check(3)
		screen.SetLaunch(game, app.LaunchState{Stage: "running"})
		v.Frame()
		v.click(t, "重试")
		screen.SetLaunch(game, app.LaunchState{})
		v.Frame()
		check(3)
		v.click(t, "重试")
		check(4)
		v.visible(t, "确认卸载")
		v.click(t, "取消")
		check(4)
		v.click(t, "重试")
		check(5)
		v.visible(t, "确认卸载")
		screen.SetDownloadDirectory(filepath.Join(os.Getenv("PINION_TEST_STORAGE_OUTPUT"), "next", "Downloads"), false, nil)
		v.Frame()
		v.Advance(400 * time.Millisecond)
		if v.HasText("确认卸载") || v.HasText("部分文件未移除，请重试") {
			t.Fatal("recovery survived directory change", v.Texts())
		}
		v.uninstallMenu(t)
		v.click(t, "卸载游戏")
		check(5)
	})
}

func testUninstall(t *testing.T, art *app.Artwork, name string, w, h int, dark bool) {
	dir := filepath.Join(os.Getenv("PINION_TEST_STORAGE_OUTPUT"), name, "Downloads")
	screen := app.New()
	screen.SetArtwork(art)
	screen.SetRuntime(app.RuntimeState{Stage: "ready"})
	screen.SetDownloadDirectory(dir, false, nil)
	var opened, logged, prepared, confirmed []string
	screen.OnOpenDownload(func(game string) { opened = append(opened, game) })
	screen.OnOpenLaunchLog(func(game string) { logged = append(logged, game) })
	screen.OnUninstall(func(game string) func() {
		prepared = append(prepared, game)
		return func() { confirmed = append(confirmed, game) }
	})
	completed := map[string]app.DownloadState{}
	for _, id := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		record, err := download.New(dir).LoadRecord(id)
		storageOK(t, err)
		completed[string(id)] = app.DownloadState{Stage: "completed", Version: record.Version, Directory: record.Directory}
		screen.SetDownload(string(id), completed[string(id)])
	}
	v := &storageView{Tester: ui.NewTester(screen.View, w, h), w: w, h: h, name: name}
	v.SetDark(dark)
	v.Advance(400 * time.Millisecond)
	for i, tc := range []struct{ game, title string }{
		{"endfield", "明日方舟：终末地"},
		{"arknights", "明日方舟（官服）"},
		{"arknights-bilibili", "明日方舟（B 服）"},
	} {
		game := tc.game
		if game == "arknights" {
			v.click(t, "明日方舟")
		} else if game == "arknights-bilibili" {
			v.click(t, "B 服")
		}
		if screen.SelectedGame() != game {
			t.Fatal(screen.SelectedGame())
		}
		withLog := game != "arknights"
		if withLog {
			screen.SetLaunch(game, app.LaunchState{LogPath: filepath.Join(dir, game+".log")})
			v.Frame()
		}
		begin := func(preview bool) {
			t.Helper()
			n := len(prepared)
			v.uninstallMenu(t)
			if _, ok := v.Find("查看启动日志"); ok != withLog {
				t.Fatal("unexpected log visibility", game)
			}
			if preview {
				v.uninstallShot(t, game+"-menu")
				settings, item := v.box(t, "下载目录设置"), v.box(t, "卸载游戏")
				v.ClickAt(item.X+item.W/2, (settings.Y+settings.H+item.Y)/2)
				if len(prepared) != n || screen.SelectedGame() != game {
					t.Fatal("separator triggered action", prepared)
				}
			}
			v.click(t, "卸载游戏")
			if len(prepared) != n+1 || prepared[n] != game || len(confirmed) != i {
				t.Fatal(prepared, confirmed)
			}
			v.need(t, "卸载 "+tc.title)
			want := "将移除 " + tc.title + " 的游戏文件、下载缓存与安装记录。"
			if !slices.Contains(v.Texts(), want) || v.HasText("保留存档") {
				t.Errorf("want exact confirmation %q, got %v", want, v.Texts())
			}
			v.visible(t, "确认卸载")
			if preview {
				v.uninstallShot(t, game+"-confirm")
			}
		}
		dismissed := func() {
			t.Helper()
			v.Frame()
			v.Advance(400 * time.Millisecond)
			if _, ok := v.Find("确认卸载"); ok || len(confirmed) != i || screen.SelectedGame() != game {
				t.Fatal("confirmation still active", game, confirmed, v.Texts())
			}
		}
		begin(true)
		v.Key(0, ui.KeyEnter)
		v.click(t, "取消")
		dismissed()
		begin(false)
		v.Key(0, ui.KeyEscape)
		dismissed()
		if game == "endfield" {
			begin(false)
			v.click(t, "明日方舟")
			v.click(t, "明日方舟：终末地")
			dismissed()
			v.uninstallMenu(t)
			v.click(t, "下载目录设置")
			v.need(t, "游戏下载目录")
			v.click(t, "明日方舟：终末地")
		}
		if game == "arknights" {
			begin(false)
			v.click(t, "B 服")
			v.click(t, "官服")
			dismissed()
			begin(false)
			screen.SetDownloadDirectory("", false, nil)
			screen.SetDownloadDirectory(dir, false, nil)
			dismissed()
			begin(false)
			screen.SetDownload(game, app.DownloadState{Stage: "downloading", Updating: true})
			screen.SetDownload(game, completed[game])
			dismissed()
			for _, running := range []bool{false, true} {
				if running {
					screen.SetLaunch(game, app.LaunchState{Stage: "running"})
				} else {
					screen.SetDownload(game, app.DownloadState{})
				}
				v.Frame()
				n := len(prepared)
				v.uninstallMenu(t)
				v.click(t, "卸载游戏")
				if len(prepared) != n {
					t.Fatal("disabled action invoked", running)
				}
				v.ClickAt(12, 12)
				screen.SetDownload(game, completed[game])
				screen.SetLaunch(game, app.LaunchState{})
				dismissed()
			}
		}
		if len(opened)+len(logged) != 0 {
			t.Fatal(opened, logged)
		}
		v.uninstallMenu(t)
		v.click(t, "打开游戏目录")
		if len(opened) != 1 || opened[0] != game {
			t.Fatal(opened)
		}
		opened = nil
		if withLog {
			v.uninstallMenu(t)
			v.click(t, "查看启动日志")
			if len(logged) != 1 || logged[0] != game {
				t.Fatal(logged)
			}
			logged = nil
		}
		// Exercise both menu heights for every channel.
		withLog = !withLog
		launch := app.LaunchState{}
		if withLog {
			launch.LogPath = filepath.Join(dir, game+".log")
		}
		screen.SetLaunch(game, launch)
		v.Frame()
		begin(false)
		button := v.box(t, "确认卸载")
		for range 2 {
			v.ClickAt(button.X+button.W/2, button.Y+button.H/2)
		}
		v.Advance(400 * time.Millisecond)
		if len(confirmed) != i+1 || confirmed[i] != game {
			t.Fatal(confirmed)
		}
		v.need(t, "正在卸载 "+tc.title+"…")
	}
}

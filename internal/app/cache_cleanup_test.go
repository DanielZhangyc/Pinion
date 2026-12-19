package app

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestCacheCleanupSettingsStatesAndLayout(t *testing.T) {
	cases := []struct {
		name      string
		state     CacheCleanupState
		wantText  string
		wantBtn   string
		wantColor func(*ui.Theme) ui.Color
		wantTip   string
	}{
		{
			name:      "idle",
			state:     CacheCleanupState{},
			wantText:  "清理安装和更新遗留的下载缓存，不影响游戏与存档",
			wantBtn:   "清理缓存",
			wantColor: func(th *ui.Theme) ui.Color { return th.TextMuted },
		},
		{
			name:      "running",
			state:     CacheCleanupState{Stage: CacheCleanupRunning},
			wantText:  "正在清理下载缓存…",
			wantBtn:   "清理中…",
			wantColor: func(th *ui.Theme) ui.Color { return th.TextMuted },
		},
		{
			name:      "done-removed",
			state:     CacheCleanupState{Stage: CacheCleanupDone, Removed: 3, FreedBytes: 512 * 1024 * 1024},
			wantText:  "已清理 3 个缓存文件，释放 512.0 MiB",
			wantBtn:   "清理缓存",
			wantColor: func(th *ui.Theme) ui.Color { return th.Text },
		},
		{
			name:      "done-removed-skipped-busy",
			state:     CacheCleanupState{Stage: CacheCleanupDone, Removed: 2, FreedBytes: 2 * 1024 * 1024 * 1024, SkippedBusy: true},
			wantText:  "已清理 2 个文件，释放 2.0 GiB，部分渠道正忙已跳过",
			wantBtn:   "清理缓存",
			wantColor: func(th *ui.Theme) ui.Color { return th.Text },
		},
		{
			name:      "done-empty",
			state:     CacheCleanupState{Stage: CacheCleanupDone},
			wantText:  "暂无可清理的下载缓存",
			wantBtn:   "清理缓存",
			wantColor: func(th *ui.Theme) ui.Color { return th.TextMuted },
		},
		{
			name:      "done-empty-skipped-busy",
			state:     CacheCleanupState{Stage: CacheCleanupDone, SkippedBusy: true},
			wantText:  "暂无可清理缓存，部分渠道正忙已跳过",
			wantBtn:   "清理缓存",
			wantColor: func(th *ui.Theme) ui.Color { return th.TextMuted },
		},
		{
			name:      "failed-none-removed",
			state:     CacheCleanupState{Stage: CacheCleanupFailed, Error: "permission denied"},
			wantText:  "清理缓存失败",
			wantBtn:   "清理缓存",
			wantColor: func(th *ui.Theme) ui.Color { return th.Danger },
			wantTip:   "permission denied",
		},
		{
			name:      "failed-partial-removed",
			state:     CacheCleanupState{Stage: CacheCleanupFailed, Removed: 4, FreedBytes: 1536 * 1024, Error: "remove volume.005: busy"},
			wantText:  "已清理 4 个文件，释放 1.5 MiB，部分清理失败",
			wantBtn:   "清理缓存",
			wantColor: func(th *ui.Theme) ui.Color { return th.Danger },
			wantTip:   "remove volume.005: busy",
		},
	}

	for _, size := range [][2]int{{1080, 700}, {860, 560}} {
		for _, dark := range []bool{false, true} {
			t.Run(fmt.Sprintf("%dx%d/dark=%t", size[0], size[1], dark), func(t *testing.T) {
				a := New()
				a.SetDownloadDirectory("/Users/example/Games", false, nil)
				a.OnCleanCache(func() {})
				view := ui.NewTester(a.View, size[0], size[1])
				view.SetDark(dark)
				if err := view.Click("设置"); err != nil {
					t.Fatal(err)
				}
				view.Advance(350 * time.Millisecond)

				dirLabel, ok := view.Find("游戏下载目录")
				if !ok {
					t.Fatal("missing 游戏下载目录 row")
				}
				cacheLabel, ok := view.Find("下载缓存")
				if !ok {
					t.Fatal("missing 下载缓存 row")
				}
				runtimeHeading, ok := view.Find("运行环境")
				if !ok {
					t.Fatal("missing 运行环境 heading")
				}
				if !(dirLabel.Y < cacheLabel.Y && cacheLabel.Y < runtimeHeading.Y) {
					t.Fatalf("cache row out of order: dir=%v cache=%v runtime=%v", dirLabel.Y, cacheLabel.Y, runtimeHeading.Y)
				}
				initialRuntimeY := runtimeHeading.Y

				for _, forbidden := range []string{"存储空间", "Pinion 数据总占用", "展开", "全选", "清理所选"} {
					if view.HasText(forbidden) {
						t.Fatalf("settings retained removed storage UI text %q", forbidden)
					}
				}

				base := ui.LightTheme()
				if dark {
					base = ui.DarkTheme()
				}
				pal := applePalette(*base)

				for _, tc := range cases {
					a.SetCacheCleanup(tc.state)
					view.Move(10, 10)
					view.Advance(50 * time.Millisecond)

					gotMsg, gotColor := cacheCleanupMessage(tc.state, &pal.Theme)
					if gotMsg != tc.wantText {
						t.Fatalf("%s: message = %q, want %q", tc.name, gotMsg, tc.wantText)
					}
					if gotColor != tc.wantColor(&pal.Theme) {
						t.Fatalf("%s: color = %+v, want %+v", tc.name, gotColor, tc.wantColor(&pal.Theme))
					}
					if !view.HasText(tc.wantText) {
						t.Fatalf("%s: missing text %q", tc.name, tc.wantText)
					}
					btn, ok := view.Find(tc.wantBtn)
					if !ok {
						t.Fatalf("%s: missing button %q", tc.name, tc.wantBtn)
					}
					if btn.X < sidebarWidth || btn.X+btn.W > float32(size[0])-pagePadding || btn.H != settingsButtonHeight {
						t.Fatalf("%s: button bounds invalid: %+v", tc.name, btn)
					}
					dirBtn, ok := view.Find("更改目录")
					if !ok || btn.X+btn.W != dirBtn.X+dirBtn.W {
						t.Fatalf("%s: button right edge %v did not align with directory button %v", tc.name, btn.X+btn.W, dirBtn.X+dirBtn.W)
					}
					textRect, ok := view.Find(tc.wantText)
					if !ok {
						t.Fatalf("%s: status text rect missing", tc.name)
					}
					if textRect.X < cacheLabel.X+cacheLabel.W || textRect.X+textRect.W > btn.X {
						t.Fatalf("%s: text %+v overlapped label %+v or button %+v", tc.name, textRect, cacheLabel, btn)
					}
					afterRuntime, _ := view.Find("运行环境")
					if afterRuntime.Y != initialRuntimeY {
						t.Fatalf("%s: settings layout shifted: runtime Y %v -> %v", tc.name, initialRuntimeY, afterRuntime.Y)
					}
					if tc.wantTip != "" {
						view.Move(textRect.X+min(textRect.W/2, 40), textRect.Y+textRect.H/2)
						view.Advance(800 * time.Millisecond)
						if !view.HasText(tc.wantTip) {
							t.Fatalf("%s: error tooltip %q not shown on hover", tc.name, tc.wantTip)
						}
					}
				}
			})
		}
	}
}

func TestCacheCleanupDisabledConditionsCallbackAndDirectoryReset(t *testing.T) {
	a := New()
	view := ui.NewTester(a.View, 1080, 700)
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)

	// 1. Disabled without callback and without directory.
	if err := view.Click("清理缓存"); err != nil {
		t.Fatal(err)
	}

	clicks := 0
	a.OnCleanCache(func() { clicks++ })
	view.Frame()

	// 2. Still disabled when downloadDirectory is empty.
	if err := view.Click("清理缓存"); err != nil {
		t.Fatal(err)
	}
	if clicks != 0 {
		t.Fatalf("clean callback fired without download directory: %d", clicks)
	}

	// 3. Disabled while directory selection is busy.
	a.SetDownloadDirectory("/games/a", true, nil)
	view.Frame()
	if err := view.Click("清理缓存"); err != nil {
		t.Fatal(err)
	}
	if clicks != 0 {
		t.Fatalf("clean callback fired while directory busy: %d", clicks)
	}

	// 4. Enabled once directory is set, even if one game is running or downloading.
	a.SetDownloadDirectory("/games/a", false, nil)
	a.SetLaunch("endfield", LaunchState{Stage: "running"})
	a.SetDownload("arknights", DownloadState{Stage: "downloading", Updating: true})
	view.Frame()
	if err := view.Click("清理缓存"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatalf("clean callback did not fire with busy game channel: clicks=%d", clicks)
	}

	// 5. Disabled while cleanup is running.
	a.SetCacheCleanup(CacheCleanupState{Stage: CacheCleanupRunning})
	view.Frame()
	if err := view.Click("清理中…"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatalf("clean callback fired during running state: clicks=%d", clicks)
	}

	// 6. Done state keeps feedback across same-directory busy/error updates, resets on path change.
	a.SetCacheCleanup(CacheCleanupState{Stage: CacheCleanupDone, Removed: 1, FreedBytes: 4096})
	view.Frame()
	if !view.HasText("已清理 1 个缓存文件，释放 4.0 KiB") {
		t.Fatal("done feedback missing")
	}

	a.SetDownloadDirectory("/games/a", false, errors.New("temporary"))
	view.Frame()
	if !view.HasText("已清理 1 个缓存文件，释放 4.0 KiB") {
		t.Fatal("same directory update unexpectedly cleared cache cleanup feedback")
	}

	a.SetDownloadDirectory("/games/b", false, nil)
	view.Frame()
	if view.HasText("已清理 1 个缓存文件，释放 4.0 KiB") {
		t.Fatal("changing download directory did not clear old cache cleanup feedback")
	}
	if !view.HasText("清理安装和更新遗留的下载缓存，不影响游戏与存档") {
		t.Fatal("idle description did not return after changing download directory")
	}

	// 7. Re-enables click after directory change and after failure.
	if err := view.Click("清理缓存"); err != nil {
		t.Fatal(err)
	}
	if clicks != 2 {
		t.Fatalf("clean callback failed after directory change: clicks=%d", clicks)
	}
	a.SetCacheCleanup(CacheCleanupState{Stage: CacheCleanupFailed})
	view.Frame()
	if !view.HasText("清理缓存失败") {
		t.Fatal("failed state without error text did not render")
	}
	if err := view.Click("清理缓存"); err != nil {
		t.Fatal(err)
	}
	if clicks != 3 {
		t.Fatalf("clean callback failed to retry from failed state: clicks=%d", clicks)
	}
}

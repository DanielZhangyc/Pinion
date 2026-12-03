package app

import (
	"bytes"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBothGamesBecomeLaunchableAfterDownload(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready"})
	a.SetVideoState(true, true, "", nil)
	var requested string
	a.OnLaunch(func(game string) { requested = game })
	view := ui.NewTester(a.View, 1080, 700)
	for _, game := range []struct{ id, label, action string }{
		{"endfield", "明日方舟：终末地", "启动游戏"},
		{"arknights", "明日方舟", "启动游戏"},
	} {
		if err := view.Click(game.label); err != nil {
			t.Fatal(err)
		}
		if _, found := view.Find(game.action); found {
			t.Fatalf("%s became launchable before download completion", game.id)
		}
		a.SetDownload(game.id, DownloadState{Stage: "completed"})
		view.Frame()
		if game.id == "endfield" {
			if _, found := view.Find("暂停视频背景"); !found {
				t.Fatal("download completion hid the Endfield video control")
			}
		}
		if err := view.Click(game.action); err != nil {
			t.Fatalf("%s launch action missing: %v", game.id, err)
		}
		if requested != game.id {
			t.Fatalf("launch requested %q, expected %q", requested, game.id)
		}
		a.SetLaunch(game.id, LaunchState{Stage: "preparing"})
		view.Frame()
		if !view.HasText("准备启动") || view.HasText("游戏运行中") {
			t.Fatal("preparation must not imply a running game")
		}
		a.SetLaunch(game.id, LaunchState{Stage: "running"})
		view.Frame()
		if _, found := view.Find(game.action); found {
			t.Fatalf("%s still offers launch while running", game.id)
		}
		for range 3 {
			view.Frame()
		}
	}
	if err := view.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("游戏运行中") {
		t.Fatal("Endfield launch state did not survive navigation and rebuilds")
	}
}

func TestLaunchPresentationPreservesBusyStatesAndFailureActions(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready"})
	a.SetDownload("endfield", DownloadState{Stage: "completed", Directory: "/games/endfield"})
	launches, logs, directories := 0, 0, 0
	a.OnLaunch(func(string) { launches++ })
	a.OnOpenLaunchLog(func(string) { logs++ })
	a.OnOpenDownload(func(string) { directories++ })
	view := ui.NewTester(a.View, 1080, 700)

	for _, state := range []struct{ stage, label string }{
		{"preparing", "准备启动"},
		{"running", "游戏运行中"},
		{"stopping", "游戏运行中"},
	} {
		a.SetLaunch("endfield", LaunchState{Stage: state.stage, LogPath: "/logs/endfield.log", DetectionError: "process query failed"})
		view.Frame()
		if err := view.Click(state.label); err != nil {
			t.Fatal(err)
		}
		if launches != 0 {
			t.Fatalf("%s allowed a duplicate launch", state.stage)
		}
		if view.HasText("查看日志") || view.HasText("/games/endfield") || view.HasText("无法检测游戏运行状态") {
			t.Fatalf("%s exposed internal launch details", state.stage)
		}
		for range 3 {
			view.Frame()
		}
	}

	a.SetLaunch("endfield", LaunchState{Stage: "failed", Error: "Wine failed to start", LogPath: "/logs/endfield.log"})
	view.Frame()
	if !view.HasText("启动失败") {
		t.Fatal("launch failure is hidden")
	}
	if err := view.Click("查看日志"); err != nil {
		t.Fatal(err)
	}
	if logs != 1 {
		t.Fatal("failure log is inaccessible")
	}
	if err := view.Click("重试"); err != nil {
		t.Fatal(err)
	}
	if launches != 1 {
		t.Fatal("failed launch cannot be retried")
	}

	a.SetLaunch("endfield", LaunchState{Stage: "exited", LogPath: "/logs/endfield.log"})
	view.Frame()
	if view.HasText("启动失败") || view.HasText("游戏运行中") || view.HasText("查看日志") || view.HasText("游戏已退出，可再次启动") {
		t.Fatal("completed launch left stale status or diagnostics")
	}
	if err := view.Click("启动游戏"); err != nil {
		t.Fatal(err)
	}
	if launches != 2 {
		t.Fatal("exited launch cannot be restarted")
	}
	if err := view.Click("打开目录"); err != nil {
		t.Fatal(err)
	}
	if directories != 1 {
		t.Fatal("game directory is inaccessible")
	}
	a.SetDownload("endfield", DownloadState{Stage: "completed", Error: "无法打开游戏目录：permission denied"})
	view.Frame()
	if !view.HasText("无法打开目录") {
		t.Fatal("opening the game directory failed without visible feedback")
	}
}

func TestDownloadPresentationKeepsProgressAndInstallRequirements(t *testing.T) {
	a := New()
	a.SetDownloadDirectory("/games", false, nil)
	a.OnDownload(func(string) {})
	view := ui.NewTester(a.View, 1080, 700)
	a.SetDownload("endfield", DownloadState{Stage: "ready", Version: "1.0", TotalBytes: 2048, RequiredBytes: 8192, Directory: "/games/endfield"})
	view.Frame()
	if !view.HasText("下载 2.0 KiB") || !view.HasText("所需空间 8.0 KiB") {
		t.Fatal("download and installation space requirements are hidden")
	}
	a.SetDownload("endfield", DownloadState{Stage: "downloading", TotalBytes: 2048, DoneBytes: 1024, BytesPerSecond: 1024, Directory: "/games/endfield", File: "internal-package.zip"})
	view.Frame()
	if !view.HasText("50.0%") || !view.HasText("剩余 1.0 KiB") || !view.HasText("1.0 KiB/s") {
		t.Fatal("download progress, remaining size or speed is hidden")
	}
	if view.HasText("/games/endfield") || view.HasText("internal-package.zip") {
		t.Fatal("download view exposed permanent path or internal filename")
	}
	a.SetDownload("endfield", DownloadState{Stage: "failed", Error: "permission denied"})
	view.Frame()
	if !view.HasText("下载失败") {
		t.Fatal("download failure is hidden")
	}
	if _, found := view.Find("重试"); !found {
		t.Fatal("failed download has no retry action")
	}
}

func TestPerGameLaunchModeToggleAndIsolation(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-1.2.5-r4"})
	a.SetAutomationRuntime(AutomationRuntimeState{
		Available: true,
		ID:        "finewine-26.3-1.2.5-r5",
		Dir:       "/tmp/fw-501",
	})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.SetDownload("arknights", DownloadState{Stage: "completed"})

	var changes []string
	a.OnLaunchModeChange(func(game, mode, res string) {
		changes = append(changes, game+":"+mode+":"+res)
	})
	var launched string
	a.OnLaunch(func(game string) { launched = game })

	view := ui.NewTester(a.View, 1080, 700)

	// Default is Normal Play on Endfield.
	if a.LaunchMode("endfield").Mode != "normal" {
		t.Fatal("Endfield should default to normal play")
	}
	if _, ok := view.Find("启动游戏"); !ok {
		t.Fatal("Normal Play launch button missing")
	}

	// Switch Endfield to MAA Mode + 1920x1080.
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	if a.LaunchMode("endfield").Mode != "automation" {
		t.Fatal("Endfield did not switch to automation mode")
	}
	if view.HasText("IPC 就绪") || view.HasText("退出自动恢复原分辨率") {
		t.Fatal("automation runtime description line should not be shown on launch card")
	}
	if err := view.Click("1920×1080"); err != nil {
		t.Fatal(err)
	}
	if a.LaunchMode("endfield").Resolution != "1920x1080" {
		t.Fatalf("Endfield scripting resolution = %q, want 1920x1080", a.LaunchMode("endfield").Resolution)
	}
	if err := view.Click("MAA 启动"); err != nil {
		t.Fatal(err)
	}
	if launched != "endfield" {
		t.Fatalf("launched = %q, want endfield", launched)
	}

	// Verify launch card stays bottom-right aligned even with scripting mode expanded.
	card, ok := view.Find("游戏启动卡片")
	if !ok || card.X+card.W != 1080-36 || card.Y+card.H != 700-36 || card.W > 460 {
		t.Fatalf("automation launch card geometry drifted: %+v", card)
	}

	// Per-game isolation: Arknights must remain in Normal Play.
	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	if a.LaunchMode("arknights").Mode != "normal" {
		t.Fatalf("Arknights mode changed to %q when Endfield switched to automation", a.LaunchMode("arknights").Mode)
	}
	if _, ok := view.Find("启动游戏"); !ok {
		t.Fatal("Arknights Normal Play launch button missing")
	}

	// Settings page reflects automation runtime and socket dir without the redundant mode summary row.
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("自动化与脚本模式") || !view.HasText("IPC 运行环境已就绪：finewine-26.3-1.2.5-r5") || !view.HasText("Socket 目录：/tmp/fw-501") {
		t.Fatal("settings page missing automation mode details")
	}
	if view.HasText("明日方舟：正常游玩") {
		t.Fatal("settings page should not show redundant per-game mode summary row")
	}
	if len(changes) != 2 || changes[0] != "endfield:automation:1280x720" || changes[1] != "endfield:automation:1920x1080" {
		t.Fatalf("unexpected mode change callbacks: %v", changes)
	}
}

func TestMissingIPCRuntimeGatesScriptingOnlyNotNormalPlay(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-1.2.5-r4"})
	a.SetAutomationRuntime(AutomationRuntimeState{
		Available: false,
		Dir:       "/tmp/fw-501",
		Error:     "未找到支持自动化 IPC 的 FineWine 运行环境（需要 finewine-26.3-1.2.5-r5 或更新版本）",
	})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	launches := 0
	a.OnLaunch(func(string) { launches++ })

	view := ui.NewTester(a.View, 1080, 700)
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("缺少自动化运行环境（需支持 IPC 的 FineWine）") {
		t.Fatal("missing IPC warning hidden")
	}
	if err := view.Click("缺少 IPC 运行环境"); err != nil {
		t.Fatal(err)
	}
	if launches != 0 {
		t.Fatal("scripting mode launched without an IPC-capable runtime")
	}

	// Switching back to Normal Play must remain launchable on r4.
	if err := view.Click("正常游玩"); err != nil {
		t.Fatal(err)
	}
	if err := view.Click("启动游戏"); err != nil {
		t.Fatal(err)
	}
	if launches != 1 {
		t.Fatal("normal play was unexpectedly blocked by missing automation runtime")
	}

	// While running, mode toggles must be disabled.
	a.SetLaunch("endfield", LaunchState{Stage: "running"})
	view.Frame()
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	if a.LaunchMode("endfield").Mode != "normal" {
		t.Fatal("mode changed while game was running")
	}
}

func TestCaptureLaunchModeScreenshots(t *testing.T) {
	outDir := os.Getenv("PINION_CAPTURE_SCREENSHOT_DIR")
	if outDir == "" {
		t.Skip("set PINION_CAPTURE_SCREENSHOT_DIR to render UI screenshots")
	}
	artwork, err := LoadArtwork()
	if err != nil {
		t.Fatal(err)
	}
	a := New()
	a.SetArtwork(artwork)
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-3.2.0-r1"})
	a.SetAutomationRuntime(AutomationRuntimeState{
		Available: true,
		ID:        "finewine-26.3-3.2.0-r1",
		Dir:       "/tmp/fw-501",
	})
	a.SetDownloadDirectory("/Users/yuchenzhang/Documents/Gryph", false, nil)
	a.SetDownload("endfield", DownloadState{Stage: "completed", Version: "1.0.0"})
	a.SetDownload("arknights", DownloadState{Stage: "completed", Version: "2.4.0"})
	a.OnLaunch(func(string) {})
	a.OnOpenDownload(func(string) {})
	a.OnChooseDirectory(func() {})

	view := ui.NewTester(a.View, 1080, 700)
	view.SetDark(true)
	view.Frame()

	save := func(name string) {
		t.Helper()
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, view.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Endfield in MAA Mode (1920x1080) with 3.2.0-r1 IPC ready.
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	if err := view.Click("1920×1080"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	view.Frame()
	save("pinion_endfield_scripting_mode.png")

	// 2. Arknights still in Normal Play (per-game isolation).
	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	view.Frame()
	save("pinion_arknights_normal_mode.png")

	// 3. Settings page showing automation runtime & socket directory.
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	view.Frame()
	save("pinion_settings_automation.png")
}

func rectPixels(view *ui.Tester, r ui.Rect) []byte {
	img := view.Image()
	b := img.Bounds()
	x0 := max(b.Min.X, int(r.X))
	y0 := max(b.Min.Y, int(r.Y))
	x1 := min(b.Max.X, int(r.X+r.W))
	y1 := min(b.Max.Y, int(r.Y+r.H))
	out := make([]byte, 0, max(0, (x1-x0)*(y1-y0)*4))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			p := img.RGBAAt(x, y)
			out = append(out, p.R, p.G, p.B, p.A)
		}
	}
	return out
}

func TestSegmentedCapsuleGeometryStretchAndSqueeze(t *testing.T) {
	// Moving right: leading (right) edge moves before trailing (left) edge,
	// stretching horizontally and squeezing height by ~15% at mid-travel.
	l0, r0, s0 := segmentedCapsuleStep(2, 62, 1, 66, 126, 0)
	if l0 != 2 || r0 != 62 || s0 != 1 {
		t.Fatalf("start geometry = (%v, %v, %v), want (2, 62, 1)", l0, r0, s0)
	}
	lm, rm, sm := segmentedCapsuleStep(2, 62, 1, 66, 126, 0.5)
	if rm-lm <= 60 {
		t.Fatalf("capsule did not stretch horizontally at mid-travel: span=[%v, %v] w=%v", lm, rm, rm-lm)
	}
	if math.Abs(float64(sm-0.85)) > 0.02 {
		t.Fatalf("mid-travel height squeeze scaleY = %v, want ~0.85", sm)
	}
	// Early travel: leading edge already moved while trailing edge is still lagging behind.
	le, re, _ := segmentedCapsuleStep(2, 62, 1, 66, 126, 0.14)
	if le != 2 || re <= 62 {
		t.Fatalf("leading edge did not move before trailing edge: [%v, %v]", le, re)
	}
	l1, r1, s1 := segmentedCapsuleStep(2, 62, 1, 66, 126, 1)
	if l1 != 66 || r1 != 126 || s1 != 1 {
		t.Fatalf("settled geometry = (%v, %v, %v), want (66, 126, 1)", l1, r1, s1)
	}

	// Moving left: left edge leads, right edge trails.
	ll, rl, sl := segmentedCapsuleStep(66, 126, 1, 2, 62, 0.14)
	if rl != 126 || ll >= 66 {
		t.Fatalf("leftward leading edge did not move first: [%v, %v]", ll, rl)
	}
	if sl >= 1 {
		t.Fatalf("leftward travel did not begin height squeeze: scaleY=%v", sl)
	}

	// Mid-travel reversal preserves current squeeze continuously without jumping to 1.0.
	_, _, sRev0 := segmentedCapsuleStep(30, 100, 0.86, 2, 62, 0)
	if math.Abs(float64(sRev0-0.86)) > 1e-4 {
		t.Fatalf("reversed start scaleY = %v, want continuous 0.86", sRev0)
	}
	_, _, sRev1 := segmentedCapsuleStep(30, 100, 0.86, 2, 62, 1)
	if sRev1 != 1 {
		t.Fatalf("reversed settled scaleY = %v, want 1", sRev1)
	}
}

func TestLaunchModeAndResolutionCapsuleMotion(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			a := New()
			a.SetRuntime(RuntimeState{Stage: "ready"})
			a.SetAutomationRuntime(AutomationRuntimeState{Available: true, ID: "finewine-ipc"})
			a.SetDownload("endfield", DownloadState{Stage: "completed"})
			view := ui.NewTester(a.View, 1080, 700)
			view.SetDark(dark)
			view.Advance(350 * time.Millisecond)

			normalBefore, ok1 := view.Find("正常游玩")
			maaBefore, ok2 := view.Find("MAA")
			if !ok1 || !ok2 {
				t.Fatal("launch mode buttons missing")
			}
			// Move pointer away so hover tint doesn't confound capsule pixel checks.
			view.Move(1070, 10)
			view.Advance(200 * time.Millisecond)

			if err := view.Click("MAA"); err != nil {
				t.Fatal(err)
			}
			view.Move(1070, 10)
			view.Advance(80 * time.Millisecond)

			// Button hitboxes must stay stationary horizontally (X and W unchanged;
			// Y moves only with the card's vertical expand).
			normalMid, _ := view.Find("正常游玩")
			maaMid, _ := view.Find("MAA")
			if normalMid.X != normalBefore.X || normalMid.W != normalBefore.W || maaMid.X != maaBefore.X || maaMid.W != maaBefore.W {
				t.Fatalf("mode button hitboxes shifted during capsule slide: normal %+v->%+v maa %+v->%+v", normalBefore, normalMid, maaBefore, maaMid)
			}

			// Wait for expand + mode capsule to settle, then test 3-way resolution capsule glide.
			view.Advance(320 * time.Millisecond)
			r720, ok720 := view.Find("1280×720")
			r1080, ok1080 := view.Find("1920×1080")
			r1440, ok1440 := view.Find("2560×1440")
			if !ok720 || !ok1080 || !ok1440 {
				t.Fatal("resolution segmented options missing")
			}
			resTrack := ui.Rect{X: r720.X, Y: r720.Y, W: r1440.X + r1440.W - r720.X, H: r720.H}
			beforeRes := rectPixels(view, resTrack)

			if err := view.Click("2560×1440"); err != nil {
				t.Fatal(err)
			}
			view.Move(1070, 10)
			view.Advance(90 * time.Millisecond)
			midRes := rectPixels(view, resTrack)

			// Hitboxes stay completely stationary on resolution switch.
			r720Mid, _ := view.Find("1280×720")
			r1080Mid, _ := view.Find("1920×1080")
			r1440Mid, _ := view.Find("2560×1440")
			if r720Mid != r720 || r1080Mid != r1080 || r1440Mid != r1440 {
				t.Fatalf("resolution button hitboxes moved during slide: %+v %+v %+v", r720Mid, r1080Mid, r1440Mid)
			}

			view.Advance(300 * time.Millisecond)
			settledRes := rectPixels(view, resTrack)
			if bytes.Equal(beforeRes, midRes) || bytes.Equal(midRes, settledRes) || bytes.Equal(beforeRes, settledRes) {
				t.Fatal("resolution capsule did not animate continuously from 1280×720 through mid-travel to 2560×1440")
			}
		})
	}
}

func TestLaunchModeRapidToggleReversalAndInteriorReflow(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready"})
	a.SetAutomationRuntime(AutomationRuntimeState{Available: true, ID: "finewine-ipc"})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.OnLaunch(func(string) {})
	a.OnDownload(func(string) {})
	a.OnOpenDownload(func(string) {})
	view := ui.NewTester(a.View, 1080, 700)
	view.Advance(350 * time.Millisecond)

	checkCardPinned := func(stage string) {
		t.Helper()
		card, ok := view.Find("游戏启动卡片")
		if !ok {
			t.Fatalf("%s: launch card missing", stage)
		}
		if math.Abs(float64(card.X+card.W-(1080-36))) > 0.5 || math.Abs(float64(card.Y+card.H-(700-36))) > 0.5 || card.W > 460 {
			t.Fatalf("%s: launch card drifted from bottom-right: %+v", stage, card)
		}
	}

	// Rapidly interrupt expand -> collapse -> expand mid-animation.
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(70 * time.Millisecond)
	checkCardPinned("mid-expand")

	if err := view.Click("正常游玩"); err != nil {
		t.Fatal(err)
	}
	if _, found := view.Find("1920×1080"); found {
		t.Fatal("collapsing resolution row must stay inert to Find immediately after toggling off MAA")
	}
	view.Advance(45 * time.Millisecond)
	checkCardPinned("mid-collapse")

	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(320 * time.Millisecond)
	checkCardPinned("settled-reexpand")
	if err := view.Click("1920×1080"); err != nil {
		t.Fatalf("resolution button unusable after rapid toggle reversal: %v", err)
	}
	if a.LaunchMode("endfield").Resolution != "1920x1080" {
		t.Fatalf("resolution = %q, want 1920x1080", a.LaunchMode("endfield").Resolution)
	}

	// Horizontal button reflow: adding "更新游戏" shifts "打开目录" smoothly instead of snapping.
	view.Advance(320 * time.Millisecond)
	openBefore, ok := view.Find("打开目录")
	if !ok {
		t.Fatal("open directory button missing")
	}
	a.SetGameUpdate("endfield", GameUpdateState{Stage: "available", LatestVersion: "2.0.0"})
	view.Frame()
	if !view.HasText("发现游戏更新 2.0.0") {
		t.Fatal("available update text missing")
	}
	view.Advance(80 * time.Millisecond)
	openMid, _ := view.Find("打开目录")
	view.Advance(240 * time.Millisecond)
	openSettled, _ := view.Find("打开目录")
	if !(openBefore.X < openMid.X && openMid.X < openSettled.X) {
		t.Fatalf("open directory button did not reflow smoothly horizontally: before=%v mid=%v settled=%v", openBefore.X, openMid.X, openSettled.X)
	}

	// Removing "更新游戏" keeps exiting ghost inert and reflows "打开目录" smoothly back left.
	a.SetGameUpdate("endfield", GameUpdateState{Stage: "current"})
	view.Frame()
	if _, found := view.Find("更新游戏"); found {
		t.Fatal("exiting update button must be inert immediately")
	}
	view.Advance(80 * time.Millisecond)
	openBackMid, _ := view.Find("打开目录")
	view.Advance(240 * time.Millisecond)
	openBackSettled, _ := view.Find("打开目录")
	if !(openSettled.X > openBackMid.X && openBackMid.X > openBackSettled.X) {
		t.Fatalf("open directory button did not reflow smoothly back left: start=%v mid=%v settled=%v", openSettled.X, openBackMid.X, openBackSettled.X)
	}
}

func TestLaunchModeReduceMotionAndPerGameIsolation(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready"})
	a.SetAutomationRuntime(AutomationRuntimeState{Available: true, ID: "finewine-ipc"})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.SetDownload("arknights", DownloadState{Stage: "completed"})
	view := ui.NewTester(a.View, 1080, 700)
	view.Advance(350 * time.Millisecond)

	// Configure Endfield to MAA + 2560x1440 while keeping Arknights in Normal Play.
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	if err := view.Click("2560×1440"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)

	// Switching Endfield -> Arknights must not animate the mode capsule across games.
	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	// Advance past cross-page card content fade so we isolate the segmented track itself.
	view.Advance(350 * time.Millisecond)
	if a.LaunchMode("arknights").Mode != "normal" {
		t.Fatalf("Arknights mode = %q, want normal", a.LaunchMode("arknights").Mode)
	}
	if _, found := view.Find("2560×1440"); found {
		t.Fatal("Endfield scripting row leaked onto Arknights")
	}

	// Switch back to Endfield: scripting row & 2560x1440 selection remain intact.
	if err := view.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	if a.LaunchMode("endfield").Mode != "automation" || a.LaunchMode("endfield").Resolution != "2560x1440" {
		t.Fatalf("Endfield launch mode state lost across game switch: %+v", a.LaunchMode("endfield"))
	}

	// Under ReduceMotion, toggling mode removes height collapse/displacement while preserving ~150ms fade/color switch.
	view.SetPreferences(ui.Preferences{ReduceMotion: true})
	view.Move(1070, 10)
	view.Advance(200 * time.Millisecond)

	cardExpanded, _ := view.Find("游戏启动卡片")
	if err := view.Click("正常游玩"); err != nil {
		t.Fatal(err)
	}
	cardCollapsedImmediate, _ := view.Find("游戏启动卡片")
	if cardCollapsedImmediate.H >= cardExpanded.H {
		t.Fatalf("ReduceMotion did not remove card collapse displacement: before=%v immediate=%v", cardExpanded.H, cardCollapsedImmediate.H)
	}

	// Color transition on the segmented buttons still fades smoothly over ~150ms.
	view.Move(1070, 10)
	view.Advance(200 * time.Millisecond)
	normalBtn, _ := view.Find("正常游玩")
	maaBtn, _ := view.Find("MAA")
	modeTrack := ui.Rect{X: normalBtn.X, Y: normalBtn.Y, W: maaBtn.X + maaBtn.W - normalBtn.X, H: normalBtn.H}
	beforeRM := rectPixels(view, modeTrack)

	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	// Under ReduceMotion, card expands immediately without vertical displacement animation.
	cardReExpanded, _ := view.Find("游戏启动卡片")
	if math.Abs(float64(cardReExpanded.H-cardExpanded.H)) > 0.5 {
		t.Fatalf("ReduceMotion did not immediately reach expanded card height: got=%v want=%v", cardReExpanded.H, cardExpanded.H)
	}
	// Recompute track at new Y for pixel fade check.
	normalAfter, _ := view.Find("正常游玩")
	maaAfter, _ := view.Find("MAA")
	modeTrackAfter := ui.Rect{X: normalAfter.X, Y: normalAfter.Y, W: maaAfter.X + maaAfter.W - normalAfter.X, H: normalAfter.H}
	view.Advance(60 * time.Millisecond)
	midRM := rectPixels(view, modeTrackAfter)
	view.Advance(150 * time.Millisecond)
	settledRM := rectPixels(view, modeTrackAfter)
	if bytes.Equal(beforeRM, settledRM) || bytes.Equal(midRM, settledRM) {
		t.Fatal("ReduceMotion did not preserve smooth ~150ms fade/color switch on segmented controls")
	}
}

func TestSegmentedCapsuleGhostRetentionAndKeyboardCardSync(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready"})
	a.SetAutomationRuntime(AutomationRuntimeState{Available: true, ID: "finewine-ipc"})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	view := ui.NewTester(a.View, 1080, 700)
	view.SetDark(true)
	view.Advance(350 * time.Millisecond)

	cardCollapsed, _ := view.Find("游戏启动卡片")

	// Tab to "MAA" and activate via keyboard Space: outer launch-card must inherit
	// the shortened 160ms keyboard duration (via a.pageKeyboard) and settle by 180ms.
	focused := false
	for range 20 {
		view.Key(0, ui.KeyTab)
		if view.Focused("MAA") {
			focused = true
			break
		}
	}
	if !focused {
		t.Fatal("could not tab focus onto MAA mode button")
	}
	view.Key(0, ui.KeySpace)
	if !a.pageKeyboard {
		t.Fatal("keyboard mode toggle did not propagate pageKeyboard to outer launch-card")
	}
	view.Advance(180 * time.Millisecond)
	cardAfter180, _ := view.Find("游戏启动卡片")
	view.Advance(200 * time.Millisecond)
	cardSettled, _ := view.Find("游戏启动卡片")
	if cardAfter180.H <= cardCollapsed.H || math.Abs(float64(cardAfter180.H-cardSettled.H)) > 0.5 {
		t.Fatalf("keyboard mode expand did not settle within shortened 160ms card duration: collapsed=%v at180ms=%v settled=%v", cardCollapsed.H, cardAfter180.H, cardSettled.H)
	}

	// Select 1920x1080 and let settle, then collapse via pointer click and check
	// that the exiting ghost retains its selected capsule on frame 1 instead of dropping it.
	if err := view.Click("1920×1080"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(350 * time.Millisecond)
	r720, _ := view.Find("1280×720")
	r1080, _ := view.Find("1920×1080")

	if err := view.Click("正常游玩"); err != nil {
		t.Fatal(err)
	}
	if a.pageKeyboard {
		t.Fatal("pointer mode toggle did not reset pageKeyboard")
	}
	// Sample a corner interior pixel (padding area, away from text glyphs) of unselected
	// 1280x720 vs selected 1920x1080 on the very first exiting ghost frame: the ghost must
	// still paint the cached selected capsule fill inside 1920x1080.
	img := view.Image()
	unselectedPx := img.RGBAAt(int(r720.X+3), int(r720.Y+3))
	selectedPx := img.RGBAAt(int(r1080.X+3), int(r1080.Y+3))
	if unselectedPx == selectedPx {
		t.Fatalf("exiting ghost dropped segmented capsule on frame 1: unselected=%+v selected=%+v", unselectedPx, selectedPx)
	}
}

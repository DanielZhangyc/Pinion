package app

import (
	"bytes"
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func regionPixels(view *ui.Tester, x0, y0, x1, y1 int) []byte {
	img := view.Image()
	var out []byte
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			p := img.RGBAAt(x, y)
			out = append(out, p.R, p.G, p.B, p.A)
		}
	}
	return out
}

func TestNavCapsuleGeometryStretchAndSqueeze(t *testing.T) {
	sidebar := ui.Rect{X: 0, Y: 52, W: sidebarWidth, H: 648}
	rest := navCapsuleRect(sidebar, 44, 44+navButtonHeight)
	if rest.W != sidebarWidth-24 || rest.H != navButtonHeight || rest.X != 12 {
		t.Fatalf("resting capsule geometry mismatch: %+v", rest)
	}

	// Leading edge pulled ahead of trailing edge stretches height and squeezes width up to ~15%.
	mid := navCapsuleRect(sidebar, 60, 220)
	if mid.H <= navButtonHeight {
		t.Fatalf("mid-travel capsule should stretch vertically: %+v", mid)
	}
	squeeze := 1 - mid.W/(sidebarWidth-24)
	if squeeze <= 0.12 || squeeze > 0.151 {
		t.Fatalf("mid-travel width squeeze = %.3f, want ~0.15 (0.12..0.151)", squeeze)
	}
	// Capsule remains horizontally centered while squeezed.
	midCenter := mid.X + mid.W/2
	if math.Abs(float64(midCenter-sidebar.W/2)) > 0.01 {
		t.Fatalf("squeezed capsule not horizontally centered: center=%v sidebarMid=%v", midCenter, sidebar.W/2)
	}

	// Collapsed width squeezes proportionally and restores cleanly on settle.
	collapsedSidebar := ui.Rect{X: 0, Y: 52, W: collapsedSidebarWidth, H: 648}
	collapsedRest := navCapsuleRect(collapsedSidebar, 44, 44+navButtonHeight)
	collapsedMid := navCapsuleRect(collapsedSidebar, 60, 220)
	if collapsedRest.W != collapsedSidebarWidth-24 || collapsedMid.W >= collapsedRest.W {
		t.Fatalf("collapsed capsule squeeze failed: rest=%+v mid=%+v", collapsedRest, collapsedMid)
	}
}

func TestSidebarActiveCapsuleContinuity(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			a := New()
			view := ui.NewTester(a.View, 1080, 700)
			view.SetDark(dark)

			// Verify stationary hitboxes before, during, and after navigation.
			arkBefore, ok1 := view.Find("明日方舟")
			endBefore, ok2 := view.Find("明日方舟：终末地")
			setBefore, ok3 := view.Find("设置")
			if !ok1 || !ok2 || !ok3 {
				t.Fatal("navigation buttons missing")
			}

			// Sample empty sidebar track between Endfield and Settings.
			gapY0 := int(endBefore.Y + endBefore.H + 40)
			gapY1 := int(setBefore.Y - 40)
			gapX0 := int(endBefore.X + endBefore.W/2 - 12)
			gapX1 := int(endBefore.X + endBefore.W/2 + 12)
			idleGap := regionPixels(view, gapX0, gapY0, gapX1, gapY1)

			// Navigate Endfield -> Settings: shared capsule slides through the gap.
			if err := view.Click("设置"); err != nil {
				t.Fatal(err)
			}
			view.Advance(64 * time.Millisecond)
			view.Frame()
			midGap := regionPixels(view, gapX0, gapY0, gapX1, gapY1)
			if bytes.Equal(idleGap, midGap) {
				t.Fatal("shared sidebar capsule did not slide across the track mid-travel")
			}

			// Hitboxes stay stationary mid-travel.
			arkMid, _ := view.Find("明日方舟")
			endMid, _ := view.Find("明日方舟：终末地")
			setMid, _ := view.Find("设置")
			if arkMid != arkBefore || endMid != endBefore || setMid != setBefore {
				t.Fatalf("sidebar button hitboxes moved during capsule travel: before=(%+v,%+v,%+v) mid=(%+v,%+v,%+v)",
					arkBefore, endBefore, setBefore, arkMid, endMid, setMid)
			}

			// Mid-animation interruption: click Arknights before Settings capsule settles.
			if err := view.Click("明日方舟"); err != nil {
				t.Fatal(err)
			}
			view.Advance(48 * time.Millisecond)
			view.Frame()
			if a.page != arknights {
				t.Fatal("interrupted navigation did not switch to arknights")
			}
			// Rapid bounce back to Endfield and settle.
			if err := view.Click("明日方舟：终末地"); err != nil {
				t.Fatal(err)
			}
			view.Advance(350 * time.Millisecond)
			view.Frame()
			settledGap := regionPixels(view, gapX0, gapY0, gapX1, gapY1)
			if !bytes.Equal(idleGap, settledGap) {
				t.Fatal("sidebar track did not restore cleanly after capsule settled")
			}

			// Window resize exemption: resizing height jumps capsule without animating.
			if err := view.Click("设置"); err != nil {
				t.Fatal(err)
			}
			view.Advance(350 * time.Millisecond)
			view.SetSize(1080, 820)
			if view.FramePending() {
				t.Fatal("window resize triggered unexpected capsule animation")
			}
			setResized, _ := view.Find("设置")
			if setResized.Y <= setBefore.Y {
				t.Fatal("settings button did not move with taller window")
			}
		})
	}
}

func TestSidebarCapsuleCollapsedAndReduceMotion(t *testing.T) {
	a := New()
	view := ui.NewTester(a.View, 1080, 700)

	// Collapse sidebar and verify capsule still slides cleanly in 82pt width.
	if err := view.Click("收起侧边栏"); err != nil {
		t.Fatal(err)
	}
	view.Advance(300 * time.Millisecond)
	endBtn, _ := view.Find("明日方舟：终末地")
	setBtn, _ := view.Find("设置")
	gapY0 := int(endBtn.Y + endBtn.H + 40)
	gapY1 := int(setBtn.Y - 40)
	gapX0 := int(endBtn.X + endBtn.W/2 - 8)
	gapX1 := int(endBtn.X + endBtn.W/2 + 8)
	idleGap := regionPixels(view, gapX0, gapY0, gapX1, gapY1)

	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Advance(64 * time.Millisecond)
	view.Frame()
	if bytes.Equal(idleGap, regionPixels(view, gapX0, gapY0, gapX1, gapY1)) {
		t.Fatal("collapsed sidebar capsule did not slide across the track")
	}
	view.Advance(320 * time.Millisecond)

	// Under ReduceMotion: no displacement across the empty gap, only ~150ms button fade.
	view.SetPreferences(ui.Preferences{ReduceMotion: true})
	// Move pointer away from sidebar buttons so hover doesn't tint pixels.
	view.Move(1070, 10)
	view.Advance(200 * time.Millisecond)

	arkBtn, _ := view.Find("明日方舟")
	arkBefore := regionPixels(view, int(arkBtn.X+2), int(arkBtn.Y+2), int(arkBtn.X+10), int(arkBtn.Y+10))
	rmGapBefore := regionPixels(view, gapX0, gapY0, gapX1, gapY1)

	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(64 * time.Millisecond)
	view.Frame()
	if !bytes.Equal(rmGapBefore, regionPixels(view, gapX0, gapY0, gapX1, gapY1)) {
		t.Fatal("ReduceMotion should not slide the sidebar capsule through the track")
	}
	arkMid := regionPixels(view, int(arkBtn.X+2), int(arkBtn.Y+2), int(arkBtn.X+10), int(arkBtn.Y+10))
	view.Advance(150 * time.Millisecond)
	view.Frame()
	arkSettled := regionPixels(view, int(arkBtn.X+2), int(arkBtn.Y+2), int(arkBtn.X+10), int(arkBtn.Y+10))
	if bytes.Equal(arkBefore, arkSettled) {
		t.Fatal("ReduceMotion did not apply selected color to target nav button")
	}
	if bytes.Equal(arkBefore, arkMid) || bytes.Equal(arkMid, arkSettled) {
		t.Fatal("ReduceMotion nav selection did not smoothly fade over ~150ms")
	}
}

func TestCrossPageAccentAndSettingsContinuity(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			a := New()
			a.SetNativeBackground(true)
			a.SetDownloadDirectory("/games", false, nil)
			a.OnDownload(func(string) {})
			var lastGlassKind GlassKind
			glassCardCalls := 0
			a.SetGlassPainter(func(kind GlassKind, rect ui.Rect, radius float32, dark bool) {
				lastGlassKind = kind
				if kind == GlassCard {
					glassCardCalls++
				}
			})

			view := ui.NewTester(a.View, 1080, 700)
			view.SetDark(dark)

			// Locate primary button inside launch card on Endfield (#fffa00).
			actionBtn, ok := view.Find("下载游戏")
			if !ok {
				t.Fatal("primary download button missing on Endfield")
			}
			sampleBtn := func() color.RGBA {
				return view.Image().RGBAAt(int(actionBtn.X+4), int(actionBtn.Y+4))
			}
			endfieldColor := sampleBtn()

			// Switch Endfield -> Arknights (#18d1ff): accent interpolates smoothly.
			if err := view.Click("明日方舟"); err != nil {
				t.Fatal(err)
			}
			view.Advance(160 * time.Millisecond)
			view.Frame()
			midColor := sampleBtn()

			view.Advance(200 * time.Millisecond)
			view.Frame()
			arknightsColor := sampleBtn()
			if endfieldColor == arknightsColor {
				t.Fatalf("game accent colors did not differ: %+v", endfieldColor)
			}
			if midColor == endfieldColor || midColor == arknightsColor {
				t.Fatalf("accent color jumped instead of interpolating: endfield=%+v mid=%+v arknights=%+v",
					endfieldColor, midColor, arknightsColor)
			}

			// Rapid game clicks preserve bottom-right launch card alignment.
			for range 4 {
				if err := view.Click("明日方舟：终末地"); err != nil {
					t.Fatal(err)
				}
				view.Advance(32 * time.Millisecond)
				if err := view.Click("明日方舟"); err != nil {
					t.Fatal(err)
				}
				view.Advance(32 * time.Millisecond)
			}
			view.Advance(350 * time.Millisecond)
			card, ok := view.Find("游戏启动卡片")
			if !ok || card.X+card.W != 1080-36 || card.Y+card.H != 700-36 {
				t.Fatalf("launch card drifted after rapid game switching: %+v", card)
			}

			// Switch Game -> Settings: surface stays opaque immediately and throughout transition;
			// exiting game card ghost must not paint GlassCard onto Settings.
			if err := view.Click("设置"); err != nil {
				t.Fatal(err)
			}
			if a.Presentation().Background != "" {
				t.Fatal("settings did not clear native background")
			}
			if view.Image().RGBAAt(1070, 680).A != 255 {
				t.Fatal("settings surface was not immediately opaque at t=0")
			}
			glassCardCalls = 0
			view.Advance(48 * time.Millisecond)
			view.Frame()
			if glassCardCalls != 0 {
				t.Fatalf("exiting game card ghost painted GlassCard %d times on Settings", glassCardCalls)
			}
			if view.Image().RGBAAt(1070, 680).A != 255 {
				t.Fatal("settings surface lost opacity mid-transition")
			}
			view.Advance(300 * time.Millisecond)
			if !view.HasText("游戏下载目录") {
				t.Fatal("settings content missing after transition settled")
			}

			// Return Settings -> Endfield: settles cleanly at bottom-right.
			if err := view.Click("明日方舟：终末地"); err != nil {
				t.Fatal(err)
			}
			view.Advance(350 * time.Millisecond)
			card, ok = view.Find("游戏启动卡片")
			if !ok || card.X+card.W != 1080-36 || card.Y+card.H != 700-36 {
				t.Fatalf("launch card did not return cleanly from settings: %+v", card)
			}
			_ = lastGlassKind
		})
	}
}

func rectNear(a, b ui.Rect, eps float64) bool {
	return math.Abs(float64(a.X-b.X)) <= eps &&
		math.Abs(float64(a.Y-b.Y)) <= eps &&
		math.Abs(float64(a.W-b.W)) <= eps &&
		math.Abs(float64(a.H-b.H)) <= eps
}

func TestLaunchCardHeightTransitionSyncsGlassAndResistsSidebarDrift(t *testing.T) {
	a := New()
	a.SetNativeBackground(true)
	a.SetRuntime(RuntimeState{Stage: "ready"})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.OnLaunch(func(string) {})
	a.OnOpenDownload(func(string) {})

	var glassCard ui.Rect
	a.SetGlassPainter(func(kind GlassKind, rect ui.Rect, radius float32, dark bool) {
		if kind == GlassCard {
			glassCard = rect
		}
	})

	view := ui.NewTester(a.View, 1080, 700)
	cardBefore, ok := view.Find("游戏启动卡片")
	if !ok {
		t.Fatal("launch card missing")
	}

	// Expand card interior by toggling MAA mode (adds 16:9 resolution row).
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(64 * time.Millisecond)
	view.Frame()
	cardMid, _ := view.Find("游戏启动卡片")
	glassMid := glassCard

	view.Advance(300 * time.Millisecond)
	view.Frame()
	cardExpanded, _ := view.Find("游戏启动卡片")

	if !(cardBefore.H < cardMid.H && cardMid.H < cardExpanded.H) {
		t.Fatalf("launch card height did not animate continuously: before=%v mid=%v expanded=%v",
			cardBefore.H, cardMid.H, cardExpanded.H)
	}
	if math.Abs(float64((cardMid.Y+cardMid.H)-(700-36))) > 0.5 || cardMid.X+cardMid.W != 1080-36 {
		t.Fatalf("launch card lost bottom-right alignment mid-growth: %+v", cardMid)
	}
	if !rectNear(glassMid, cardMid, 1e-3) {
		t.Fatalf("GlassCard rect desynced from animated launch card: glass=%+v card=%+v", glassMid, cardMid)
	}

	// Interrupt mid-collapse by toggling back to Normal Play, then reversing to MAA.
	if err := view.Click("正常游玩"); err != nil {
		t.Fatal(err)
	}
	view.Advance(64 * time.Millisecond)
	view.Frame()
	cardShrinking, _ := view.Find("游戏启动卡片")
	if !(cardBefore.H < cardShrinking.H && cardShrinking.H < cardExpanded.H) {
		t.Fatalf("launch card did not shrink smoothly: %v (bounds %v..%v)", cardShrinking.H, cardBefore.H, cardExpanded.H)
	}
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(300 * time.Millisecond)
	cardFinal, _ := view.Find("游戏启动卡片")
	if math.Abs(float64(cardFinal.H-cardExpanded.H)) > 0.5 {
		t.Fatalf("interrupted height reversal did not settle to expanded height: got=%v want=%v", cardFinal.H, cardExpanded.H)
	}

	// Collapsing the sidebar must NOT cause horizontal lag/drift on launch-card.
	if err := view.Click("收起侧边栏"); err != nil {
		t.Fatal(err)
	}
	view.Advance(64 * time.Millisecond)
	view.Frame()
	cardDuringSidebar, _ := view.Find("游戏启动卡片")
	if cardDuringSidebar.X+cardDuringSidebar.W != 1080-36 {
		t.Fatalf("launch card drifted horizontally during sidebar collapse: %+v", cardDuringSidebar)
	}
}

func TestButtonColorTransitionsAndPlaybackIconHandoff(t *testing.T) {
	a := New()
	a.SetVideoState(true, true, "", nil)
	view := ui.NewTester(a.View, 1080, 700)

	// 1. Button hover/press color interpolates smoothly without moving or scaling.
	view.Move(1070, 10)
	view.Advance(200 * time.Millisecond)
	btnRect, ok := view.Find("暂停视频背景")
	if !ok {
		t.Fatal("playback button missing")
	}
	sampleBg := func() color.RGBA {
		return view.Image().RGBAAt(int(btnRect.X+4), int(btnRect.Y+4))
	}
	restColor := sampleBg()

	cx, cy := btnRect.X+btnRect.W/2, btnRect.Y+btnRect.H/2
	view.Move(cx, cy)
	view.Advance(64 * time.Millisecond)
	view.Frame()
	hoverMid := sampleBg()
	hoverRect, _ := view.Find("暂停视频背景")
	if hoverRect != btnRect {
		t.Fatalf("button moved on hover: before=%+v hover=%+v", btnRect, hoverRect)
	}
	view.Advance(100 * time.Millisecond)
	view.Frame()
	hoverFull := sampleBg()
	if hoverMid == restColor || hoverMid == hoverFull {
		t.Fatalf("button hover color did not interpolate smoothly: rest=%+v mid=%+v full=%+v", restColor, hoverMid, hoverFull)
	}

	// 2. Video playback icon handoff (pauseIcon <-> playIcon).
	view.Move(1070, 10)
	view.Advance(200 * time.Millisecond)
	iconBox := func() []byte {
		return regionPixels(view, int(btnRect.X+10), int(btnRect.Y+10), int(btnRect.X+btnRect.W-10), int(btnRect.Y+btnRect.H-10))
	}
	pausePixels := iconBox()

	if err := view.Click("暂停视频背景"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(64 * time.Millisecond)
	view.Frame()
	midIconPixels := iconBox()

	view.Advance(200 * time.Millisecond)
	view.Frame()
	playPixels := iconBox()

	if bytes.Equal(pausePixels, playPixels) {
		t.Fatal("playback icon did not change between pause and play")
	}
	if bytes.Equal(midIconPixels, pausePixels) || bytes.Equal(midIconPixels, playPixels) {
		t.Fatal("playback icon jumped instead of transitioning smoothly")
	}

	// Rapid toggle mid-handoff restores pause icon cleanly.
	if err := view.Click("播放视频背景"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(48 * time.Millisecond)
	if err := view.Click("暂停视频背景"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(250 * time.Millisecond)
	if !a.videoPaused {
		t.Fatal("rapid playback toggle lost final paused state")
	}

	// 3. Under ReduceMotion, programmatic playback icon switch fades smoothly within 150ms.
	view.SetPreferences(ui.Preferences{ReduceMotion: true})
	view.Advance(200 * time.Millisecond)
	rmPlay := iconBox()
	a.videoPaused = false
	view.Frame()
	view.Advance(64 * time.Millisecond)
	view.Frame()
	rmMid := iconBox()
	view.Advance(120 * time.Millisecond)
	view.Frame()
	rmPause := iconBox()
	if bytes.Equal(rmPlay, rmPause) {
		t.Fatal("ReduceMotion playback icon did not change")
	}
	if bytes.Equal(rmMid, rmPlay) || bytes.Equal(rmMid, rmPause) {
		t.Fatal("ReduceMotion playback icon did not fade smoothly")
	}
}

func TestKeyboardNavigationUsesShortenedDurationAndReduceMotionRemovesShift(t *testing.T) {
	// Keyboard-triggered capsule & page transition settle within ~170ms.
	a := New()
	view := ui.NewTester(a.View, 1080, 700)
	// Navigate via keyboard input path (mirroring FocusVisible Space/Enter activation).
	a.navigateInput(settings, true)
	view.Frame()
	if !view.FramePending() {
		t.Fatal("keyboard navigation should animate with shortened duration")
	}
	view.Advance(180 * time.Millisecond)
	view.Frame()
	if !view.HasText("游戏下载目录") {
		t.Fatal("settings page did not appear after keyboard navigation")
	}

	// Under ReduceMotion, switching Game <-> Settings removes Y displacement while keeping ~150ms fade.
	view.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := view.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	// Card must already sit at its final bottom-right coordinates (no vertical shift under ReduceMotion).
	cardAtStart, ok := view.Find("游戏启动卡片")
	if !ok || cardAtStart.X+cardAtStart.W != 1080-36 || cardAtStart.Y+cardAtStart.H != 700-36 {
		t.Fatalf("ReduceMotion page switch should not vertically displace launch card: %+v", cardAtStart)
	}
	view.Advance(160 * time.Millisecond)
	cardSettled, _ := view.Find("游戏启动卡片")
	if cardSettled != cardAtStart {
		t.Fatalf("ReduceMotion card moved during fade: start=%+v settled=%+v", cardAtStart, cardSettled)
	}
}

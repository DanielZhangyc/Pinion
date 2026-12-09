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

func TestNavCapsuleGeometryFixedHeightAndWidth(t *testing.T) {
	sidebar := ui.Rect{X: 0, Y: headerHeight, W: sidebarWidth, H: 700 - headerHeight}
	rest := navCapsuleRect(sidebar, 44)
	if rest.W != sidebarWidth-sidebarPadX*2 || rest.H != navButtonHeight || rest.X != sidebarPadX || rest.Y != headerHeight+44 {
		t.Fatalf("resting capsule geometry mismatch: %+v", rest)
	}

	// Mid-travel positions retain exact full width and fixed height (no stretch or pinch).
	mid := navCapsuleRect(sidebar, 72)
	if mid.W != rest.W || mid.H != navButtonHeight || mid.X != rest.X {
		t.Fatalf("mid-travel capsule distorted: rest=%+v mid=%+v", rest, mid)
	}

	// Collapsed width spans the rail cleanly without squeezing.
	collapsedSidebar := ui.Rect{X: 0, Y: headerHeight, W: collapsedSidebarWidth, H: 700 - headerHeight}
	collapsedRest := navCapsuleRect(collapsedSidebar, 44)
	collapsedMid := navCapsuleRect(collapsedSidebar, 72)
	if collapsedRest.W != collapsedSidebarWidth-sidebarPadX*2 || collapsedMid.W != collapsedRest.W || collapsedMid.H != navButtonHeight {
		t.Fatalf("collapsed capsule geometry mismatch: rest=%+v mid=%+v", collapsedRest, collapsedMid)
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
			view.Move(1070, 10)
			view.Advance(200 * time.Millisecond)

			// Verify stationary hitboxes before, during, and after navigation.
			arkBefore, ok1 := view.Find("明日方舟")
			endBefore, ok2 := view.Find("明日方舟：终末地")
			setBefore, ok3 := view.Find("设置")
			if !ok1 || !ok2 || !ok3 {
				t.Fatal("navigation buttons missing")
			}

			// 1. Adjacent game tabs (Endfield -> Arknights) glide cleanly through the 8px gap between them.
			betweenY0 := int(arkBefore.Y + arkBefore.H + 1)
			betweenY1 := int(endBefore.Y - 1)
			betweenX0 := int(arkBefore.X + 8)
			betweenX1 := int(arkBefore.X + arkBefore.W - 8)
			idleBetween := regionPixels(view, betweenX0, betweenY0, betweenX1, betweenY1)

			if err := view.Click("明日方舟"); err != nil {
				t.Fatal(err)
			}
			view.Move(1070, 10)
			view.Advance(64 * time.Millisecond)
			view.Frame()
			midBetween := regionPixels(view, betweenX0, betweenY0, betweenX1, betweenY1)
			if bytes.Equal(idleBetween, midBetween) {
				t.Fatal("adjacent game tab indicator did not glide smoothly between Endfield and Arknights")
			}

			// Hitboxes stay stationary mid-glide.
			arkMid, _ := view.Find("明日方舟")
			endMid, _ := view.Find("明日方舟：终末地")
			setMid, _ := view.Find("设置")
			if arkMid != arkBefore || endMid != endBefore || setMid != setBefore {
				t.Fatalf("sidebar button hitboxes moved during glide: before=(%+v,%+v,%+v) mid=(%+v,%+v,%+v)",
					arkBefore, endBefore, setBefore, arkMid, endMid, setMid)
			}

			// Mid-flight interruption back to Endfield settles cleanly.
			if err := view.Click("明日方舟：终末地"); err != nil {
				t.Fatal(err)
			}
			view.Move(1070, 10)
			view.Advance(350 * time.Millisecond)
			view.Frame()
			if !bytes.Equal(idleBetween, regionPixels(view, betweenX0, betweenY0, betweenX1, betweenY1)) {
				t.Fatal("gap between game tabs did not clear after spring glide settled")
			}

			// 2. Top game group <-> bottom Settings cross-fades in place without shooting across empty spacer.
			gapY0 := int(endBefore.Y + endBefore.H + 40)
			gapY1 := int(setBefore.Y - 40)
			gapX0 := int(endBefore.X + endBefore.W/2 - 12)
			gapX1 := int(endBefore.X + endBefore.W/2 + 12)
			idleGap := regionPixels(view, gapX0, gapY0, gapX1, gapY1)
			setIdle := regionPixels(view, int(setBefore.X+2), int(setBefore.Y+2), int(setBefore.X+10), int(setBefore.Y+10))

			if err := view.Click("设置"); err != nil {
				t.Fatal(err)
			}
			view.Move(1070, 10)
			view.Advance(64 * time.Millisecond)
			view.Frame()
			if !bytes.Equal(idleGap, regionPixels(view, gapX0, gapY0, gapX1, gapY1)) {
				t.Fatal("sidebar indicator shot across empty spacer when switching to Settings")
			}
			setFadeMid := regionPixels(view, int(setBefore.X+2), int(setBefore.Y+2), int(setBefore.X+10), int(setBefore.Y+10))
			view.Advance(220 * time.Millisecond)
			view.Frame()
			setSettled := regionPixels(view, int(setBefore.X+2), int(setBefore.Y+2), int(setBefore.X+10), int(setBefore.Y+10))
			if bytes.Equal(setIdle, setSettled) || bytes.Equal(setIdle, setFadeMid) || bytes.Equal(setFadeMid, setSettled) {
				t.Fatal("settings indicator did not smoothly cross-fade in place")
			}

			// 3. Returning Settings -> Arknights (different game) fades cleanly onto Arknights without crossing gap.
			if err := view.Click("明日方舟"); err != nil {
				t.Fatal(err)
			}
			view.Move(1070, 10)
			view.Advance(64 * time.Millisecond)
			view.Frame()
			if !bytes.Equal(idleGap, regionPixels(view, gapX0, gapY0, gapX1, gapY1)) {
				t.Fatal("sidebar indicator shot across empty spacer when returning from Settings")
			}
			if a.page != arknights {
				t.Fatal("navigation from settings did not switch to arknights")
			}
			view.Advance(250 * time.Millisecond)
			view.Frame()

			// 4. Window resize exemption: resizing height snaps indicator without animating.
			if err := view.Click("设置"); err != nil {
				t.Fatal(err)
			}
			view.Move(1070, 10)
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

	// Collapse sidebar and verify adjacent glide + Settings cross-fade in 88pt width.
	if err := view.Click("收起侧边栏"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(300 * time.Millisecond)
	arkBtn, _ := view.Find("明日方舟")
	endBtn, _ := view.Find("明日方舟：终末地")
	setBtn, _ := view.Find("设置")

	// Adjacent game glide inside collapsed rail.
	betweenY0 := int(arkBtn.Y + arkBtn.H + 1)
	betweenY1 := int(endBtn.Y - 1)
	betweenX0 := int(arkBtn.X + 8)
	betweenX1 := int(arkBtn.X + arkBtn.W - 8)
	idleBetween := regionPixels(view, betweenX0, betweenY0, betweenX1, betweenY1)

	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(64 * time.Millisecond)
	view.Frame()
	if bytes.Equal(idleBetween, regionPixels(view, betweenX0, betweenY0, betweenX1, betweenY1)) {
		t.Fatal("collapsed sidebar indicator did not glide between adjacent game tabs")
	}
	view.Advance(300 * time.Millisecond)

	// Settings switch in collapsed rail cross-fades cleanly without crossing empty gap.
	gapY0 := int(endBtn.Y + endBtn.H + 40)
	gapY1 := int(setBtn.Y - 40)
	gapX0 := int(endBtn.X + endBtn.W/2 - 8)
	gapX1 := int(endBtn.X + endBtn.W/2 + 8)
	idleGap := regionPixels(view, gapX0, gapY0, gapX1, gapY1)

	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(64 * time.Millisecond)
	view.Frame()
	if !bytes.Equal(idleGap, regionPixels(view, gapX0, gapY0, gapX1, gapY1)) {
		t.Fatal("collapsed sidebar indicator shot across empty spacer on Settings switch")
	}
	view.Advance(320 * time.Millisecond)

	// Under ReduceMotion: zero displacement across any gap (both Settings->Game and Game->Game fade in place).
	view.SetPreferences(ui.Preferences{ReduceMotion: true})
	view.Move(1070, 10)
	view.Advance(200 * time.Millisecond)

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

	// Under ReduceMotion, switching Arknights -> Endfield also fades in place with zero movement through gap.
	endBefore := regionPixels(view, int(endBtn.X+2), int(endBtn.Y+2), int(endBtn.X+10), int(endBtn.Y+10))
	rmBetweenBefore := regionPixels(view, betweenX0, betweenY0, betweenX1, betweenY1)
	if err := view.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	view.Move(1070, 10)
	view.Advance(64 * time.Millisecond)
	view.Frame()
	if !bytes.Equal(rmBetweenBefore, regionPixels(view, betweenX0, betweenY0, betweenX1, betweenY1)) {
		t.Fatal("ReduceMotion slid indicator between game tabs instead of cross-fading in place")
	}
	endMid := regionPixels(view, int(endBtn.X+2), int(endBtn.Y+2), int(endBtn.X+10), int(endBtn.Y+10))
	view.Advance(150 * time.Millisecond)
	view.Frame()
	endSettled := regionPixels(view, int(endBtn.X+2), int(endBtn.Y+2), int(endBtn.X+10), int(endBtn.Y+10))
	if bytes.Equal(endBefore, endSettled) || bytes.Equal(endBefore, endMid) || bytes.Equal(endMid, endSettled) {
		t.Fatal("ReduceMotion game-to-game selection did not smoothly fade over ~150ms")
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

			// Locate primary button inside launch card on Endfield (single restrained accent #0071E3).
			actionBtn, ok := view.Find("下载游戏")
			if !ok {
				t.Fatal("primary download button missing on Endfield")
			}
			sampleBtn := func() color.RGBA {
				return view.Image().RGBAAt(int(actionBtn.X+12), int(actionBtn.Y+12))
			}
			endfieldColor := sampleBtn()
			wantAccent := color.RGBA{R: 0x00, G: 0x71, B: 0xe3, A: 0xff}
			if endfieldColor != wantAccent {
				t.Fatalf("Endfield primary accent = %+v, want single accent %+v", endfieldColor, wantAccent)
			}

			// Switch Endfield -> Arknights: keeps the same restrained single accent across pages.
			if err := view.Click("明日方舟"); err != nil {
				t.Fatal(err)
			}
			view.Advance(360 * time.Millisecond)
			view.Frame()
			arkActionBtn, ok := view.Find("下载游戏")
			if !ok {
				t.Fatal("primary download button missing on Arknights")
			}
			arknightsColor := view.Image().RGBAAt(int(arkActionBtn.X+12), int(arkActionBtn.Y+12))
			if arknightsColor != wantAccent {
				t.Fatalf("Arknights primary accent = %+v, want consistent single accent %+v", arknightsColor, wantAccent)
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
			if !ok || card.X+card.W != 1080-pagePadding || card.Y+card.H != 700-pagePadding {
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
			if !ok || card.X+card.W != 1080-pagePadding || card.Y+card.H != 700-pagePadding {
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
	if math.Abs(float64((cardMid.Y+cardMid.H)-(700-pagePadding))) > 0.5 || cardMid.X+cardMid.W != 1080-pagePadding {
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
	if cardDuringSidebar.X+cardDuringSidebar.W != 1080-pagePadding {
		t.Fatalf("launch card drifted horizontally during sidebar collapse: %+v", cardDuringSidebar)
	}
}

func TestButtonColorTransitionsAndPlaybackIconHandoff(t *testing.T) {
	a := New()
	a.SetVideoState(true, true, "", nil)
	view := ui.NewTester(a.View, 1080, 700)

	// 1. Button hover/press color interpolates smoothly without moving or scaling.
	// Hover the launch card first so intent-revealed playback control is visible before sampling hover transition.
	card, _ := view.Find("游戏启动卡片")
	view.Move(card.X+16, card.Y+16)
	view.Advance(220 * time.Millisecond)
	btnRect, ok := view.Find("暂停视频背景")
	if !ok {
		t.Fatal("playback button missing")
	}
	sampleBg := func() color.RGBA {
		return view.Image().RGBAAt(int(btnRect.X+10), int(btnRect.Y+10))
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
	view.Move(card.X+16, card.Y+16)
	view.Advance(200 * time.Millisecond)
	iconBox := func() []byte {
		return regionPixels(view, int(btnRect.X+10), int(btnRect.Y+10), int(btnRect.X+btnRect.W-10), int(btnRect.Y+btnRect.H-10))
	}
	pausePixels := iconBox()

	if err := view.Click("暂停视频背景"); err != nil {
		t.Fatal(err)
	}
	view.Move(card.X+16, card.Y+16)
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
	view.Move(card.X+16, card.Y+16)
	view.Advance(48 * time.Millisecond)
	if err := view.Click("暂停视频背景"); err != nil {
		t.Fatal(err)
	}
	view.Move(card.X+16, card.Y+16)
	view.Advance(250 * time.Millisecond)
	if !a.videoPaused {
		t.Fatal("rapid playback toggle lost final paused state")
	}

	// 3. Under ReduceMotion, programmatic playback icon switch fades smoothly within 150ms.
	view.SetPreferences(ui.Preferences{ReduceMotion: true})
	view.Move(card.X+16, card.Y+16)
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
	if !ok || cardAtStart.X+cardAtStart.W != 1080-pagePadding || cardAtStart.Y+cardAtStart.H != 700-pagePadding {
		t.Fatalf("ReduceMotion page switch should not vertically displace launch card: %+v", cardAtStart)
	}
	view.Advance(160 * time.Millisecond)
	cardSettled, _ := view.Find("游戏启动卡片")
	if cardSettled != cardAtStart {
		t.Fatalf("ReduceMotion card moved during fade: start=%+v settled=%+v", cardAtStart, cardSettled)
	}
}

package app

import (
	"bytes"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestDesignSpecTypographyColorsAndGridTokens(t *testing.T) {
	// 1. Geist font family is embedded and registered with CoreText / MyGo.
	foundGeist := false
	for _, f := range ui.FontFamilies() {
		if strings.EqualFold(f.Name, "Geist") && f.Registered {
			foundGeist = true
			break
		}
	}
	if !foundGeist {
		t.Fatal("Geist font was not registered with ui.RegisterFont")
	}
	if !strings.HasPrefix(globalFontFamily, "Geist") {
		t.Fatalf("globalFontFamily = %q, want Geist prefix", globalFontFamily)
	}

	// 2. Title 18px (600/700), body 16px or 14px (400/500).
	if fontTitle != 18 || fontBodyLg != 16 || fontBody != 14 {
		t.Fatalf("font sizes = (%v, %v, %v), want (18, 16, 14)", fontTitle, fontBodyLg, fontBody)
	}
	if weightSemibold != 600 || weightBold != 700 || weightRegular != 400 || weightMedium != 500 {
		t.Fatal("font weight tokens do not match 400/500/600/700")
	}

	// 3. Light theme text colors: #181818 primary, #6A6A6A secondary, single accent #0071E3.
	light := applePalette(*ui.LightTheme())
	if light.Text != ui.Hex("#181818") {
		t.Fatalf("light primary text = %+v, want #181818", light.Text)
	}
	if light.TextMuted != ui.Hex("#6a6a6a") {
		t.Fatalf("light secondary text = %+v, want #6A6A6A", light.TextMuted)
	}
	if light.Accent != ui.Hex("#0071e3") {
		t.Fatalf("accent = %+v, want #0071E3", light.Accent)
	}

	// 4. All spacing tokens strictly multiples of 4px.
	spacings := []int{
		space1, space2, space3, space4, space5, space6, space8, space10, space12,
		sidebarWidth, collapsedSidebarWidth, headerHeight, sidebarToggleSize,
		sidebarPadX, navButtonHeight, navButtonGap, sidebarBottomPadding,
		pagePadding, launchCardMaxWidth, actionButtonHeight, iconButtonSize, settingsButtonHeight,
		settingsRowMinHeight, swatchSize, swatchWellWidth,
		settingsMaxWidth, settingsLabelWidth, panelInset, menuWidth, menuSubWidth, menuPadding,
		menuItemHeight, menuItemPadX, menuGap, menuSubOffset,
	}
	for _, s := range spacings {
		if s%4 != 0 {
			t.Fatalf("spacing token %d is not a multiple of 4px", s)
		}
	}

	// 5. All corner radii within [8, 40].
	radii := []int{radiusSmall, radiusMedium, radiusLarge, radiusPanel, radiusModal}
	for _, r := range radii {
		if r < 8 || r > 40 {
			t.Fatalf("radius token %d out of [8, 40]", r)
		}
	}

	// 6. Reicon icon framing: 18px glyph inside 24x24 transparent box.
	if iconFrameSize != 24 || iconGlyphSize != 18 {
		t.Fatalf("icon dimensions = (%d, %d), want (24, 18)", iconFrameSize, iconGlyphSize)
	}
}

func TestNoExplanatorySubtitlesOrSecondaryLabels(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-3.2.0-r1"})
	a.SetAutomationRuntime(AutomationRuntimeState{Available: true, ID: "finewine-26.3-3.2.0-r1", Dir: "/tmp/fw-501"})
	a.SetDownloadDirectory("/Users/example/Games", false, nil)
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.OnLaunch(func(string) {})
	a.OnOpenDownload(func(string) {})
	a.OnRuntimeRepair(func() {})

	view := ui.NewTester(a.View, 1080, 700)
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(300 * time.Millisecond)

	for _, forbidden := range []string{"启动模式", "16:9 窗口"} {
		if view.HasText(forbidden) {
			t.Fatalf("launch panel retained forbidden secondary label %q", forbidden)
		}
	}

	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Advance(300 * time.Millisecond)
	for _, forbidden := range []string{
		"启动时自动检查更新",
		"用于修复点启动后立即失败的问题。游戏文件和存档会保留。",
		"IPC 运行环境已就绪：",
		"Socket 目录：",
	} {
		if view.HasText(forbidden) {
			t.Fatalf("settings retained forbidden explanatory prose %q", forbidden)
		}
	}
}

func TestIntentBasedControlReveal(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-3.2.0-r1"})
	a.SetDownloadDirectory("/Users/example/Games", false, nil)
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.SetVideoState(true, true, "", nil)
	a.OnLaunch(func(string) {})
	a.OnOpenDownload(func(string) {})
	a.OnCheckUpdate(func() {})
	a.OnRuntimeRepair(func() {})
	a.OnChooseDirectory(func() {})

	view := ui.NewTester(a.View, 1080, 700)
	view.SetDark(false)
	// Move pointer away from launch card and let intent animation settle to idle (0).
	view.Move(400, 100)
	view.Advance(300 * time.Millisecond)

	card, ok := view.Find("游戏启动卡片")
	if !ok {
		t.Fatal("launch card missing")
	}
	openBtn, ok := view.Find("打开目录")
	if !ok {
		t.Fatal("open directory button missing")
	}
	moreBtn, ok := view.Find("更多选项")
	if !ok {
		t.Fatal("more options button missing")
	}

	// At rest, secondary button area matches plain card surface (uniform #FFFFFF pixels).
	cardBg := view.Image().RGBAAt(int(card.X+card.W-12), int(card.Y+card.H-12))
	openIdle := rectPixels(view, openBtn)
	if !allPixelsEqual(openIdle, cardBg) {
		t.Fatalf("secondary control '打开目录' was visible at rest (expected hidden until intent)")
	}
	moreIdle := rectPixels(view, moreBtn)
	if !allPixelsEqual(moreIdle, cardBg) {
		t.Fatalf("secondary control '更多选项' was visible at rest (expected hidden until intent)")
	}

	// 1. Hovering the launch panel reveals secondary controls smoothly.
	view.Move(card.X+24, card.Y+24)
	view.Advance(220 * time.Millisecond)
	openHover := rectPixels(view, openBtn)
	if bytes.Equal(openIdle, openHover) {
		t.Fatal("hovering launch panel did not reveal '打开目录'")
	}
	moreHover := rectPixels(view, moreBtn)
	if bytes.Equal(moreIdle, moreHover) {
		t.Fatal("hovering launch panel did not reveal '更多选项'")
	}

	// Moving away hides them again.
	view.Move(400, 100)
	view.Advance(240 * time.Millisecond)
	if !allPixelsEqual(rectPixels(view, openBtn), cardBg) {
		t.Fatal("secondary control did not hide after leaving launch panel")
	}

	// 2. Scrolling over the game page reveals launch panel secondary controls.
	view.Scroll(500, 300, 0, 20)
	view.Advance(220 * time.Millisecond)
	if bytes.Equal(openIdle, rectPixels(view, openBtn)) {
		t.Fatal("scrolling game area did not reveal launch secondary controls")
	}
	view.Advance(scrollIntentHold + 300*time.Millisecond)
	if !allPixelsEqual(rectPixels(view, openBtn), cardBg) {
		t.Fatal("scroll-triggered reveal did not settle back to hidden")
	}

	// 3. Keyboard focus within the launch panel reveals secondary controls.
	for range 20 {
		view.Key(0, ui.KeyTab)
		if view.Focused("启动游戏") || view.Focused("打开目录") {
			break
		}
	}
	view.Advance(220 * time.Millisecond)
	if bytes.Equal(openIdle, rectPixels(view, openBtn)) {
		t.Fatal("focusing inside launch panel did not reveal secondary controls")
	}

	// 4. Settings page: action buttons are immediately visible by default (no hidden mystery actions).
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Move(980, 100)
	view.Advance(320 * time.Millisecond)

	settingsBg := view.Image().RGBAAt(1020, 640)
	for _, label := range []string{"更改目录", "修复启动环境", "检查更新"} {
		btn, ok := view.Find(label)
		if !ok {
			t.Fatalf("settings action button %q missing", label)
		}
		if allPixelsEqual(rectPixels(view, btn), settingsBg) {
			t.Fatalf("settings action button %q should be visible by default at rest", label)
		}
	}
}

func TestSafeTriangleGeometry(t *testing.T) {
	// Submenu on the left: facing edge is X = 400, Y in [200, 360].
	subLeft := ui.Rect{X: 200, Y: 200, W: 200, H: 160}
	// Anchor inside parent menu A at (460, 220).
	if !pointInSafeTriangle(430, 250, 460, 220, subLeft, true) {
		t.Fatal("diagonal point heading toward left submenu should be inside safe triangle")
	}
	if pointInSafeTriangle(460, 280, 460, 220, subLeft, true) {
		t.Fatal("straight vertical move down should be outside safe triangle")
	}
	if pointInSafeTriangle(490, 250, 460, 220, subLeft, true) {
		t.Fatal("point moving away from left submenu should be outside safe triangle")
	}

	// Submenu on the right: facing edge is X = 500, Y in [200, 360].
	subRight := ui.Rect{X: 500, Y: 200, W: 200, H: 160}
	if !pointInSafeTriangle(470, 250, 440, 220, subRight, false) {
		t.Fatal("diagonal point heading toward right submenu should be inside safe triangle")
	}
	if pointInSafeTriangle(440, 280, 440, 220, subRight, false) {
		t.Fatal("straight vertical move down should be outside right-opening safe triangle")
	}
}

func TestDesktopMultiLevelMenuDelaysAndSafeTriangle(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-3.2.0-r1"})
	a.SetAutomationRuntime(AutomationRuntimeState{Available: true, ID: "finewine-26.3-3.2.0-r1", Dir: "/tmp/fw-501"})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.SetVideoState(true, true, "", nil)
	a.OnLaunch(func(string) {})
	a.OnOpenDownload(func(string) {})

	view := ui.NewTester(a.View, 1080, 700)
	// Hover launch card, then click "更多选项" to open parent menu A.
	card, _ := view.Find("游戏启动卡片")
	view.Move(card.X+24, card.Y+24)
	view.Advance(200 * time.Millisecond)
	if err := view.Click("更多选项"); err != nil {
		t.Fatal(err)
	}
	parentMenu, ok := view.Find("启动选项菜单")
	if !ok {
		t.Fatal("desktop multi-level parent menu did not open")
	}
	if parentMenu.X < 0 || parentMenu.Y < 0 || parentMenu.X+parentMenu.W > 1080 || parentMenu.Y+parentMenu.H > 700 {
		t.Fatalf("parent menu clipped outside window: %+v", parentMenu)
	}

	modeItem, ok := view.Find("启动模式")
	if !ok {
		t.Fatal("parent item '启动模式' missing")
	}
	resItem, ok := view.Find("窗口分辨率")
	if !ok {
		t.Fatal("parent item '窗口分辨率' missing")
	}

	// 1. Open delay: hovering '启动模式' for < 120ms must NOT open submenu B yet.
	startX := modeItem.X + modeItem.W - 20
	startY := modeItem.Y + modeItem.H/2
	view.Move(startX, startY)
	view.Advance(60 * time.Millisecond)
	if _, open := view.Find("启动模式子菜单"); open {
		t.Fatal("submenu opened prematurely before open delay elapsed")
	}

	// After 120ms open delay, submenu B opens cleanly without clipping.
	view.Advance(80 * time.Millisecond)
	subMode, ok := view.Find("启动模式子菜单")
	if !ok {
		t.Fatal("submenu '启动模式子菜单' did not open after open delay")
	}
	if subMode.X < 0 || subMode.Y < 0 || subMode.X+subMode.W > 1080 || subMode.Y+subMode.H > 700 {
		t.Fatalf("submenu clipped outside window: %+v", subMode)
	}

	// Neither parent menu nor submenu may overlap or clip into the launch card.
	if parentMenu.Y+parentMenu.H > card.Y-space2 {
		t.Fatalf("parent menu overlapped launch card: menu=%+v card=%+v", parentMenu, card)
	}
	if subMode.Y+subMode.H > card.Y-space2 {
		t.Fatalf("submenu overlapped launch card: sub=%+v card=%+v", subMode, card)
	}

	// 2. Safe triangle: move diagonally from '启动模式' across '窗口分辨率' toward the bottom of subMode.
	// Because the trajectory stays inside triangle(anchor, subTop, subBottom), subMode MUST remain open
	// and NOT switch to '窗口分辨率子菜单' even past menuOpenDelay!
	diagX := resItem.X + 24
	diagY := resItem.Y + 12
	if !pointInSafeTriangle(diagX, diagY, startX, startY, subMode, true) {
		t.Fatalf("test diagonal point (%v,%v) not inside safe triangle from (%v,%v) to %+v", diagX, diagY, startX, startY, subMode)
	}
	view.Move(diagX, diagY)
	view.Advance(160 * time.Millisecond)
	if _, stillOpen := view.Find("启动模式子菜单"); !stillOpen {
		t.Fatal("safe triangle failed to keep '启动模式子菜单' open during diagonal move across sibling item")
	}
	if _, switched := view.Find("窗口分辨率子菜单"); switched {
		t.Fatal("menu prematurely switched to traversed sibling submenu inside safe triangle")
	}

	// Entering submenu B keeps it open indefinitely.
	view.Move(subMode.X+subMode.W/2, subMode.Y+subMode.H/2)
	view.Advance(400 * time.Millisecond)
	if _, stillOpen := view.Find("启动模式子菜单"); !stillOpen {
		t.Fatal("submenu closed while pointer was inside it")
	}

	// 3. Close delay: leaving submenu into empty space keeps it open before 240ms,
	// re-entering cancels close, and staying outside > 240ms closes submenu.
	view.Move(120, 120)
	view.Advance(120 * time.Millisecond)
	if _, stillOpen := view.Find("启动模式子菜单"); !stillOpen {
		t.Fatal("submenu closed prematurely before close delay elapsed")
	}
	view.Move(subMode.X+subMode.W/2, subMode.Y+subMode.H/2)
	view.Advance(200 * time.Millisecond)
	if _, stillOpen := view.Find("启动模式子菜单"); !stillOpen {
		t.Fatal("re-entering submenu did not cancel close delay")
	}
	view.Move(120, 120)
	view.Advance(280 * time.Millisecond)
	if _, stillOpen := view.Find("启动模式子菜单"); stillOpen {
		t.Fatal("submenu did not close after close delay elapsed")
	}

	// 4. Direct hover on '窗口分辨率' opens its submenu after 120ms and clicking '2560×1440' selects it.
	view.Move(resItem.X+resItem.W/2, resItem.Y+resItem.H/2)
	view.Advance(150 * time.Millisecond)
	subRes, ok := view.Find("窗口分辨率子菜单")
	if !ok {
		t.Fatal("submenu '窗口分辨率子菜单' did not open")
	}
	// Click the 3rd option ("2560×1440") inside subRes.
	opt3Y := subRes.Y + menuPadding + 2*(menuItemHeight+menuGap) + menuItemHeight/2
	view.ClickAt(subRes.X+subRes.W/2, opt3Y)
	view.Advance(100 * time.Millisecond)
	if a.LaunchMode("endfield").Mode != "automation" || a.LaunchMode("endfield").Resolution != "2560x1440" {
		t.Fatalf("selecting resolution from multi-level submenu failed: %+v", a.LaunchMode("endfield"))
	}
	if _, open := view.Find("启动选项菜单"); open {
		t.Fatal("desktop menu did not close after choosing a leaf item")
	}
}

func TestAccentColorPresetsAndNativeColorWell(t *testing.T) {
	a := New()
	a.SetDownloadDirectory("/games", false, nil)
	a.OnDownload(func(string) {})
	var notified []string
	a.OnAccentColorChange(func(hex string) { notified = append(notified, hex) })

	view := ui.NewTester(a.View, 1080, 700)
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Advance(320 * time.Millisecond)

	// 1. Clicking Auto and each curated preset updates app state and notifies persistence.
	if err := view.Click("主题色：自动"); err != nil {
		t.Fatalf("click auto preset: %v", err)
	}
	view.Advance(220 * time.Millisecond)
	if got := a.AccentColor(); got != accentModeAuto {
		t.Fatalf("after clicking auto, AccentColor() = %q, want %q", got, accentModeAuto)
	}

	// Verify Auto per-game accent dynamically paints Arknights (#18d1ff) and Endfield (#fffa00).
	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	arkBtn, ok := view.Find("下载游戏")
	if !ok {
		t.Fatal("Arknights download button missing")
	}
	if got := view.Image().RGBAAt(int(arkBtn.X+12), int(arkBtn.Y+12)); got != (color.RGBA{R: 0x18, G: 0xd1, B: 0xff, A: 0xff}) {
		t.Fatalf("auto mode Arknights button = %+v, want #18d1ff", got)
	}
	if err := view.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	endBtn, ok := view.Find("下载游戏")
	if !ok {
		t.Fatal("Endfield download button missing")
	}
	if got := view.Image().RGBAAt(int(endBtn.X+12), int(endBtn.Y+12)); got != (color.RGBA{R: 0xff, G: 0xfa, B: 0x00, A: 0xff}) {
		t.Fatalf("auto mode Endfield button = %+v, want #fffa00", got)
	}

	// Return to Settings and verify every fixed preset (including 方舟青 and 终末地黄).
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Advance(320 * time.Millisecond)
	for _, p := range accentPresets {
		if err := view.Click("主题色：" + p.name); err != nil {
			t.Fatalf("click preset %q: %v", p.name, err)
		}
		view.Advance(220 * time.Millisecond)
		if got := a.AccentColor(); got != p.hex {
			t.Fatalf("after clicking %q, AccentColor() = %q, want %q", p.name, got, p.hex)
		}
	}
	if len(notified) != len(accentPresets)+1 {
		t.Fatalf("OnAccentColorChange called %d times, want %d", len(notified), len(accentPresets)+1)
	}

	// Verify Endfield Yellow (#fffa00) and Arknights Cyan (#18d1ff) derive dark button text
	// AND legible darkened inline accent ink on light surfaces.
	for _, hex := range []string{arknightsAccentHex, endfieldAccentHex} {
		lightP := applePaletteWithAccent(*ui.LightTheme(), ui.Hex(hex))
		if lightP.AccentText != ui.Hex("#181818") {
			t.Fatalf("light %s AccentText = %+v, want #181818", hex, lightP.AccentText)
		}
		if inkLum := relativeLuminance(accentInkColor(lightP.Accent, false)); inkLum > 0.20 {
			t.Fatalf("light %s accentInk luminance = %.3f > 0.20 (too faint on white)", hex, inkLum)
		}
	}

	// Verify Graphite in dark mode lifts to high-contrast light accent (#e5e5ea) with #181818 text.
	darkGraphite := applePaletteWithAccent(*ui.DarkTheme(), ui.Hex("#2c2c2e"))
	if darkGraphite.Accent != ui.Hex("#e5e5ea") || darkGraphite.AccentText != ui.Hex("#181818") {
		t.Fatalf("dark graphite derived accent=%+v text=%+v, want #e5e5ea / #181818", darkGraphite.Accent, darkGraphite.AccentText)
	}
	// Bright custom accent automatically picks dark text (#181818) for legibility.
	brightCustom := applePaletteWithAccent(*ui.LightTheme(), ui.Hex("#f5d742"))
	if brightCustom.AccentText != ui.Hex("#181818") {
		t.Fatalf("bright custom AccentText = %+v, want #181818", brightCustom.AccentText)
	}

	// 2. Clicking the custom color well opens the opaque-only ColorPicker popover cleanly inside viewport.
	if err := view.Click("自定义主题色"); err != nil {
		t.Fatal(err)
	}
	view.Advance(100 * time.Millisecond)
	svCanvas, ok := view.Find("饱和度与明度")
	if !ok {
		t.Fatal("custom color well did not open SV canvas")
	}
	hueSlider, ok := view.Find("色相")
	if !ok {
		t.Fatal("hue slider missing in color picker")
	}
	hexInput, ok := view.Find("颜色代码")
	if !ok {
		t.Fatal("hex input missing in color picker")
	}
	if _, hasOpacity := view.Find("Opacity"); hasOpacity {
		t.Fatal("opaque accent color picker must not show an opacity slider")
	}
	for _, r := range []ui.Rect{svCanvas, hueSlider, hexInput} {
		if r.X < 0 || r.Y < 0 || r.X+r.W > 1080 || r.Y+r.H > 700 {
			t.Fatalf("ColorPicker control clipped outside window: %+v", r)
		}
	}

	// Clicking inside the SV canvas updates accent color and invokes persistence callback.
	beforeNotify := len(notified)
	beforeHex := a.AccentColor()
	view.ClickAt(svCanvas.X+svCanvas.W*0.65, svCanvas.Y+svCanvas.H*0.25)
	view.Advance(220 * time.Millisecond)
	pickedHex := a.AccentColor()
	if pickedHex == beforeHex {
		t.Fatalf("clicking SV canvas did not change accent color (still %q)", pickedHex)
	}
	if len(notified) <= beforeNotify || notified[len(notified)-1] != pickedHex {
		t.Fatalf("SV canvas selection did not notify persistence: %v", notified)
	}

	// Escape closes popover cleanly.
	view.Key(0, ui.KeyEscape)
	view.Advance(100 * time.Millisecond)
	if _, stillOpen := view.Find("饱和度与明度"); stillOpen {
		t.Fatal("Escape did not close ColorPicker popover")
	}

	// Switch back to Endfield and verify primary CTA renders with the newly picked custom accent.
	if err := view.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	btn, ok := view.Find("下载游戏")
	if !ok {
		t.Fatal("primary download button missing")
	}
	gotColor := view.Image().RGBAAt(int(btn.X+12), int(btn.Y+12))
	parsedPicked, _ := parseAccentHex(pickedHex)
	wantColor := color.RGBA{R: parsedPicked.R, G: parsedPicked.G, B: parsedPicked.B, A: 0xff}
	if gotColor != wantColor {
		t.Fatalf("primary button color = %+v, want custom accent %+v", gotColor, wantColor)
	}
}

func TestLaunchCardUnifiedLeftAlignmentAcrossGames(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-3.2.0-r1"})
	a.SetAutomationRuntime(AutomationRuntimeState{Available: true, ID: "finewine-26.3-3.2.0-r1", Dir: "/tmp/fw-501"})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.SetDownload("arknights", DownloadState{Stage: "completed"})
	a.OnLaunch(func(string) {})
	a.OnOpenDownload(func(string) {})

	view := ui.NewTester(a.View, 1080, 700)
	checkAligned := func(gameLabel string) (modeX, resX, ctaX float32) {
		t.Helper()
		if err := view.Click(gameLabel); err != nil {
			t.Fatal(err)
		}
		view.Advance(350 * time.Millisecond)
		if err := view.Click("MAA"); err != nil {
			t.Fatal(err)
		}
		view.Advance(350 * time.Millisecond)
		normalBtn, ok1 := view.Find("正常游玩")
		resBtn, ok2 := view.Find("1280×720")
		ctaBtn, ok3 := view.Find("MAA 启动")
		if !ok1 || !ok2 || !ok3 {
			t.Fatalf("%s: missing aligned launch controls", gameLabel)
		}
		// Segmented controls inset buttons by space1 (4px) inside their track, so track left edge = btn.X - space1.
		modeTrackX := normalBtn.X - space1
		resTrackX := resBtn.X - space1
		if modeTrackX != ctaBtn.X || resTrackX != ctaBtn.X {
			t.Fatalf("%s: controls do not share one left alignment edge: modeTrackX=%v resTrackX=%v ctaX=%v",
				gameLabel, modeTrackX, resTrackX, ctaBtn.X)
		}
		if resBtn.Y <= normalBtn.Y {
			t.Fatalf("%s: resolution row must sit directly below mode row: modeY=%v resY=%v", gameLabel, normalBtn.Y, resBtn.Y)
		}
		return modeTrackX, resTrackX, ctaBtn.X
	}

	eModeX, eResX, eCtaX := checkAligned("明日方舟：终末地")
	aModeX, aResX, aCtaX := checkAligned("明日方舟")
	if eModeX != aModeX || eResX != aResX || eCtaX != aCtaX {
		t.Fatalf("alignment shifted between games: endfield=(%v,%v,%v) arknights=(%v,%v,%v)",
			eModeX, eResX, eCtaX, aModeX, aResX, aCtaX)
	}
}

func allPixelsEqual(pix []byte, want color.RGBA) bool {
	if len(pix) < 4 {
		return false
	}
	for i := 0; i+3 < len(pix); i += 4 {
		if pix[i] != want.R || pix[i+1] != want.G || pix[i+2] != want.B || pix[i+3] != want.A {
			return false
		}
	}
	return true
}

func TestCaptureDesignSpecScreenshots(t *testing.T) {
	outDir := os.Getenv("PINION_CAPTURE_SPEC_DIR")
	if outDir == "" {
		t.Skip("set PINION_CAPTURE_SPEC_DIR to render design-spec visual verification screenshots")
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}
	artwork, err := LoadArtwork()
	if err != nil {
		t.Fatal(err)
	}

	makeApp := func() *App {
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
		a.SetDownload("arknights-bilibili", DownloadState{
			Stage:          "downloading",
			DoneBytes:      1400 * 1024 * 1024,
			TotalBytes:     4096 * 1024 * 1024,
			BytesPerSecond: 42 * 1024 * 1024,
		})
		a.SetVideoState(true, true, "", nil)
		a.OnLaunch(func(string) {})
		a.OnDownload(func(string) {})
		a.OnOpenDownload(func(string) {})
		a.OnChooseDirectory(func() {})
		a.OnCheckUpdate(func() {})
		a.OnRuntimeRepair(func() {})
		return a
	}

	save := func(view *ui.Tester, name string) {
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

	// Light mode (1080x700) — primary Apple minimalist spec verification
	a := makeApp()
	view := ui.NewTester(a.View, 1080, 700)
	view.SetDark(false)
	view.Move(400, 100)
	view.Advance(350 * time.Millisecond)
	save(view, "01_light_endfield_idle.png")

	// Hover launch panel -> reveals secondary controls
	card, _ := view.Find("游戏启动卡片")
	view.Move(card.X+24, card.Y+24)
	view.Advance(300 * time.Millisecond)
	save(view, "02_light_endfield_hover_intent.png")

	// Open desktop multi-level menu + hover submenu
	if err := view.Click("更多选项"); err != nil {
		t.Fatal(err)
	}
	view.Advance(200 * time.Millisecond)
	resItem, _ := view.Find("窗口分辨率")
	view.Move(resItem.X+resItem.W/2, resItem.Y+resItem.H/2)
	view.Advance(220 * time.Millisecond)
	save(view, "03_light_multilevel_menu.png")

	// Close menu, switch to MAA + 1920x1080 (also capture mid-transition frame at 64ms)
	view.Key(0, ui.KeyEscape)
	view.Key(0, ui.KeyEscape)
	view.Advance(200 * time.Millisecond)
	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Advance(64 * time.Millisecond)
	view.Frame()
	save(view, "04b_light_endfield_maa_mid_transition.png")
	view.Advance(300 * time.Millisecond)
	if err := view.Click("1920×1080"); err != nil {
		t.Fatal(err)
	}
	view.Move(card.X+24, card.Y+24)
	view.Advance(350 * time.Millisecond)
	save(view, "04_light_endfield_maa.png")

	// Arknights normal (official), MAA (official), & downloading (bilibili)
	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	view.Move(card.X+24, card.Y+24)
	view.Advance(350 * time.Millisecond)
	save(view, "05_light_arknights_hover.png")

	if err := view.Click("MAA"); err != nil {
		t.Fatal(err)
	}
	view.Move(card.X+24, card.Y+24)
	view.Advance(350 * time.Millisecond)
	save(view, "05b_light_arknights_maa.png")
	if err := view.Click("正常游玩"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)

	if err := view.Click("B 服"); err != nil {
		t.Fatal(err)
	}
	view.Advance(350 * time.Millisecond)
	save(view, "06_light_arknights_downloading.png")

	// Mark download completed before inspecting idle/hover Settings so repair action is enabled.
	a.SetDownload("arknights-bilibili", DownloadState{Stage: "completed", Version: "2.4.0"})

	// Settings page (idle vs hovered)
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Move(980, 100)
	view.Advance(350 * time.Millisecond)
	save(view, "07_light_settings_idle.png")

	repairBtn, _ := view.Find("修复启动环境")
	view.Move(repairBtn.X+20, repairBtn.Y+16)
	view.Advance(260 * time.Millisecond)
	save(view, "08_light_settings_hover.png")

	dirBtnS, _ := view.Find("更改目录")
	view.Move(dirBtnS.X-40, dirBtnS.Y+16)
	view.Advance(260 * time.Millisecond)
	save(view, "08b_light_settings_dir_hover.png")

	// Compact minimum window size 860x560 + collapsed sidebar
	view.SetSize(860, 560)
	if err := view.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	if err := view.Click("收起侧边栏"); err != nil {
		t.Fatal(err)
	}
	cardCompact, _ := view.Find("游戏启动卡片")
	view.Move(cardCompact.X+24, cardCompact.Y+24)
	view.Advance(350 * time.Millisecond)
	save(view, "09_light_860x560_collapsed.png")

	// Dark mode (1080x700) — endfield with menu + settings
	ad := makeApp()
	ad.SetDownload("arknights-bilibili", DownloadState{Stage: "completed", Version: "2.4.0"})
	vd := ui.NewTester(ad.View, 1080, 700)
	vd.SetDark(true)
	cardD, _ := vd.Find("游戏启动卡片")
	vd.Move(cardD.X+24, cardD.Y+24)
	vd.Advance(350 * time.Millisecond)
	if err := vd.Click("更多选项"); err != nil {
		t.Fatal(err)
	}
	vd.Advance(200 * time.Millisecond)
	modeItemD, _ := vd.Find("启动模式")
	vd.Move(modeItemD.X+modeItemD.W/2, modeItemD.Y+modeItemD.H/2)
	vd.Advance(220 * time.Millisecond)
	save(vd, "10_dark_endfield_menu.png")

	vd.Key(0, ui.KeyEscape)
	vd.Key(0, ui.KeyEscape)
	if err := vd.Click("设置"); err != nil {
		t.Fatal(err)
	}
	repairBtnD, _ := vd.Find("修复启动环境")
	vd.Move(repairBtnD.X+20, repairBtnD.Y+16)
	vd.Advance(350 * time.Millisecond)
	save(vd, "11_dark_settings_hover.png")

	// Sidebar mid-transition snapshots:
	// 12: Adjacent game tab glide (Endfield -> Arknights at 64ms)
	as := makeApp()
	vs := ui.NewTester(as.View, 1080, 700)
	vs.SetDark(false)
	vs.Move(1070, 10)
	vs.Advance(300 * time.Millisecond)
	if err := vs.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	vs.Move(1070, 10)
	vs.Advance(64 * time.Millisecond)
	vs.Frame()
	save(vs, "12_light_sidebar_mid_game_glide.png")
	vs.Advance(300 * time.Millisecond)

	// 13: Top game -> bottom Settings cross-fade at 64ms (empty spacer stays clean)
	if err := vs.Click("设置"); err != nil {
		t.Fatal(err)
	}
	vs.Move(1070, 10)
	vs.Advance(64 * time.Millisecond)
	vs.Frame()
	save(vs, "13_light_sidebar_mid_settings_fade.png")
	vs.Advance(300 * time.Millisecond)

	// 14: Light Settings with native ColorWell ColorPicker popover open
	if err := vs.Click("自定义主题色"); err != nil {
		t.Fatal(err)
	}
	vs.Advance(150 * time.Millisecond)
	save(vs, "14_light_settings_colorpicker_open.png")

	// 15: Dark Settings with native ColorWell ColorPicker popover open
	if err := vd.Click("自定义主题色"); err != nil {
		t.Fatal(err)
	}
	vd.Advance(150 * time.Millisecond)
	save(vd, "15_dark_settings_colorpicker_open.png")

	// 16: Light Auto mode on Endfield (#fffa00) & Arknights (#18d1ff)
	vs.Key(0, ui.KeyEscape)
	if err := vs.Click("主题色：自动"); err != nil {
		t.Fatal(err)
	}
	vs.Advance(220 * time.Millisecond)
	save(vs, "16a_light_settings_auto_selected.png")
	if err := vs.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	cardP, _ := vs.Find("游戏启动卡片")
	vs.Move(cardP.X+24, cardP.Y+24)
	vs.Advance(350 * time.Millisecond)
	save(vs, "16_light_endfield_auto_yellow.png")
	if err := vs.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	vs.Move(cardP.X+24, cardP.Y+24)
	vs.Advance(350 * time.Millisecond)
	save(vs, "16b_light_arknights_auto_cyan.png")

	// 17: Dark Auto mode on Endfield (#fffa00) + Graphite preset check
	vd.Key(0, ui.KeyEscape)
	if err := vd.Click("主题色：自动"); err != nil {
		t.Fatal(err)
	}
	vd.Advance(220 * time.Millisecond)
	if err := vd.Click("明日方舟：终末地"); err != nil {
		t.Fatal(err)
	}
	cardG, _ := vd.Find("游戏启动卡片")
	vd.Move(cardG.X+24, cardG.Y+24)
	vd.Advance(350 * time.Millisecond)
	save(vd, "17_dark_endfield_auto_yellow.png")
}

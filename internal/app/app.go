// Package app contains the launcher's native interface and navigation state.
package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type page uint8

const (
	arknights page = iota
	endfield
	settings
)

type gameContentKey page

const (
	sidebarWidth          = 240 // 60 * 4px
	collapsedSidebarWidth = 88  // 22 * 4px
	headerHeight          = 56  // 14 * 4px
	sidebarToggleSize     = 40  // 10 * 4px
	sidebarPadX           = space4
	navButtonHeight       = space12 // 48px
	navButtonGap          = space2  // 8px
	sidebarBottomPadding  = space6  // 24px
	pagePadding           = space12 // 48px (1.5x generous margin)
	launchCardMaxWidth    = 480     // 120 * 4px
	actionButtonHeight    = 44      // 11 * 4px
	iconButtonSize        = 36      // 9 * 4px
	settingsButtonHeight  = 36      // 9 * 4px
	settingsRowMinHeight  = 40      // 10 * 4px
	swatchSize            = 28      // 7 * 4px
	swatchWellWidth       = 44      // 11 * 4px
	settingsMaxWidth      = 680     // 170 * 4px
	settingsLabelWidth    = 148     // 37 * 4px

	cardResizeDuration         = 240 * time.Millisecond
	cardResizeKeyboardDuration = 160 * time.Millisecond
	pageTransitionDuration     = 260 * time.Millisecond
	pageKeyboardDuration       = 160 * time.Millisecond
	reduceMotionFadeDuration   = 150 * time.Millisecond
	navSlideSpringDuration     = 220 * time.Millisecond
	navSlideKeyboardDuration   = 140 * time.Millisecond
	navCrossFadeDuration       = 150 * time.Millisecond
	accentTransitionDuration   = 160 * time.Millisecond
	buttonHoverDuration        = 130 * time.Millisecond
	buttonPressDuration        = 120 * time.Millisecond
	intentRevealDuration       = 160 * time.Millisecond
	playbackIconDuration       = 170 * time.Millisecond
	scrollIntentHold           = 2400 * time.Millisecond
)

// Presentation describes user choices, independently of native player objects.
type Presentation struct {
	Endfield     bool
	Background   string
	SidebarWidth float64
	Paused       bool
}

// GlassKind identifies a native backdrop material in window coordinates.
type GlassKind uint8

const (
	GlassSidebar GlassKind = iota
	GlassCard
)

// GlassPainter synchronizes native material geometry during painting.
type GlassPainter func(kind GlassKind, rect ui.Rect, radius float32, dark bool)

var drawerEase = ui.CubicBezier(.32, .72, 0, 1)

// App owns persistent state. UI elements belong only to their current build.
type App struct {
	page                page
	arknightsChannel    int
	channelSaveError    string
	onSelectChannel     func(string)
	artwork             *Artwork
	collapsed           bool
	compactWidth        float32
	videoPaused         bool
	videoReady          bool
	videoAvailable      bool
	videoStatus         string
	mediaStatus         string
	mediaError          string
	playbackError       string
	gameError           string
	onPresentation      func(Presentation)
	glassPainter        GlassPainter
	nativeBackground    bool
	reduceTransparency  bool
	downloadDirectory   string
	directoryBusy       bool
	directoryError      string
	cacheCleanup        CacheCleanupState
	onCleanCache        func()
	downloads           map[string]DownloadState
	gameUpdates         map[string]GameUpdateState
	launches            map[string]LaunchState
	launchModes         map[string]LaunchModeState
	automationRuntime   AutomationRuntimeState
	onLaunch            func(string)
	onLaunchReset       func(string, LaunchState)
	onLaunchModeChange  func(string, string, string)
	onOpenLaunchLog     func(string)
	onChooseDirectory   func()
	onDownload          func(string)
	onFullUpdate        func(string)
	onOpenDownload      func(string)
	onUninstall         func(string) func()
	uninstalls          map[string]*uninstallPanel
	runtime             RuntimeState
	onRuntimeAction     func()
	runtimeRepair       RuntimeRepairState
	onRuntimeRepair     func()
	onInstallRosetta    func()
	update              UpdateState
	dismissedUpdate     string
	onCheckUpdate       func()
	onOpenUpdate        func()
	accentColor         ui.Color
	accentAuto          bool
	accentPickerOpen    bool
	onAccentColorChange func(string)

	endfieldGraphics          EndfieldGraphicsState
	endfieldGraphicsOpen      bool
	endfieldGraphicsBusy      bool
	endfieldGraphicsLoadError string
	endfieldGraphicsSaveError string
	onChangeEndfieldGraphics  func(EndfieldGraphicsState)

	// Desktop multi-level menu & intent-reveal interaction state.
	launchMenu       desktopMenuState
	launchCardHandle ui.Handle
	cardScrollUntil  time.Time
	settingsScroll   ui.ScrollState

	// Navigation continuity animation metadata (never stores UI elements).
	navInit        bool
	navLastPage    page
	navLastGame    page
	navGameAlpha   float32
	navLastSideH   float32
	navLastTopPad  float32
	navKeyboard    bool
	prevPage       page
	pageSeq        uint64
	pageEnteredSeq uint64
	pageKeyboard   bool
}

func New() *App {
	return &App{
		page:         endfield,
		prevPage:     endfield,
		navLastPage:  endfield,
		navLastGame:  endfield,
		compactWidth: collapsedSidebarWidth,
		mediaStatus:  "正在检查官方素材…",
		accentColor:  ui.Hex(defaultAccentHex),
		downloads:    make(map[string]DownloadState),
		uninstalls:   make(map[string]*uninstallPanel),
		gameUpdates:  make(map[string]GameUpdateState),
		launches:     make(map[string]LaunchState),
		launchModes:  make(map[string]LaunchModeState),
		runtime:      RuntimeState{Stage: "checking"},
		launchMenu:   newDesktopMenuState(),

		endfieldGraphics: DefaultEndfieldGraphicsState(),
	}
}

// SetAccentColor restores or sets the active accent color from "auto" or a #RRGGBB hex string.
// Empty or invalid values fall back to the default Apple Blue accent.
func (a *App) SetAccentColor(hex string) {
	if strings.EqualFold(strings.TrimSpace(hex), accentModeAuto) {
		a.accentAuto = true
		return
	}
	a.accentAuto = false
	if c, ok := parseAccentHex(hex); ok {
		a.accentColor = c
		return
	}
	a.accentColor = ui.Hex(defaultAccentHex)
}

// AccentColor returns "auto" when per-game adaptive accent is active, or lowercase #rrggbb.
func (a *App) AccentColor() string {
	if a.accentAuto {
		return accentModeAuto
	}
	return formatHexColor(a.accentColor)
}

// OnAccentColorChange registers a callback invoked when the user selects a new accent color.
func (a *App) OnAccentColorChange(fn func(string)) {
	a.onAccentColorChange = fn
}

func (a *App) applyAccentAuto() {
	a.accentAuto = true
	if a.onAccentColorChange != nil {
		a.onAccentColorChange(accentModeAuto)
	}
}

func (a *App) applyAccentColor(c ui.Color) {
	opaque := ui.RGB(c.R, c.G, c.B)
	a.accentAuto = false
	a.accentColor = opaque
	if a.onAccentColorChange != nil {
		a.onAccentColorChange(formatHexColor(opaque))
	}
}

func (a *App) Presentation() Presentation {
	width := float64(sidebarWidth)
	if a.collapsed {
		width = float64(a.compactWidth)
	}
	background := ""
	if a.page == arknights {
		background = "arknights"
	} else if a.page == endfield {
		background = "endfield"
	}
	return Presentation{Endfield: a.page == endfield, Background: background, SidebarWidth: width, Paused: a.videoPaused}
}

func (a *App) SetNativeBackground(ready bool) { a.nativeBackground = ready }

func (a *App) SetGlassPainter(painter GlassPainter) { a.glassPainter = painter }

func (a *App) SetReduceTransparency(reduce bool) { a.reduceTransparency = reduce }

func (a *App) OnPresentationChange(fn func(Presentation)) {
	a.onPresentation = fn
	a.present()
}

func (a *App) present() {
	if a.onPresentation != nil {
		a.onPresentation(a.Presentation())
	}
}

func (a *App) navigate(destination page) {
	a.navigateInput(destination, false)
}

func (a *App) navigateInput(destination page, keyboard bool) {
	if destination != a.page {
		a.dismissUninstall(a.selectedGame())
		a.launchMenu.reset()
		a.endfieldGraphicsOpen = false
		a.accentPickerOpen = false
		a.prevPage = a.page
		a.page = destination
		a.pageSeq++
		a.pageKeyboard = keyboard
		a.navKeyboard = keyboard
	}
	a.present()
}

func (a *App) SetMediaStatus(status string, err error) {
	a.mediaStatus = status
	a.mediaError = ""
	if err != nil {
		a.mediaError = err.Error()
	}
}

func (a *App) SetVideoState(available, ready bool, status string, err error) {
	a.videoAvailable, a.videoReady, a.videoStatus = available, ready, status
	a.playbackError = ""
	if err != nil {
		a.playbackError = err.Error()
	}
}

func (a *App) SetGameDetectionError(err error) {
	a.gameError = ""
	if err != nil {
		a.gameError = err.Error()
	}
}

// SetArtwork publishes decoded assets on the UI thread through Window.Update.
func (a *App) SetArtwork(artwork *Artwork) {
	a.artwork = artwork
}

func ceilTo4(v float32) float32 {
	if v <= 0 {
		return 0
	}
	return float32(((int(math.Ceil(float64(v))) + 3) / 4) * 4)
}

func ceilTo8(v float32) float32 {
	if v <= 0 {
		return 0
	}
	return float32(((int(math.Ceil(float64(v))) + 7) / 8) * 8)
}

func (a *App) View(c *ui.Context) {
	if game := a.selectedGame(); a.uninstalls[game] != nil {
		c.OnShortcut(0, ui.KeyEscape, func() { a.dismissUninstall(game) })
	}
	colors := a.palette(*c.Theme())
	accentAnim := ui.Animation{Duration: accentTransitionDuration, Ease: ui.EaseOut}
	if c.Preferences().ReduceMotion {
		accentAnim = ui.Animation{Duration: reduceMotionFadeDuration, Ease: ui.EaseInOut}
	}
	colors.Accent = c.Root().AnimateColor("theme-accent", colors.Accent, accentAnim)
	colors.AccentHover = c.Root().AnimateColor("theme-accent-hover", colors.AccentHover, accentAnim)
	colors.AccentPressed = c.Root().AnimateColor("theme-accent-pressed", colors.AccentPressed, accentAnim)
	colors.AccentText = c.Root().AnimateColor("theme-accent-text", colors.AccentText, accentAnim)
	colors.Selection = colors.Accent.Alpha(.18)
	colors.Focus = colors.Accent.Alpha(.55)
	if colors.Dark {
		colors.Selection = colors.Accent.Alpha(.28)
		colors.Focus = colors.Accent.Alpha(.65)
	}
	theme := colors.Theme
	c.SetTheme(&theme)
	c.Root().Background(ui.Transparent)

	root := ui.Column(c.Key("window")).Fill().TextColor(theme.Text)
	bar := c.TitleBar()
	compactWidth := compactSidebarWidth(bar.Left)
	targetWidth := float32(sidebarWidth)
	if a.collapsed {
		targetWidth = compactWidth
	}
	width := root.AnimateWith("sidebar-width", targetWidth, 240*time.Millisecond, drawerEase)
	root.Draw(func(p *ui.Painter, r ui.Rect) {
		if !a.nativeBackground || a.page == settings {
			p.Fill(r, theme.Background, 0)
			if a.page != settings && a.artwork != nil {
				p.Image(a.artwork.background(a.page), r, ui.Cover)
			}
		}
		sidebar := ui.Rect{X: r.X, Y: r.Y, W: width, H: r.H}
		a.glass(GlassSidebar, sidebar, 0, theme.Dark)
		p.Fill(sidebar, a.materialTint(colors.sidebar, .82), 0)
	})

	pageJustChanged := a.pageEnteredSeq != a.pageSeq
	a.pageEnteredSeq = a.pageSeq
	toggleTop := ceilTo4(max(bar.Height, 28))
	sidebarTop := max(float32(space6), ceilTo4(toggleTop+sidebarToggleSize+space4-headerHeight))

	root.Children(func() {
		ui.Row(c.Key("header")).FillWidth().Height(headerHeight).Gap(0).Children(func() {
			ui.Box(c).Fill().DragWindow()
		})
		ui.Row(c.Key("body")).FillWidth().Grow(1).AlignItems(ui.Stretch).Children(func() {
			sidebar := ui.Column(c.Key("sidebar")).Label("游戏导航").Width(width).Shrink(0).FillHeight().Clip().
				Padding(sidebarTop, sidebarPadX, sidebarBottomPadding).Gap(navButtonGap)
			ind := a.sidebarIndicatorState(c, sidebar, sidebarTop)
			sidebar.Draw(func(p *ui.Painter, r ui.Rect) {
				if ind.reduceMotion {
					for i, alpha := range ind.rmOpacity {
						if alpha > 0.005 {
							top, _ := navItemSpan(page(i), sidebarTop, r.H)
							p.Fill(navCapsuleRect(r, top), colors.itemActive.Alpha(alpha), radiusMedium)
						}
					}
					return
				}
				if ind.gameOpacity > 0.005 {
					top := ind.gameTop
					if !ind.ready {
						top, _ = navItemSpan(a.navLastGame, sidebarTop, r.H)
					}
					p.Fill(navCapsuleRect(r, top), colors.itemActive.Alpha(ind.gameOpacity), radiusMedium)
				}
				if ind.settingsOpacity > 0.005 {
					top, _ := navItemSpan(settings, sidebarTop, r.H)
					p.Fill(navCapsuleRect(r, top), colors.itemActive.Alpha(ind.settingsOpacity), radiusMedium)
				}
			})
			sidebar.Children(func() {
				a.navigation(c, "arknights", "明日方舟", arknights, arknightsIcon, width)
				a.navigation(c, "endfield", "明日方舟：终末地", endfield, endfieldIcon, width)
				ui.Spacer(c)
				a.navigation(c, "settings", "设置", settings, settingsIcon, width)
			})

			content := ui.Column(c.Key("main")).Grow(1).FillHeight().Clip()
			if a.page == settings {
				content.Background(theme.Background)
			}
			content.Children(func() {
				a.updateNotice(c)
				if a.page == settings {
					body := ui.Scroll(c.Key("page-settings")).FillWidth().Grow(1).
						TrackScroll(&a.settingsScroll).
						Background(theme.Background).
						Transition(a.pageTransition(c, 16, 12, pageJustChanged))
					body.Children(func() {
						ui.Column(c).FillWidth().AlignItems(ui.Center).
							Padding(space8, pagePadding, pagePadding).Gap(0).Children(func() {
							a.settings(c)
						})
					})
				} else {
					body := ui.Column(c.Key("page-game")).FillWidth().Grow(1).
						HandleInput(func(ev ui.InputEvent) bool {
							if ev.Kind == ui.InputScroll {
								a.cardScrollUntil = ev.Time.Add(scrollIntentHold)
								return false
							}
							return false
						}).
						Transition(a.pageTransition(c, -16, -12, pageJustChanged && a.prevPage == settings))
					body.Children(func() {
						ui.Column(c).FillWidth().FillHeight().Padding(space4, pagePadding, pagePadding).Gap(space8).Children(func() {
							switchingGame := pageJustChanged && a.prevPage != settings
							switch a.page {
							case arknights:
								a.game(c, "明日方舟", arknightsIcon, switchingGame)
							case endfield:
								a.game(c, "明日方舟：终末地", endfieldIcon, switchingGame)
							}
						})
					})
				}
			})
		})
		a.sidebarToggle(c, compactWidth, toggleTop)
	})
	// Keep the overlay parent mounted while MyGo paints the panel's exit.
	ui.Overlay(c, func() {
		if a.page == endfield && a.endfieldGraphicsOpen {
			a.endfieldGraphicsPanel(c, a.launchCardHandle.Bounds(c))
		}
	})
}

func (a *App) pageTransition(c *ui.Context, enterY, exitY float32, entering bool) ui.ElementTransition {
	var anim ui.Animation
	switch {
	case c.Preferences().ReduceMotion:
		if entering {
			anim = ui.Animation{Delay: 70 * time.Millisecond, Duration: 80 * time.Millisecond, Ease: ui.EaseInOut}
		} else {
			anim = ui.Animation{Duration: 45 * time.Millisecond, Ease: ui.EaseInOut}
		}
	case a.pageKeyboard:
		if entering {
			anim = ui.Animation{Delay: 75 * time.Millisecond, Duration: 85 * time.Millisecond, Ease: drawerEase}
		} else {
			anim = ui.Animation{Duration: 45 * time.Millisecond, Ease: ui.EaseOut}
		}
	default:
		if entering {
			anim = ui.Animation{Delay: 120 * time.Millisecond, Duration: 140 * time.Millisecond, Ease: drawerEase}
		} else {
			anim = ui.Animation{Duration: 80 * time.Millisecond, Ease: ui.EaseOut}
		}
	}
	return ui.ElementTransition{
		Animation: &anim,
		Colors:    true,
		Enter:     &ui.Motion{Y: enterY, Opacity: 0},
		Exit:      &ui.Motion{Y: exitY, Opacity: 0},
	}
}

func navItemSpan(p page, topPad, sidebarH float32) (top, bot float32) {
	switch p {
	case arknights:
		return topPad, topPad + navButtonHeight
	case endfield:
		top = topPad + navButtonHeight + navButtonGap
		return top, top + navButtonHeight
	case settings:
		minBot := topPad + 3*navButtonHeight + 2*navButtonGap
		bot = max(minBot, sidebarH-sidebarBottomPadding)
		return bot - navButtonHeight, bot
	default:
		return topPad, topPad + navButtonHeight
	}
}

type sidebarIndicator struct {
	gameTop         float32
	gameOpacity     float32
	settingsOpacity float32
	reduceMotion    bool
	rmOpacity       [3]float32
	ready           bool
}

var navReduceMotionKeys = [3]string{"nav-rm-ark", "nav-rm-end", "nav-rm-set"}

// navCapsuleRect returns a fixed-height, full-width indicator pill at sidebar-local Y.
func navCapsuleRect(sidebarRect ui.Rect, top float32) ui.Rect {
	fullW := max(float32(0), sidebarRect.W-sidebarPadX*2)
	return ui.Rect{X: sidebarRect.X + sidebarPadX, Y: sidebarRect.Y + top, W: fullW, H: navButtonHeight}
}

// sidebarIndicatorState computes crisp, non-distorting indicator motion:
//   - Between adjacent game tabs (arknights <-> endfield): glides cleanly via a
//     critically damped spring (no vertical stretch or horizontal width pinch).
//   - Between the top game group and bottom settings tab: cross-fades calmly in
//     place instead of shooting a bar across the empty sidebar spacer.
//   - Under ReduceMotion: cross-fades every tab calmly in place with zero motion.
func (a *App) sidebarIndicatorState(c *ui.Context, sidebar ui.Element, sidebarTop float32) sidebarIndicator {
	isSettings := a.page == settings
	if !isSettings {
		a.navLastGame = a.page
	}

	reduceMotion := c.Preferences().ReduceMotion
	fadeDur := navCrossFadeDuration
	if reduceMotion {
		fadeDur = reduceMotionFadeDuration
	}

	gameTargetAlpha := float32(1)
	settingsTargetAlpha := float32(0)
	if isSettings {
		gameTargetAlpha = 0
		settingsTargetAlpha = 1
	}

	var rmTargets [3]float32
	if int(a.page) >= 0 && int(a.page) < len(rmTargets) {
		rmTargets[a.page] = 1
	}

	sidebarH := sidebar.LayoutBounds().H
	if sidebarH <= 0 {
		a.navGameAlpha = gameTargetAlpha
		return sidebarIndicator{
			gameOpacity:     gameTargetAlpha,
			settingsOpacity: settingsTargetAlpha,
			reduceMotion:    reduceMotion,
			rmOpacity:       rmTargets,
			ready:           false,
		}
	}

	gameTargetTop, _ := navItemSpan(a.navLastGame, sidebarTop, sidebarH)
	if !a.navInit {
		sidebar.Jump("nav-game-y", gameTargetTop)
		buttonStateFactor(sidebar, "nav-game-alpha", !isSettings, time.Nanosecond)
		buttonStateFactor(sidebar, "nav-settings-alpha", isSettings, time.Nanosecond)
		for i, k := range navReduceMotionKeys {
			buttonStateFactor(sidebar, k, rmTargets[i] > 0.5, time.Nanosecond)
		}
		a.navInit = true
		a.navLastPage = a.page
		a.navGameAlpha = gameTargetAlpha
		a.navLastSideH = sidebarH
		a.navLastTopPad = sidebarTop
		return sidebarIndicator{
			gameTop:         gameTargetTop,
			gameOpacity:     gameTargetAlpha,
			settingsOpacity: settingsTargetAlpha,
			reduceMotion:    reduceMotion,
			rmOpacity:       rmTargets,
			ready:           true,
		}
	}

	// Window resize or titlebar height change snaps without animating.
	if sidebarH != a.navLastSideH || sidebarTop != a.navLastTopPad {
		sidebar.Jump("nav-game-y", gameTargetTop)
		a.navLastSideH = sidebarH
		a.navLastTopPad = sidebarTop
	}

	// When returning from Settings to a different game after the game pill has
	// faded out, snap it invisibly onto the target before fading it in place.
	if a.page != a.navLastPage {
		if a.navLastPage == settings && !isSettings && a.navGameAlpha <= 0.05 {
			sidebar.Jump("nav-game-y", gameTargetTop)
		}
		a.navLastPage = a.page
	}

	if reduceMotion {
		gameTop := sidebar.Jump("nav-game-y", gameTargetTop)
		sidebar.AnimateColor("nav-game-alpha", ui.Color{R: 255, G: 255, B: 255, A: uint8(gameTargetAlpha * 255)}, ui.Animation{Duration: time.Nanosecond})
		sidebar.AnimateColor("nav-settings-alpha", ui.Color{R: 255, G: 255, B: 255, A: uint8(settingsTargetAlpha * 255)}, ui.Animation{Duration: time.Nanosecond})
		a.navGameAlpha = gameTargetAlpha
		var rmOpacity [3]float32
		for i, k := range navReduceMotionKeys {
			rmOpacity[i] = buttonStateFactor(sidebar, k, rmTargets[i] > 0.5, fadeDur)
		}
		return sidebarIndicator{
			gameTop:         gameTop,
			gameOpacity:     gameTargetAlpha,
			settingsOpacity: settingsTargetAlpha,
			reduceMotion:    true,
			rmOpacity:       rmOpacity,
			ready:           true,
		}
	}

	for i, k := range navReduceMotionKeys {
		buttonStateFactor(sidebar, k, rmTargets[i] > 0.5, time.Nanosecond)
	}
	springDur := navSlideSpringDuration
	if a.navKeyboard {
		springDur = navSlideKeyboardDuration
	}
	gameTop := sidebar.AnimateTo("nav-game-y", gameTargetTop, ui.Animation{
		Spring: ui.SpringOptions{Duration: springDur, Bounce: 0},
	})
	gameAlpha := buttonStateFactor(sidebar, "nav-game-alpha", !isSettings, fadeDur)
	settingsAlpha := buttonStateFactor(sidebar, "nav-settings-alpha", isSettings, fadeDur)
	a.navGameAlpha = gameAlpha
	return sidebarIndicator{
		gameTop:         gameTop,
		gameOpacity:     gameAlpha,
		settingsOpacity: settingsAlpha,
		reduceMotion:    false,
		rmOpacity:       rmTargets,
		ready:           true,
	}
}

// compactSidebarWidth rounds traffic-light clearance onto the 8px grid so
// collapsed width, toggle offset, and icon centering all land on exact 4px multiples.
func compactSidebarWidth(trafficLightsRight float32) float32 {
	if trafficLightsRight <= 0 {
		trafficLightsRight = 70
	}
	return max(float32(collapsedSidebarWidth), ceilTo8(trafficLightsRight+space3))
}

func (a *App) sidebarToggle(c *ui.Context, compactWidth, top float32) {
	t := c.Theme()
	label := "收起侧边栏"
	if a.collapsed {
		label = "展开侧边栏"
	}
	button := ui.ButtonBase(c.Key("toggle-sidebar")).Absolute().
		Left((compactWidth-sidebarToggleSize)/2).Top(top).
		Size(sidebarToggleSize, sidebarToggleSize).Label(label)
	keyboard := button.FocusVisible()
	button.OnClick(func() {
		if keyboard {
			c.DisableAnimations()
		}
		a.compactWidth = compactWidth
		a.collapsed = !a.collapsed
		a.present()
	})
	a.buttonFeedbackStyle(button, t, buttonStyle{
		transparent: true,
		radius:      radiusSmall,
	})
	tooltip(c, button, label)
	button.Children(func() {
		reiconColored(c, sidebarIcon, t.TextMuted)
	})
}

func (a *App) navigation(c *ui.Context, key, label string, destination page, icon *ui.SVG, width float32) {
	t := c.Theme()
	selected := a.page == destination
	iconPadding := max(float32(0), (compactSidebarWidth(c.TitleBar().Left)-iconFrameSize)/2-sidebarPadX)
	button := ui.ButtonBase(c.Key(key)).FillWidth().Height(navButtonHeight).Padding(0, iconPadding).
		Gap(space3).Justify(ui.Start).Clip().Label(label).Selected(selected).
		Radius(radiusMedium).Border(0, ui.Transparent).FocusRing(false).Cursor(ui.CursorPointer)
	keyboard := button.FocusVisible()
	button.OnClick(func() { a.navigateInput(destination, keyboard) })
	if a.collapsed {
		tooltip(c, button, label)
	}

	// Keep the selected tab's own background transparent so it never clashes with
	// the sliding/cross-fading sidebar indicator pill underneath.
	hoverAlpha := float32(0.045)
	pressAlpha := float32(0.085)
	if t.Dark {
		hoverAlpha = 0.065
		pressAlpha = 0.11
	}
	targetBg := ui.Transparent
	bgDur := buttonHoverDuration
	if selected {
		bgDur = time.Nanosecond
	} else if button.Pressed() {
		targetBg = t.Text.Alpha(pressAlpha)
	} else if button.Hovered() {
		targetBg = t.Text.Alpha(hoverAlpha)
	}
	bg := button.AnimateColor("nav-bg", targetBg, ui.Animation{Duration: bgDur, Ease: ui.EaseOut})
	button.Background(bg)

	targetText := t.TextMuted
	if selected || button.Hovered() || button.Pressed() {
		targetText = t.Text
	}
	textColor := button.AnimateColor("nav-fg", targetText, ui.Animation{Duration: navCrossFadeDuration, Ease: ui.EaseOut})
	button.TextColor(textColor)

	focused := button.FocusVisible()
	button.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if focused {
			p.Stroke(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, t.Focus, radiusMedium+2, 1.5)
		}
	})

	button.Children(func() {
		reiconColored(c, icon, textColor)
		ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).TextColor(textColor).
			SingleLine().Width(148).Shrink(0).
			Opacity(min(1, max(0, (width-104)/136)))
	})
}

func (a *App) intentOpacity(c *ui.Context, host ui.Element, key string, active bool) float32 {
	target := float32(0)
	if active {
		target = 1
	}
	dur := intentRevealDuration
	if c.Preferences().ReduceMotion {
		dur = reduceMotionFadeDuration
	}
	return host.AnimateTo(key, target, ui.Animation{Duration: dur, Ease: ui.EaseOut})
}

func (a *App) game(c *ui.Context, title string, icon *ui.SVG, switchingGame bool) {
	t := c.Theme()
	colors := applePalette(*t)
	cardAnimDur := cardResizeDuration
	if a.pageKeyboard {
		cardAnimDur = cardResizeKeyboardDuration
	}
	now := c.Now()
	scrollActive := a.cardScrollUntil.After(now)
	if scrollActive {
		c.After(a.cardScrollUntil.Sub(now))
	}

	ui.Column(c.Key("launch-card-anchor")).FillWidth().MaxWidth(launchCardMaxWidth).AlignSelf(ui.End).
		FillHeight().Justify(ui.End).Children(func() {
		card := ui.Column(c.Key("launch-card")).Bind(&a.launchCardHandle).Label("游戏启动卡片").FillWidth().
			Padding(panelInset).Radius(panelRadius).Background(a.materialTint(colors.cardPanel, .86)).
			Transition(ui.ElementTransition{
				Position: true,
				Size:     true,
				Duration: cardAnimDur,
				Ease:     drawerEase,
			}).
			Draw(func(_ *ui.Painter, r ui.Rect) {
				if a.page != settings {
					a.glass(GlassCard, r, panelRadius, t.Dark)
				}
			})

		cardIntent := card.Hovered() || card.FocusWithin() || a.launchMenu.open || a.endfieldGraphicsOpen || scrollActive
		secondaryOpacity := a.intentOpacity(c, card, "launch-secondary-opacity", cardIntent)

		card.Children(func() {
			enterY, exitY := float32(-8), float32(-8)
			if a.page == endfield {
				enterY, exitY = 8, 8
			}
			ui.Column(c.Key(gameContentKey(a.page))).FillWidth().Gap(space5).
				Transition(a.pageTransition(c, enterY, exitY, switchingGame)).
				Children(func() {
					game := a.selectedGame()
					panel := a.uninstalls[game]
					launchReady := a.downloads[game].Stage == "completed"
					ui.Row(c).FillWidth().Gap(space3).AlignItems(ui.Center).Children(func() {
						reiconColored(c, icon, t.Text)
						ui.Text(c, title).Label("当前游戏").FontSize(fontTitle).FontWeight(weightSemibold).TextColor(t.Text).SingleLine()
						if a.page == arknights {
							ui.Box(c).Width(space1).Shrink(0)
							a.channelPill(c)
						}
						ui.Spacer(c).PassThrough()
						if panel == nil {
							a.launchOptionsTrigger(c, secondaryOpacity)
						}
					})
					if panel != nil {
						a.uninstallDetails(c, game, panel)
						return
					}
					if a.downloads[game].Stage == uninstallPending {
						ui.Row(c.Key("uninstall-pending")).FillWidth().Gap(space3).AlignItems(ui.Center).Children(func() {
							ui.Text(c, partialUninstallMessage).FontSize(fontBody).TextColor(t.Danger)
							a.uninstallRetry(c, game)
						})
						return
					}
					if a.page == arknights && a.channelSaveError != "" {
						message := ui.Text(c, "渠道选择未保存，重启后可能恢复原选择").
							FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
						tooltip(c, message, a.channelSaveError)
					}
					a.runtimeDetails(c, false)
					if a.page == endfield {
						mounted := ui.Local(card, "graphics-errors-mounted", func() bool { return false })
						hasError := a.endfieldGraphicsLoadError != "" || a.endfieldGraphicsSaveError != ""
						cardRevealRow(c, card, *mounted, "graphics-error-endfield", hasError, 0, 0, false, func() {
							a.endfieldGraphicsErrors(c)
						})
						*mounted = true
					}
					if launchReady {
						a.launchDetails(c, secondaryOpacity)
					} else {
						a.downloadDetails(c)
					}
					ui.Row(c.Key("launch-actions")).FillWidth().Gap(space3).AlignItems(ui.Center).PassThrough().
						Transition(ui.ElementTransition{
							Position: true,
							Duration: cardAnimDur,
							Ease:     drawerEase,
						}).
						Children(func() {
							if launchReady {
								a.launchButtons(c, secondaryOpacity)
								return
							}
							a.downloadButton(c)
							a.launchPreviousVersion(c, secondaryOpacity)
							a.fullUpdateButton(c, secondaryOpacity)
							ui.Spacer(c).PassThrough()
							if a.page == endfield && a.videoAvailable {
								a.playback(c, secondaryOpacity)
							}
						})
				})
		})
	})

	a.renderDesktopMenu(c, "launch-options-menu", &a.launchMenu, a.launchCardHandle.Bounds(c), a.launchMenuItems())
}

func (a *App) launchOptionsTrigger(c *ui.Context, opacity float32) {
	t := c.Theme()
	btn := ui.ButtonBase(c.Key("launch-options")).Bind(&a.launchMenu.triggerHandle).
		Size(iconButtonSize, iconButtonSize).Label("更多选项").Opacity(opacity).
		OnClick(func() {
			a.endfieldGraphicsOpen = false
			a.launchMenu.toggle(c.Now())
		})
	a.buttonFeedbackStyle(btn, t, buttonStyle{
		selected:    a.launchMenu.open,
		transparent: true,
		radius:      radiusSmall,
	})
	tooltip(c, btn, "更多选项")
	btn.Children(func() {
		iconColor := t.TextMuted
		if a.launchMenu.open || btn.Hovered() || btn.Pressed() {
			iconColor = t.Text
		}
		reiconColored(c, moreIcon, iconColor)
	})
}

func (a *App) launchMenuItems() []desktopMenuItem {
	game := a.selectedGame()
	modeState := a.LaunchMode(game)
	busy := a.GameBusy(game)
	launchReady := a.downloads[game].Stage == "completed"
	isAutomation := modeState.Mode == "automation"

	items := []desktopMenuItem{
		{
			key:      "mode",
			label:    "启动模式",
			icon:     cpuIcon,
			disabled: busy,
			children: []desktopMenuItem{
				{
					key:      "mode-normal",
					label:    "正常游玩",
					checked:  !isAutomation,
					disabled: busy,
					onSelect: func() { a.selectLaunchMode(game, "normal", modeState.Resolution) },
				},
				{
					key:      "mode-automation",
					label:    "MAA",
					checked:  isAutomation,
					disabled: busy,
					onSelect: func() { a.selectLaunchMode(game, "automation", modeState.Resolution) },
				},
			},
		},
		{
			key:      "resolution",
			label:    "窗口分辨率",
			icon:     monitorIcon,
			disabled: busy,
			children: []desktopMenuItem{
				{
					key:      "res-720",
					label:    "1280×720",
					checked:  isAutomation && modeState.Resolution == "1280x720",
					disabled: busy,
					onSelect: func() { a.selectLaunchMode(game, "automation", "1280x720") },
				},
				{
					key:      "res-1080",
					label:    "1920×1080",
					checked:  isAutomation && modeState.Resolution == "1920x1080",
					disabled: busy,
					onSelect: func() { a.selectLaunchMode(game, "automation", "1920x1080") },
				},
				{
					key:      "res-1440",
					label:    "2560×1440",
					checked:  isAutomation && modeState.Resolution == "2560x1440",
					disabled: busy,
					onSelect: func() { a.selectLaunchMode(game, "automation", "2560x1440") },
				},
			},
		},
	}

	if a.page == endfield {
		items = append(items, desktopMenuItem{
			key:      "graphics",
			label:    "图形与性能",
			icon:     layerIcon,
			onSelect: func() { a.endfieldGraphicsOpen = true },
		})
	}

	if a.page == arknights {
		items = append(items, desktopMenuItem{
			key:   "channel",
			label: "游戏渠道",
			icon:  layerIcon,
			children: []desktopMenuItem{
				{
					key:     "channel-official",
					label:   "官服",
					checked: a.arknightsChannel == 0,
					onSelect: func() {
						a.SetArknightsChannel("arknights")
						if a.onSelectChannel != nil {
							a.onSelectChannel(a.selectedGame())
						}
					},
				},
				{
					key:     "channel-bilibili",
					label:   "B 服",
					checked: a.arknightsChannel == 1,
					onSelect: func() {
						a.SetArknightsChannel("arknights-bilibili")
						if a.onSelectChannel != nil {
							a.onSelectChannel(a.selectedGame())
						}
					},
				},
			},
		})
	}

	if a.page == endfield && a.videoAvailable {
		items = append(items, desktopMenuItem{
			key:   "video",
			label: "背景视频",
			icon:  playIcon,
			children: []desktopMenuItem{
				{
					key:     "video-play",
					label:   "播放背景",
					checked: !a.videoPaused,
					onSelect: func() {
						a.videoPaused = false
						a.present()
					},
				},
				{
					key:     "video-pause",
					label:   "暂停背景",
					checked: a.videoPaused,
					onSelect: func() {
						a.videoPaused = true
						a.present()
					},
				},
			},
		})
	}

	dirChildren := []desktopMenuItem{
		{
			key:      "dir-open",
			label:    "打开游戏目录",
			icon:     folderIcon,
			disabled: !launchReady || a.onOpenDownload == nil,
			onSelect: func() {
				if a.onOpenDownload != nil {
					a.onOpenDownload(game)
				}
			},
		},
	}
	if a.launches[game].LogPath != "" {
		dirChildren = append(dirChildren, desktopMenuItem{
			key:      "dir-log",
			label:    "查看启动日志",
			icon:     documentIcon,
			disabled: a.onOpenLaunchLog == nil,
			onSelect: func() {
				if a.onOpenLaunchLog != nil {
					a.onOpenLaunchLog(game)
				}
			},
		})
	}
	dirChildren = append(dirChildren, desktopMenuItem{
		key:   "dir-settings",
		label: "下载目录设置",
		icon:  settingsIcon,
		onSelect: func() {
			a.navigate(settings)
		},
	}, desktopMenuItem{
		key:         "dir-uninstall",
		label:       "卸载游戏",
		icon:        uninstallIcon,
		destructive: true,
		disabled:    !a.canUninstall(game),
		onSelect:    func() { a.beginUninstall(game) },
	})
	items = append(items, desktopMenuItem{
		key:      "files",
		label:    "目录与日志",
		icon:     folderIcon,
		children: dirChildren,
	})

	return items
}

func (a *App) glass(kind GlassKind, rect ui.Rect, radius float32, dark bool) {
	if a.glassPainter != nil {
		a.glassPainter(kind, rect, radius, dark)
	}
}

func (a *App) materialTint(color ui.Color, opacity float32) ui.Color {
	if a.nativeBackground && a.glassPainter != nil && !a.reduceTransparency {
		return color.Alpha(opacity)
	}
	return color
}

type buttonStyle struct {
	selected    bool
	primary     bool
	transparent bool
	radius      float32
}

func buttonStateFactor(button ui.Element, key string, active bool, dur time.Duration) float32 {
	target := ui.Color{R: 255, G: 255, B: 255, A: 0}
	if active {
		target.A = 255
	}
	return float32(button.AnimateColor(key, target, ui.Animation{Duration: dur, Ease: ui.EaseInOut}).A) / 255
}

// buttonFeedback keeps native accessibility and keyboard behavior with borderless Apple surfaces.
func (a *App) buttonFeedback(button ui.Element, t *ui.Theme, selected, primary bool) {
	a.buttonFeedbackStyle(button, t, buttonStyle{selected: selected, primary: primary})
}

func (a *App) buttonFeedbackStyle(button ui.Element, t *ui.Theme, style buttonStyle) {
	colors := applePalette(*t)
	restFill, selFill, hoverFill, pressFill := t.Surface, colors.itemActive, t.SurfaceHover, t.SurfacePressed
	text := t.Text
	if style.transparent {
		restFill = ui.Transparent
	}
	if style.primary {
		restFill, selFill, hoverFill, pressFill = t.Accent, t.Accent, t.AccentHover, t.AccentPressed
		text = t.AccentText
	}

	disabled := button.IsDisabled()
	selK := buttonStateFactor(button, "btn-sel", style.selected, reduceMotionFadeDuration)
	hoverK := buttonStateFactor(button, "btn-hover", button.Hovered() && !disabled, buttonHoverDuration)
	pressK := buttonStateFactor(button, "btn-press", button.Pressed() && !disabled, buttonPressDuration)

	fill := mixColorPremul(restFill, selFill, selK)
	fill = mixColorPremul(fill, hoverFill, hoverK)
	fill = mixColorPremul(fill, pressFill, pressK)

	radius := style.radius
	if radius <= 0 {
		radius = radiusMedium
	}
	if disabled {
		if style.primary {
			fill = t.Surface
			text = t.TextMuted
		} else {
			text = t.TextMuted
		}
	}

	button.Radius(radius).Background(fill).TextColor(text).Border(0, ui.Transparent).FocusRing(false)
	if !disabled {
		button.Cursor(ui.CursorPointer)
	}
	focused := button.FocusVisible()
	button.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if focused {
			p.Stroke(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, t.Focus, radius+2, 1.5)
		}
	})
}

func (a *App) playback(c *ui.Context, opacity float32) {
	t := c.Theme()
	label, icon := "暂停视频背景", pauseIcon
	if a.videoPaused {
		label, icon = "播放视频背景", playIcon
	}
	if c.Preferences().ReduceMotion {
		label = "已按系统设置暂停背景"
	}
	button := ui.ButtonBase(c.Key("toggle-video")).Size(actionButtonHeight, actionButtonHeight).Label(label).
		Opacity(opacity).
		Disabled(c.Preferences().ReduceMotion).
		OnClick(func() { a.videoPaused = !a.videoPaused; a.present() })
	a.buttonFeedbackStyle(button, t, buttonStyle{
		transparent: true,
		radius:      radiusMedium,
	})
	tooltip(c, button, label)
	iconAnim := ui.Animation{Duration: playbackIconDuration, Ease: drawerEase}
	if c.Preferences().ReduceMotion {
		iconAnim = ui.Animation{Duration: reduceMotionFadeDuration, Ease: ui.EaseInOut}
	}
	button.Children(func() {
		reiconTransition(c, "toggle-video-icon", icon, iconAnim)
	})
}

func statusDot(c *ui.Context, color ui.Color) {
	ui.Box(c).Size(space2, space2).Shrink(0).Radius(space1).Background(color)
}

func (a *App) settingsGroup(c *ui.Context, key, title string, build func()) {
	t := c.Theme()
	ui.Column(c.Key(key)).FillWidth().MaxWidth(settingsMaxWidth).Gap(space4).Children(func() {
		ui.Text(c, title).FontSize(fontTitle).FontWeight(weightBold).TextColor(t.Text)
		ui.Column(c).FillWidth().Gap(space4).Children(build)
	})
}

func (a *App) settingsModuleSeparator(c *ui.Context, key string) {
	t := c.Theme()
	lineColor := ui.Hex("#181818").Alpha(.08)
	if t.Dark {
		lineColor = ui.Hex("#ffffff").Alpha(.09)
	}
	ui.Box(c.Key(key)).FillWidth().MaxWidth(settingsMaxWidth).Padding(space8, 0).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(lineColor)
	})
}

func (a *App) settingsRow(
	c *ui.Context,
	key string,
	label string,
	value func(),
	action func(),
	extra func(),
) {
	t := c.Theme()
	ui.Column(c.Key(key)).FillWidth().MinHeight(settingsRowMinHeight).
		Justify(ui.Center).Gap(space2).Children(func() {
		ui.Row(c).FillWidth().Gap(space6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).Width(settingsLabelWidth).Shrink(0).
				FontSize(fontBodyLg).FontWeight(weightMedium).TextColor(t.Text).SingleLine()
			ui.Column(c).Grow(1).Gap(space1).Children(value)
			if action != nil {
				action()
			}
		})
		if extra != nil {
			ui.Column(c).FillWidth().Padding(0, 0, 0, settingsLabelWidth+space6).Gap(space2).Children(extra)
		}
	})
}

func (a *App) accentSettings(c *ui.Context) {
	t := c.Theme()
	activeHex := formatHexColor(a.accentColor)
	innerEdge := ui.Hex("#181818").Alpha(.10)
	if t.Dark {
		innerEdge = ui.Hex("#ffffff").Alpha(.14)
	}
	readout := accentPresetName(a.accentColor)
	if a.accentAuto {
		readout = "自动"
	}
	a.settingsRow(c, "accent-settings", "主题色", func() {
		ui.Row(c).FillWidth().Gap(space3).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(space1).AlignItems(ui.Center).Children(func() {
				// Auto per-game accent swatch: split Arknights Cyan / Endfield Yellow hemisphere circle.
				autoSelected := a.accentAuto
				autoBtn := ui.ButtonBase(c.Key("accent-auto")).Size(swatchSize, swatchSize).
					Radius(swatchSize/2).Background(ui.Transparent).Border(0, ui.Transparent).
					FocusRing(false).Cursor(ui.CursorPointer).
					Label("主题色：自动").Selected(autoSelected).
					OnClick(func() { a.applyAccentAuto() })
				tooltip(c, autoBtn, "自动（随游戏切换）")
				autoFocused := autoBtn.FocusVisible()
				autoHovered := autoBtn.Hovered()
				autoBtn.Draw(func(painter *ui.Painter, r ui.Rect) {
					dot := ui.Rect{X: r.X + space1, Y: r.Y + space1, W: r.W - space1*2, H: r.H - space1*2}
					painter.Clip(dot, dot.W/2, func() {
						half := dot.W / 2
						painter.Fill(ui.Rect{X: dot.X, Y: dot.Y, W: half, H: dot.H}, ui.Hex(arknightsAccentHex), 0)
						painter.Fill(ui.Rect{X: dot.X + half, Y: dot.Y, W: dot.W - half, H: dot.H}, ui.Hex(endfieldAccentHex), 0)
					})
					painter.Stroke(dot, innerEdge, dot.W/2, 1)
					ring := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
					if autoSelected {
						painter.Stroke(ring, t.Text, ring.W/2, 1.5)
					} else if autoHovered {
						painter.Stroke(ring, t.TextMuted.Alpha(.45), ring.W/2, 1.5)
					}
					if autoFocused {
						painter.Stroke(r, t.Focus, r.W/2, 1.5)
					}
				})

				matchedPreset := autoSelected
				for _, preset := range accentPresets {
					p := preset
					isSelected := !a.accentAuto && activeHex == p.hex
					if isSelected {
						matchedPreset = true
					}
					swatchColor := p.color
					if t.Dark && relativeLuminance(swatchColor) < 0.045 {
						swatchColor = ui.Hex("#e5e5ea")
					}
					btn := ui.ButtonBase(c.Key("accent-"+p.key)).Size(swatchSize, swatchSize).
						Radius(swatchSize/2).Background(ui.Transparent).Border(0, ui.Transparent).
						FocusRing(false).Cursor(ui.CursorPointer).
						Label("主题色：" + p.name).Selected(isSelected).
						OnClick(func() { a.applyAccentColor(p.color) })
					tooltip(c, btn, p.tooltip)
					focused := btn.FocusVisible()
					hovered := btn.Hovered()
					btn.Draw(func(painter *ui.Painter, r ui.Rect) {
						dot := ui.Rect{X: r.X + space1, Y: r.Y + space1, W: r.W - space1*2, H: r.H - space1*2}
						painter.Fill(dot, swatchColor, dot.W/2)
						painter.Stroke(dot, innerEdge, dot.W/2, 1)
						ring := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
						if isSelected {
							painter.Stroke(ring, t.Text, ring.W/2, 1.5)
						} else if hovered {
							painter.Stroke(ring, t.TextMuted.Alpha(.45), ring.W/2, 1.5)
						}
						if focused {
							painter.Stroke(r, t.Focus, r.W/2, 1.5)
						}
					})
				}

				ui.Box(c).Width(space1).Shrink(0)
				// Concentric capsule trigger (14px outer / 4px inset / 10px inner) paired directly
				// with MyGo's native PopoverBase and opaque accentColorPicker.
				isCustom := !matchedPreset
				previewColor := a.activeAccentColor()
				if t.Dark && relativeLuminance(previewColor) < 0.045 {
					previewColor = ui.Hex("#e5e5ea")
				}
				well := ui.ButtonBase(c.Key("accent-color-well")).Size(swatchWellWidth, swatchSize).
					Radius(swatchSize/2).Background(ui.Transparent).Border(0, ui.Transparent).
					FocusRing(false).Cursor(ui.CursorPointer).
					Role(ui.RoleColorWell).Label("自定义主题色").Expanded(a.accentPickerOpen).
					OnClick(func() { a.accentPickerOpen = !a.accentPickerOpen })
				wellFocused := well.FocusVisible()
				wellHovered := well.Hovered()
				wellOpen := a.accentPickerOpen
				well.Draw(func(painter *ui.Painter, r ui.Rect) {
					dot := ui.Rect{X: r.X + space1, Y: r.Y + space1, W: r.W - space1*2, H: r.H - space1*2}
					innerR := dot.H / 2
					painter.Fill(dot, previewColor, innerR)
					painter.Stroke(dot, innerEdge, innerR, 1)

					ring := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
					ringR := ring.H / 2
					switch {
					case isCustom || wellOpen:
						painter.Stroke(ring, t.Text, ringR, 1.5)
					case wellHovered:
						painter.Stroke(ring, t.TextMuted.Alpha(.65), ringR, 1.5)
					default:
						painter.Stroke(ring, t.Border, ringR, 1.5)
					}
					if wellFocused {
						painter.Stroke(r, t.Focus, r.H/2, 1.5)
					}
				})
				tooltip(c, well, "自定义主题色")

				colors := applePalette(*t)
				ui.PopoverBase(c.Key("accent-color-popover"), well, &a.accentPickerOpen, func(panel ui.Element) {
					panel.Margin(space2, 0, 0, 0).Padding(space4).Radius(radiusLarge).
						Background(colors.cardPanel).Border(1, t.Border).
						Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.14))
					a.accentColorPicker(c)
				})
			})
			ui.Text(c, readout).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted).SingleLine()
		})
	}, nil, nil)
}

func (a *App) directorySettings(c *ui.Context) {
	t := c.Theme()
	uninstalling := false
	for _, panel := range a.uninstalls {
		if panel.state == UninstallRunning {
			uninstalling = true
			break
		}
	}
	path := a.downloadDirectory
	if path == "" {
		path = "未选择目录"
	}
	label := "选择下载目录"
	if a.downloadDirectory != "" {
		label = "更改目录"
	}
	if a.directoryBusy {
		label = "正在检查目录"
	}
	var extra func()
	if a.directoryError != "" {
		extra = func() {
			message := ui.Text(c, "无法使用此目录").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
			tooltip(c, message, a.directoryError)
		}
	}
	a.settingsRow(c, "download-directory-settings", "游戏下载目录", func() {
		pathColor := t.Text
		if a.downloadDirectory == "" {
			pathColor = t.TextMuted
		}
		location := ui.Text(c, path).FillWidth().SingleLine().FontSize(fontBody).FontWeight(weightRegular).TextColor(pathColor)
		tooltip(c, location, path)
	}, func() {
		button := ui.ButtonBase(c.Key("choose-directory")).Height(settingsButtonHeight).Padding(0, space4).
			Gap(space2).Label(label).
			Disabled(a.directoryBusy || uninstalling || a.onChooseDirectory == nil).OnClick(func() { a.onChooseDirectory() })
		a.buttonFeedbackStyle(button, t, buttonStyle{
			primary: a.downloadDirectory == "",
			radius:  radiusSmall,
		})
		button.Children(func() {
			reicon(c, folderIcon)
			ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).SingleLine()
		})
	}, extra)
}

func (a *App) settings(c *ui.Context) {
	a.settingsGroup(c, "settings-group-general", "通用", func() {
		a.accentSettings(c)
		a.directorySettings(c)
		a.cacheCleanupSettings(c)
	})
	a.settingsModuleSeparator(c, "settings-sep-1")
	a.settingsGroup(c, "settings-group-runtime", "运行环境", func() {
		a.runtimeSettings(c)
		a.automationSettings(c)
	})
	a.settingsModuleSeparator(c, "settings-sep-2")
	a.settingsGroup(c, "settings-group-about", "关于", func() {
		a.updateSettings(c)
	})
}

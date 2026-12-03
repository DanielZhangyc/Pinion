// Package app contains the launcher's native interface and navigation state.
package app

import (
	"math"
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
	sidebarWidth          = 232
	collapsedSidebarWidth = 82
	navButtonHeight       = 44
	navButtonGap          = 6
	sidebarBottomPadding  = 16

	cardResizeDuration         = 240 * time.Millisecond
	cardResizeKeyboardDuration = 160 * time.Millisecond
	pageTransitionDuration     = 270 * time.Millisecond
	pageKeyboardDuration       = 170 * time.Millisecond
	reduceMotionFadeDuration   = 150 * time.Millisecond
	buttonHoverDuration        = 130 * time.Millisecond
	buttonPressDuration        = 120 * time.Millisecond
	playbackIconDuration       = 170 * time.Millisecond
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
	page               page
	arknightsChannel   int
	channelSaveError   string
	onSelectChannel    func(string)
	artwork            *Artwork
	collapsed          bool
	compactWidth       float32
	videoPaused        bool
	videoReady         bool
	videoAvailable     bool
	videoStatus        string
	mediaStatus        string
	mediaError         string
	playbackError      string
	gameError          string
	onPresentation     func(Presentation)
	glassPainter       GlassPainter
	nativeBackground   bool
	reduceTransparency bool
	downloadDirectory  string
	directoryBusy      bool
	directoryError     string
	downloads          map[string]DownloadState
	gameUpdates        map[string]GameUpdateState
	launches           map[string]LaunchState
	launchModes        map[string]LaunchModeState
	automationRuntime  AutomationRuntimeState
	onLaunch           func(string)
	onLaunchModeChange func(string, string, string)
	onOpenLaunchLog    func(string)
	onChooseDirectory  func()
	onDownload         func(string)
	onFullUpdate       func(string)
	onOpenDownload     func(string)
	runtime            RuntimeState
	onRuntimeAction    func()
	runtimeRepair      RuntimeRepairState
	onRuntimeRepair    func()
	onInstallRosetta   func()
	update             UpdateState
	dismissedUpdate    string
	onCheckUpdate      func()
	onOpenUpdate       func()

	// Navigation continuity animation metadata (never stores UI elements).
	navInit        bool
	navLastPage    page
	navLastSideH   float32
	navLastTopPad  float32
	navLeadIsBot   bool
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
		compactWidth: collapsedSidebarWidth,
		mediaStatus:  "正在检查官方素材…",
		downloads:    make(map[string]DownloadState),
		gameUpdates:  make(map[string]GameUpdateState),
		launches:     make(map[string]LaunchState),
		launchModes:  make(map[string]LaunchModeState),
		runtime:      RuntimeState{Stage: "checking"},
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

func (a *App) View(c *ui.Context) {
	// Copy the current system theme on each build so appearance changes keep
	// propagating after the application opens.
	colors := a.palette(*c.Theme())
	accentAnim := a.accentAnimation(c)
	colors.Accent = c.Root().AnimateColor("page-accent", colors.Accent, accentAnim)
	colors.AccentHover = c.Root().AnimateColor("page-accent-hover", colors.AccentHover, accentAnim)
	colors.AccentPressed = c.Root().AnimateColor("page-accent-pressed", colors.AccentPressed, accentAnim)
	theme := colors.Theme
	c.SetTheme(&theme)
	// Native imagery and blur sit below the UI's tinted palette surfaces.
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
		p.Fill(sidebar, a.materialTint(colors.panel, .4), 0)
		p.Fill(ui.Rect{X: r.X + width - hairline, Y: r.Y, W: hairline, H: r.H}, colors.divider, 0)
	})
	pageJustChanged := a.pageEnteredSeq != a.pageSeq
	a.pageEnteredSeq = a.pageSeq
	reduceMotion := c.Preferences().ReduceMotion
	sidebarTop := max(float32(16), max(bar.Height, 28)+40-52)
	root.Children(func() {
		// The header remains draggable; the compact toggle sits below the lights.
		ui.Row(c.Key("header")).FillWidth().Height(52).Gap(0).Children(func() {
			ui.Box(c).Fill().DragWindow()
		})
		ui.Row(c.Key("body")).FillWidth().Grow(1).AlignItems(ui.Stretch).Children(func() {
			sidebar := ui.Column(c.Key("sidebar")).Label("游戏导航").Width(width).Shrink(0).FillHeight().Clip().
				Padding(sidebarTop, 12, sidebarBottomPadding).Gap(navButtonGap)
			capTop, capBot, capsuleReady := a.sidebarCapsuleSpan(sidebar, sidebarTop)
			sidebar.Draw(func(p *ui.Painter, r ui.Rect) {
				if reduceMotion {
					return
				}
				top, bot := capTop, capBot
				if !capsuleReady {
					top, bot = navItemSpan(a.page, sidebarTop, r.H)
				}
				capRect := navCapsuleRect(r, top, bot)
				p.Fill(capRect, theme.SurfacePressed, controlRadius)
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
					// Settings stays opaque so underlying game text never bleeds through,
					// entering from the bottom (settings tab side) and reversing on exit.
					body := ui.Scroll(c.Key("page-settings")).FillWidth().Grow(1).
						Background(theme.Background).
						Transition(a.pageTransition(c, 18, 14, pageJustChanged))
					body.Children(func() {
						ui.Column(c).FillWidth().Padding(12, 36, 36).Gap(28).Children(func() {
							a.settings(c)
						})
					})
				} else {
					// Game container is shared between arknights and endfield; it enters from
					// the top when returning from settings and exits upward when opening settings.
					body := ui.Column(c.Key("page-game")).FillWidth().Grow(1).
						Transition(a.pageTransition(c, -18, -14, pageJustChanged && a.prevPage == settings))
					body.Children(func() {
						ui.Column(c).FillWidth().FillHeight().Padding(12, 36, 36).Gap(28).Children(func() {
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
		a.sidebarToggle(c, compactWidth, max(bar.Height, 28))
	})
}

func (a *App) accentAnimation(c *ui.Context) ui.Animation {
	if c.Preferences().ReduceMotion {
		return ui.Animation{Duration: reduceMotionFadeDuration, Ease: ui.EaseInOut}
	}
	dur := pageTransitionDuration
	if a.pageKeyboard {
		dur = pageKeyboardDuration
	}
	return ui.Animation{Duration: dur, Ease: drawerEase}
}

// pageTransition configures directional page/card content transitions:
// old content fades out in the first ~30%, new content enters after ~46%.
// Under ReduceMotion, MyGo strips Y displacement and performs a 150ms fade in place.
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
			anim = ui.Animation{Delay: 80 * time.Millisecond, Duration: 90 * time.Millisecond, Ease: drawerEase}
		} else {
			anim = ui.Animation{Duration: 50 * time.Millisecond, Ease: ui.EaseOut}
		}
	default:
		if entering {
			anim = ui.Animation{Delay: 125 * time.Millisecond, Duration: 145 * time.Millisecond, Ease: drawerEase}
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

func navCapsuleDurations(keyboard bool) (leadDur, trailDelay, trailDur time.Duration) {
	if keyboard {
		return 125 * time.Millisecond, 12 * time.Millisecond, 158 * time.Millisecond
	}
	return 210 * time.Millisecond, 20 * time.Millisecond, 265 * time.Millisecond
}

// navCapsuleRect computes the painted capsule box from animated top/bottom edges
// in sidebar-local Y, applying up to ~15% orthogonal width squeeze while stretched
// mid-travel and restoring full width as the capsule settles.
func navCapsuleRect(sidebarRect ui.Rect, top, bot float32) ui.Rect {
	if bot-top < navButtonHeight {
		mid := (top + bot) / 2
		top, bot = mid-navButtonHeight/2, mid+navButtonHeight/2
	}
	fullW := max(float32(0), sidebarRect.W-24)
	stretch := max(float32(0), (bot-top)-navButtonHeight)
	squeeze := float32(0.15) * float32(math.Tanh(float64(stretch/(navButtonHeight*0.28))))
	capW := fullW * (1 - squeeze)
	capX := sidebarRect.X + 12 + (fullW-capW)/2
	return ui.Rect{X: capX, Y: sidebarRect.Y + top, W: capW, H: bot - top}
}

func (a *App) sidebarCapsuleSpan(sidebar ui.Element, sidebarTop float32) (top, bot float32, ready bool) {
	sidebarH := sidebar.LayoutBounds().H
	if sidebarH <= 0 {
		return 0, 0, false
	}
	targetTop, targetBot := navItemSpan(a.page, sidebarTop, sidebarH)
	if !a.navInit {
		initTop, initBot := navItemSpan(a.navLastPage, sidebarTop, sidebarH)
		sidebar.Jump("nav-capsule-top", initTop)
		sidebar.Jump("nav-capsule-bot", initBot)
		a.navInit = true
		a.navLastSideH = sidebarH
		a.navLastTopPad = sidebarTop
	} else if sidebarH != a.navLastSideH || sidebarTop != a.navLastTopPad {
		// Window resize or titlebar height change is exempt from animation.
		oldTop, oldBot := navItemSpan(a.navLastPage, sidebarTop, sidebarH)
		sidebar.Jump("nav-capsule-top", oldTop)
		sidebar.Jump("nav-capsule-bot", oldBot)
		a.navLastSideH = sidebarH
		a.navLastTopPad = sidebarTop
	}
	if a.page != a.navLastPage {
		a.navLeadIsBot = a.page > a.navLastPage
		a.navLastPage = a.page
	}
	leadDur, trailDelay, trailDur := navCapsuleDurations(a.navKeyboard)
	leadAnim := ui.Animation{Duration: leadDur, Ease: drawerEase}
	trailAnim := ui.Animation{Duration: trailDur, Delay: trailDelay, Ease: drawerEase}
	topAnim, botAnim := leadAnim, trailAnim
	if a.navLeadIsBot {
		topAnim, botAnim = trailAnim, leadAnim
	}
	top = sidebar.AnimateTo("nav-capsule-top", targetTop, topAnim)
	bot = sidebar.AnimateTo("nav-capsule-bot", targetBot, botAnim)
	return top, bot, true
}

// TitleBar.Left ends at the zoom button's right edge, without trailing padding.
func compactSidebarWidth(trafficLightsRight float32) float32 {
	if trafficLightsRight <= 0 {
		trafficLightsRight = 70
	}
	return trafficLightsRight + 12
}

func (a *App) sidebarToggle(c *ui.Context, compactWidth, top float32) {
	t := c.Theme()
	label := "收起侧边栏"
	if a.collapsed {
		label = "展开侧边栏"
	}
	button := ui.ButtonBase(c.Key("toggle-sidebar")).Absolute().Left((compactWidth-32)/2).Top(top).
		Size(32, 32).Label(label)
	keyboard := button.FocusVisible()
	button.OnClick(func() {
		if keyboard {
			c.DisableAnimations()
		}
		a.compactWidth = compactWidth
		a.collapsed = !a.collapsed
		a.present()
	})
	a.buttonFeedbackStyle(button, t, buttonStyle{transparent: true})
	tooltip(c, button, label)
	button.Children(func() { ui.Icon(c, sidebarIcon).Size(16, 16) })
}

func (a *App) navigation(c *ui.Context, key, label string, destination page, icon *ui.SVG, width float32) {
	t := c.Theme()
	selected := a.page == destination
	iconPadding := max(0, (compactSidebarWidth(c.TitleBar().Left)-24)/2-12)
	button := ui.ButtonBase(c.Key(key)).FillWidth().Height(navButtonHeight).Padding(0, iconPadding).
		Gap(12).Clip().Label(label).Selected(selected)
	keyboard := button.FocusVisible()
	button.OnClick(func() { a.navigateInput(destination, keyboard) })
	if a.collapsed {
		tooltip(c, button, label)
	}
	// Under ReduceMotion, per-button fade/color switch replaces the sliding capsule.
	a.buttonFeedbackStyle(button, t, buttonStyle{
		selected:    selected && c.Preferences().ReduceMotion,
		transparent: true,
		noBorder:    true,
	})
	button.Children(func() {
		ui.Icon(c, icon).Size(24, 24).Shrink(0)
		// Fixed text geometry prevents squeezed glyphs while the sidebar clips.
		text := ui.Text(c, label).FontSize(fontBody).SingleLine().Width(144).Shrink(0).
			Opacity(min(1, max(0, (width-100)/132)))
		if selected {
			text.Bold()
		}
	})
}

func (a *App) game(c *ui.Context, title string, icon *ui.SVG, switchingGame bool) {
	t := c.Theme()
	colors := radixPalette(*t)
	cardAnimDur := cardResizeDuration
	if a.pageKeyboard {
		cardAnimDur = cardResizeKeyboardDuration
	}
	// Anchor launch-card inside a right-aligned wrapper so sidebar width changes
	// never cause parent-relative X lag on launch-card's position/size transition.
	ui.Column(c.Key("launch-card-anchor")).FillWidth().MaxWidth(460).AlignSelf(ui.End).
		FillHeight().Justify(ui.End).Children(func() {
		card := ui.Column(c.Key("launch-card")).Label("游戏启动卡片").FillWidth().
			Padding(panelInset).Radius(panelRadius).Background(a.materialTint(colors.panel, .4)).Border(hairline, colors.divider).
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
		card.Children(func() {
			enterY, exitY := float32(-10), float32(-8)
			if a.page == endfield {
				enterY, exitY = 10, 8
			}
			ui.Column(c.Key(gameContentKey(a.page))).FillWidth().Gap(12).
				Transition(a.pageTransition(c, enterY, exitY, switchingGame)).
				Children(func() {
					ui.Row(c).Gap(12).AlignItems(ui.Center).Padding(4).Children(func() {
						ui.Icon(c, icon).Size(24, 24).Shrink(0)
						ui.Text(c, title).Label("当前游戏").FontSize(fontTitle).Bold()
					})
					if a.page == arknights {
						a.channelSelector(c)
					}
					launchReady := a.downloads[a.selectedGame()].Stage == "completed"
					a.runtimeDetails(c, false)
					if launchReady {
						a.launchDetails(c)
					} else {
						a.downloadDetails(c)
					}
					ui.Row(c.Key("launch-actions")).FillWidth().Gap(8).PassThrough().
						Transition(ui.ElementTransition{
							Position: true,
							Duration: cardAnimDur,
							Ease:     drawerEase,
						}).
						Children(func() {
							if launchReady {
								a.launchButtons(c)
								return
							}
							a.downloadButton(c)
							a.launchPreviousVersion(c)
							a.fullUpdateButton(c)
							ui.Spacer(c).PassThrough()
							if a.page == endfield && a.videoAvailable {
								a.playback(c)
							}
						})
				})
		})
	})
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
	noBorder    bool
}

func buttonStateFactor(button ui.Element, key string, active bool, dur time.Duration) float32 {
	target := ui.Color{R: 255, G: 255, B: 255, A: 0}
	if active {
		target.A = 255
	}
	return float32(button.AnimateColor(key, target, ui.Animation{Duration: dur, Ease: ui.EaseInOut}).A) / 255
}

// buttonFeedback keeps the native accessibility and keyboard behavior of ButtonBase.
func (a *App) buttonFeedback(button ui.Element, t *ui.Theme, selected, primary bool) {
	a.buttonFeedbackStyle(button, t, buttonStyle{selected: selected, primary: primary})
}

func (a *App) buttonFeedbackStyle(button ui.Element, t *ui.Theme, style buttonStyle) {
	colors := radixPalette(*t)
	restFill, selFill, hoverFill, pressFill := t.Surface, t.SurfacePressed, t.SurfaceHover, t.SurfacePressed
	restBorder, hoverBorder, pressBorder := t.Border, colors.borderHover, colors.borderHover
	text := t.Text
	if style.transparent {
		restFill, restBorder = ui.Transparent, ui.Transparent
	}
	if style.primary {
		restFill, selFill, hoverFill, pressFill = t.Accent, t.Accent, t.AccentHover, t.AccentPressed
		restBorder, hoverBorder, pressBorder = t.Accent, t.AccentHover, t.AccentPressed
		text = t.AccentText
	}

	disabled := button.IsDisabled()
	selK := buttonStateFactor(button, "btn-sel", style.selected, reduceMotionFadeDuration)
	hoverK := buttonStateFactor(button, "btn-hover", button.Hovered() && !disabled, buttonHoverDuration)
	pressK := buttonStateFactor(button, "btn-press", button.Pressed() && !disabled, buttonPressDuration)

	fill := mixColorPremul(restFill, selFill, selK)
	fill = mixColorPremul(fill, hoverFill, hoverK)
	fill = mixColorPremul(fill, pressFill, pressK)

	borderW := float32(hairline)
	border := ui.Transparent
	if style.noBorder {
		borderW = 0
	} else {
		border = mixColorPremul(restBorder, hoverBorder, hoverK)
		border = mixColorPremul(border, pressBorder, pressK)
	}

	button.Radius(controlRadius).Background(fill).TextColor(text).Border(borderW, border).FocusRing(false)
	if !disabled {
		button.Cursor(ui.CursorPointer)
	}
	focused := button.FocusVisible()
	button.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if focused {
			p.Stroke(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, t.Focus, controlRadius+2, hairline)
		}
	})
}

func (a *App) playback(c *ui.Context) {
	t := c.Theme()
	label, icon := "暂停视频背景", pauseIcon
	if a.videoPaused {
		label, icon = "播放视频背景", playIcon
	}
	if c.Preferences().ReduceMotion {
		label = "已按系统设置暂停背景"
	}
	button := ui.ButtonBase(c.Key("toggle-video")).Size(40, 40).Label(label).
		Disabled(c.Preferences().ReduceMotion).
		OnClick(func() { a.videoPaused = !a.videoPaused; a.present() })
	a.buttonFeedback(button, t, false, false)
	tooltip(c, button, label)
	iconAnim := ui.Animation{Duration: playbackIconDuration, Ease: drawerEase}
	if c.Preferences().ReduceMotion {
		iconAnim = ui.Animation{Duration: reduceMotionFadeDuration, Ease: ui.EaseInOut}
	}
	button.Children(func() {
		ui.Icon(c.Key("toggle-video-icon"), icon).Size(18, 18).
			ContentTransition(ui.ContentTransition{Animation: &iconAnim})
	})
}

func (a *App) settings(c *ui.Context) {
	t := c.Theme()
	ui.Text(c, "设置").FontSize(fontTitle).Bold()
	a.updateSettings(c)
	ui.Column(c.Key("runtime-settings")).FillWidth().MaxWidth(640).Gap(12).Children(func() {
		ui.Text(c, "游戏运行环境").FontSize(fontBody).Bold()
		a.runtimeDetails(c, true)
		a.runtimeActions(c)
		a.runtimeRepairAction(c)
	})
	a.automationSettings(c)
	ui.Column(c).FillWidth().MaxWidth(640).Gap(16).Children(func() {
		ui.Text(c, "游戏下载目录").FontSize(fontBody).Bold()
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
		ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
			location := ui.Text(c, path).FillWidth().SingleLine().FontSize(fontBody).TextColor(t.TextMuted)
			tooltip(c, location, path)
			button := ui.ButtonBase(c.Key("choose-directory")).Height(40).Padding(0, 16).Label(label).
				Disabled(a.directoryBusy || a.onChooseDirectory == nil).OnClick(func() { a.onChooseDirectory() })
			a.buttonFeedback(button, t, false, true)
			tooltip(c, button, "选择原目录可继续下载；更改目录不会移动文件")
			button.Children(func() { ui.Text(c, label).FontSize(fontBody) })
		})
		if a.directoryError != "" {
			message := ui.Text(c, "无法使用此目录").FontSize(fontSmall).TextColor(t.Danger)
			tooltip(c, message, a.directoryError)
		}
	})
}

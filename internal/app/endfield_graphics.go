package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

type EndfieldGraphicsState struct {
	Backend    string
	FrameCap   int
	MetalFX    string
	RetinaMode bool
	MetalHUD   bool
	WineDebug  bool
}

var (
	endfieldBackends  = []string{"vulkan", "dxmt"}
	endfieldFrameCaps = []int{0, 120, 60}
	endfieldMetalFX   = []string{"off", "spatial", "nvext"}
)

func DefaultEndfieldGraphicsState() EndfieldGraphicsState {
	return EndfieldGraphicsState{Backend: "vulkan", FrameCap: 0, MetalFX: "off", RetinaMode: true}
}

func (a *App) SetEndfieldGraphics(state EndfieldGraphicsState, busy bool, loadErr error) {
	defaults := DefaultEndfieldGraphicsState()
	if !slices.Contains(endfieldBackends, state.Backend) {
		state.Backend = defaults.Backend
	}
	if !slices.Contains(endfieldFrameCaps, state.FrameCap) {
		state.FrameCap = defaults.FrameCap
	}
	if !slices.Contains(endfieldMetalFX, state.MetalFX) {
		state.MetalFX = defaults.MetalFX
	}
	a.endfieldGraphics, a.endfieldGraphicsBusy, a.endfieldGraphicsLoadError = state, busy, ""
	if loadErr != nil {
		a.endfieldGraphicsLoadError = loadErr.Error()
	}
}

func (a *App) SetEndfieldGraphicsSaveError(err error) {
	a.endfieldGraphicsSaveError = ""
	if err != nil {
		a.endfieldGraphicsSaveError = err.Error()
	}
}

func (a *App) OnChangeEndfieldGraphics(fn func(EndfieldGraphicsState)) {
	a.onChangeEndfieldGraphics = fn
}

func (a *App) EndfieldGraphics() EndfieldGraphicsState { return a.endfieldGraphics }

func (a *App) changeEndfieldGraphics(next EndfieldGraphicsState) {
	if next == a.endfieldGraphics && a.endfieldGraphicsLoadError == "" {
		return
	}
	a.endfieldGraphics = next
	a.endfieldGraphicsLoadError = ""
	if a.onChangeEndfieldGraphics != nil {
		a.onChangeEndfieldGraphics(next)
	}
}

func (a *App) endfieldGraphicsErrors(c *ui.Context) {
	t := c.Theme()
	if a.endfieldGraphicsLoadError != "" {
		message := ui.Text(c, "图形设置无效，请重新选择或点击“恢复推荐默认”").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
		tooltip(c, message, a.endfieldGraphicsLoadError)
	}
	if a.endfieldGraphicsSaveError != "" {
		message := ui.Text(c, "图形设置未保存，重启后可能恢复原设置").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
		tooltip(c, message, a.endfieldGraphicsSaveError)
	}
}

func (a *App) endfieldGraphicsPanel(c *ui.Context, card ui.Rect) {
	t := c.Theme()
	colors := applePalette(*t)
	winW, winH := c.Size()
	width := min(float32(launchCardMaxWidth), winW-2*space4)
	x := clampCoord(card.X+card.W-width, space4, winW-width-space4)
	bottom := clampCoord(card.Y-space3, space4, winH-space4)
	maxH := bottom - space4
	sidebar := float32(a.Presentation().SidebarWidth)

	ui.Box(c.Key("graphics-backdrop")).Absolute().Left(sidebar).Top(0).Size(winW-sidebar, winH).
		OnClick(func() { a.endfieldGraphicsOpen = false })
	panel := ui.Column(c.Key("graphics-panel")).Absolute().Left(x).Bottom(winH-bottom).Width(width).MaxHeight(maxH).Padding(space2, 0).
		Background(colors.cardPanel.Mix(colors.menuSurface, .25)).TextColor(t.Text).Border(1, colors.segThumbBorder).Radius(radiusLarge).
		Shadow(0, space1, space4, 0, ui.RGBA(0, 0, 0, .09)).
		Role(ui.RolePopup).Label("终末地图形与性能")
	// MyGo repositions absolute overlays after layout transitions, so use a
	// transform for the lift. The non-interactive exit copy keeps that offset.
	const enterDuration = 200 * time.Millisecond
	entered := ui.Local(panel, "entered", func() bool { return false })
	transition := ui.ElementTransition{Duration: reduceMotionFadeDuration, Ease: ui.EaseInOut, Colors: true, Enter: &ui.Motion{}}
	reduced := c.Preferences().ReduceMotion
	if !*entered && !reduced {
		panel.Jump("lift", space1)
		transition.Duration = enterDuration
		transition.Ease = drawerEase
	}
	*entered = true
	offset := panel.AnimateWith("lift", 0, enterDuration, drawerEase)
	transition.Exit = &ui.Motion{}
	if !reduced {
		transition.Exit.Y = space1 - offset
	}
	panel.Translate(0, offset).Transition(transition)
	if panel.OverlayShortcut(0, ui.KeyEscape) || panel.PressedOutside() {
		a.endfieldGraphicsOpen = false
	}
	panel.Children(func() {
		ui.Scroll(c.Key("graphics-scroll")).FillWidth().Padding(space1, space5, space2).Gap(space2).
			Children(func() { a.endfieldGraphicsControls(c) })
	})
}

func (a *App) endfieldGraphicsControls(c *ui.Context) {
	t := c.Theme()
	next, busy := a.endfieldGraphics, a.endfieldGraphicsBusy
	vulkan := next.Backend == "vulkan"
	ui.Row(c).FillWidth().Margin(0, 0, space1, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "终末地图形与性能").FontSize(fontTitle).FontWeight(weightSemibold).TextColor(t.Text).Focusable().AutoFocus().FocusRing(false)
		ui.Spacer(c)
		defaults := DefaultEndfieldGraphicsState()
		defaults.WineDebug = a.endfieldGraphics.WineDebug
		reset := ui.ButtonBase(c.Key("endfield-reset")).Height(space8).Padding(0, space2).Label("恢复推荐默认").
			Disabled(busy || a.onChangeEndfieldGraphics == nil || (next == defaults && a.endfieldGraphicsLoadError == "")).
			OnClick(func() { a.changeEndfieldGraphics(defaults) })
		a.buttonFeedbackStyle(reset, t, buttonStyle{transparent: true, radius: radiusSmall})
		reset.Children(func() { ui.Text(c, "恢复推荐默认").FontSize(fontBody).TextColor(t.TextMuted).SingleLine() })
	})
	if a.GameBusy("endfield") {
		ui.Text(c, "终末地运行中，更改将在下次启动时生效").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
	}
	a.endfieldGraphicsErrors(c)
	const labelWidth, segmentHeight = 92, 28
	segment := func(key, label string, selected int, disabled bool, options []segmentedOption, selectOption func(int)) {
		ui.Row(c.Key(key)).FillWidth().Gap(space3).AlignItems(ui.Center).Children(func() {
			title := ui.Text(c, label).Width(labelWidth).FontSize(fontBody).FontWeight(weightMedium)
			if disabled {
				title.TextColor(t.TextMuted)
			}
			segmentedControl(c, key, selected, segmentHeight, space2, disabled, options, func(i int, _ bool) {
				selectOption(i)
				a.changeEndfieldGraphics(next)
			})
		})
	}
	segment("backend", "图形后端", slices.Index(endfieldBackends, next.Backend), busy, []segmentedOption{
		{key: "vulkan", label: "Vulkan（推荐）"},
		{key: "dxmt", label: "DX11 (DXMT)"},
	}, func(i int) { next.Backend = endfieldBackends[i] })
	fade := ui.ElementTransition{Duration: segmentColorDuration, Ease: ui.EaseInOut, Colors: true,
		Enter: &ui.Motion{Opacity: 0}, Exit: &ui.Motion{Opacity: 0}}
	// Cross-fade the disabled controls without delaying their input guard.
	ui.Column(c.Key("dxmt-options")).FillWidth().Gap(space1).Children(func() {
		ui.Column(c.Key(vulkan)).FillWidth().Gap(space2).Transition(fade).Children(func() {
			segment("frame-cap", "帧率上限", slices.Index(endfieldFrameCaps, next.FrameCap), busy || vulkan, []segmentedOption{
				{key: "unlimited", label: "不限"},
				{key: "120", label: "120 FPS"},
				{key: "60", label: "60 FPS"},
			}, func(i int) { next.FrameCap = endfieldFrameCaps[i] })
			segment("metalfx", "MetalFX 超分", slices.Index(endfieldMetalFX, next.MetalFX), busy || vulkan, []segmentedOption{
				{key: "off", label: "关闭"},
				{key: "spatial", label: "空间超分"},
				{key: "nvext", label: "DLSS → MetalFX（实验）"},
			}, func(i int) { next.MetalFX = endfieldMetalFX[i] })
		})
		ui.Box(c.Key("hint")).FillWidth().Height(space5).Padding(0, 0, 0, labelWidth+space3).Children(func() {
			if vulkan {
				ui.Text(c.Key("dxmt-only"), "仅在使用 DX11 (DXMT) 时生效").FontSize(fontBody).TextColor(t.TextMuted).Transition(fade)
			} else if next.MetalFX == "nvext" {
				ui.Text(c.Key("nvext"), "依赖运行库 DXMT 修复，若黑屏请切回关闭").FontSize(fontBody).TextColor(t.Warning).Transition(fade)
			}
		})
	})
	check := func(key, label, description string, value *bool) {
		ui.Column(c.Key(key)).Gap(space1).Children(func() {
			ui.Checkbox(c.Key(key), value, label).Label(label).FontWeight(weightMedium).Description(description).Disabled(busy).
				OnChange(func() { a.changeEndfieldGraphics(next) })
			ui.Text(c, description).Margin(0, 0, 0, space6).FontSize(fontBody).TextColor(t.TextMuted)
		})
	}
	ui.Row(c.Key("display-options")).FillWidth().Justify(ui.SpaceBetween).Children(func() {
		check("endfield-retina", "Retina 高分屏模式", "关闭可降低显存占用", &next.RetinaMode)
		check("endfield-metal-hud", "Metal 性能浮层（HUD）", "启动游戏后显示实时 FPS 与帧时间", &next.MetalHUD)
	})
}

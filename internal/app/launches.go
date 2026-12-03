package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	segmentSlideDuration      = 270 * time.Millisecond
	segmentSlideKeyDuration   = 170 * time.Millisecond
	segmentColorDuration      = 150 * time.Millisecond
	segmentHoverDuration      = 130 * time.Millisecond
	cardSectionDuration       = 240 * time.Millisecond
	cardSectionKeyDuration    = 160 * time.Millisecond
	cardSectionExitDuration   = 85 * time.Millisecond
	cardSectionExitKeyDur     = 55 * time.Millisecond
	cardReflowDuration        = 190 * time.Millisecond
	cardReducedMotionDuration = 150 * time.Millisecond
)

type segmentedOption struct {
	key     string
	label   string
	tooltip string
}

type segmentedCapsuleState struct {
	handles     []ui.Handle
	selected    int
	initialized bool
	keyboard    bool
	moving      bool
	startTime   time.Time
	duration    time.Duration
	fromLeft    float32
	fromRight   float32
	fromScaleY  float32
	toLeft      float32
	toRight     float32
	curLeft     float32
	curRight    float32
	curTop      float32
	curH        float32
	curScaleY   float32
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerp32(a, b, t float32) float32 {
	return a + (b-a)*t
}

func actionButtonReflowTransition(c *ui.Context) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{}
	}
	return ui.ElementTransition{
		Duration: cardReflowDuration,
		Ease:     ui.EaseInOut,
		Position: true,
		Size:     true,
	}
}

func actionButtonEnterExitTransition(c *ui.Context) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{
			Duration: cardReducedMotionDuration,
			Ease:     ui.EaseInOut,
			Enter:    &ui.Motion{Opacity: 0},
			Exit:     &ui.Motion{Opacity: 0},
		}
	}
	return ui.ElementTransition{
		Duration: cardReflowDuration,
		Ease:     ui.EaseInOut,
		Position: true,
		Size:     true,
		Enter:    &ui.Motion{X: -6, Opacity: 0},
		Exit:     &ui.Motion{Collapse: true, Opacity: 0},
	}
}

func cardSiblingTransition(c *ui.Context) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{}
	}
	return ui.ElementTransition{
		Duration: cardReflowDuration,
		Ease:     ui.EaseInOut,
		Position: true,
	}
}

func cardSectionExitTransition(c *ui.Context, keyboard bool) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{
			Duration: cardReducedMotionDuration,
			Ease:     ui.EaseInOut,
			Enter:    &ui.Motion{Opacity: 0},
			Exit:     &ui.Motion{Opacity: 0},
		}
	}
	exitDur := cardSectionExitDuration
	if keyboard {
		exitDur = cardSectionExitKeyDur
	}
	return ui.ElementTransition{
		Duration: exitDur,
		Ease:     ui.EaseOut,
		Position: true,
		Exit:     &ui.Motion{Collapse: true, Opacity: 0},
	}
}

func cardBlockTransition(c *ui.Context) ui.ElementTransition {
	if c.Preferences().ReduceMotion {
		return ui.ElementTransition{
			Duration: cardReducedMotionDuration,
			Ease:     ui.EaseInOut,
			Enter:    &ui.Motion{Opacity: 0},
			Exit:     &ui.Motion{Opacity: 0},
		}
	}
	return ui.ElementTransition{
		Duration: cardReflowDuration,
		Ease:     drawerEase,
		Position: true,
		Enter:    &ui.Motion{Y: -4, Opacity: 0},
		Exit:     &ui.Motion{Collapse: true, Opacity: 0},
	}
}

// segmentedCapsuleStep computes the horizontal span and vertical squeeze scale
// for a shared sliding segmented capsule at normalized progress u in [0, 1].
// The leading edge moves first while the trailing edge follows, stretching
// horizontally and squeezing height by ~15% at mid-travel, restoring on settle.
func segmentedCapsuleStep(fromLeft, fromRight, fromScaleY, toLeft, toRight, u float32) (left, right, scaleY float32) {
	u = clamp01(u)
	if u >= 1 {
		return toLeft, toRight, 1
	}
	if fromScaleY <= 0 {
		fromScaleY = 1
	}
	const leadEnd = float32(0.78)
	const trailStart = float32(0.14)
	leadT := drawerEase(clamp01(u / leadEnd))
	trailT := drawerEase(clamp01((u - trailStart) / (1 - trailStart)))
	fromCenter := (fromLeft + fromRight) / 2
	toCenter := (toLeft + toRight) / 2
	if toCenter >= fromCenter {
		left = lerp32(fromLeft, toLeft, trailT)
		right = lerp32(fromRight, toRight, leadT)
	} else {
		left = lerp32(fromLeft, toLeft, leadT)
		right = lerp32(fromRight, toRight, trailT)
	}
	minW := min(fromRight-fromLeft, toRight-toLeft) * 0.5
	if right-left < minW {
		mid := (left + right) / 2
		left, right = mid-minW/2, mid+minW/2
	}
	oneMinusU := 1 - u
	scaleY = oneMinusU*oneMinusU*fromScaleY + 2*oneMinusU*u*0.70 + u*u*1.0
	return left, right, scaleY
}

// cardRevealRow builds a collapsible row inside a Gap(0) container:
//   - When expanding, content stays hidden until ~48% progress, then fades cleanly
//     into place while the card opens without blocking immediate test clicks.
//   - When collapsing, the row unmounts immediately so exiting ghosts are inert
//     and fade/collapse out during the first ~35% of the card collapse.
//   - Under ReduceMotion, collapse and displacement are removed in favor of a 150ms fade.
func cardRevealRow(c *ui.Context, parent ui.Element, parentMounted bool, key string, visible bool, topGap, bottomGap float32, keyboard bool, build func()) {
	chKey := "reveal-" + key
	target := float32(0)
	if visible {
		target = 1
	}
	dur := cardSectionDuration
	if keyboard {
		dur = cardSectionKeyDuration
	}
	var progress float32
	if !parentMounted {
		progress = parent.Jump(chKey, target)
	} else {
		progress = parent.AnimateTo(chKey, target, ui.Animation{Duration: dur, Ease: ui.Linear})
	}
	if !visible {
		return
	}
	row := ui.Column(c.Key(key)).FillWidth().Transition(cardSectionExitTransition(c, keyboard))
	if topGap > 0 || bottomGap > 0 {
		row.Padding(topGap, 0, bottomGap, 0)
	}
	if !c.Preferences().ReduceMotion && progress < 1 {
		fade := ui.EaseOut(clamp01((progress - 0.48) / 0.52))
		row.Opacity(fade)
		eased := drawerEase(clamp01(progress))
		if dy := -6 * (1 - eased); math.Abs(float64(dy)) > 0.01 {
			row.Translate(0, dy)
		}
	}
	row.Children(build)
}

func segmentedControl(
	c *ui.Context,
	key string,
	selected int,
	height, padX float32,
	disabled bool,
	options []segmentedOption,
	onSelect func(index int, keyboard bool),
) {
	if len(options) == 0 {
		return
	}
	if selected < 0 || selected >= len(options) {
		selected = 0
	}
	t := c.Theme()
	colors := radixPalette(*t)
	reduceMotion := c.Preferences().ReduceMotion

	track := ui.Row(c.Key(key)).Shrink(0).AlignItems(ui.Center).
		Padding(2).Gap(2).Radius(controlRadius+2).
		Background(t.Surface).Border(hairline, colors.divider)

	st := ui.Local(track, "capsule", func() segmentedCapsuleState {
		return segmentedCapsuleState{
			handles:   make([]ui.Handle, len(options)),
			selected:  selected,
			curScaleY: 1,
		}
	})
	if len(st.handles) < len(options) {
		grown := make([]ui.Handle, len(options))
		copy(grown, st.handles)
		st.handles = grown
	}

	capsuleFill := t.SurfacePressed
	capsuleBorder := colors.borderHover
	track.Draw(func(p *ui.Painter, r ui.Rect) {
		if selected < 0 || selected >= len(st.handles) {
			return
		}
		segRect := st.handles[selected].Bounds(c)
		if segRect.W <= 0 || segRect.H <= 0 {
			// Exiting ghost: segment handle state was swept, so keep painting the last cached capsule
			// as the track fades/collapses out instead of dropping the capsule on frame 1.
			if !reduceMotion && st.initialized && st.curH > 0 && st.curRight > st.curLeft {
				scaleY := st.curScaleY
				if scaleY <= 0 {
					scaleY = 1
				}
				capsuleH := st.curH * scaleY
				capsuleY := r.Y + st.curTop + (st.curH-capsuleH)/2
				capsuleRect := ui.Rect{X: r.X + st.curLeft, Y: capsuleY, W: st.curRight - st.curLeft, H: capsuleH}
				p.Fill(capsuleRect, capsuleFill, controlRadius)
				p.Stroke(capsuleRect, capsuleBorder, controlRadius, hairline)
			}
			return
		}
		targetLeft := segRect.X - r.X
		targetRight := segRect.X + segRect.W - r.X
		targetTop := segRect.Y - r.Y
		targetH := segRect.H
		st.curTop, st.curH = targetTop, targetH

		if reduceMotion {
			st.initialized = true
			st.selected = selected
			st.moving = false
			st.keyboard = false
			st.fromLeft, st.fromRight, st.fromScaleY = targetLeft, targetRight, 1
			st.toLeft, st.toRight = targetLeft, targetRight
			st.curLeft, st.curRight, st.curScaleY = targetLeft, targetRight, 1
			return
		}

		now := p.Now()
		if !st.initialized {
			st.initialized = true
			st.selected = selected
			st.moving = false
			st.keyboard = false
			st.fromLeft, st.fromRight, st.fromScaleY = targetLeft, targetRight, 1
			st.toLeft, st.toRight = targetLeft, targetRight
			st.curLeft, st.curRight, st.curScaleY = targetLeft, targetRight, 1
		} else if selected != st.selected {
			st.fromLeft = st.curLeft
			st.fromRight = st.curRight
			st.fromScaleY = st.curScaleY
			if st.fromScaleY <= 0 {
				st.fromScaleY = 1
			}
			st.toLeft = targetLeft
			st.toRight = targetRight
			st.startTime = now
			st.duration = segmentSlideDuration
			if st.keyboard {
				st.duration = segmentSlideKeyDuration
			}
			st.moving = true
			st.selected = selected
			st.keyboard = false
		} else {
			// Window resize or layout reflow without selection change: keep capsule aligned without animating.
			st.toLeft = targetLeft
			st.toRight = targetRight
			if !st.moving {
				st.fromLeft, st.fromRight, st.fromScaleY = targetLeft, targetRight, 1
				st.curLeft, st.curRight, st.curScaleY = targetLeft, targetRight, 1
			}
		}

		left, right, scaleY := st.toLeft, st.toRight, float32(1)
		if st.moving && st.duration > 0 {
			u := clamp01(float32(now.Sub(st.startTime)) / float32(st.duration))
			if u >= 1 {
				st.moving = false
				st.curLeft, st.curRight, st.curScaleY = st.toLeft, st.toRight, 1
			} else {
				left, right, scaleY = segmentedCapsuleStep(st.fromLeft, st.fromRight, st.fromScaleY, st.toLeft, st.toRight, u)
				st.curLeft, st.curRight, st.curScaleY = left, right, scaleY
				p.AnimationFrame()
			}
		}

		capsuleH := targetH * scaleY
		capsuleY := r.Y + targetTop + (targetH-capsuleH)/2
		capsuleRect := ui.Rect{X: r.X + left, Y: capsuleY, W: max(right-left, 0), H: capsuleH}
		p.Fill(capsuleRect, capsuleFill, controlRadius)
		p.Stroke(capsuleRect, capsuleBorder, controlRadius, hairline)
	})

	track.Children(func() {
		for i, opt := range options {
			idx := i
			isSelected := idx == selected
			btn := ui.ButtonBase(c.Key(opt.key)).Bind(&st.handles[idx]).
				Height(height).Padding(0, padX).Radius(controlRadius).
				Label(opt.label).Selected(isSelected).Disabled(disabled).FocusRing(false)
			keyboard := btn.FocusVisible()
			btn.OnClick(func() {
				if idx != selected {
					st.keyboard = keyboard
				}
				onSelect(idx, keyboard)
			})
			if !disabled {
				btn.Cursor(ui.CursorPointer)
			}

			var targetBg, targetBorder ui.Color
			if reduceMotion {
				if isSelected {
					targetBg, targetBorder = t.SurfacePressed, colors.borderHover
				} else if btn.Pressed() {
					targetBg, targetBorder = t.SurfacePressed, ui.Transparent
				} else if btn.Hovered() {
					targetBg, targetBorder = t.SurfaceHover, ui.Transparent
				} else {
					targetBg, targetBorder = ui.Transparent, ui.Transparent
				}
				colorAnim := ui.Animation{Duration: cardReducedMotionDuration, Ease: ui.EaseInOut}
				bg := btn.AnimateColor("seg-bg", targetBg, colorAnim)
				border := btn.AnimateColor("seg-border", targetBorder, colorAnim)
				btn.Background(bg).Border(hairline, border)
			} else {
				if isSelected {
					targetBg = ui.Transparent
				} else if btn.Pressed() {
					targetBg = t.SurfacePressed.Alpha(0.6)
				} else if btn.Hovered() {
					targetBg = t.SurfaceHover
				} else {
					targetBg = ui.Transparent
				}
				bg := btn.AnimateColor("seg-bg", targetBg, ui.Animation{Duration: segmentHoverDuration, Ease: ui.EaseInOut})
				btn.Background(bg).Border(0, ui.Transparent)
			}

			targetText := t.TextMuted
			if isSelected || btn.Hovered() || btn.Pressed() {
				targetText = t.Text
			}
			textColor := btn.AnimateColor("seg-text", targetText, ui.Animation{Duration: segmentColorDuration, Ease: ui.EaseInOut})
			btn.TextColor(textColor)

			focused := btn.FocusVisible()
			btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
				if focused {
					p.Stroke(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, t.Focus, controlRadius+2, hairline)
				}
			})
			tooltip(c, btn, opt.tooltip)
			btn.Children(func() {
				ui.Text(c, opt.label).FontSize(fontSmall).FontWeight(500).SingleLine()
			})
		}
	})
}

// LaunchState is presentation data, published only on the UI thread.
type LaunchState struct {
	Stage, Error, LogPath string
	DetectionError        string
}

// LaunchModeState holds one game's Normal Play vs. Automation/Scripting mode selection.
type LaunchModeState struct {
	Mode       string // "normal" or "automation"
	Resolution string // "1280x720", "1920x1080", or "2560x1440"
	Error      string
}

// AutomationRuntimeState summarizes IPC-capable FineWine runtime discovery for Scripting Mode.
type AutomationRuntimeState struct {
	Available bool
	ID        string
	Dir       string
	Error     string
}

var scriptingResolutions = []string{"1280x720", "1920x1080", "2560x1440"}

func (a *App) OnLaunch(fn func(string))                           { a.onLaunch = fn }
func (a *App) OnLaunchModeChange(fn func(string, string, string)) { a.onLaunchModeChange = fn }
func (a *App) OnOpenLaunchLog(fn func(string))                    { a.onOpenLaunchLog = fn }
func (a *App) SetLaunch(game string, state LaunchState) {
	a.launches[game] = state
}

func (a *App) SetLaunchMode(game string, state LaunchModeState) {
	if state.Mode == "" {
		state.Mode = "normal"
	}
	if state.Resolution == "" {
		state.Resolution = "1280x720"
	}
	a.launchModes[game] = state
}

func (a *App) LaunchMode(game string) LaunchModeState {
	s := a.launchModes[game]
	if s.Mode == "" {
		s.Mode = "normal"
	}
	if s.Resolution == "" {
		s.Resolution = "1280x720"
	}
	return s
}

func (a *App) SetAutomationRuntime(state AutomationRuntimeState) {
	a.automationRuntime = state
}

func (a *App) GameBusy(game string) bool {
	switch a.launches[game].Stage {
	case "preparing", "running", "stopping":
		return true
	}
	return false
}

// A paused or failed update keeps the previous completed record launchable.
func (a *App) GameLaunchable(game string) bool {
	s := a.downloads[game]
	return s.Stage == "completed" || s.Updating && (s.Stage == "ready" || s.Stage == "paused" || s.Stage == "failed")
}

func (a *App) launchDetails(c *ui.Context) {
	game := a.selectedGame()
	s := a.launches[game]
	details := ui.Column(c.Key("launch-details-" + game)).FillWidth().Gap(0).Transition(cardSiblingTransition(c))
	mounted := ui.Local(details, "mounted", func() bool { return false })
	wasMounted := *mounted
	details.Children(func() {
		a.gameUpdateDetailsIn(c, details, wasMounted)
		a.launchModeControls(c)
		cardRevealRow(c, details, wasMounted, "launch-failure-"+game, s.Stage == "failed", 12, 0, false, func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				failure := ui.Text(c, "启动失败").FillWidth().FontSize(fontBody).TextColor(c.Theme().Danger)
				tooltip(c, failure, s.Error)
				if s.LogPath != "" {
					button := ui.ButtonBase(c.Key("open-launch-log")).Height(40).Padding(0, 12).
						Label("查看日志").Disabled(a.onOpenLaunchLog == nil).OnClick(func() { a.onOpenLaunchLog(game) }).
						Transition(actionButtonEnterExitTransition(c))
					a.buttonFeedback(button, c.Theme(), false, false)
					button.Children(func() { ui.Text(c, "查看日志").FontSize(fontBody) })
				}
			})
		})
		detail := a.downloads[game].Error
		cardRevealRow(c, details, wasMounted, "launch-dir-error-"+game, detail != "", 12, 0, false, func() {
			failure := ui.Text(c, "无法打开目录").FontSize(fontBody).TextColor(c.Theme().Danger)
			tooltip(c, failure, detail)
		})
	})
	*mounted = true
}

func (a *App) launchModeControls(c *ui.Context) {
	t := c.Theme()
	game := a.selectedGame()
	modeState := a.LaunchMode(game)
	busy := a.GameBusy(game)
	isAutomation := modeState.Mode == "automation"

	modeCol := ui.Column(c.Key("launch-mode-" + game)).FillWidth().Gap(0).Transition(cardSiblingTransition(c))
	mounted := ui.Local(modeCol, "mounted", func() bool { return false })
	wasMounted := *mounted
	modeKeyboard := ui.Local(modeCol, "mode-keyboard", func() bool { return false })

	modeCol.Children(func() {
		ui.Row(c.Key("launch-mode-row-" + game)).FillWidth().Gap(8).AlignItems(ui.Center).
			Transition(cardSiblingTransition(c)).Children(func() {
			ui.Text(c, "启动模式").FontSize(fontSmall).TextColor(t.TextMuted)
			ui.Spacer(c).PassThrough()
			selectedMode := 0
			if isAutomation {
				selectedMode = 1
			}
			segmentedControl(c, "seg-mode-"+game, selectedMode, 28, 10, busy, []segmentedOption{
				{
					key:     "mode-normal-" + game,
					label:   "正常游玩",
					tooltip: "保留原生分辨率与用户配置，不注入自动化 IPC 钩子",
				},
				{
					key:     "mode-automation-" + game,
					label:   "MAA",
					tooltip: "自动使用支持 0013 IPC 的 FineWine，以 16:9 窗口模式启动并在退出后恢复原分辨率",
				},
			}, func(idx int, keyboard bool) {
				*modeKeyboard = keyboard
				a.pageKeyboard = keyboard
				mode := "normal"
				if idx == 1 {
					mode = "automation"
				}
				a.selectLaunchMode(game, mode, modeState.Resolution)
			})
		})

		kb := *modeKeyboard
		cardRevealRow(c, modeCol, wasMounted, "scripting-res-row-"+game, isAutomation, 8, 0, kb, func() {
			ui.Row(c.Key("scripting-res-inner-" + game)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "16:9 窗口").FontSize(fontSmall).TextColor(t.TextMuted)
				ui.Spacer(c).PassThrough()
				selectedRes := 0
				resOptions := make([]segmentedOption, len(scriptingResolutions))
				for i, preset := range scriptingResolutions {
					if modeState.Resolution == preset {
						selectedRes = i
					}
					resOptions[i] = segmentedOption{
						key:   "res-" + game + "-" + preset,
						label: strings.Replace(preset, "x", "×", 1),
					}
				}
				segmentedControl(c, "seg-res-"+game, selectedRes, 24, 8, busy, resOptions, func(idx int, _ bool) {
					if idx >= 0 && idx < len(scriptingResolutions) {
						a.selectLaunchMode(game, "automation", scriptingResolutions[idx])
					}
				})
			})
		})

		showMissingIPC := isAutomation && !a.automationRuntime.Available && a.automationRuntime.Error != ""
		cardRevealRow(c, modeCol, wasMounted, "missing-ipc-"+game, showMissingIPC, 8, 0, kb, func() {
			warn := ui.Text(c, "缺少自动化运行环境（需支持 IPC 的 FineWine）").FontSize(fontSmall).TextColor(t.Danger)
			tooltip(c, warn, a.automationRuntime.Error)
		})

		cardRevealRow(c, modeCol, wasMounted, "mode-error-"+game, modeState.Error != "", 8, 0, false, func() {
			errText := ui.Text(c, "启动模式保存失败").FontSize(fontSmall).TextColor(t.Danger)
			tooltip(c, errText, modeState.Error)
		})
	})
	*mounted = true
}

func (a *App) selectLaunchMode(game, mode, resolution string) {
	if a.GameBusy(game) {
		return
	}
	if resolution == "" {
		resolution = "1280x720"
	}
	a.launchModes[game] = LaunchModeState{Mode: mode, Resolution: resolution}
	if a.onLaunchModeChange != nil {
		a.onLaunchModeChange(game, mode, resolution)
	}
}

func (a *App) automationSettings(c *ui.Context) {
	t := c.Theme()
	ui.Column(c.Key("automation-settings")).FillWidth().MaxWidth(640).Gap(10).Children(func() {
		ui.Text(c, "自动化与脚本模式").FontSize(fontBody).Bold()
		runtimeLabel := "正在检测自动化 IPC 运行环境…"
		runtimeColor := t.TextMuted
		if a.automationRuntime.Available {
			runtimeLabel = "IPC 运行环境已就绪：" + a.automationRuntime.ID
		} else if a.automationRuntime.Error != "" {
			runtimeLabel = "未检测到支持 0013 IPC 的 FineWine 运行环境"
			runtimeColor = t.Danger
		}
		rtText := ui.Text(c, runtimeLabel).FontSize(fontSmall).TextColor(runtimeColor)
		tooltip(c, rtText, a.automationRuntime.Error)

		if a.automationRuntime.Dir != "" {
			dirText := ui.Text(c, "Socket 目录："+a.automationRuntime.Dir).SingleLine().FontSize(fontSmall).TextColor(t.TextMuted)
			tooltip(c, dirText, "MAA 模式下注入 FINEWINE_AUTOMATION_DIR（0700、路径 < 104 字节），正常游玩不启用")
		}
	})
}

func (a *App) launchButtons(c *ui.Context) {
	game := a.selectedGame()
	s := a.launches[game]
	modeState := a.LaunchMode(game)
	updating := a.gameUpdates[game].Stage == "available" && !a.GameBusy(game)
	if updating {
		button := ui.ButtonBase(c.Key("update-game")).Height(40).Padding(0, 16).
			Label("更新游戏").Disabled(a.onDownload == nil || a.directoryBusy).
			Transition(actionButtonEnterExitTransition(c)).
			OnClick(func() { a.onDownload(game) })
		a.buttonFeedback(button, c.Theme(), false, true)
		button.Children(func() { ui.Text(c, "更新游戏").FontSize(fontBody) })
	}
	label, disabled := "启动游戏", a.onLaunch == nil
	if modeState.Mode == "automation" {
		label = "MAA 启动"
	}
	switch s.Stage {
	case "preparing":
		label, disabled = "准备启动", true
	case "running", "stopping":
		label, disabled = "游戏运行中", true
	case "failed":
		label = "重试"
	}
	if updating {
		label = "启动当前版本"
	}
	if modeState.Mode == "automation" && !a.automationRuntime.Available && a.automationRuntime.Error != "" &&
		s.Stage != "running" && s.Stage != "stopping" && s.Stage != "preparing" {
		label, disabled = "缺少 IPC 运行环境", true
	} else if !a.RuntimeReady() && s.Stage != "running" && s.Stage != "stopping" && s.Stage != "preparing" {
		label, disabled = "等待运行环境", true
	}
	button := ui.ButtonBase(c.Key("launch-action")).Height(40).Padding(0, 16).
		Label(label).Disabled(disabled).Transition(actionButtonReflowTransition(c)).
		OnClick(func() { a.onLaunch(game) })
	a.buttonFeedback(button, c.Theme(), false, !updating)
	button.Children(func() { ui.Text(c, label).FontSize(fontBody) })

	open := ui.ButtonBase(c.Key("open-game-directory")).Height(40).Padding(0, 12).
		Label("打开目录").Disabled(a.onOpenDownload == nil).Transition(actionButtonReflowTransition(c)).
		OnClick(func() { a.onOpenDownload(game) })
	a.buttonFeedback(open, c.Theme(), false, false)
	open.Children(func() { ui.Text(c, "打开目录").FontSize(fontBody) })
	if a.page == endfield && a.videoAvailable {
		ui.Spacer(c).PassThrough()
		a.playback(c)
	}
}

func (a *App) launchPreviousVersion(c *ui.Context) {
	game := a.selectedGame()
	if !a.downloads[game].Updating || !a.GameLaunchable(game) {
		return
	}
	label := "启动当前版本"
	if a.GameBusy(game) {
		label = "游戏运行中"
	}
	button := ui.ButtonBase(c.Key("launch-previous")).Height(40).Padding(0, 12).
		Label(label).Disabled(a.onLaunch == nil || !a.RuntimeReady() || a.GameBusy(game)).
		Transition(actionButtonEnterExitTransition(c)).
		OnClick(func() { a.onLaunch(game) })
	a.buttonFeedback(button, c.Theme(), false, false)
	button.Children(func() { ui.Text(c, label).FontSize(fontBody) })
}

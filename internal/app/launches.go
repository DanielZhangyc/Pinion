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
		Enter:    &ui.Motion{X: -4, Opacity: 0},
		Exit:     &ui.Motion{Collapse: true, Opacity: 0},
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

// segmentedCapsuleStep computes the horizontal span for a shared sliding pill thumb
// at normalized progress u in [0, 1], keeping fixed vertical height (no jelly squish).
func segmentedCapsuleStep(fromLeft, fromRight, _, toLeft, toRight, u float32) (left, right, scaleY float32) {
	u = clamp01(u)
	if u >= 1 {
		return toLeft, toRight, 1
	}
	eased := drawerEase(u)
	return lerp32(fromLeft, toLeft, eased), lerp32(fromRight, toRight, eased), 1
}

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
		fade := ui.EaseOut(clamp01((progress - 0.16) / 0.84))
		row.Opacity(fade)
		eased := drawerEase(clamp01(progress))
		if dy := -4 * (1 - eased); math.Abs(float64(dy)) > 0.01 {
			row.Translate(0, dy)
		}
	}
	row.Children(build)
}

// segmentedControl renders a macOS-style monochrome segmented switch:
// a quiet concentric track (12px outer radius, 4px inset) with a crisp 8px sliding thumb
// so every option group is self-evident and keeps a strict shared left edge.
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
	colors := applePalette(*t)
	reduceMotion := c.Preferences().ReduceMotion

	track := ui.Row(c.Key(key)).Shrink(0).AlignItems(ui.Center).
		Padding(space1).Gap(space1).Radius(radiusMedium).Background(colors.segTrack)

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
	if !disabled {
		if track.Shortcut(0, ui.KeyLeft) && selected > 0 {
			st.keyboard = true
			onSelect(selected-1, true)
		} else if track.Shortcut(0, ui.KeyRight) && selected+1 < len(options) {
			st.keyboard = true
			onSelect(selected+1, true)
		}
	}

	paintThumb := func(p *ui.Painter, rect ui.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		if !t.Dark {
			p.Shadow(rect, radiusSmall, 0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.06))
		}
		p.Fill(rect, colors.segThumb, radiusSmall)
		p.Stroke(rect, colors.segThumbBorder, radiusSmall, 1)
	}

	track.Draw(func(p *ui.Painter, r ui.Rect) {
		if selected < 0 || selected >= len(st.handles) {
			return
		}
		segRect := st.handles[selected].Bounds(c)
		if segRect.W <= 0 || segRect.H <= 0 {
			if !reduceMotion && st.initialized && st.curH > 0 && st.curRight > st.curLeft {
				capsuleRect := ui.Rect{X: r.X + st.curLeft, Y: r.Y + st.curTop, W: st.curRight - st.curLeft, H: st.curH}
				paintThumb(p, capsuleRect)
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
			st.fromScaleY = 1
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
			st.toLeft = targetLeft
			st.toRight = targetRight
			if !st.moving {
				st.fromLeft, st.fromRight, st.fromScaleY = targetLeft, targetRight, 1
				st.curLeft, st.curRight, st.curScaleY = targetLeft, targetRight, 1
			}
		}

		left, right := st.toLeft, st.toRight
		if st.moving && st.duration > 0 {
			u := clamp01(float32(now.Sub(st.startTime)) / float32(st.duration))
			if u >= 1 {
				st.moving = false
				st.curLeft, st.curRight, st.curScaleY = st.toLeft, st.toRight, 1
			} else {
				left, right, _ = segmentedCapsuleStep(st.fromLeft, st.fromRight, 1, st.toLeft, st.toRight, u)
				st.curLeft, st.curRight, st.curScaleY = left, right, 1
				p.AnimationFrame()
			}
		}

		capsuleRect := ui.Rect{X: r.X + left, Y: r.Y + targetTop, W: max(right-left, 0), H: targetH}
		paintThumb(p, capsuleRect)
	})

	hoverFill := t.Text.Alpha(.045)
	pressFill := t.Text.Alpha(.08)
	if t.Dark {
		hoverFill = t.Text.Alpha(.065)
		pressFill = t.Text.Alpha(.11)
	}

	track.Children(func() {
		for i, opt := range options {
			idx := i
			isSelected := idx == selected
			btn := ui.ButtonBase(c.Key(opt.key)).Bind(&st.handles[idx]).
				Height(height).Padding(0, padX).Radius(radiusSmall).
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

			if reduceMotion {
				var targetBg ui.Color
				if isSelected {
					targetBg = colors.segThumb
				} else if btn.Pressed() {
					targetBg = pressFill
				} else if btn.Hovered() {
					targetBg = hoverFill
				} else {
					targetBg = ui.Transparent
				}
				bg := btn.AnimateColor("seg-bg", targetBg, ui.Animation{Duration: cardReducedMotionDuration, Ease: ui.EaseInOut})
				btn.Background(bg).Border(0, ui.Transparent)
			} else {
				// Keep segment buttons transparent so no lingering gray hover/press rectangle
				// clashes with the sliding white thumb mid-transition (hover feedback is via text contrast).
				btn.Background(ui.Transparent).Border(0, ui.Transparent)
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
					p.Stroke(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, t.Focus, radiusSmall+2, 1.5)
				}
			})
			tooltip(c, btn, opt.tooltip)
			btn.Children(func() {
				ui.Text(c, opt.label).FontSize(fontBody).FontWeight(weightMedium).SingleLine()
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

func (a *App) OnLaunchFailureCleared(fn func(string, LaunchState)) {
	a.onLaunchReset = fn
}

func (a *App) ClearLaunchFailure(game string) {
	state := a.launches[game]
	if state.Stage == "failed" {
		state.Stage, state.Error = "", ""
		a.launches[game] = state
		if a.onLaunchReset != nil {
			a.onLaunchReset(game, state)
		}
	}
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

func (a *App) launchDetails(c *ui.Context, secondaryOpacity float32) {
	game := a.selectedGame()
	s := a.launches[game]
	details := ui.Column(c.Key("launch-details-" + game)).FillWidth().Gap(0)
	mounted := ui.Local(details, "mounted", func() bool { return false })
	wasMounted := *mounted
	details.Children(func() {
		a.gameUpdateDetailsIn(c, details, wasMounted)
		a.launchModeControls(c)
		cardRevealRow(c, details, wasMounted, "launch-failure-"+game, s.Stage == "failed", space4, 0, false, func() {
			ui.Row(c).FillWidth().Gap(space3).AlignItems(ui.Center).Children(func() {
				failure := ui.Text(c, "启动失败").Grow(1).FontSize(fontBody).FontWeight(weightMedium).TextColor(c.Theme().Danger)
				tooltip(c, failure, s.Error)
				if s.LogPath != "" {
					button := ui.ButtonBase(c.Key("open-launch-log")).Height(space10).Padding(0, space3).
						Gap(space2).Label("查看日志").Disabled(a.onOpenLaunchLog == nil).
						OnClick(func() { a.onOpenLaunchLog(game) }).
						Transition(actionButtonEnterExitTransition(c))
					a.buttonFeedback(button, c.Theme(), false, false)
					button.Children(func() {
						reicon(c, documentIcon)
						ui.Text(c, "查看日志").FontSize(fontBody).FontWeight(weightMedium).SingleLine()
					})
				}
			})
		})
		detail := a.downloads[game].Error
		cardRevealRow(c, details, wasMounted, "launch-dir-error-"+game, detail != "", space3, 0, false, func() {
			failure := ui.Text(c, "无法打开目录").FontSize(fontBody).FontWeight(weightRegular).TextColor(c.Theme().Danger)
			tooltip(c, failure, detail)
		})
	})
	*mounted = true
	_ = secondaryOpacity
}

func (a *App) launchModePill(c *ui.Context, game string) {
	modeState := a.LaunchMode(game)
	busy := a.GameBusy(game)
	selectedMode := 0
	if modeState.Mode == "automation" {
		selectedMode = 1
	}
	segmentedControl(c, "seg-mode-"+game, selectedMode, space8, space3, busy, []segmentedOption{
		{key: "mode-normal-" + game, label: "正常游玩"},
		{key: "mode-automation-" + game, label: "MAA"},
	}, func(idx int, keyboard bool) {
		a.pageKeyboard = keyboard
		mode := "normal"
		if idx == 1 {
			mode = "automation"
		}
		a.selectLaunchMode(game, mode, modeState.Resolution)
	})
}

func (a *App) launchModeControls(c *ui.Context) {
	t := c.Theme()
	game := a.selectedGame()
	modeState := a.LaunchMode(game)
	busy := a.GameBusy(game)
	isAutomation := modeState.Mode == "automation"

	modeCol := ui.Column(c.Key("launch-mode-" + game)).FillWidth().Gap(0)
	mounted := ui.Local(modeCol, "mounted", func() bool { return false })
	wasMounted := *mounted

	modeCol.Children(func() {
		// Unified left-aligned launch configuration across all games:
		// Row 1 = Launch Mode (正常游玩 / MAA)
		// Row 2 = Window Resolution (tightly grouped 8px below Mode only when MAA is active)
		ui.Row(c.Key("launch-mode-row-" + game)).FillWidth().AlignItems(ui.Center).Children(func() {
			a.launchModePill(c, game)
		})

		kb := a.pageKeyboard
		cardRevealRow(c, modeCol, wasMounted, "scripting-res-row-"+game, isAutomation, space2, 0, kb, func() {
			ui.Row(c.Key("scripting-res-inner-" + game)).FillWidth().AlignItems(ui.Center).Children(func() {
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
				segmentedControl(c, "seg-res-"+game, selectedRes, space8, space3, busy, resOptions, func(idx int, _ bool) {
					if idx >= 0 && idx < len(scriptingResolutions) {
						a.selectLaunchMode(game, "automation", scriptingResolutions[idx])
					}
				})
			})
		})

		showMissingIPC := isAutomation && !a.automationRuntime.Available && a.automationRuntime.Error != ""
		cardRevealRow(c, modeCol, wasMounted, "missing-ipc-"+game, showMissingIPC, space3, 0, kb, func() {
			warn := ui.Text(c, "缺少自动化运行环境").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
			tooltip(c, warn, a.automationRuntime.Error)
		})

		cardRevealRow(c, modeCol, wasMounted, "mode-error-"+game, modeState.Error != "", space3, 0, false, func() {
			errText := ui.Text(c, "启动模式保存失败").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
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
	runtimeLabel := "正在检测运行环境"
	runtimeColor := t.TextMuted
	dotColor := t.TextMuted
	if a.automationRuntime.Available {
		runtimeLabel = a.automationRuntime.ID
		runtimeColor = t.Text
		dotColor = t.Success
	} else if a.automationRuntime.Error != "" {
		runtimeLabel = "未检测到支持 IPC 的运行环境"
		runtimeColor = t.Danger
		dotColor = t.Danger
	}
	a.settingsRow(c, "automation-settings", "自动化与脚本模式", func() {
		ui.Row(c).Gap(space2).AlignItems(ui.Center).Children(func() {
			statusDot(c, dotColor)
			rtText := ui.Text(c, runtimeLabel).FontSize(fontBodyLg).FontWeight(weightRegular).TextColor(runtimeColor)
			tooltip(c, rtText, a.automationRuntime.Error)
		})
		if a.automationRuntime.Dir != "" {
			dirText := ui.Text(c, a.automationRuntime.Dir).SingleLine().FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
			tooltip(c, dirText, a.automationRuntime.Dir)
		}
	}, nil, nil)
}

func (a *App) launchButtons(c *ui.Context, secondaryOpacity float32) {
	game := a.selectedGame()
	s := a.launches[game]
	modeState := a.LaunchMode(game)
	updating := a.gameUpdates[game].Stage == "available" && !a.GameBusy(game)
	if updating {
		button := ui.ButtonBase(c.Key("update-game")).Height(actionButtonHeight).Padding(0, space6).
			Label("更新游戏").Disabled(a.onDownload == nil || a.directoryBusy).
			Transition(actionButtonEnterExitTransition(c)).
			OnClick(func() { a.onDownload(game) })
		a.buttonFeedback(button, c.Theme(), false, true)
		button.Children(func() { ui.Text(c, "更新游戏").FontSize(fontBodyLg).FontWeight(weightMedium).SingleLine() })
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
	isPrimary := !updating
	button := ui.ButtonBase(c.Key("launch-action")).Height(actionButtonHeight).Padding(0, space6).
		Label(label).Disabled(disabled).Transition(actionButtonReflowTransition(c)).
		OnClick(func() { a.onLaunch(game) })
	if isPrimary {
		button.MinWidth(128)
	}
	if !isPrimary {
		button.Opacity(secondaryOpacity)
	}
	a.buttonFeedback(button, c.Theme(), false, isPrimary)
	btnFont := float32(fontBodyLg)
	if !isPrimary {
		btnFont = fontBody
	}
	button.Children(func() { ui.Text(c, label).FontSize(btnFont).FontWeight(weightMedium).SingleLine() })

	open := ui.ButtonBase(c.Key("open-game-directory")).Height(actionButtonHeight).Padding(0, space4).
		Gap(space2).Label("打开目录").Opacity(secondaryOpacity).
		Disabled(a.onOpenDownload == nil).Transition(actionButtonReflowTransition(c)).
		OnClick(func() { a.onOpenDownload(game) })
	a.buttonFeedbackStyle(open, c.Theme(), buttonStyle{transparent: true, radius: radiusMedium})
	open.Children(func() {
		reicon(c, folderIcon)
		ui.Text(c, "打开目录").FontSize(fontBody).FontWeight(weightMedium).SingleLine()
	})
	if a.page == endfield && a.videoAvailable {
		ui.Spacer(c).PassThrough()
		a.playback(c, secondaryOpacity)
	}
}

func (a *App) launchPreviousVersion(c *ui.Context, secondaryOpacity float32) {
	game := a.selectedGame()
	if !a.downloads[game].Updating || !a.GameLaunchable(game) {
		return
	}
	label := "启动当前版本"
	if a.GameBusy(game) {
		label = "游戏运行中"
	}
	button := ui.ButtonBase(c.Key("launch-previous")).Height(actionButtonHeight).Padding(0, space4).
		Label(label).Opacity(secondaryOpacity).
		Disabled(a.onLaunch == nil || !a.RuntimeReady() || a.GameBusy(game)).
		Transition(actionButtonEnterExitTransition(c)).
		OnClick(func() { a.onLaunch(game) })
	a.buttonFeedback(button, c.Theme(), false, false)
	button.Children(func() { ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
}

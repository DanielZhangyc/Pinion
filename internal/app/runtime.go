package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// RuntimeState is shared by both game pages and published on the UI thread.
type RuntimeState struct {
	Stage, ID, Error      string
	DoneBytes, TotalBytes int64
}

func (a *App) SetRuntime(state RuntimeState) { a.runtime = state }
func (a *App) RuntimeReady() bool {
	return a.runtime.Stage == "ready" && a.runtimeRepair.Stage != "repairing"
}
func (a *App) OnRuntimeAction(fn func())  { a.onRuntimeAction = fn }
func (a *App) OnInstallRosetta(fn func()) { a.onInstallRosetta = fn }

func (s RuntimeState) busy() bool {
	switch s.Stage {
	case "checking", "downloading", "verifying", "extracting", "pausing":
		return true
	}
	return false
}

func (a *App) runtimeDetails(c *ui.Context, expanded bool) {
	s := a.runtime
	if s.Stage == "ready" && !expanded {
		return
	}
	status := "正在检查运行环境"
	switch s.Stage {
	case "downloading":
		status = "正在下载运行环境"
	case "verifying":
		status = "正在校验运行环境"
	case "extracting":
		status = "正在安装运行环境"
	case "ready":
		status = "FineWine 已就绪"
	case "failed":
		status = "运行环境准备失败"
	case "paused":
		status = "运行环境准备已暂停"
	case "pausing":
		status = "正在暂停运行环境准备"
	case "rosetta":
		status = "需要安装 Rosetta"
	}
	t := c.Theme()
	color := t.TextMuted
	if s.Stage == "ready" && expanded {
		color = t.Text
	}
	if s.Stage == "failed" || s.Stage == "rosetta" {
		color = t.Danger
	}
	if !expanded {
		block := ui.Column(c.Key("runtime-card-details")).FillWidth().Gap(0).
			Transition(cardBlockTransition(c))
		mounted := ui.Local(block, "mounted", func() bool { return false })
		wasMounted := *mounted
		block.Children(func() {
			label := ui.Text(c, status).FontSize(fontBody).FontWeight(weightRegular).TextColor(color)
			if s.Error != "" {
				tooltip(c, label, s.Error)
			}
			hasProgress := s.busy() && s.TotalBytes > 0
			cardRevealRow(c, block, wasMounted, "runtime-card-progress", hasProgress, space2, 0, false, func() {
				ui.Column(c).FillWidth().Gap(space2).Children(func() {
					ratio := max(0, min(1, float64(s.DoneBytes)/float64(s.TotalBytes)))
					ui.Progress(c.Key("runtime-progress"), ratio).FillWidth().Label(status)
					ui.Text(c, fmt.Sprintf("%.1f%% · %s / %s", ratio*100, formatBytes(s.DoneBytes), formatBytes(s.TotalBytes))).
						FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
				})
			})
			showLink := s.Stage == "failed" || s.Stage == "paused" || s.Stage == "rosetta"
			cardRevealRow(c, block, wasMounted, "runtime-card-link", showLink, space3, 0, false, func() {
				button := ui.ButtonBase(c.Key("runtime-settings-link")).Height(space8).Padding(0, space3).
					Label("设置运行环境").Transition(actionButtonEnterExitTransition(c)).
					OnClick(func() { a.navigate(settings) })
				a.buttonFeedbackStyle(button, t, buttonStyle{radius: radiusSmall})
				button.Children(func() { ui.Text(c, "设置运行环境").FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
			})
		})
		*mounted = true
		return
	}
	dotColor := t.TextMuted
	switch {
	case s.Stage == "ready":
		dotColor = t.Success
	case s.Stage == "failed" || s.Stage == "rosetta":
		dotColor = t.Danger
	case s.busy():
		dotColor = t.Accent
	}
	ui.Row(c).Gap(space2).AlignItems(ui.Center).Children(func() {
		statusDot(c, dotColor)
		ui.Text(c, status).FontSize(fontBodyLg).FontWeight(weightRegular).TextColor(color)
	})
	if s.Error != "" {
		ui.Text(c, s.Error).FontSize(fontBody).FontWeight(weightRegular).FillWidth().TextColor(t.Danger)
	}
	if s.Stage == "ready" && s.ID != "" {
		ui.Text(c, s.ID).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
	}
	if s.busy() && s.TotalBytes > 0 {
		ratio := max(0, min(1, float64(s.DoneBytes)/float64(s.TotalBytes)))
		ui.Progress(c.Key("runtime-progress"), ratio).FillWidth().Label(status)
		ui.Text(c, fmt.Sprintf("%.1f%% · %s / %s", ratio*100, formatBytes(s.DoneBytes), formatBytes(s.TotalBytes))).
			FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
	}
}

func (a *App) runtimeActions(c *ui.Context) {
	s := a.runtime
	if s.Stage == "ready" {
		return
	}
	ui.Row(c).Gap(space2).Children(func() {
		if s.Stage == "rosetta" {
			button := ui.ButtonBase(c.Key("install-rosetta")).Height(settingsButtonHeight).Padding(0, space4).
				Label("安装 Rosetta").Disabled(a.onInstallRosetta == nil).OnClick(func() { a.onInstallRosetta() })
			a.buttonFeedbackStyle(button, c.Theme(), buttonStyle{primary: true, radius: radiusSmall})
			button.Children(func() { ui.Text(c, "安装 Rosetta").FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
		}
		label := "重新准备"
		if s.busy() {
			label = "暂停准备"
		}
		if s.Stage == "paused" {
			label = "继续准备"
		}
		if s.Stage == "rosetta" {
			label = "重新检查"
		}
		button := ui.ButtonBase(c.Key("runtime-action")).Height(settingsButtonHeight).Padding(0, space4).
			Label(label).Disabled(a.onRuntimeAction == nil || s.Stage == "pausing").OnClick(func() { a.onRuntimeAction() })
		a.buttonFeedbackStyle(button, c.Theme(), buttonStyle{
			primary: s.Stage != "rosetta",
			radius:  radiusSmall,
		})
		button.Children(func() { ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
	})
}

package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

func (a *App) runtimeDetails(c *ui.Context, expanded bool) {
	s := a.runtime
	if s.Stage == "ready" && !expanded {
		return
	}
	status := "正在检查运行环境"
	switch s.Stage {
	case "downloading", "fallback":
		status = "正在下载运行环境"
	case "verifying":
		status = "正在校验运行环境"
	case "copying", "extracting":
		status = "正在安装运行环境"
	case "resetting":
		status = "正在重置损坏的运行环境"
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
			ui.Row(c).FillWidth().Gap(space3).AlignItems(ui.Center).Children(func() {
				label := ui.Text(c, status).FontSize(fontBody).FontWeight(weightRegular).TextColor(color)
				if s.Error != "" {
					tooltip(c, label, s.Error)
				}
				if s.Stage == "failed" || s.Stage == "paused" || s.Stage == "rosetta" {
					ui.Spacer(c)
					button := ui.ButtonBase(c.Key("runtime-settings-link")).Height(space8).Padding(0, space3).
						Label("设置运行环境").Transition(actionButtonEnterExitTransition(c)).
						OnClick(func() { a.navigate(settings) })
					a.buttonFeedbackStyle(button, t, buttonStyle{radius: radiusSmall})
					button.Children(func() { ui.Text(c, "设置运行环境").FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
				}
			})
			hasProgress := (s.busy() || s.Stage == "paused") && s.TotalBytes > 0
			cardRevealRow(c, block, wasMounted, "runtime-card-progress", hasProgress, space2, 0, false, func() {
				ui.Column(c).FillWidth().Gap(space2).Children(func() {
					runtimeProgress(c, status, s.DoneBytes, s.TotalBytes)
				})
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
	a.runtimeFeedback(c, s.Message, s.Error, s.Damaged)
	if s.Stage == "ready" && s.ID != "" {
		ui.Text(c, s.ID).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
	}
	if (s.busy() || s.Stage == "paused") && s.TotalBytes > 0 {
		runtimeProgress(c, status, s.DoneBytes, s.TotalBytes)
	}
	if s.Stage == "ready" {
		a.runtimeUpdateDetails(c)
	}
}

func runtimeProgress(c *ui.Context, status string, done, total int64) {
	ratio := max(0, min(1, float64(done)/float64(total)))
	ui.Progress(c.Key("runtime-progress"), ratio).FillWidth().Label(status)
	ui.Text(c, fmt.Sprintf("%.1f%% · %s / %s", ratio*100, formatBytes(done), formatBytes(total))).
		FontSize(fontBody).FontWeight(weightRegular).TextColor(c.Theme().TextMuted)
}

func (a *App) runtimeFeedback(c *ui.Context, message, problem string, damaged bool) {
	t := c.Theme()
	if message != "" {
		ui.Text(c, message).FillWidth().FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
	}
	if problem != "" {
		ui.Text(c, problem).FillWidth().FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
	}
	if damaged {
		blocked := !a.RuntimeResetAvailable()
		const reason = "请先退出游戏并等待下载结束，再重新安装运行环境。"
		if blocked && problem != reason {
			ui.Text(c, reason).FillWidth().FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
		}
		ui.Row(c).Children(func() {
			a.runtimeButton(c, "runtime-reset", "重新安装运行环境", true, blocked, a.runtime.onReset)
		})
	}
}

func (a *App) runtimeUpdateDetails(c *ui.Context) {
	s := a.runtime
	u := s.Update
	var status, action string
	switch u.Stage {
	case "checking":
		status = "正在检查运行环境更新"
	case "current":
		status = "当前运行环境已是最新"
	case "available":
		status, action = fmt.Sprintf("发现新版本运行环境 %s", u.ID), "更新运行环境"
	case "starting", "downloading", "fallback":
		status, action = "正在下载运行环境更新", "暂停更新"
	case "verifying":
		status, action = "正在校验运行环境更新", "暂停更新"
	case "copying", "extracting":
		status, action = "正在安装运行环境更新", "暂停更新"
	case "pausing":
		status, action = "正在暂停", "暂停更新"
	case "paused":
		status, action = "运行环境更新已暂停", "继续更新"
	case "failed":
		action = "重试更新"
	case "resetting":
		status = "正在重置损坏的运行环境"
	}
	if status != "" {
		ui.Text(c, status).FillWidth().FontSize(fontBody).FontWeight(weightRegular).TextColor(c.Theme().TextMuted)
	}
	a.runtimeFeedback(c, u.Message, u.Error, u.Damaged)
	if (u.Busy() || u.Stage == "paused") && u.TotalBytes > 0 {
		runtimeProgress(c, status, u.DoneBytes, u.TotalBytes)
	}
	if u.Damaged || u.Stage == "resetting" {
		return
	}
	if action != "" || s.onCheck != nil {
		ui.Row(c).Gap(space2).AlignItems(ui.Center).Children(func() {
			if action != "" {
				a.runtimeButton(c, "runtime-update-"+action, action, true, u.Stage == "pausing" || a.runtimeRepair.Stage == "repairing", s.onUpdate)
			}
			if s.onCheck != nil {
				a.runtimeButton(c, "runtime-check", "检查运行环境更新", false, u.Stage == "checking", s.onCheck)
			}
		})
	}
}

func (a *App) runtimeButton(c *ui.Context, key, label string, primary, disabled bool, action func()) {
	button := ui.ButtonBase(c.Key(key)).Height(settingsButtonHeight).Padding(0, space4).
		Label(label).Disabled(disabled || action == nil).OnClick(action)
	a.buttonFeedbackStyle(button, c.Theme(), buttonStyle{primary: primary, radius: radiusSmall})
	button.Children(func() { ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
}

func (a *App) runtimeActions(c *ui.Context) {
	s := a.runtime
	if s.Stage == "ready" || s.Damaged || s.Stage == "resetting" {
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
			Label(label).Disabled(a.onRuntimeAction == nil || s.Stage == "pausing" || s.Update.Busy() || a.runtimeRepair.Stage == "repairing").OnClick(func() { a.onRuntimeAction() })
		a.buttonFeedbackStyle(button, c.Theme(), buttonStyle{
			primary: s.Stage != "rosetta",
			radius:  radiusSmall,
		})
		button.Children(func() { ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
	})
}

package app

import "github.com/egoist/mygo/ui"

type RuntimeRepairState struct {
	Stage, Message string
}

func (a *App) SetRuntimeRepair(state RuntimeRepairState) { a.runtimeRepair = state }
func (a *App) OnRuntimeRepair(fn func())                 { a.onRuntimeRepair = fn }

func (a *App) RuntimeRepairAvailable() bool {
	return a.runtimeRepair.Stage != "repairing" && a.runtimeRepairBlocked() == ""
}

func (a *App) runtimeRepairBlocked() string {
	if a.runtime.Stage != "ready" || a.runtime.Update.Busy() {
		return "请先完成运行环境准备。"
	}
	for _, game := range []string{"arknights", "arknights-bilibili", "endfield"} {
		if a.GameBusy(game) {
			return "请先退出游戏，再修复启动环境。"
		}
		switch a.downloads[game].Stage {
		case "preparing", "downloading", "extracting", "verifying", "pausing":
			return "请等待游戏下载或更新结束，再修复启动环境。"
		}
	}
	return ""
}

func (a *App) runtimeRepairButton(c *ui.Context) {
	t := c.Theme()
	label := "修复启动环境"
	if a.runtimeRepair.Stage == "repairing" {
		label = "正在修复启动环境"
	}
	button := ui.ButtonBase(c.Key("runtime-repair-action")).
		Height(settingsButtonHeight).Padding(0, space4).Gap(space2).
		Label(label).
		Disabled(a.onRuntimeRepair == nil || !a.RuntimeRepairAvailable()).
		OnClick(func() { a.onRuntimeRepair() })
	a.buttonFeedbackStyle(button, t, buttonStyle{radius: radiusSmall})
	button.Children(func() {
		reicon(c, refreshIcon)
		ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).SingleLine()
	})
}

func (a *App) runtimeRepairMessage(c *ui.Context) {
	t := c.Theme()
	s := a.runtimeRepair
	ui.Row(c).AlignItems(ui.Center).Gap(space2).Children(func() {
		message, color := s.Message, t.TextMuted
		switch blocked := a.runtimeRepairBlocked(); {
		case s.Stage == "repairing":
			statusDot(c, t.Accent)
			message = "正在检查启动缓存…"
		case blocked != "":
			message = blocked
		case s.Stage == "completed":
			statusDot(c, t.Success)
			color = t.Text
		case s.Stage == "failed":
			statusDot(c, t.Danger)
			color = t.Danger
		default:
			message = "游戏启动失败时可清理并重建 Wine 启动缓存"
		}
		text := ui.Text(c, message).SingleLine().FontSize(fontBody).FontWeight(weightRegular).TextColor(color)
		tooltip(c, text, message)
	})
}

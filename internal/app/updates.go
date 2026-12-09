package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// UpdateState is published by the release checker on the UI thread.
type UpdateState struct {
	Stage, CurrentVersion, LatestVersion, Error string
}

func (a *App) SetUpdate(state UpdateState) { a.update = state }
func (a *App) OnCheckUpdate(fn func())     { a.onCheckUpdate = fn }
func (a *App) OnOpenUpdate(fn func())      { a.onOpenUpdate = fn }

func (a *App) updateNotice(c *ui.Context) {
	s := a.update
	if s.Stage != "available" || a.dismissedUpdate == s.LatestVersion || a.page == settings {
		return
	}
	t := c.Theme()
	colors := applePalette(*t)
	ui.Column(c.Key("update-notice")).FillWidth().Padding(space4, pagePadding, 0).Gap(space2).Children(func() {
		ui.Row(c).FillWidth().Padding(space4, space5).Gap(space3).AlignItems(ui.Center).
			Background(a.materialTint(colors.cardPanel, .88)).Radius(radiusLarge).Children(func() {
			ui.Text(c, fmt.Sprintf("Pinion %s 可用", s.LatestVersion)).Grow(1).
				FontSize(fontBodyLg).FontWeight(weightMedium).TextColor(t.Text)
			a.openUpdateButton(c)
			button := ui.ButtonBase(c.Key("dismiss-update")).Height(space10).Padding(0, space4).Label("稍后").
				OnClick(func() { a.dismissedUpdate = s.LatestVersion })
			a.buttonFeedbackStyle(button, t, buttonStyle{transparent: true, radius: radiusMedium})
			button.Children(func() { ui.Text(c, "稍后").FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
		})
		if s.Error != "" {
			ui.Text(c, s.Error).FillWidth().FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
		}
	})
}

func (a *App) updateSettings(c *ui.Context) {
	s := a.update
	t := c.Theme()
	version := s.CurrentVersion
	if version == "" {
		version = "开发版本"
	}
	status := ""
	statusColor := t.TextMuted
	switch s.Stage {
	case "checking":
		status = "正在检查更新"
	case "available":
		status = fmt.Sprintf("发现新版本 %s", s.LatestVersion)
		statusColor = accentInkColor(t.Accent, t.Dark)
	case "current":
		status = "当前没有可用更新"
	case "unpublished":
		status = "未找到正式版本"
	case "failed":
		status = "检查更新失败"
		statusColor = t.Danger
	}
	var extra func()
	if s.Error != "" {
		extra = func() {
			message := ui.Text(c, s.Error).FillWidth().FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
			tooltip(c, message, s.Error)
		}
	}
	a.settingsRow(c, "update-settings", "软件更新", func() {
		ui.Text(c, fmt.Sprintf("Pinion %s", version)).FontSize(fontBodyLg).FontWeight(weightRegular).TextColor(t.Text)
		if status != "" {
			ui.Text(c, status).FontSize(fontBody).FontWeight(weightRegular).TextColor(statusColor)
		}
	}, func() {
		ui.Row(c).Gap(space2).Children(func() {
			button := ui.ButtonBase(c.Key("check-update")).Height(settingsButtonHeight).Padding(0, space4).
				Gap(space2).Label("检查更新").
				Disabled(s.Stage == "checking" || a.onCheckUpdate == nil).OnClick(func() { a.onCheckUpdate() })
			a.buttonFeedbackStyle(button, t, buttonStyle{radius: radiusSmall})
			button.Children(func() {
				reicon(c, refreshIcon)
				ui.Text(c, "检查更新").FontSize(fontBody).FontWeight(weightMedium).SingleLine()
			})
			if s.Stage == "available" {
				a.openUpdateButton(c)
			}
		})
	}, extra)
}

func (a *App) openUpdateButton(c *ui.Context) {
	button := ui.ButtonBase(c.Key("open-update")).Height(settingsButtonHeight).Padding(0, space4).Label("查看更新").
		Disabled(a.onOpenUpdate == nil).OnClick(func() { a.onOpenUpdate() })
	a.buttonFeedbackStyle(button, c.Theme(), buttonStyle{primary: true, radius: radiusSmall})
	button.Children(func() { ui.Text(c, "查看更新").FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
}

package app

import "github.com/egoist/mygo/ui"

var uninstallIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
<path d="M3 6H21 M9 6V4Q9 2.5 10.5 2.5H13.5Q15 2.5 15 4V6 M5.5 6L6.5 19Q6.7 21.5 9 21.5H15Q17.3 21.5 17.5 19L18.5 6 M10 10V17 M14 10V17"/>
</svg>`))

type UninstallState int

const (
	uninstallPending        = "uninstall-pending"
	partialUninstallMessage = "部分文件未移除，请重试"
)

const (
	UninstallIdle UninstallState = iota
	UninstallRunning
	UninstallBusy
	UninstallTargetChanged
	UninstallUnsafeTarget
	UninstallFailed
	UninstallPartialFailed
)

type uninstallPanel struct {
	state   UninstallState
	confirm func()
}

// OnUninstall binds the current installation when the menu item is chosen.
// Preparing the action must not mutate files. Only the returned action may
// start work, after rechecking the captured job and installation identity.
func (a *App) OnUninstall(prepare func(game string) func()) {
	a.onUninstall = prepare
}

// Publish the non-launchable failed download first. Recovery belongs to that
// download, so dismissing the panel leaves it intact and SetDownload replaces it.
func (a *App) SetUninstallState(game string, state UninstallState) {
	if state == UninstallIdle {
		delete(a.uninstalls, game)
		return
	}
	if state == UninstallPartialFailed && a.downloads[game].Stage == "failed" {
		a.downloads[game] = DownloadState{Stage: uninstallPending}
	}
	a.uninstalls[game] = &uninstallPanel{state: state}
}

func (a *App) dismissUninstall(game string) {
	if panel := a.uninstalls[game]; panel != nil && panel.state != UninstallRunning {
		delete(a.uninstalls, game)
	}
}

func (a *App) canUninstall(game string) bool {
	eligible := a.GameLaunchable(game) || a.downloads[game].Stage == uninstallPending
	return a.onUninstall != nil && eligible && !a.directoryBusy && !a.GameBusy(game)
}

func (a *App) beginUninstall(game string) {
	if a.selectedGame() != game || !a.canUninstall(game) {
		return
	}
	confirm := a.onUninstall(game)
	if confirm == nil {
		a.SetUninstallState(game, UninstallTargetChanged)
		return
	}
	a.uninstalls[game] = &uninstallPanel{confirm: confirm}
}

var uninstallNames = map[string]string{
	"arknights":          "明日方舟（官服）",
	"arknights-bilibili": "明日方舟（B 服）",
	"endfield":           "明日方舟：终末地",
}

func (a *App) uninstallDetails(c *ui.Context, game string, panel *uninstallPanel) {
	t := c.Theme()
	name := uninstallNames[game]
	if panel.state == UninstallRunning {
		ui.Text(c, "正在卸载 "+name+"…").FontSize(fontBodyLg).FontWeight(weightMedium)
		return
	}
	available := a.canUninstall(game)
	state := panel.state
	if !available && panel.confirm != nil {
		state = UninstallBusy
	}
	ui.Column(c.Key("uninstall-details")).FillWidth().Gap(space2).Children(func() {
		ui.Text(c, "卸载 "+name).FontSize(fontBodyLg).FontWeight(weightSemibold)
		if state == UninstallIdle {
			ui.Text(c, "将移除 "+name+" 的游戏文件、下载缓存与安装记录。").
				FillWidth().FontSize(fontBody).TextColor(t.TextMuted)
			return
		}
		message, color := "", t.Danger
		switch state {
		case UninstallBusy:
			message, color = "游戏运行中或正在下载更新，暂不可卸载", t.Warning
		case UninstallTargetChanged:
			message, color = "目录内容已变化，已取消卸载，请重新确认", t.Warning
		case UninstallUnsafeTarget:
			message = "无法确认目录归属，已取消卸载"
		case UninstallFailed:
			message = "卸载失败，请重试"
		case UninstallPartialFailed:
			message = partialUninstallMessage
		}
		ui.Text(c, message).FillWidth().FontSize(fontBody).TextColor(color)
	})
	ui.Row(c.Key("uninstall-actions")).FillWidth().Gap(space3).Children(func() {
		if panel.confirm == nil && available {
			a.uninstallRetry(c, game)
		}
		ui.Spacer(c)
		a.runtimeButton(c, "uninstall-cancel", "取消", false, false, func() { a.dismissUninstall(game) })
		if panel.confirm == nil {
			return
		}
		button := ui.ButtonBase(c.Key("uninstall-confirm")).Label("确认卸载").Height(settingsButtonHeight).
			Padding(0, space4).Disabled(!available).OnClick(func() {
			if a.uninstalls[game] != panel || a.selectedGame() != game || !a.canUninstall(game) {
				return
			}
			a.SetUninstallState(game, UninstallRunning)
			panel.confirm()
		})
		a.buttonFeedbackStyle(button, t, buttonStyle{radius: radiusSmall})
		if available {
			button.TextColor(t.Danger)
		}
		button.Children(func() {
			ui.Text(c, "确认卸载").FontSize(fontBody).FontWeight(weightSemibold)
		})
	})
}

func (a *App) uninstallRetry(c *ui.Context, game string) {
	a.runtimeButton(c, "uninstall-retry", "重试", false, !a.canUninstall(game), func() { a.beginUninstall(game) })
}

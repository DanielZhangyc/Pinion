package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// DownloadState is presentation data, published only on the UI thread.
type DownloadState struct {
	Stage, Version, Directory, File, Error string
	CleanupWarning                         string
	DoneBytes, TotalBytes, RequiredBytes   int64
	BytesPerSecond                         float64
	Updating                               bool
	Differential                           bool
}

func (a *App) OnChooseDirectory(fn func())    { a.onChooseDirectory = fn }
func (a *App) OnDownload(fn func(string))     { a.onDownload = fn }
func (a *App) OnFullUpdate(fn func(string))   { a.onFullUpdate = fn }
func (a *App) OnOpenDownload(fn func(string)) { a.onOpenDownload = fn }
func (a *App) SetDownload(game string, state DownloadState) {
	a.dismissUninstall(game)
	a.downloads[game] = state
}

func (a *App) SetDownloadDirectory(path string, busy bool, err error) {
	if busy || path != a.downloadDirectory {
		a.dismissUninstall(a.selectedGame())
		if path != a.downloadDirectory {
			clear(a.uninstalls)
			for game, state := range a.downloads {
				if state.Stage == uninstallPending {
					delete(a.downloads, game)
				}
			}
		}
		a.closeStorage()
	}
	a.downloadDirectory, a.directoryBusy, a.directoryError = path, busy, ""
	if err != nil {
		a.directoryError = err.Error()
	}
}

// Arknights channels share one page; the borderless pill control selects one.
var arknightsChannels = []string{"arknights", "arknights-bilibili"}

func (a *App) OnSelectChannel(fn func(string)) { a.onSelectChannel = fn }

func (a *App) SetChannelSaveError(err error) {
	a.channelSaveError = ""
	if err != nil {
		a.channelSaveError = err.Error()
	}
}

// SetArknightsChannel restores a saved channel; unknown values select official.
func (a *App) SetArknightsChannel(game string) {
	previous := a.selectedGame()
	a.arknightsChannel = 0
	for i, channel := range arknightsChannels {
		if channel == game {
			a.arknightsChannel = i
		}
	}
	if previous != a.selectedGame() {
		a.dismissUninstall(previous)
	}
}

// SelectedGame is the game whose download and launch state the page shows.
func (a *App) SelectedGame() string { return a.selectedGame() }

func (a *App) selectedGame() string {
	switch a.page {
	case arknights:
		return arknightsChannels[max(0, min(a.arknightsChannel, len(arknightsChannels)-1))]
	case endfield:
		return "endfield"
	default:
		return ""
	}
}

func (a *App) channelPill(c *ui.Context) {
	segmentedControl(c, "arknights-channel", a.arknightsChannel, swatchSize, space3, false, []segmentedOption{
		{key: "channel-official", label: "官服"},
		{key: "channel-bilibili", label: "B 服"},
	}, func(idx int, _ bool) {
		if idx < 0 || idx >= len(arknightsChannels) || idx == a.arknightsChannel {
			return
		}
		a.SetArknightsChannel(arknightsChannels[idx])
		if a.onSelectChannel != nil {
			a.onSelectChannel(a.selectedGame())
		}
	})
}

func (a *App) downloadDetails(c *ui.Context) {
	t := c.Theme()
	game := a.selectedGame()
	s := a.downloads[game]
	status := ""
	switch s.Stage {
	case "loading-record":
		status = "读取下载记录"
	case "checking":
		status = "获取下载信息"
	case "preparing":
		status = "检查下载目录"
	case "downloading":
		status = "正在下载"
	case "extracting":
		status = "正在解压"
	case "verifying":
		status = "正在校验"
	case "pausing":
		status = "正在暂停"
	case "paused":
		status = "下载已暂停"
	case "failed":
		status = "下载失败"
	}
	if s.Updating {
		switch s.Stage {
		case "downloading":
			status = "正在下载更新"
		case "extracting":
			status = "正在安装更新"
			if s.Differential {
				status = "正在应用差分更新"
			}
		case "verifying":
			status = "正在校验更新"
		case "paused":
			status = "更新已暂停"
		}
	}
	hasError := s.Error != "" || s.Stage == "failed"
	hasStatus := !hasError && status != ""
	hasReady := s.Stage == "ready"
	hasProgress := (s.Stage == "downloading" || s.Stage == "extracting" || s.Stage == "verifying" || s.Stage == "paused" || s.Stage == "pausing") && s.TotalBytes > 0
	if !hasError && !hasStatus && !hasReady && !hasProgress {
		return
	}

	details := ui.Column(c.Key("download-details-" + game)).FillWidth().Gap(0).
		Transition(cardBlockTransition(c))
	mounted := ui.Local(details, "mounted", func() bool { return false })
	wasMounted := *mounted
	details.Children(func() {
		cardRevealRow(c, details, wasMounted, "download-status-"+game, hasError || hasStatus, 0, 0, false, func() {
			if hasError {
				label := "下载失败"
				if s.Updating {
					label = "更新失败，当前版本已保留"
				}
				failure := ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).TextColor(t.Danger)
				tooltip(c, failure, s.Error)
			} else if hasStatus {
				ui.Text(c, status).FontSize(fontBody).FontWeight(weightMedium).TextColor(t.Text)
			}
		})
		topGap := float32(0)
		if hasError || hasStatus {
			topGap = space3
		}
		cardRevealRow(c, details, wasMounted, "download-ready-"+game, hasReady, topGap, 0, false, func() {
			ui.Column(c).FillWidth().Gap(space2).Children(func() {
				if s.Updating {
					mode := "完整更新"
					if s.Differential {
						mode = "差分更新"
					}
					ui.Text(c, mode).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
				}
				ui.Row(c).FillWidth().Gap(space4).Children(func() {
					ui.Text(c, "下载 "+formatBytes(s.TotalBytes)).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
					ui.Text(c, "所需空间 "+formatBytes(s.RequiredBytes)).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
				})
			})
		})
		cardRevealRow(c, details, wasMounted, "download-progress-block-"+game, hasProgress, topGap, 0, false, func() {
			ui.Column(c).FillWidth().Gap(space2).Children(func() {
				ratio := max(0, min(1, float64(s.DoneBytes)/float64(s.TotalBytes)))
				ui.Progress(c.Key("download-progress"), ratio).FillWidth().Label(status)
				ui.Row(c).FillWidth().Gap(space4).Children(func() {
					ui.Text(c, fmt.Sprintf("%.1f%%", ratio*100)).FontSize(fontBody).FontWeight(weightMedium).TextColor(accentInkColor(t.Accent, t.Dark))
					ui.Text(c, "剩余 "+formatBytes(max(0, s.TotalBytes-s.DoneBytes))).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
					ui.Spacer(c).PassThrough()
					if s.Stage == "downloading" && s.BytesPerSecond > 0 {
						ui.Text(c, formatBytes(int64(s.BytesPerSecond))+"/s").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.TextMuted)
					}
				})
			})
		})
	})
	*mounted = true
}

func (a *App) downloadButton(c *ui.Context) {
	game := a.selectedGame()
	s := a.downloads[game]
	label, disabled := "下载游戏", a.onDownload == nil || a.directoryBusy
	if a.downloadDirectory == "" {
		label, disabled = "选择下载目录", false
	} else {
		switch s.Stage {
		case "loading-record":
			label, disabled = "读取记录中", true
		case "checking", "preparing", "downloading", "extracting", "verifying":
			label = "暂停"
		case "ready":
			label = "开始下载"
			if s.Updating {
				label = "开始更新"
			}
		case "paused":
			label = "继续下载"
			if s.Updating {
				label = "继续更新"
			}
		case "pausing":
			label, disabled = "正在暂停", true
		case "failed":
			label = "重试"
		case "completed":
			label, disabled = "打开目录", a.onOpenDownload == nil
		}
	}
	if s.Updating && a.GameBusy(game) {
		label, disabled = "游戏运行中", true
	}
	button := ui.ButtonBase(c.Key("download-action")).Height(actionButtonHeight).Padding(0, space6).
		Label(label).Disabled(disabled).Transition(actionButtonReflowTransition(c)).OnClick(func() {
		if a.downloadDirectory == "" {
			a.navigate(settings)
		} else if s.Stage == "completed" {
			a.onOpenDownload(game)
		} else {
			a.onDownload(game)
		}
	})
	a.buttonFeedback(button, c.Theme(), false, true)
	button.Children(func() { ui.Text(c, label).FontSize(fontBodyLg).FontWeight(weightMedium).SingleLine() })
}

func (a *App) fullUpdateButton(c *ui.Context, secondaryOpacity float32) {
	game := a.selectedGame()
	s := a.downloads[game]
	if !s.Updating || !s.Differential || (s.Stage != "ready" && s.Stage != "failed") {
		return
	}
	button := ui.ButtonBase(c.Key("full-game-update")).Height(actionButtonHeight).Padding(0, space4).
		Label("改用完整更新").Opacity(secondaryOpacity).
		Disabled(a.onFullUpdate == nil || a.directoryBusy || a.GameBusy(game)).
		Transition(actionButtonEnterExitTransition(c)).
		OnClick(func() { a.onFullUpdate(game) })
	a.buttonFeedback(button, c.Theme(), false, false)
	button.Children(func() { ui.Text(c, "改用完整更新").FontSize(fontBody).FontWeight(weightMedium).SingleLine() })
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n), "B"
	for _, suffix = range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}

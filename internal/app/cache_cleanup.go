package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

type CacheCleanupStage string

const (
	CacheCleanupIdle    CacheCleanupStage = ""
	CacheCleanupRunning CacheCleanupStage = "running"
	CacheCleanupDone    CacheCleanupStage = "done"
	CacheCleanupFailed  CacheCleanupStage = "failed"
)

// CacheCleanupState is presentation data, published only on the UI thread.
type CacheCleanupState struct {
	Stage       CacheCleanupStage
	Removed     int
	FreedBytes  int64
	SkippedBusy bool
	Error       string
}

func (a *App) OnCleanCache(fn func())                  { a.onCleanCache = fn }
func (a *App) SetCacheCleanup(state CacheCleanupState) { a.cacheCleanup = state }

func (a *App) cacheCleanupSettings(c *ui.Context) {
	t := c.Theme()
	s := a.cacheCleanup
	message, color := cacheCleanupMessage(s, t)
	tip := message
	if s.Stage == CacheCleanupFailed && s.Error != "" {
		tip = s.Error
	}
	label := "清理缓存"
	if s.Stage == CacheCleanupRunning {
		label = "清理中…"
	}
	disabled := s.Stage == CacheCleanupRunning || a.downloadDirectory == "" || a.directoryBusy || a.onCleanCache == nil
	a.settingsRow(c, "cache-cleanup-settings", "下载缓存", func() {
		text := ui.Text(c, message).FillWidth().SingleLine().
			FontSize(fontBody).FontWeight(weightRegular).TextColor(color)
		tooltip(c, text, tip)
	}, func() {
		button := ui.ButtonBase(c.Key("clean-cache")).Height(settingsButtonHeight).Padding(0, space4).
			Gap(space2).Shrink(0).Label(label).Disabled(disabled).OnClick(func() { a.onCleanCache() })
		a.buttonFeedbackStyle(button, t, buttonStyle{radius: radiusSmall})
		button.Children(func() {
			reicon(c, uninstallIcon)
			ui.Text(c, label).FontSize(fontBody).FontWeight(weightMedium).SingleLine()
		})
	}, nil)
}

func cacheCleanupMessage(s CacheCleanupState, t *ui.Theme) (string, ui.Color) {
	switch s.Stage {
	case CacheCleanupRunning:
		return "正在清理下载缓存…", t.TextMuted
	case CacheCleanupDone:
		switch {
		case s.Removed > 0 && !s.SkippedBusy:
			return fmt.Sprintf("已清理 %d 个缓存文件，释放 %s", s.Removed, formatBytes(s.FreedBytes)), t.Text
		case s.Removed > 0 && s.SkippedBusy:
			return fmt.Sprintf("已清理 %d 个文件，释放 %s，部分渠道正忙已跳过", s.Removed, formatBytes(s.FreedBytes)), t.Text
		case s.SkippedBusy:
			return "暂无可清理缓存，部分渠道正忙已跳过", t.TextMuted
		default:
			return "暂无可清理的下载缓存", t.TextMuted
		}
	case CacheCleanupFailed:
		if s.Removed > 0 {
			return fmt.Sprintf("已清理 %d 个文件，释放 %s，部分清理失败", s.Removed, formatBytes(s.FreedBytes)), t.Danger
		}
		return "清理缓存失败", t.Danger
	default:
		return "清理安装和更新遗留的下载缓存，不影响游戏与存档", t.TextMuted
	}
}

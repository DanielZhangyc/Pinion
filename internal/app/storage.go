package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"pinion/internal/download"

	"github.com/egoist/mygo/ui"
)

var storageChannels = [...]struct {
	game download.GameID
	name string
}{
	{download.Arknights, "明日方舟（官服）"},
	{download.ArknightsBilibili, "明日方舟（B 服）"},
	{download.Endfield, "明日方舟：终末地"},
}

const storageBusy = "下载、更新或游戏运行中，暂不可清理"

type storagePanel struct {
	start            func(*download.StorageSnapshot, []download.GameID) context.CancelFunc
	open, confirming bool
	cancel           context.CancelFunc
	snapshot         *download.StorageSnapshot
	selected         [len(storageChannels)]bool
	results          map[download.GameID]download.CleanupResult
}

func (a *App) OnStorage(fn func(*download.StorageSnapshot, []download.GameID) context.CancelFunc) {
	a.storage.start = fn
}

func (a *App) closeStorage() {
	if a.storage.cancel != nil {
		a.storage.cancel()
	}
	a.storage = storagePanel{start: a.storage.start}
}

func (a *App) SetStorage(snapshot *download.StorageSnapshot, results map[download.GameID]download.CleanupResult) {
	a.storage = storagePanel{start: a.storage.start, open: true, snapshot: snapshot, results: results}
}

func (a *App) scanStorage() {
	s := &a.storage
	if s.cancel != nil || a.directoryBusy || a.page != settings {
		return
	}
	a.SetStorage(nil, nil)
	s.cancel = s.start(nil, nil)
}

func storageSize(n int64, unknown bool) string {
	if unknown {
		return "未知"
	}
	return formatBytes(n)
}

func (a *App) storageSettings(c *ui.Context) {
	s, t := &a.storage, c.Theme()
	label, summary := "展开", "按需查看 Pinion 数据占用与下载缓存"
	action := a.scanStorage
	if s.open {
		label, summary, action = "收起", "仅统计 Pinion 数据，不删除游戏、存档或进行中的下载", a.closeStorage
	}
	a.settingsRow(c, "storage", "存储空间", func() {
		ui.Text(c, summary).FillWidth().FontSize(fontBody).TextColor(t.TextMuted)
	}, func() {
		a.runtimeButton(c, "storage-toggle", label, false, a.directoryBusy || s.start == nil, action)
	}, nil)
	if !s.open {
		return
	}
	panel := ui.Column(c.Key("storage-details")).FillWidth().Gap(space3)
	if a.downloadDirectory != "" {
		panel.MinHeight(320)
	}
	panel.Children(func() {
		snap := s.snapshot
		if snap == nil {
			if s.cancel != nil {
				ui.Text(c, "正在扫描存储空间…").FontSize(fontBody).TextColor(t.TextMuted)
				return
			}
			ui.Text(c, "扫描存储空间失败").FontSize(fontBody).TextColor(t.Danger)
			s.feedback(c)
			a.runtimeButton(c, "storage-retry", "重试", false, false, a.scanStorage)
			return
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(space3).Children(func() {
			ui.Text(c, "Pinion 数据总占用").FontSize(fontBodyLg).FontWeight(weightMedium)
			ui.Text(c, storageSize(snap.TotalBytes, snap.Partial)).FontSize(fontTitle).FontWeight(weightSemibold)
			ui.Spacer(c)
			a.runtimeButton(c, "storage-refresh", "刷新", false, s.cancel != nil || s.confirming, a.scanStorage)
		})
		ui.Row(c).FillWidth().Gap(space6).Children(func() {
			storageMetric(c, "共享运行环境", snap.RuntimeBytes, snap.RuntimeErr)
			storageMetric(c, "其他应用数据", snap.AppBytes, snap.AppErr)
		})
		readFailed := snap.RuntimeErr != nil || snap.AppErr != nil
		for _, u := range snap.Channels {
			if u.Err != nil && !errors.Is(u.Err, download.ErrStorageBusy) {
				readFailed = true
			}
		}
		if readFailed {
			ui.Text(c, "部分目录读取失败，已显示其余统计").FontSize(fontBody).TextColor(t.Warning)
		}
		if a.downloadDirectory == "" {
			ui.Text(c, "未选择游戏下载目录，仅显示共享运行环境与应用数据").FontSize(fontBody).TextColor(t.TextMuted)
			return
		}
		a.storageSelection(c)
		s.feedback(c)
	})
}

func storageMetric(c *ui.Context, label string, n int64, err error) {
	ui.Row(c).Grow(1).Gap(space2).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fontBody).TextColor(c.Theme().TextMuted)
		ui.Text(c, storageSize(n, err != nil)).FontSize(fontBody).FontWeight(weightMedium)
	})
}

func (a *App) storageSelection(c *ui.Context) {
	s, t := &a.storage, c.Theme()
	var games []download.GameID
	var targets []string
	var size int64
	var eligible [len(storageChannels)]bool
	count := 0
	known := true
	for i, channel := range storageChannels {
		u := s.snapshot.Channels[channel.game]
		eligible[i] = u.Err == nil && u.Volumes > 0
		if eligible[i] {
			count++
			if s.selected[i] {
				games = append(games, channel.game)
				targets = append(targets, channel.name)
				size += u.EstimatedBytes
				known = known && u.EstimateKnown
			}
		}
		status, color := "无可清理分卷", t.TextMuted
		switch {
		case errors.Is(u.Err, download.ErrStorageBusy):
			status, color = storageBusy, t.Warning
		case u.Err != nil:
			status, color = "未知", t.Warning
		case eligible[i] && u.EstimateKnown:
			status, color = "可清理 · 预计释放 "+formatBytes(u.EstimatedBytes), t.Text
		case eligible[i]:
			status, color = "可清理 · 释放量未知", t.Text
		}
		ui.Column(c.Key(string(channel.game))).FillWidth().Gap(space1).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(space2).Children(func() {
				ui.Checkbox(c.Key("choose"), &s.selected[i], channel.name).Label(channel.name).
					Disabled(!eligible[i] || s.confirming || s.cancel != nil)
				ui.Spacer(c)
				ui.Text(c, status).FontSize(fontBody).TextColor(color)
			})
			ui.Row(c).FillWidth().Gap(space3).Children(func() {
				storageMetric(c, "游戏文件", u.GameBytes, u.Err)
				storageMetric(c, "已完成下载缓存", u.CompletedBytes, u.Err)
				storageMetric(c, "其他下载数据", u.OtherBytes, u.Err)
			})
		})
	}
	if s.cancel != nil {
		ui.Text(c, "正在清理已完成下载缓存…").FontSize(fontBody).TextColor(t.TextMuted)
		return
	}
	if count == 0 {
		if !s.snapshot.Partial {
			ui.Text(c, "暂无可清理的已完成下载缓存").FontSize(fontBody).TextColor(t.TextMuted)
		}
		return
	}
	if s.confirming {
		body := "将清理 " + strings.Join(targets, "、") + " 的已完成下载分卷，预计释放量未知。不会删除游戏本体、存档或进行中的下载。"
		if known {
			body = "将清理 " + strings.Join(targets, "、") + " 的已完成下载分卷，预计可释放 " + formatBytes(size) + "。不会删除游戏本体、存档或进行中的下载。"
		}
		ui.Text(c, "确认清理下载缓存").FontWeight(weightSemibold).FontSize(fontBodyLg)
		ui.Text(c, body).FillWidth().FontSize(fontBody)
		ui.Row(c.Key("storage-confirmation")).FillWidth().Gap(space2).Children(func() {
			ui.Spacer(c)
			a.runtimeButton(c, "storage-cancel", "取消", false, false, func() { s.confirming = false })
			a.runtimeButton(c, "storage-confirm", "确认清理", true, false, func() {
				if s.confirming && s.cancel == nil {
					s.confirming = false
					s.cancel = s.start(s.snapshot, games)
				}
			})
		})
		return
	}
	ui.Row(c.Key("storage-actions")).FillWidth().Gap(space2).AlignItems(ui.Center).Children(func() {
		all, label := len(games) == count, "全选"
		if all {
			label = "取消全选"
		}
		a.runtimeButton(c, "storage-all", label, false, false, func() {
			for i := range eligible {
				s.selected[i] = eligible[i] && !all
			}
		})
		ui.Spacer(c)
		summary := fmt.Sprintf("已选 %d 项，释放量未知", len(games))
		if known {
			summary = fmt.Sprintf("已选 %d 项，预计释放 %s", len(games), formatBytes(size))
		}
		ui.Text(c, summary).FontSize(fontBody).TextColor(t.TextMuted)
		a.runtimeButton(c, "storage-clean", "清理所选", true, len(games) == 0, func() {
			s.results = nil
			s.confirming = true
		})
	})
}

func (s *storagePanel) feedback(c *ui.Context) {
	if len(s.results) == 0 {
		return
	}
	removed, remaining := 0, 0
	var busy, changed, failed bool
	for _, r := range s.results {
		removed += r.Removed
		remaining += r.Remaining
		switch {
		case errors.Is(r.Err, download.ErrStorageBusy):
			busy = true
		case errors.Is(r.Err, download.ErrStorageChanged) && s.snapshot != nil:
			changed = true
		case r.Err != nil:
			failed = true
		}
	}
	t := c.Theme()
	switch {
	case removed > 0 && remaining > 0:
		ui.Text(c, fmt.Sprintf("已清理 %d 个分卷，%d 个未清理，可重新选择后清理", removed, remaining)).FillWidth().FontSize(fontBody).TextColor(t.Warning)
	case failed:
		ui.Text(c, "清理失败，请重新选择后清理").FontSize(fontBody).TextColor(t.Danger)
	case !busy && !changed:
		ui.Text(c, fmt.Sprintf("已清理 %d 个分卷", removed)).FontSize(fontBody).TextColor(t.Success)
	}
	if busy && s.snapshot == nil {
		ui.Text(c, storageBusy).FontSize(fontBody).TextColor(t.Warning)
	}
	if changed {
		ui.Text(c, "下载缓存已变化，已重新扫描，请重新确认").FontSize(fontBody).TextColor(t.Warning)
	}
}

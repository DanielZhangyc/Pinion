package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// GameUpdateState keeps a network check separate from the usable installation.
type GameUpdateState struct {
	Stage, InstalledVersion, LatestVersion, Error string
	ActionError                                   string
}

func (a *App) SetGameUpdate(game string, state GameUpdateState) {
	a.gameUpdates[game] = state
}

func (a *App) gameUpdateDetails(c *ui.Context) {
	game := a.selectedGame()
	col := ui.Column(c.Key("game-updates-" + game)).FillWidth().Gap(0)
	mounted := ui.Local(col, "mounted", func() bool { return false })
	wasMounted := *mounted
	col.Children(func() {
		a.gameUpdateDetailsIn(c, col, wasMounted)
	})
	*mounted = true
}

func (a *App) gameUpdateDetailsIn(c *ui.Context, parent ui.Element, parentMounted bool) {
	game := a.selectedGame()
	s := a.gameUpdates[game]
	t := c.Theme()
	cardRevealRow(c, parent, parentMounted, "game-update-available-"+game, s.Stage == "available", 0, space3, false, func() {
		ui.Text(c, fmt.Sprintf("发现游戏更新 %s", s.LatestVersion)).FontSize(fontBody).FontWeight(weightMedium).TextColor(accentInkColor(t.Accent, t.Dark))
	})
	cardRevealRow(c, parent, parentMounted, "game-update-error-"+game, s.Error != "", 0, space3, false, func() {
		failure := ui.Text(c, "检查游戏更新失败").FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
		tooltip(c, failure, s.Error)
	})
	cardRevealRow(c, parent, parentMounted, "game-update-action-error-"+game, s.ActionError != "", 0, space3, false, func() {
		ui.Text(c, s.ActionError).FontSize(fontBody).FontWeight(weightRegular).TextColor(t.Danger)
	})
}

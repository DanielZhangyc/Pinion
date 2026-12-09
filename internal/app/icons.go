package app

import (
	_ "embed"

	"github.com/egoist/mygo/ui"
)

const (
	iconFrameSize = 24
	iconGlyphSize = 18
)

//go:embed icons/arknights.svg
var arknightsSVG []byte

//go:embed icons/endfield.svg
var endfieldSVG []byte

//go:embed icons/settings.svg
var settingsSVG []byte

//go:embed icons/sidebar.svg
var sidebarSVG []byte

//go:embed icons/pause.svg
var pauseSVG []byte

//go:embed icons/play.svg
var playSVG []byte

//go:embed icons/more.svg
var moreSVG []byte

//go:embed icons/chevron-right.svg
var chevronRightSVG []byte

//go:embed icons/check.svg
var checkSVG []byte

//go:embed icons/folder.svg
var folderSVG []byte

//go:embed icons/monitor.svg
var monitorSVG []byte

//go:embed icons/cpu.svg
var cpuSVG []byte

//go:embed icons/layer.svg
var layerSVG []byte

//go:embed icons/document.svg
var documentSVG []byte

//go:embed icons/refresh.svg
var refreshSVG []byte

var (
	arknightsIcon    = ui.MustParseSVG(arknightsSVG)
	endfieldIcon     = ui.MustParseSVG(endfieldSVG)
	settingsIcon     = ui.MustParseSVG(settingsSVG)
	sidebarIcon      = ui.MustParseSVG(sidebarSVG)
	pauseIcon        = ui.MustParseSVG(pauseSVG)
	playIcon         = ui.MustParseSVG(playSVG)
	moreIcon         = ui.MustParseSVG(moreSVG)
	chevronRightIcon = ui.MustParseSVG(chevronRightSVG)
	checkIcon        = ui.MustParseSVG(checkSVG)
	folderIcon       = ui.MustParseSVG(folderSVG)
	monitorIcon      = ui.MustParseSVG(monitorSVG)
	cpuIcon          = ui.MustParseSVG(cpuSVG)
	layerIcon        = ui.MustParseSVG(layerSVG)
	documentIcon     = ui.MustParseSVG(documentSVG)
	refreshIcon      = ui.MustParseSVG(refreshSVG)
)

// reicon renders an 18px icon centered inside a 24px × 24px transparent frame.
func reicon(c *ui.Context, icon *ui.SVG) ui.Element {
	return ui.Box(c).Size(iconFrameSize, iconFrameSize).Center().Shrink(0).Children(func() {
		ui.Icon(c, icon).Size(iconGlyphSize, iconGlyphSize)
	})
}

// reiconColored renders an 18px icon in color inside a 24px × 24px transparent frame.
func reiconColored(c *ui.Context, icon *ui.SVG, color ui.Color) ui.Element {
	return ui.Box(c).Size(iconFrameSize, iconFrameSize).Center().Shrink(0).TextColor(color).Children(func() {
		ui.Icon(c, icon).Size(iconGlyphSize, iconGlyphSize)
	})
}

// reiconTransition renders an 18px icon inside a 24px × 24px transparent frame with a content transition.
func reiconTransition(c *ui.Context, key string, icon *ui.SVG, anim ui.Animation) ui.Element {
	return ui.Box(c).Size(iconFrameSize, iconFrameSize).Center().Shrink(0).Children(func() {
		ui.Icon(c.Key(key), icon).Size(iconGlyphSize, iconGlyphSize).
			ContentTransition(ui.ContentTransition{Animation: &anim})
	})
}

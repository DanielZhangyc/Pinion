package app

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	// Strict 4px spacing grid (multiples of 4 only).
	space1  = 4
	space2  = 8
	space3  = 12
	space4  = 16
	space5  = 20
	space6  = 24
	space8  = 32
	space10 = 40
	space12 = 48

	// Typography scale: titles 18px (600/700), body 16px or 14px (400/500).
	fontBody   = 14
	fontBodyLg = 16
	fontTitle  = 18

	weightRegular  = 400
	weightMedium   = 500
	weightSemibold = 600
	weightBold     = 700

	// Corner radius scale strictly within [8, 40] by component size and hierarchy.
	radiusSmall  = 8
	radiusMedium = 12
	radiusLarge  = 20
	radiusPanel  = 28
	radiusModal  = 36

	panelInset  = space6
	panelRadius = radiusPanel

	defaultAccentHex   = "#0071e3"
	arknightsAccentHex = "#18d1ff"
	endfieldAccentHex  = "#fffa00"
	accentModeAuto     = "auto"
)

type accentPreset struct {
	key     string
	name    string
	tooltip string
	hex     string
	color   ui.Color
}

var accentPresets = []accentPreset{
	{key: "arknights", name: "方舟青", tooltip: "明日方舟 · 方舟青", hex: arknightsAccentHex, color: ui.Hex(arknightsAccentHex)},
	{key: "endfield", name: "终末地黄", tooltip: "终末地 · 终末地黄", hex: endfieldAccentHex, color: ui.Hex(endfieldAccentHex)},
	{key: "apple-blue", name: "蔚蓝", tooltip: "蔚蓝", hex: defaultAccentHex, color: ui.Hex(defaultAccentHex)},
	{key: "pine", name: "松青", tooltip: "松青", hex: "#1f7a5a", color: ui.Hex("#1f7a5a")},
	{key: "crimson", name: "绯红", tooltip: "绯红", hex: "#c93b47", color: ui.Hex("#c93b47")},
	{key: "graphite", name: "石墨", tooltip: "石墨", hex: "#2c2c2e", color: ui.Hex("#2c2c2e")},
}

type palette struct {
	ui.Theme
	sidebar, cardPanel, menuSurface, itemActive ui.Color
	segTrack, segThumb, segThumbBorder          ui.Color
}

func formatHexColor(c ui.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

func parseAccentHex(raw string) (ui.Color, bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 7 || s[0] != '#' {
		return ui.Color{}, false
	}
	var rgb [3]uint8
	for i := range 3 {
		hi, ok1 := hexNibble(s[1+i*2])
		lo, ok2 := hexNibble(s[2+i*2])
		if !ok1 || !ok2 {
			return ui.Color{}, false
		}
		rgb[i] = hi<<4 | lo
	}
	return ui.RGB(rgb[0], rgb[1], rgb[2]), true
}

func hexNibble(b byte) (uint8, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func relativeLuminance(c ui.Color) float64 {
	lin := func(u uint8) float64 {
		v := float64(u) / 255.0
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func accentDerived(raw ui.Color, dark bool) (accent, hover, pressed, text ui.Color) {
	if raw.A == 0 {
		raw = ui.Hex(defaultAccentHex)
	}
	accent = ui.RGB(raw.R, raw.G, raw.B)
	lum := relativeLuminance(accent)

	// In dark mode, lift near-black accents (such as Graphite) so primary actions
	// remain distinct from dark panel surfaces.
	if dark && lum < 0.045 {
		accent = ui.Hex("#e5e5ea")
		lum = relativeLuminance(accent)
	}

	if lum > 0.34 {
		text = ui.Hex("#181818")
		hover = accent.Mix(ui.Hex("#181818"), .08)
		pressed = accent.Mix(ui.Hex("#181818"), .16)
	} else {
		text = ui.Hex("#ffffff")
		if dark {
			hover = accent.Mix(ui.Hex("#ffffff"), .12)
			pressed = accent.Mix(ui.Hex("#000000"), .12)
		} else if lum < 0.045 {
			hover = accent.Mix(ui.Hex("#ffffff"), .12)
			pressed = accent.Mix(ui.Hex("#000000"), .18)
		} else {
			hover = accent.Mix(ui.Hex("#000000"), .12)
			pressed = accent.Mix(ui.Hex("#000000"), .22)
		}
	}
	return accent, hover, pressed, text
}

// accentInkColor returns a legible foreground ink derived from accent for inline
// text and checkmarks on light or dark neutral surfaces (e.g. darkening Endfield
// #fffa00 or Arknights #18d1ff on light #ffffff cards to keep >= 4.5:1 contrast).
func accentInkColor(accent ui.Color, dark bool) ui.Color {
	if dark {
		if relativeLuminance(accent) < 0.045 {
			return ui.Hex("#e5e5ea")
		}
		return accent
	}
	if relativeLuminance(accent) <= 0.24 {
		return accent
	}
	for step := 1; step <= 18; step++ {
		cand := accent.Mix(ui.Hex("#181818"), float32(step)*0.05)
		if relativeLuminance(cand) <= 0.18 {
			return cand
		}
	}
	return ui.Hex("#181818")
}

func accentPresetName(c ui.Color) string {
	hex := formatHexColor(c)
	for _, p := range accentPresets {
		if p.hex == hex {
			return p.name
		}
	}
	return strings.ToUpper(hex)
}

// applePalette builds a minimalist monochrome palette (90% neutral black/white/gray)
// paired with one restrained accent color for primary actions and key progress data.
func applePalette(base ui.Theme) palette {
	return applePaletteWithAccent(base, ui.Hex(defaultAccentHex))
}

func applePaletteWithAccent(base ui.Theme, rawAccent ui.Color) palette {
	accent, accentHover, accentPressed, accentText := accentDerived(rawAccent, base.Dark)

	if base.Dark {
		base.Background = ui.Hex("#121214")
		base.Surface = ui.Hex("#26262a")
		base.SurfaceHover = ui.Hex("#303036")
		base.SurfacePressed = ui.Hex("#3a3a42")
		base.Border = ui.Hex("#3a3a42")
		base.Text = ui.Hex("#f5f5f7")
		base.TextMuted = ui.Hex("#9a9aa0")
		base.Accent, base.AccentHover, base.AccentPressed = accent, accentHover, accentPressed
		base.AccentText = accentText
		base.Danger = ui.Hex("#eb6a6a")
		base.Warning = ui.Hex("#d9a23b")
		base.Success = ui.Hex("#47b881")
		base.Selection = accent.Alpha(.28)
		base.Focus = accent.Alpha(.65)
		base.Inverse, base.InverseText = ui.Hex("#f5f5f7"), ui.Hex("#181818")
		base.Scrollbar = ui.Hex("#ffffff").Alpha(.24)
		base.FontSize, base.Font, base.Radius, base.Spacing = fontBody, globalFontFamily, radiusMedium, space1
		return palette{
			Theme:          base,
			sidebar:        ui.Hex("#1a1a1d"),
			cardPanel:      ui.Hex("#1c1c1f"),
			menuSurface:    ui.Hex("#242428"),
			itemActive:     ui.Hex("#2e2e34"),
			segTrack:       ui.Hex("#26262a"),
			segThumb:       ui.Hex("#3a3a42"),
			segThumbBorder: ui.Hex("#ffffff").Alpha(.08),
		}
	}

	// Light appearance: Apple minimalist white/gray canvas with exact #181818 and #6A6A6A text.
	base.Background = ui.Hex("#ffffff")
	base.Surface = ui.Hex("#f5f5f7")
	base.SurfaceHover = ui.Hex("#ebebef")
	base.SurfacePressed = ui.Hex("#e0e0e6")
	base.Border = ui.Hex("#e0e0e6")
	base.Text = ui.Hex("#181818")
	base.TextMuted = ui.Hex("#6a6a6a")
	base.Accent, base.AccentHover, base.AccentPressed = accent, accentHover, accentPressed
	base.AccentText = accentText
	base.Danger = ui.Hex("#c93b3b")
	base.Warning = ui.Hex("#9a6700")
	base.Success = ui.Hex("#227a4b")
	base.Selection = accent.Alpha(.18)
	base.Focus = accent.Alpha(.55)
	base.Inverse, base.InverseText = ui.Hex("#181818"), ui.Hex("#ffffff")
	base.Scrollbar = ui.Hex("#181818").Alpha(.22)
	base.FontSize, base.Font, base.Radius, base.Spacing = fontBody, globalFontFamily, radiusMedium, space1
	return palette{
		Theme:          base,
		sidebar:        ui.Hex("#f5f5f7"),
		cardPanel:      ui.Hex("#ffffff"),
		menuSurface:    ui.Hex("#f5f5f7"),
		itemActive:     ui.Hex("#e6e6eb"),
		segTrack:       ui.Hex("#f2f2f5"),
		segThumb:       ui.Hex("#ffffff"),
		segThumbBorder: ui.Hex("#181818").Alpha(.07),
	}
}

func (a *App) activeAccentColor() ui.Color {
	if a.accentAuto {
		switch a.page {
		case arknights:
			return ui.Hex(arknightsAccentHex)
		case endfield:
			return ui.Hex(endfieldAccentHex)
		default:
			return ui.Hex(defaultAccentHex)
		}
	}
	return a.accentColor
}

func (a *App) palette(base ui.Theme) palette {
	return applePaletteWithAccent(base, a.activeAccentColor())
}

// mixColorPremul blends two colors with premultiplied alpha so fading from
// transparent preserves the target hue without darkening mid-transition.
func mixColorPremul(a, b ui.Color, t float32) ui.Color {
	t = max(0, min(t, 1))
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	aa, ba := float32(a.A)/255, float32(b.A)/255
	alpha := aa + (ba-aa)*t
	if alpha <= 0 {
		return ui.Transparent
	}
	ch := func(x, y uint8) uint8 {
		v := (float32(x)*aa*(1-t) + float32(y)*ba*t) / alpha
		return uint8(max(0, min(255, v+0.5)))
	}
	return ui.Color{
		R: ch(a.R, b.R),
		G: ch(a.G, b.G),
		B: ch(a.B, b.B),
		A: uint8(max(0, min(255, alpha*255+0.5))),
	}
}

// TooltipBase retains native focus and accessibility behavior with borderless
// monochrome styling on the 4px spacing grid.
func tooltip(c *ui.Context, anchor ui.Element, text string) {
	if text == "" {
		return
	}
	anchor.Description(text)
	t := c.Theme()
	ui.TooltipBase(c, anchor, func(tip ui.Element) {
		tip.MaxWidth(360).Padding(space2, space3).Radius(radiusSmall).
			Background(t.Inverse).TextColor(t.InverseText).
			AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, space2, 0).
			Children(func() { ui.Text(c, text).FontSize(fontBody).FontWeight(weightRegular) })
	})
}

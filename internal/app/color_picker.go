package app

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type hsvColor struct {
	h, s, v float64
}

func rgbToHSV(c ui.Color) hsvColor {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi := max(r, max(g, b))
	lo := min(r, min(g, b))
	d := hi - lo
	var h float64
	switch {
	case d == 0:
	case hi == r:
		h = 60 * math.Mod((g-b)/d, 6)
	case hi == g:
		h = 60 * ((b-r)/d + 2)
	default:
		h = 60 * ((r-g)/d + 4)
	}
	if h < 0 {
		h += 360
	}
	s := 0.0
	if hi > 0 {
		s = d / hi
	}
	return hsvColor{h: h, s: s, v: hi}
}

func (x hsvColor) rgb() ui.Color {
	c := x.v * x.s
	h := math.Mod(x.h, 360) / 60
	y := c * (1 - math.Abs(math.Mod(h, 2)-1))
	var r, g, b float64
	switch {
	case h < 1:
		r, g = c, y
	case h < 2:
		r, g = y, c
	case h < 3:
		g, b = c, y
	case h < 4:
		g, b = y, c
	case h < 5:
		r, b = y, c
	default:
		r, b = c, y
	}
	m := x.v - c
	toByte := func(v float64) uint8 {
		return uint8(math.Round(max(0, min(1, v)) * 255))
	}
	return ui.RGB(toByte(r+m), toByte(g+m), toByte(b+m))
}

type accentPickerState struct {
	hsv      hsvColor
	last     ui.Color
	hex      string
	dragging bool
}

// accentColorPicker composes MyGo's native SliderBase, TextInput, and Painter primitives
// into an opaque-only (#RRGGBB) color picker without an unused opacity channel and with
// single-clip rounded SV rendering (eliminating two-pass anti-aliasing corner fringes).
func (a *App) accentColorPicker(c *ui.Context) {
	t := c.Theme()
	panel := ui.Column(c.Key("accent-color-picker")).Width(240).Shrink(0).Gap(space3)
	active := a.activeAccentColor()
	curOpaque := ui.RGB(active.R, active.G, active.B)
	st := ui.Local(panel, "hsv-state", func() accentPickerState {
		return accentPickerState{
			hsv:  rgbToHSV(curOpaque),
			last: curOpaque,
			hex:  formatHexColor(curOpaque),
		}
	})
	if curOpaque != st.last {
		st.hsv = rgbToHSV(curOpaque)
		st.last = curOpaque
		st.hex = formatHexColor(curOpaque)
	}

	commit := func(next hsvColor, preserveHex bool) {
		next.h = math.Mod(next.h, 360)
		if next.h < 0 {
			next.h += 360
		}
		next.s = max(0, min(1, next.s))
		next.v = max(0, min(1, next.v))
		st.hsv = next
		rgb := next.rgb()
		st.last = rgb
		if !preserveHex {
			st.hex = formatHexColor(rgb)
		}
		if rgb != curOpaque {
			a.applyAccentColor(rgb)
			curOpaque = rgb
			c.AnimationFrame()
		}
	}

	panel.Children(func() {
		// 1. Saturation / Brightness canvas clipped once inside a single rounded mask.
		const svHeight = 152 // 38 * 4px
		var sqHandle ui.Handle
		sq := ui.Box(c.Key("accent-sv-canvas")).Bind(&sqHandle).FillWidth().Height(svHeight).
			Radius(radiusMedium).Focusable().FocusRing(false).Cursor(ui.CursorCrosshair).
			Role(ui.RoleSlider).Label("饱和度与明度")

		applyPointer := func(x, y float32) {
			b := sqHandle.Bounds(c)
			if b.W <= 0 || b.H <= 0 {
				return
			}
			s := max(0, min(1, float64(x/b.W)))
			v := max(0, min(1, 1-float64(y/b.H)))
			commit(hsvColor{h: st.hsv.h, s: s, v: v}, false)
		}
		sq.HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Button == 0 {
					st.dragging = true
					applyPointer(ev.X, ev.Y)
					return true
				}
			case ui.InputPointerMove:
				if st.dragging {
					applyPointer(ev.X, ev.Y)
					return true
				}
			case ui.InputPointerUp:
				if st.dragging {
					st.dragging = false
					return true
				}
			}
			return false
		})
		switch {
		case sq.Shortcut(0, ui.KeyRight):
			commit(hsvColor{h: st.hsv.h, s: st.hsv.s + 0.02, v: st.hsv.v}, false)
		case sq.Shortcut(0, ui.KeyLeft):
			commit(hsvColor{h: st.hsv.h, s: st.hsv.s - 0.02, v: st.hsv.v}, false)
		case sq.Shortcut(0, ui.KeyUp):
			commit(hsvColor{h: st.hsv.h, s: st.hsv.s, v: st.hsv.v + 0.02}, false)
		case sq.Shortcut(0, ui.KeyDown):
			commit(hsvColor{h: st.hsv.h, s: st.hsv.s, v: st.hsv.v - 0.02}, false)
		}

		hsv := st.hsv
		hueColor := hsvColor{h: hsv.h, s: 1, v: 1}.rgb()
		colors := applePalette(*t)
		sqBorder := ui.RGBA(0, 0, 0, 0.08)
		if t.Dark {
			sqBorder = ui.RGBA(255, 255, 255, 0.10)
		}
		sqFocused := sq.FocusVisible()
		sq.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Clip(r, radiusMedium, func() {
				p.FillGradient(r, ui.LinearGradient{From: ui.RGB(255, 255, 255), To: hueColor, Angle: 90}, 0)
				p.FillGradient(r, ui.LinearGradient{From: ui.RGBA(0, 0, 0, 0), To: ui.RGB(0, 0, 0), Angle: 180}, 0)
			})
			// Seal the 1px two-pass anti-aliasing fringe on rounded corners with the panel color
			// before drawing the crisp 1px edge hairline and the selection handle on top.
			mask := ui.Rect{X: r.X - 1, Y: r.Y - 1, W: r.W + 2, H: r.H + 2}
			p.Stroke(mask, colors.cardPanel, radiusMedium+1, 2.5)
			inner := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
			p.Stroke(inner, sqBorder, radiusMedium-1, 1)

			cx := r.X + r.W*float32(hsv.s)
			cy := r.Y + r.H*float32(1-hsv.v)
			const d = float32(14)
			p.Stroke(ui.Rect{X: cx - d/2, Y: cy - d/2, W: d, H: d}, ui.RGB(255, 255, 255), d/2, 2)
			p.Stroke(ui.Rect{X: cx - d/2 - 1, Y: cy - d/2 - 1, W: d + 2, H: d + 2}, ui.RGBA(0, 0, 0, 0.30), d/2+1, 1)
			if sqFocused {
				p.Stroke(ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}, t.Focus, radiusMedium+2, 1.5)
			}
		})

		// 2. Native MyGo SliderBase for Hue (0..360) — no opacity bar.
		h := st.hsv.h
		const knobW = float32(12)
		hs := ui.SliderBase(c.Key("accent-hue-slider"), &h, 0, 360).
			FillWidth().Height(space4).Padding(0, knobW/2).
			FocusRing(false).Cursor(ui.CursorPointer).Label("色相")
		if hs.Changed() {
			commit(hsvColor{h: h, s: st.hsv.s, v: st.hsv.v}, false)
		}
		frac := float32(max(0, min(1, h/360)))
		held := float32(0)
		if hs.Pressed() {
			held = 1
		}
		heldAnim := hs.AnimateTo("hue-held", held, ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut})
		hsFocused := hs.FocusVisible()
		hs.Draw(func(p *ui.Painter, r ui.Rect) {
			bar := ui.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: r.H - 4}
			p.Clip(bar, bar.H/2, func() {
				hues := [7]ui.Color{
					ui.RGB(255, 0, 0), ui.RGB(255, 255, 0), ui.RGB(0, 255, 0),
					ui.RGB(0, 255, 255), ui.RGB(0, 0, 255), ui.RGB(255, 0, 255), ui.RGB(255, 0, 0),
				}
				segW := bar.W / 6
				for i := range 6 {
					p.FillGradient(
						ui.Rect{X: bar.X + segW*float32(i), Y: bar.Y, W: segW + 0.5, H: bar.H},
						ui.LinearGradient{From: hues[i], To: hues[i+1], Angle: 90},
						0,
					)
				}
			})
			x := r.X + knobW/2 + (r.W-knobW)*frac
			g := 1 + 0.16*heldAnim
			kw, kh := knobW*g, r.H*g
			k := ui.Rect{X: x - kw/2, Y: r.Y + r.H/2 - kh/2, W: kw, H: kh}
			p.Shadow(k, k.W/2, 0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.30))
			p.Fill(k, ui.RGB(255, 255, 255), k.W/2)
			if hsFocused {
				p.Stroke(ui.Rect{X: k.X - 2, Y: k.Y - 2, W: k.W + 4, H: k.H + 4}, t.Focus, k.W/2+2, 1.5)
			}
		})

		// 3. Rounded live preview chip + native TextInput for #RRGGBB (matching 32px height).
		ui.Row(c).FillWidth().Gap(space2).AlignItems(ui.Center).Children(func() {
			now := curOpaque
			ui.Box(c).Size(space8, space8).Shrink(0).Radius(radiusSmall).Draw(func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, now, radiusSmall)
				p.Stroke(r, sqBorder, radiusSmall, 1)
			})
			in := ui.TextInput(c.Key("accent-hex-input"), &st.hex).
				Label("颜色代码").Height(space8).Grow(1).Radius(radiusSmall).FontFeatures("tnum")
			if in.Changed() {
				candidate := strings.TrimSpace(st.hex)
				if len(candidate) == 6 {
					candidate = "#" + candidate
				}
				if parsed, ok := parseAccentHex(candidate); ok {
					commit(rgbToHSV(parsed), true)
				}
			}
			if !in.Focused() {
				canonical := formatHexColor(curOpaque)
				if st.hex != canonical {
					st.hex = canonical
				}
			}
		})
	})
}

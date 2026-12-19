package app

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	menuOpenDelay         = 120 * time.Millisecond
	menuCloseDelay        = 240 * time.Millisecond
	menuSafeTriangleGrace = 320 * time.Millisecond

	menuWidth      = 224
	menuSubWidth   = 188
	menuPadding    = space2  // 8px
	menuItemHeight = space10 // 40px
	menuItemPadX   = space3  // 12px
	menuGap        = space1  // 4px
	menuSubOffset  = space2  // 8px
)

type desktopMenuItem struct {
	key         string
	label       string
	icon        *ui.SVG
	checked     bool
	disabled    bool
	destructive bool
	onSelect    func()
	children    []desktopMenuItem
}

type desktopMenuState struct {
	open           bool
	openedAt       time.Time
	activeSub      int
	pendingSub     int
	pendingOpenAt  time.Time
	closeSubAt     time.Time
	subOnLeft      bool
	hasLastPtr     bool
	lastX, lastY   float32
	hasAnchor      bool
	anchorX        float32
	anchorY        float32
	anchorAt       time.Time
	parentHandle   ui.Handle
	subHandle      ui.Handle
	triggerHandle  ui.Handle
	parentItemRect []ui.Rect
}

func newDesktopMenuState() desktopMenuState {
	return desktopMenuState{
		activeSub:  -1,
		pendingSub: -1,
	}
}

func (s *desktopMenuState) reset() {
	s.open = false
	s.openedAt = time.Time{}
	s.activeSub = -1
	s.pendingSub = -1
	s.pendingOpenAt = time.Time{}
	s.closeSubAt = time.Time{}
	s.hasLastPtr = false
	s.hasAnchor = false
}

func (s *desktopMenuState) toggle(now time.Time) {
	if s.open {
		s.reset()
		return
	}
	s.reset()
	s.open = true
	s.openedAt = now
}

func cross2D(ax, ay, bx, by, px, py float32) float32 {
	return (bx-ax)*(py-ay) - (by-ay)*(px-ax)
}

// pointInSafeTriangle reports whether (px, py) lies inside the safe triangle formed
// by the pointer coordinate (ax, ay) and the facing top/bottom edge endpoints of submenu B.
func pointInSafeTriangle(px, py, ax, ay float32, sub ui.Rect, subOnLeft bool) bool {
	if sub.W <= 0 || sub.H <= 0 {
		return false
	}
	edgeX := sub.X
	if subOnLeft {
		edgeX = sub.X + sub.W
		if ax <= edgeX || px > ax {
			return false
		}
	} else {
		if ax >= edgeX || px < ax {
			return false
		}
	}
	topX, topY := edgeX, sub.Y
	botX, botY := edgeX, sub.Y+sub.H

	d1 := cross2D(ax, ay, topX, topY, px, py)
	d2 := cross2D(topX, topY, botX, botY, px, py)
	d3 := cross2D(botX, botY, ax, ay, px, py)
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

func rectContainsPoint(r ui.Rect, x, y float32) bool {
	return r.W > 0 && r.H > 0 && x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}

func menuPanelHeight(count int) float32 {
	if count <= 0 {
		return menuPadding * 2
	}
	return float32(count)*menuItemHeight + float32(count-1)*menuGap + menuPadding*2
}

func clampCoord(v, lo, hi float32) float32 {
	if hi < lo {
		return lo
	}
	return max(lo, min(v, hi))
}

func (a *App) renderDesktopMenu(c *ui.Context, key string, st *desktopMenuState, cardRect ui.Rect, items []desktopMenuItem) {
	if !st.open || len(items) == 0 {
		return
	}
	if st.activeSub >= len(items) || (st.activeSub >= 0 && len(items[st.activeSub].children) == 0) {
		st.activeSub = -1
	}

	winW, winH := c.Size()
	anchor := st.triggerHandle.Bounds(c)
	parentW := float32(menuWidth)
	parentH := menuPanelHeight(len(items))

	// Place parent menu cleanly above the entire launch panel with a 12px gap
	// so neither parent menu nor submenu ever overlaps or merges into the card.
	baseRight := anchor.X + anchor.W
	baseTop := anchor.Y
	baseBot := anchor.Y + anchor.H
	if cardRect.W > 0 && cardRect.H > 0 {
		baseRight = cardRect.X + cardRect.W
		baseTop = cardRect.Y
		baseBot = cardRect.Y + cardRect.H
	}

	parentX := clampCoord(baseRight-parentW, space4, winW-parentW-space4)
	aboveCard := baseTop-space3-parentH >= space4
	parentY := baseTop - space3 - parentH
	if !aboveCard {
		parentY = clampCoord(baseBot+space3, space4, winH-parentH-space4)
	}
	parentRect := ui.Rect{X: parentX, Y: parentY, W: parentW, H: parentH}

	if len(st.parentItemRect) != len(items) {
		st.parentItemRect = make([]ui.Rect, len(items))
	}
	for i := range items {
		st.parentItemRect[i] = ui.Rect{
			X: parentX + menuPadding,
			Y: parentY + menuPadding + float32(i)*(menuItemHeight+menuGap),
			W: parentW - menuPadding*2,
			H: menuItemHeight,
		}
	}

	computeSubRect := func(active int) ui.Rect {
		if active < 0 || active >= len(items) || len(items[active].children) == 0 {
			return ui.Rect{}
		}
		subItems := items[active].children
		subW := float32(menuSubWidth)
		subH := menuPanelHeight(len(subItems))
		for _, item := range subItems {
			if item.destructive {
				subH += menuGap + 1 // Divider plus the extra gap before the row.
			}
		}
		canRight := parentX+parentW+menuSubOffset+subW+space4 <= winW
		canLeft := parentX-menuSubOffset-subW >= space4
		st.subOnLeft = !canRight && canLeft
		subX := parentX + parentW + menuSubOffset
		if st.subOnLeft {
			subX = parentX - menuSubOffset - subW
		}
		subX = clampCoord(subX, space4, winW-subW-space4)
		maxSubY := winH - subH - space4
		if aboveCard {
			maxSubY = min(maxSubY, baseTop-space3-subH)
		}
		subY := clampCoord(st.parentItemRect[active].Y-menuPadding, space4, maxSubY)
		return ui.Rect{X: subX, Y: subY, W: subW, H: subH}
	}

	subRect := computeSubRect(st.activeSub)

	// Evaluate desktop menu hover state machine (open delay, close delay, safe triangle).
	px, py, overWin := c.Root().PointerPosition()
	now := c.Now()
	st.stepPointer(c, items, parentRect, subRect, px, py, overWin, now)

	// Recompute subRect if stepPointer opened or switched the active submenu on this frame.
	subRect = computeSubRect(st.activeSub)

	t := c.Theme()
	colors := applePalette(*t)
	menuAnim := ui.Animation{Duration: 150 * time.Millisecond, Ease: drawerEase}
	if c.Preferences().ReduceMotion {
		menuAnim = ui.Animation{Duration: reduceMotionFadeDuration, Ease: ui.EaseInOut}
	}

	ui.Overlay(c, func() {
		parentPanel := ui.Column(c.Key(key + "-parent")).Bind(&st.parentHandle).
			Absolute().Left(parentRect.X).Top(parentRect.Y).Width(parentRect.W).
			Padding(menuPadding).Gap(menuGap).Radius(radiusLarge).
			Background(colors.menuSurface).TextColor(t.Text).
			Role(ui.RolePopup).Label("启动选项菜单").
			Transition(ui.ElementTransition{
				Animation: &menuAnim,
				Enter:     &ui.Motion{Y: 4, Opacity: 0},
				Exit:      &ui.Motion{Opacity: 0},
			})
		if parentPanel.OverlayShortcut(0, ui.KeyEscape) {
			if st.activeSub >= 0 {
				st.activeSub = -1
				st.pendingSub = -1
			} else {
				st.reset()
			}
		}
		parentPanel.Children(func() {
			for i, item := range items {
				idx := i
				hasSub := len(item.children) > 0
				isActive := hasSub && st.activeSub == idx
				a.renderMenuRow(c, key+"-item-"+item.key, item, hasSub, isActive, func() {
					if hasSub {
						st.activeSub = idx
						st.pendingSub = -1
						st.closeSubAt = time.Time{}
						return
					}
					if item.onSelect != nil {
						item.onSelect()
					}
					st.reset()
				})
			}
		})

		var subPanel ui.Element
		hasSubPanel := st.activeSub >= 0 && st.activeSub < len(items) && len(items[st.activeSub].children) > 0
		if hasSubPanel {
			subItems := items[st.activeSub].children
			enterX := float32(-4)
			if st.subOnLeft {
				enterX = 4
			}
			subPanel = ui.Column(c.Key(key + "-sub-" + items[st.activeSub].key)).Bind(&st.subHandle).
				Absolute().Left(subRect.X).Top(subRect.Y).Width(subRect.W).
				Padding(menuPadding).Gap(menuGap).Radius(radiusLarge).
				Background(colors.menuSurface).TextColor(t.Text).
				Role(ui.RolePopup).Label(items[st.activeSub].label + "子菜单").
				Transition(ui.ElementTransition{
					Animation: &menuAnim,
					Enter:     &ui.Motion{X: enterX, Opacity: 0},
					Exit:      &ui.Motion{Opacity: 0},
				})
			subPanel.Children(func() {
				for _, sub := range subItems {
					leaf := sub
					if leaf.destructive {
						ui.Divider(c.Key(leaf.key + "-separator"))
					}
					a.renderMenuRow(c, key+"-subitem-"+leaf.key, leaf, false, false, func() {
						if leaf.onSelect != nil {
							leaf.onSelect()
						}
						st.reset()
					})
				}
			})
		}

		// Dismiss when clicking outside both parent menu A, submenu B, and the trigger button.
		if now != st.openedAt && !rectContainsPoint(anchor, px, py) {
			outsideParent := parentPanel.PressedOutside()
			outsideSub := !hasSubPanel || subPanel.PressedOutside()
			if outsideParent && outsideSub {
				st.reset()
			}
		}
	})
}

func (s *desktopMenuState) stepPointer(
	c *ui.Context,
	items []desktopMenuItem,
	parentRect, subRect ui.Rect,
	px, py float32,
	overWin bool,
	now time.Time,
) {
	hoveredItem := -1
	if overWin && rectContainsPoint(parentRect, px, py) {
		for i, r := range s.parentItemRect {
			if rectContainsPoint(r, px, py) {
				hoveredItem = i
				break
			}
		}
	}
	inSub := s.activeSub >= 0 && overWin && rectContainsPoint(subRect, px, py)
	pointerMoved := !s.hasLastPtr || math.Abs(float64(px-s.lastX)) > 0.25 || math.Abs(float64(py-s.lastY)) > 0.25

	if s.activeSub >= 0 {
		switch {
		case inSub || hoveredItem == s.activeSub:
			// Actively inside submenu B or its parent item A: cancel close/switch timers
			// and keep anchor updated while on parent item A.
			s.closeSubAt = time.Time{}
			s.pendingSub = -1
			s.pendingOpenAt = time.Time{}
			if hoveredItem == s.activeSub {
				s.anchorX, s.anchorY = px, py
				s.hasAnchor = true
				s.anchorAt = now
			}
		default:
			inTriangle := overWin && s.hasAnchor &&
				pointInSafeTriangle(px, py, s.anchorX, s.anchorY, subRect, s.subOnLeft) &&
				now.Sub(s.anchorAt) < menuSafeTriangleGrace

			if inTriangle {
				// Pointer is moving inside the safe triangle from parent menu A toward submenu B:
				// hold submenu B open and defer switching to any traversed sibling item.
				s.closeSubAt = time.Time{}
				s.pendingSub = -1
				s.pendingOpenAt = time.Time{}
				if pointerMoved {
					edgeX := subRect.X
					if s.subOnLeft {
						edgeX = subRect.X + subRect.W
					}
					if math.Abs(float64(px-edgeX)) < math.Abs(float64(s.anchorX-edgeX)) {
						s.anchorX, s.anchorY = px, py
						s.anchorAt = now
					}
				}
				if rem := menuSafeTriangleGrace - now.Sub(s.anchorAt); rem > 0 {
					c.After(rem)
				}
			} else if hoveredItem >= 0 && len(items[hoveredItem].children) > 0 && !items[hoveredItem].disabled {
				// Outside safe triangle and hovering another parent item with submenu: apply open delay.
				s.closeSubAt = time.Time{}
				if s.pendingSub != hoveredItem {
					s.pendingSub = hoveredItem
					s.pendingOpenAt = now.Add(menuOpenDelay)
				}
				if !now.Before(s.pendingOpenAt) {
					s.activeSub = hoveredItem
					s.pendingSub = -1
					s.pendingOpenAt = time.Time{}
					s.anchorX, s.anchorY = px, py
					s.hasAnchor = true
					s.anchorAt = now
				} else {
					c.After(s.pendingOpenAt.Sub(now))
				}
			} else {
				// Left submenu B and active item without entering another submenu trigger: apply close delay.
				s.pendingSub = -1
				s.pendingOpenAt = time.Time{}
				if s.closeSubAt.IsZero() {
					s.closeSubAt = now.Add(menuCloseDelay)
				}
				if !now.Before(s.closeSubAt) {
					s.activeSub = -1
					s.closeSubAt = time.Time{}
					s.hasAnchor = false
				} else {
					c.After(s.closeSubAt.Sub(now))
				}
			}
		}
	} else {
		s.closeSubAt = time.Time{}
		if hoveredItem >= 0 && len(items[hoveredItem].children) > 0 && !items[hoveredItem].disabled {
			if s.pendingSub != hoveredItem {
				s.pendingSub = hoveredItem
				s.pendingOpenAt = now.Add(menuOpenDelay)
			}
			if !now.Before(s.pendingOpenAt) {
				s.activeSub = hoveredItem
				s.pendingSub = -1
				s.pendingOpenAt = time.Time{}
				s.anchorX, s.anchorY = px, py
				s.hasAnchor = true
				s.anchorAt = now
			} else {
				c.After(s.pendingOpenAt.Sub(now))
			}
		} else {
			s.pendingSub = -1
			s.pendingOpenAt = time.Time{}
		}
	}

	s.lastX, s.lastY, s.hasLastPtr = px, py, overWin
}

func (a *App) renderMenuRow(
	c *ui.Context,
	key string,
	item desktopMenuItem,
	hasSub bool,
	active bool,
	onClick func(),
) {
	t := c.Theme()
	row := ui.ButtonBase(c.Key(key)).FillWidth().Height(menuItemHeight).
		Padding(0, menuItemPadX).Gap(space2).AlignItems(ui.Center).Justify(ui.Start).
		Label(item.label).Disabled(item.disabled).Selected(active || item.checked).
		OnClick(onClick)
	a.buttonFeedbackStyle(row, t, buttonStyle{
		selected:    active,
		transparent: true,
		radius:      radiusMedium,
	})
	row.Children(func() {
		textColor := t.Text
		if item.destructive {
			textColor = t.Danger
		}
		if item.disabled {
			textColor = t.TextMuted
		}
		if item.icon != nil {
			iconColor := t.TextMuted
			if item.destructive {
				iconColor = textColor
			} else if active || row.Hovered() {
				iconColor = t.Text
			}
			reiconColored(c, item.icon, iconColor)
		}
		weight := weightRegular
		if item.checked || active {
			weight = weightMedium
		}
		ui.Text(c, item.label).Grow(1).SingleLine().FontSize(fontBody).FontWeight(weight).TextColor(textColor)
		if hasSub {
			reiconColored(c, chevronRightIcon, t.TextMuted)
		} else if item.checked {
			reiconColored(c, checkIcon, accentInkColor(t.Accent, t.Dark))
		}
	})
}

package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestRuntimeSettingsLayout(t *testing.T) {
	for _, size := range [][2]int{{860, 560}, {1080, 700}} {
		for _, dark := range []bool{false, true} {
			t.Run(fmt.Sprintf("%dx%d/dark=%t", size[0], size[1], dark), func(t *testing.T) {
				v := runtimeSettingsView(t, size[0], size[1])
				v.SetDark(dark)
				v.enableChannel()
				v.Advance(time.Second)
				rect := func(label string) ui.Rect {
					t.Helper()
					r, ok := v.Find(label)
					if !ok || r.W <= 0 || r.H <= 0 {
						t.Fatalf("missing %q", label)
					}
					return r
				}
				const automation = "自动化与脚本模式"
				initialY := rect(automation).Y
				rect("游戏启动失败时可清理并重建 Wine 启动缓存")
				v.app.SetRuntimeUpdate(RuntimeUpdateState{Stage: "current"})
				v.Frame()
				if rect(automation).Y != initialY {
					t.Fatal("first check shifted settings")
				}
				// Measure between the preceding status line and the next centered label.
				cacheBounds := func() (float32, float32) {
					prev := rect("当前运行环境已是最新")
					next := rect(automation)
					return next.Y, next.Y + next.H/2 - settingsRowMinHeight/2 - 2*space4 - (prev.Y + prev.H)
				}
				y, height := cacheBounds()
				v.press(t, "修复启动环境", "repair")
				const done = "启动缓存检查完成，未发现损坏。"
				for _, state := range []RuntimeRepairState{{Stage: "repairing"}, {Stage: "completed", Message: done}} {
					v.app.SetRuntimeRepair(state)
					v.Frame()
					if state.Stage == "repairing" {
						rect("正在检查启动缓存…")
					}
					newY, newHeight := cacheBounds()
					t.Logf("%s automation Y %v→%v, cache height %v→%v", state.Stage, y, newY, height, newHeight)
					if newY != y || newHeight != height {
						t.Error("cache feedback shifted settings")
					}
				}
				rect(done)
				rect("启动缓存")
				v.app.SetRuntimeUpdate(RuntimeUpdateState{Stage: "available", ID: "finewine-26.3-3.4.0-r1"})
				v.Frame()
				const version = "finewine-26.3-3.3.0-r3"
				const notice = "发现新版本 finewine-26.3-3.4.0-r1"
				var idWidth, noticeWidth float32
				ui.NewTester(func(c *ui.Context) {
					idWidth, _ = c.MeasureText(0, ui.Span{Text: version, Font: globalFontFamily, Size: 12})
					noticeWidth, _ = c.MeasureText(0, ui.Span{Text: notice, Font: globalFontFamily, Size: fontBody})
				}, size[0], size[1])
				checkLayout := func() {
					t.Helper()
					id, status := rect(version), rect(notice)
					check, update := rect(checkLabel), rect("更新运行环境")
					if id.W < idWidth || status.W < noticeWidth ||
						check.W != settingsButtonHeight || check.H != settingsButtonHeight || check.Y != update.Y ||
						check.X+check.W >= update.X || update.X+update.W > float32(size[0]) || update.W < 6*fontBody+2*space4 ||
						max(id.X+id.W+space2, status.X+status.W) >= check.X {
						t.Fatalf("clipped or overlapping at sidebar width %v: badge end %v, notice width %v/%v, check %+v, update %+v",
							rect("游戏导航").W, id.X+id.W+space2, status.W, noticeWidth, check, update)
					}
				}
				checkLayout()
				for _, toggle := range []string{"收起侧边栏", "展开侧边栏"} {
					start := rect("游戏导航").W
					v.press(t, toggle, "")
					checkLayout()
					id := rect(version)
					t.Logf("%s first frame: sidebar %v, badge end %v, notice width %v, check X %v",
						toggle, rect("游戏导航").W, id.X+id.W+space2, rect(notice).W, rect(checkLabel).X)
					for frame := range 16 {
						v.Advance(16 * time.Millisecond)
						checkLayout()
						if frame == 3 {
							if w := rect("游戏导航").W; w <= collapsedSidebarWidth || w >= sidebarWidth {
								t.Fatalf("%s did not animate: %v", toggle, w)
							}
						}
					}
					if rect("游戏导航").W == start {
						t.Fatalf("%s did not change sidebar width", toggle)
					}
				}
				v.press(t, checkLabel, "check")
				v.press(t, "更新运行环境", "update")
			})
		}
	}
}

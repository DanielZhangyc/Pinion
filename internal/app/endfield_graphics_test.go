package app

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	graphicsPanel = "终末地图形与性能"
	graphicsReset = "恢复推荐默认"
)

func graphicsRect(t *testing.T, v *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := v.Find(label)
	if !ok {
		t.Fatalf("missing %q in %v", label, v.Texts())
	}
	return r
}

func graphicsClick(t *testing.T, v *ui.Tester, label string) {
	t.Helper()
	if err := v.Click(label); err != nil {
		t.Fatal(err)
	}
	v.Frame()
}

func openGraphics(t *testing.T, v *ui.Tester) ui.Rect {
	t.Helper()
	card := graphicsRect(t, v, "游戏启动卡片")
	v.Move(card.X+24, card.Y+24)
	v.Advance(200 * time.Millisecond)
	graphicsClick(t, v, "更多选项")
	graphicsClick(t, v, "图形与性能")
	return graphicsRect(t, v, graphicsPanel)
}

func TestEndfieldGraphics(t *testing.T) {
	for _, size := range [][2]int{{860, 560}, {1080, 700}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			a := New()
			a.SetRuntime(RuntimeState{Stage: "ready"})
			a.SetAutomationRuntime(AutomationRuntimeState{Available: true})
			a.SetDownload("endfield", DownloadState{Stage: "completed"})
			a.SetLaunchMode("endfield", LaunchModeState{Mode: "automation"})
			defaults := DefaultEndfieldGraphicsState()
			defaults.WineDebug = true
			a.SetEndfieldGraphics(defaults, false, nil)
			var changes []EndfieldGraphicsState
			a.OnChangeEndfieldGraphics(func(s EndfieldGraphicsState) { changes = append(changes, s) })
			v := ui.NewTester(a.View, size[0], size[1])
			openGraphics(t, v)
			click := func(label string, want ...EndfieldGraphicsState) {
				t.Helper()
				changes = nil
				graphicsClick(t, v, label)
				if !slices.Equal(changes, want) {
					t.Fatalf("%s: changes %+v, want %+v", label, changes, want)
				}
			}
			scroll := func(dy float32) {
				panel := graphicsRect(t, v, graphicsPanel)
				v.Scroll(panel.X+panel.W/2, panel.Y+panel.H/2, 0, dy)
				v.Advance(300 * time.Millisecond)
			}
			for _, label := range []string{"图形后端", "帧率上限", "MetalFX 超分"} {
				graphicsRect(t, v, label)
			}
			click(graphicsReset)
			if v.Focused(graphicsReset) {
				t.Fatal("default reset took focus")
			}
			panel, card := graphicsRect(t, v, graphicsPanel), graphicsRect(t, v, "游戏启动卡片")
			if panel.Y+panel.H > card.Y-8 {
				t.Fatalf("panel %+v overlaps MAA card %+v", panel, card)
			}
			graphicsRect(t, v, "仅在使用 DX11 (DXMT) 时生效")
			click("60 FPS")
			click("空间超分")
			want := defaults
			want.Backend = "dxmt"
			click("DX11 (DXMT)", want)
			click(graphicsReset, defaults)
			for _, edit := range []func(*EndfieldGraphicsState){
				func(s *EndfieldGraphicsState) { s.Backend = "dxmt" },
				func(s *EndfieldGraphicsState) { s.FrameCap = 120 },
				func(s *EndfieldGraphicsState) { s.MetalFX = "spatial" },
				func(s *EndfieldGraphicsState) { s.RetinaMode = false },
				func(s *EndfieldGraphicsState) { s.MetalHUD = true },
			} {
				changed := defaults
				edit(&changed)
				a.SetEndfieldGraphics(changed, false, nil)
				v.Frame()
				click(graphicsReset, defaults)
			}
			want = defaults
			want.Backend = "dxmt"
			click("DX11 (DXMT)", want)
			want.FrameCap = 60
			click("60 FPS", want)
			want.MetalFX = "nvext"
			click("DLSS → MetalFX（实验）", want)
			graphicsRect(t, v, "依赖运行库 DXMT 修复，若黑屏请切回关闭")
			scroll(500)
			want.RetinaMode = false
			click("Retina 高分屏模式", want)
			want.MetalHUD = true
			click("Metal 性能浮层（HUD）", want)
			scroll(-500)
			a.SetEndfieldGraphics(want, true, nil)
			v.Frame()
			for _, label := range []string{graphicsReset, "Vulkan（推荐）", "120 FPS", "空间超分"} {
				click(label)
			}
			scroll(500)
			click("Retina 高分屏模式")
			click("Metal 性能浮层（HUD）")
			scroll(-500)
			a.SetEndfieldGraphics(want, false, nil)
			v.Frame()
			click(graphicsReset, defaults)
			a.SetEndfieldGraphics(defaults, false, errors.New("backend"))
			v.Frame()
			click(graphicsReset, defaults)
			if a.endfieldGraphicsLoadError != "" {
				t.Fatal("reset left load error")
			}
			v.Key(0, ui.KeyEscape)
			if v.HasText(graphicsPanel) {
				t.Fatal("Escape left panel open")
			}
			openGraphics(t, v)
			v.ClickAt(card.X+24, card.Y+24)
			if v.HasText(graphicsPanel) {
				t.Fatal("outside click left panel open")
			}
			for _, dest := range []string{"明日方舟", "设置"} {
				openGraphics(t, v)
				graphicsClick(t, v, dest)
				v.Advance(350 * time.Millisecond)
				if v.HasText(graphicsPanel) || (dest == "明日方舟" && a.page != arknights) || (dest == "设置" && a.page != settings) {
					t.Fatalf("single click did not navigate to %s and close panel", dest)
				}
				if dest == "明日方舟" {
					graphicsClick(t, v, "更多选项")
					graphicsRect(t, v, "启动选项菜单")
				}
				if v.HasText("图形与性能") {
					t.Fatalf("graphics controls leaked onto %s", dest)
				}
				if dest == "明日方舟" {
					v.Key(0, ui.KeyEscape)
					graphicsClick(t, v, "明日方舟：终末地")
					v.Advance(350 * time.Millisecond)
				}
			}
		})
	}
}

func TestEndfieldGraphicsErrors(t *testing.T) {
	for _, size := range [][2]int{{860, 560}, {1080, 700}} {
		for _, stage := range []string{"completed", "paused"} {
			t.Run(fmt.Sprintf("%dx%d/%s", size[0], size[1], stage), func(t *testing.T) {
				a := New()
				a.SetRuntime(RuntimeState{Stage: "ready"})
				a.SetDownload("endfield", DownloadState{Stage: stage, Updating: stage == "paused"})
				a.SetLaunchMode("endfield", LaunchModeState{Mode: "automation"})
				a.SetLaunch("endfield", LaunchState{Stage: "running"})
				a.SetEndfieldGraphics(DefaultEndfieldGraphicsState(), false, errors.New("load"))
				a.SetEndfieldGraphicsSaveError(errors.New("save"))
				v := ui.NewTester(a.View, size[0], size[1])
				messages := []string{"图形设置无效，请重新选择或点击“恢复推荐默认”", "图形设置未保存，重启后可能恢复原设置"}
				for _, msg := range messages {
					graphicsRect(t, v, msg)
				}
				openGraphics(t, v)
				v.Advance(250 * time.Millisecond)
				panel, card := graphicsRect(t, v, graphicsPanel), graphicsRect(t, v, "游戏启动卡片")
				if panel.Y < space4 || panel.Y+panel.H > card.Y-space2 {
					t.Fatalf("error panel %+v outside available area above %+v", panel, card)
				}
				graphicsRect(t, v, "终末地运行中，更改将在下次启动时生效")
				for _, msg := range messages {
					count := 0
					for _, text := range v.Texts() {
						if text == msg {
							count++
						}
					}
					if count != 2 {
						t.Fatalf("expected %q on card and panel, got %d", msg, count)
					}
				}
			})
		}
	}
}

func TestEndfieldGraphicsMotion(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		t.Run(fmt.Sprintf("reduced=%t", reduced), func(t *testing.T) {
			a := New()
			a.SetRuntime(RuntimeState{Stage: "ready"})
			a.SetDownload("endfield", DownloadState{Stage: "completed"})
			a.SetLaunchMode("endfield", LaunchModeState{Mode: "automation"})
			v := ui.NewTester(a.View, 860, 560)
			v.SetPreferences(ui.Preferences{ReduceMotion: reduced})
			start := openGraphics(t, v)
			// Sample the title, clear of the departing options menu on the right.
			title := ui.Rect{X: start.X + space4, Y: start.Y + space2, W: 160, H: space10}
			before := rectPixels(v, title)
			v.Advance(48 * time.Millisecond)
			mid := graphicsRect(t, v, graphicsPanel)
			entering := rectPixels(v, title)
			v.Advance(200 * time.Millisecond)
			end := graphicsRect(t, v, graphicsPanel)
			visible := rectPixels(v, title)
			if bytes.Equal(before, entering) || bytes.Equal(entering, visible) {
				t.Fatal("title did not fade in")
			}
			if reduced {
				if start != mid || mid != end {
					t.Fatalf("reduced motion moved panel: %v %v %v", start, mid, end)
				}
			} else if !(start.Y > mid.Y && mid.Y > end.Y) {
				t.Fatalf("panel did not rise from the card: %v %v %v", start, mid, end)
			}
			card := graphicsRect(t, v, "游戏启动卡片")
			for _, panel := range []ui.Rect{start, mid, end} {
				if panel.Y < space4 || panel.Y+panel.H > card.Y-space2 {
					t.Fatalf("moving panel %+v outside available area above %+v", panel, card)
				}
			}
			v.Key(0, ui.KeyEscape)
			v.Advance(64 * time.Millisecond)
			leaving := rectPixels(v, title)
			// Exit copies have no hit box. Locate the first row of title ink
			// relative to each frame's contrast so fading does not count as motion.
			titleTop := func(pixels []byte) int {
				threshold := (int(slices.Min(pixels)) + int(slices.Max(pixels))) / 2
				first := slices.IndexFunc(pixels, func(b byte) bool { return int(b) < threshold })
				return first / (4 * int(title.W))
			}
			from, to := titleTop(visible), titleTop(leaving)
			if (reduced && from != to) || (!reduced && to <= from) {
				t.Fatalf("unexpected exit motion: title row %d to %d, reduced=%t", from, to, reduced)
			}
			v.Advance(110 * time.Millisecond)
			if bytes.Equal(visible, leaving) || bytes.Equal(leaving, rectPixels(v, title)) || v.HasText(graphicsPanel) {
				t.Fatal("Escape did not leave a fading, non-interactive panel")
			}
		})
	}
}

func TestEndfieldGraphicsInterruptAndBackendFade(t *testing.T) {
	a := New()
	a.SetRuntime(RuntimeState{Stage: "ready"})
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	v := ui.NewTester(a.View, 1080, 700)
	openGraphics(t, v)
	v.Advance(48 * time.Millisecond)
	v.Key(0, ui.KeyEscape)
	if v.HasText(graphicsPanel) {
		t.Fatal("Escape ignored during entrance")
	}
	graphicsClick(t, v, "更多选项")
	graphicsClick(t, v, "图形与性能")
	v.Advance(250 * time.Millisecond)
	panel := graphicsRect(t, v, graphicsPanel)
	retina := graphicsRect(t, v, "Retina 高分屏模式")
	fps := graphicsRect(t, v, "60 FPS")
	disabled := rectPixels(v, fps)
	graphicsClick(t, v, "DX11 (DXMT)")
	v.Advance(64 * time.Millisecond)
	changing := rectPixels(v, fps)
	v.Advance(200 * time.Millisecond)
	if bytes.Equal(disabled, changing) || bytes.Equal(changing, rectPixels(v, fps)) {
		t.Fatal("DXMT controls did not fade into their enabled state")
	}
	graphicsClick(t, v, "DLSS → MetalFX（实验）")
	v.Advance(40 * time.Millisecond)
	graphicsClick(t, v, "Vulkan（推荐）")
	graphicsClick(t, v, "60 FPS")
	if a.EndfieldGraphics().FrameCap != 0 {
		t.Fatal("disabled frame cap accepted input during transition")
	}
	for _, delay := range []time.Duration{40 * time.Millisecond, 200 * time.Millisecond} {
		v.Advance(delay)
		if graphicsRect(t, v, graphicsPanel) != panel || graphicsRect(t, v, "Retina 高分屏模式") != retina {
			t.Fatal("backend hint moved panel or display controls")
		}
	}
}

package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	checkLabel   = "检查运行环境更新"
	resetLabel   = "重新安装运行环境"
	fallbackText = "增量更新无法应用（HTTP 404），将切换为完整运行环境包（finewine-26.3-3.3.0-r4）。"
)

type runtimeView struct {
	*ui.Tester
	app           *App
	width, height int
	calls         string
}

func runtimeSettingsView(t *testing.T, w, h int) *runtimeView {
	t.Helper()
	a := New()
	v := &runtimeView{app: a, width: w, height: h}
	a.OnRuntimeAction(func() { v.calls += "prepare" })
	a.OnRuntimeReset(func() { v.calls += "reset" })
	a.OnRuntimeRepair(func() { v.calls += "repair" })
	a.OnLaunch(func(game string) { v.calls += game })
	a.SetDownload("endfield", DownloadState{Stage: "completed"})
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "finewine-26.3-3.3.0-r3"})
	v.Tester = ui.NewTester(a.View, w, h)
	v.press(t, "设置", "")
	return v
}

func (v *runtimeView) enableChannel() {
	v.app.OnRuntimeCheck(func() { v.calls += "check" })
	v.app.OnRuntimeUpdate(func() { v.calls += "update" })
	v.Frame()
}

func (v *runtimeView) visible(t *testing.T, label string) {
	t.Helper()
	r, ok := v.Find(label)
	if !ok {
		t.Fatalf("missing %q in %v", label, v.Texts())
	}
	if r.Y+r.H > float32(v.height) || r.Y < headerHeight || r.H == 0 {
		v.Scroll(float32(v.width)/2, float32(v.height)/2, 0, r.Y-float32(v.height)/2)
		v.Advance(300 * time.Millisecond)
		r, ok = v.Find(label)
	}
	if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(v.width) || r.Y+r.H > float32(v.height) {
		t.Fatalf("%q outside settings viewport: %+v", label, r)
	}
}

func (v *runtimeView) absent(t *testing.T, labels ...string) {
	t.Helper()
	for _, label := range labels {
		if _, ok := v.Find(label); ok {
			t.Fatalf("unexpected %q in %v", label, v.Texts())
		}
	}
}

// An empty expectation also checks that disabled buttons dispatch nothing.
func (v *runtimeView) press(t *testing.T, label, want string) {
	t.Helper()
	v.visible(t, label)
	if err := v.Click(label); err != nil {
		t.Fatal(err)
	}
	if v.calls != want {
		t.Fatalf("%s/%s click %q dispatched %q, want %q", v.app.runtime.Stage, v.app.runtime.Update.Stage, label, v.calls, want)
	}
	v.calls = ""
}

func TestRuntimeFallbackAndResetControls(t *testing.T) {
	for _, size := range [][2]int{{860, 560}, {1080, 700}} {
		for _, optional := range []bool{false, true} {
			t.Run(fmt.Sprintf("%dx%d/optional=%t", size[0], size[1], optional), func(t *testing.T) {
				v := runtimeSettingsView(t, size[0], size[1])
				v.enableChannel()
				a := v.app
				publish := func(stage string, done, total int64, message, problem string, damaged bool) {
					t.Helper()
					if optional {
						a.SetRuntimeUpdate(RuntimeUpdateState{Stage: stage, ID: "finewine-26.3-3.3.0-r4", DoneBytes: done, TotalBytes: total, Message: message, Error: problem, Damaged: damaged})
					} else {
						a.SetRuntime(RuntimeState{Stage: stage, DoneBytes: done, TotalBytes: total, Message: message, Error: problem, Damaged: damaged})
					}
					v.Frame()
					if optional {
						v.visible(t, "FineWine 已就绪")
					} else {
						v.absent(t, checkLabel)
					}
				}
				publish("downloading", 1<<20, 2<<20, "", "", false)
				const deltaProgress = "50.0% · 1.0 MiB / 2.0 MiB"
				v.visible(t, deltaProgress)
				v.press(t, "修复启动环境", "")
				publish("fallback", 0, 460<<20, fallbackText, "", false)
				v.absent(t, deltaProgress)
				v.visible(t, fallbackText)
				v.visible(t, "0.0% · 0 B / 460.0 MiB")
				if optional {
					v.press(t, checkLabel, "check")
					v.press(t, "暂停更新", "update")
				} else {
					v.press(t, "暂停准备", "prepare")
				}
				publish("paused", 115<<20, 460<<20, fallbackText, "", false)
				v.visible(t, fallbackText)
				v.visible(t, "25.0% · 115.0 MiB / 460.0 MiB")
				if optional {
					v.press(t, "继续更新", "update")
				} else {
					v.press(t, "继续准备", "prepare")
				}
				publish("extracting", 2<<20, 8<<20, "", "", false)
				v.visible(t, "25.0% · 2.0 MiB / 8.0 MiB")
				publish("copying", 3<<20, 6<<20, "", "", false)
				v.visible(t, "50.0% · 3.0 MiB / 6.0 MiB")
				v.absent(t, "25.0% · 2.0 MiB / 8.0 MiB")

				const failure = "无法重置损坏的运行环境：permission denied"
				const blocked = "请先退出游戏并等待下载结束，再重新安装运行环境。"
				publish("failed", 0, 0, "", failure, true)
				v.visible(t, failure)
				v.absent(t, checkLabel, "重试更新", "重新准备", "暂停准备", "暂停更新", blocked)
				if a.RuntimeReady() != optional {
					t.Fatal("incorrect launch access after damage")
				}
				v.press(t, resetLabel, "reset")
				a.SetLaunch("arknights-bilibili", LaunchState{Stage: "running"})
				v.Frame()
				v.visible(t, blocked)
				v.press(t, resetLabel, "")
				a.SetLaunch("arknights-bilibili", LaunchState{Stage: "exited"})
				a.SetDownload("arknights", DownloadState{Stage: "downloading"})
				v.Frame()
				v.visible(t, blocked)
				v.press(t, resetLabel, "")
				a.SetDownload("arknights", DownloadState{Stage: "completed"})
				a.SetRuntimeRepair(RuntimeRepairState{Stage: "repairing"})
				v.Frame()
				v.press(t, resetLabel, "")
				if !optional {
					publish("failed", 0, 0, "", "", false)
					v.press(t, "重新准备", "")
					publish("failed", 0, 0, "", failure, true)
				}
				a.SetRuntimeRepair(RuntimeRepairState{Stage: "completed"})
				v.Frame()
				v.absent(t, blocked)
				v.press(t, resetLabel, "reset")
				publish("resetting", 0, 0, "", "", false)
				v.visible(t, "正在重置损坏的运行环境")
				v.absent(t, resetLabel, checkLabel, "暂停准备", "暂停更新", "重新准备", "重试更新")
				v.press(t, "修复启动环境", "")
				if a.RuntimeReady() {
					t.Fatal("reset left launch enabled")
				}
			})
		}
	}
}

func TestRuntimeChannelControls(t *testing.T) {
	for _, size := range [][2]int{{860, 560}, {1080, 700}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			v := runtimeSettingsView(t, size[0], size[1])
			v.visible(t, "FineWine 已就绪")
			v.absent(t, checkLabel, "更新运行环境")
			v.enableChannel()
			v.press(t, checkLabel, "check")
			const updateID = "finewine-26.3-3.3.0-r4"
			for _, tc := range []struct {
				stage, status, problem, action string
				busy                           bool
			}{
				{"checking", "正在检查运行环境更新", "", "", false},
				{"current", "当前运行环境已是最新", "", "", false},
				{"checkFailed", "", "检查运行环境更新失败", "", false},
				{"withdrawn", "", "runtime release no longer authorized", "", false},
				{"available", "发现新版本运行环境 " + updateID, "", "更新运行环境", false},
				{"starting", "正在下载运行环境更新", "", "暂停更新", true},
				{"downloading", "正在下载运行环境更新", "", "暂停更新", true},
				{"pausing", "正在暂停", "", "暂停更新", true},
				{"paused", "运行环境更新已暂停", "", "继续更新", false},
				{"verifying", "正在校验运行环境更新", "", "暂停更新", true},
				{"extracting", "正在安装运行环境更新", "", "暂停更新", true},
				{"copying", "正在安装运行环境更新", "", "暂停更新", true},
				{"failed", "", "运行环境更新包校验失败，已清理损坏的下载缓存，请点击“重试更新”重新下载。", "重试更新", false},
			} {
				t.Run(tc.stage, func(t *testing.T) {
					u := RuntimeUpdateState{Stage: tc.stage, Error: tc.problem}
					if tc.action != "" {
						u.ID = updateID
					}
					if tc.stage == "downloading" || tc.stage == "paused" {
						u.DoneBytes, u.TotalBytes = 1024, 4096
					}
					v.app.SetRuntimeUpdate(u)
					v.Frame()
					v.visible(t, "FineWine 已就绪")
					v.visible(t, "finewine-26.3-3.3.0-r3")
					if tc.status != "" {
						v.visible(t, tc.status)
					}
					if tc.problem != "" {
						v.visible(t, tc.problem)
					}
					if u.TotalBytes != 0 {
						v.visible(t, "25.0% · 1.0 KiB / 4.0 KiB")
					}
					if tc.stage == "checking" {
						v.press(t, checkLabel, "")
					} else {
						v.press(t, checkLabel, "check")
					}
					if tc.action == "" {
						v.absent(t, "更新运行环境", "暂停更新", "继续更新", "重试更新")
					} else if tc.stage == "pausing" {
						v.press(t, tc.action, "")
					} else {
						v.press(t, tc.action, "update")
					}
					if tc.busy {
						v.press(t, "修复启动环境", "")
					}
					if v.app.RuntimeReady() == tc.busy {
						t.Fatalf("unexpected launch readiness for %s", tc.stage)
					}
					if tc.stage == "paused" || tc.stage == "failed" || tc.stage == "downloading" {
						v.press(t, "明日方舟：终末地", "")
						if tc.busy {
							v.press(t, "等待运行环境", "")
						} else {
							v.press(t, "启动游戏", "endfield")
						}
						v.press(t, "设置", "")
					}
				})
			}
			v.app.SetRuntimeUpdate(RuntimeUpdateState{Stage: "available", ID: updateID})
			v.Frame()
			v.press(t, "修复启动环境", "repair")
			v.app.SetRuntimeRepair(RuntimeRepairState{Stage: "repairing"})
			v.Frame()
			v.press(t, "更新运行环境", "")
			v.press(t, "正在修复启动环境", "")
			v.app.SetRuntimeRepair(RuntimeRepairState{Stage: "completed"})
			v.Frame()
			v.press(t, "更新运行环境", "update")
		})
	}
}

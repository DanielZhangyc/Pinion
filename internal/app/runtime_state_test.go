package app

import "testing"

func TestRuntimeWindowState(t *testing.T) {
	a, b := New(), New()
	var calls int
	a.OnRuntimeCheck(func() { calls++ })
	a.OnRuntimeUpdate(func() { calls += 2 })
	a.OnRuntimeReset(func() { calls += 4 })
	a.SetRuntimeUpdate(RuntimeUpdateState{Stage: "paused", ID: "r4", DoneBytes: 7, TotalBytes: 100})
	a.SetRuntime(RuntimeState{Stage: "ready", ID: "r3"})
	a.runtime.onCheck()
	a.runtime.onUpdate()
	a.runtime.onReset()
	if calls != 7 || !a.RuntimeReady() || a.runtime.Update.DoneBytes != 7 || b.runtime.onCheck != nil || b.runtime.onUpdate != nil || b.runtime.onReset != nil || b.runtime.Update.ID != "" {
		t.Fatal("cross-window or lost runtime state")
	}
	for _, stage := range []string{"copying", "extracting", "resetting", "starting", "pausing", "fallback", "downloading", "verifying"} {
		a.SetRuntimeUpdate(RuntimeUpdateState{Stage: stage})
		if a.RuntimeResetAvailable() || a.RuntimeReady() {
			t.Fatal(stage)
		}
	}
	a.SetRuntimeUpdate(RuntimeUpdateState{Stage: "failed", Damaged: true})
	if !a.RuntimeReady() || !a.RuntimeResetAvailable() {
		t.Fatal("failed update blocked current")
	}
	a.SetRuntimeRepair(RuntimeRepairState{Stage: "repairing"})
	if a.RuntimeResetAvailable() || a.RuntimeReady() {
		t.Fatal("repair did not exclude reset and launch")
	}
	a.SetRuntimeRepair(RuntimeRepairState{})
	a.SetRuntime(RuntimeState{Stage: "failed", Damaged: true})
	a.SetDownload("arknights-bilibili", DownloadState{Stage: "verifying"})
	if a.RuntimeResetAvailable() {
		t.Fatal("reset during verification")
	}
	a.SetDownload("arknights-bilibili", DownloadState{Stage: "paused"})
	if !a.RuntimeResetAvailable() {
		t.Fatal("paused download blocked reset")
	}
}

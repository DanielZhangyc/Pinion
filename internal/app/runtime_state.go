package app

// RuntimeState is shared by both game pages and published on the UI thread.
type RuntimeState struct {
	Stage, ID, Error, Message  string
	DoneBytes, TotalBytes      int64
	Damaged                    bool
	Update                     RuntimeUpdateState
	onCheck, onUpdate, onReset func()
}

type RuntimeUpdateState struct {
	Stage, ID, Error, Message string
	DoneBytes, TotalBytes     int64
	Damaged                   bool
}

func (a *App) SetRuntime(state RuntimeState) {
	state.Update = a.runtime.Update
	state.onCheck, state.onUpdate, state.onReset = a.runtime.onCheck, a.runtime.onUpdate, a.runtime.onReset
	a.runtime = state
}
func (a *App) SetRuntimeUpdate(state RuntimeUpdateState) { a.runtime.Update = state }
func (a *App) OnRuntimeCheck(fn func())                  { a.runtime.onCheck = fn }
func (a *App) OnRuntimeUpdate(fn func())                 { a.runtime.onUpdate = fn }
func (a *App) OnRuntimeReset(fn func())                  { a.runtime.onReset = fn }
func (a *App) OnRuntimeAction(fn func())                 { a.onRuntimeAction = fn }
func (a *App) OnInstallRosetta(fn func())                { a.onInstallRosetta = fn }

func (a *App) RuntimeReady() bool {
	return a.runtime.Stage == "ready" && !a.runtime.Update.Busy() && a.runtimeRepair.Stage != "repairing"
}

func (a *App) RuntimeResetAvailable() bool {
	if a.runtimeRepair.Stage == "repairing" || a.runtime.busy() || a.runtime.Update.Busy() {
		return false
	}
	for _, game := range []string{"arknights", "arknights-bilibili", "endfield"} {
		if a.GameBusy(game) {
			return false
		}
		switch a.downloads[game].Stage {
		case "preparing", "downloading", "extracting", "verifying", "pausing":
			return false
		}
	}
	return true
}

func (s RuntimeState) busy() bool {
	return s.Stage == "checking" || runtimeInstalling(s.Stage)
}

func (s RuntimeUpdateState) Busy() bool {
	return runtimeInstalling(s.Stage)
}

func runtimeInstalling(stage string) bool {
	switch stage {
	case "starting", "downloading", "verifying", "extracting", "copying", "fallback", "pausing", "resetting":
		return true
	}
	return false
}

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"pinion/internal/app"
	"pinion/internal/settings"

	"github.com/egoist/mygo/ui"
)

func TestChannelSaveKeepsLatestSelection(t *testing.T) {
	store := settings.New(filepath.Join(t.TempDir(), "settings.json"))
	d := &downloads{store: store}
	old := &channelSave{game: "arknights-bilibili"}
	latest := &channelSave{game: "arknights"}
	d.channel.Store(old)
	d.channel.Store(latest)
	// Deliberately run the older worker after the newer one has persisted.
	for _, request := range []*channelSave{latest, old} {
		if err := d.saveChannel(request); err != nil {
			t.Fatal(err)
		}
	}
	if prefs, err := store.Load(); err != nil || prefs.Games.ArknightsChannel != latest.game {
		t.Fatalf("saved preferences = %+v, %v", prefs, err)
	}
}

func TestChannelLoadKeepsSelectionMadeWhileLoading(t *testing.T) {
	screen := app.New()
	d := &downloads{screen: screen}
	view := ui.NewTester(screen.View, 1080, 700)
	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	initial := d.channel.Load()
	screen.OnSelectChannel(func(game string) { d.channel.Store(&channelSave{game: game}) })
	if err := view.Click("B 服"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	if d.channel.Load() == initial {
		t.Fatal("channel selection was not delivered")
	}
	d.restoreChannel(initial, "arknights")
	if got := screen.SelectedGame(); got != "arknights-bilibili" {
		t.Fatalf("stale settings restored %q over the user's selection", got)
	}
}

func TestDirectoryRecoveryKeepsLatestChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	screen := app.New()
	store := settings.New(path)
	d := &downloads{screen: screen, store: store}
	view := ui.NewTester(screen.View, 1080, 700)
	if err := view.Click("明日方舟"); err != nil {
		t.Fatal(err)
	}
	request := &channelSave{game: "arknights-bilibili"}
	d.channel.Store(request)
	channelErr := d.saveChannel(request)
	if channelErr == nil {
		t.Fatal("channel write accepted corrupt settings")
	}
	d.channelSaved(request, channelErr)
	view.Frame()
	const warning = "渠道选择未保存，重启后可能恢复原选择"
	if !view.HasText(warning) {
		t.Fatal("current channel save failure did not appear")
	}
	directory := t.TempDir()
	saved, err := d.saveDirectory(directory)
	if err != nil {
		t.Fatal(err)
	}
	want := settings.Default()
	want.Downloads.Directory = directory
	want.Games.ArknightsChannel = request.game
	prefs, err := store.Load()
	if err != nil || prefs != want {
		t.Fatalf("recovered preferences = %+v, %v; want %+v", prefs, err, want)
	}
	d.directorySaved(saved)
	d.channelSaved(request, errors.New("late result from the earlier save"))
	view.Frame()
	if view.HasText(warning) {
		t.Fatal("stale channel save failure appeared after successful recovery")
	}
}

func TestAccentColorSaveKeepsLatestSelection(t *testing.T) {
	store := settings.New(filepath.Join(t.TempDir(), "settings.json"))
	d := &downloads{store: store}
	old := &accentSave{hex: "#c46d1b"}
	latest := &accentSave{hex: "#1f7a5a"}
	d.accent.Store(old)
	d.accent.Store(latest)
	for _, request := range []*accentSave{latest, old} {
		if err := d.saveAccentColor(request); err != nil {
			t.Fatal(err)
		}
	}
	if prefs, err := store.Load(); err != nil || prefs.Appearance.AccentColor != latest.hex {
		t.Fatalf("saved preferences = %+v, %v", prefs, err)
	}
}

func TestAccentColorLoadKeepsSelectionMadeWhileLoading(t *testing.T) {
	screen := app.New()
	d := &downloads{screen: screen}
	view := ui.NewTester(screen.View, 1080, 700)
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	initial := d.accent.Load()
	screen.OnAccentColorChange(func(hex string) { d.accent.Store(&accentSave{hex: hex}) })
	if err := view.Click("主题色：松青"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	if d.accent.Load() == initial {
		t.Fatal("accent selection was not delivered")
	}
	d.restoreAccentColor(initial, "#5856d6")
	if got := screen.AccentColor(); got != "#1f7a5a" {
		t.Fatalf("stale settings restored %q over the user's selection", got)
	}
}

func TestDirectoryRecoveryKeepsLatestAccentColor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	screen := app.New()
	store := settings.New(path)
	d := &downloads{screen: screen, store: store}
	d.accent.Store(&accentSave{hex: "#c93b47"})
	directory := t.TempDir()
	if _, err := d.saveDirectory(directory); err != nil {
		t.Fatal(err)
	}
	prefs, err := store.Load()
	if err != nil || prefs.Downloads.Directory != directory || prefs.Appearance.AccentColor != "#c93b47" {
		t.Fatalf("recovered preferences = %+v, %v", prefs, err)
	}
}

func TestFutureVersionRefusedBySaveDirectoryAndStartupLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	raw := []byte("{\n  \"schema_version\": 99,\n  \"downloads\": {\n    \"directory\": \"/tmp/future-games\"\n  },\n  \"future_flag\": true\n}\n")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	screen := app.New()
	store := settings.New(path)
	d := &downloads{screen: screen, store: store, choosing: true}

	// Startup load surfaces a clear Chinese upgrade message.
	prefs, loadErr := d.loadSettings()
	if !errors.Is(loadErr, settings.ErrUnsupportedVersion) {
		t.Fatalf("loadSettings() err = %v; want ErrUnsupportedVersion", loadErr)
	}
	var unsupported *settings.UnsupportedVersionError
	if !errors.As(loadErr, &unsupported) || unsupported.Found != 99 || unsupported.Supported != settings.CurrentSchemaVersion {
		t.Fatalf("UnsupportedVersionError = %+v; want Found=99 Supported=%d", unsupported, settings.CurrentSchemaVersion)
	}
	wantMsg := fmt.Sprintf("配置文件版本过新（v99，当前仅支持 v%d），请升级 Pinion 后再修改设置", settings.CurrentSchemaVersion)
	if got := formatLoadSettingsError(loadErr).Error(); got != wantMsg {
		t.Fatalf("formatLoadSettingsError() = %q; want %q", got, wantMsg)
	}

	d.applyLoadedSettings(nil, nil, prefs, loadErr)
	if d.choosing || d.directory != "" {
		t.Fatalf("applyLoadedSettings state = choosing:%v directory:%q; want false, empty", d.choosing, d.directory)
	}
	view := ui.NewTester(screen.View, 1080, 700)
	if err := view.Click("设置"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	if !view.HasText("无法使用此目录") {
		t.Fatal("settings page did not render directory error state after future-version load failure")
	}

	// saveDirectory must refuse to overwrite future-version settings even when pending selections exist.
	d.channel.Store(&channelSave{game: settings.ArknightsChannelBilibili})
	d.accent.Store(&accentSave{hex: "#1f7a5a"})
	req := d.stageGraphics(app.DefaultEndfieldGraphicsState())
	graphicsErr := d.saveGraphics(req)
	if !errors.Is(graphicsErr, settings.ErrUnsupportedVersion) {
		t.Fatalf("saveGraphics: %v", graphicsErr)
	}
	d.graphicsSaved(req, graphicsErr)
	saved, saveErr := d.saveDirectory(t.TempDir())
	if saved != nil || !errors.Is(saveErr, settings.ErrUnsupportedVersion) {
		t.Fatalf("saveDirectory() = %v, %v; want nil, ErrUnsupportedVersion", saved, saveErr)
	}
	if got := formatSaveDirectoryError(saveErr).Error(); got != wantMsg {
		t.Fatalf("formatSaveDirectoryError() = %q; want %q", got, wantMsg)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, raw) {
		t.Fatalf("future-version settings.json was modified:\ngot:  %q\nwant: %q", after, raw)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".bak") {
			t.Fatalf("unexpected backup file %q created for future-version config", entry.Name())
		}
	}
}

func TestGraphicsSaveLatestOffline(t *testing.T) {
	d := &downloads{screen: app.New(), store: settings.New(filepath.Join(t.TempDir(), "settings.json"))}
	want := settings.Default()
	want.Downloads.Directory = filepath.Join(t.TempDir(), "offline", "Games")
	want.Appearance.AccentColor = "#1f7a5a"
	want.Games.ArknightsChannel = settings.ArknightsChannelBilibili
	want.Games.Endfield = settings.GameSettings{LaunchMode: settings.LaunchModeAutomation, ScriptingResolution: "1920x1080"}
	want.Automation.Dir = "/tmp/fw-501"
	if err := d.store.Update(func(p *settings.Settings) error {
		*p = want
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	state := app.DefaultEndfieldGraphicsState()
	old := d.stageGraphics(state)
	state.Backend, state.FrameCap, state.RetinaMode = "dxmt", 120, false
	latest := d.stageGraphics(state)
	for _, req := range []*graphicsSave{latest, old} {
		if err := d.saveGraphics(req); err != nil {
			t.Fatal(err)
		}
	}
	want.Games.EndfieldGraphics = settings.ResolvedEndfieldGraphics(state).Persisted()
	if got, err := d.store.Load(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("offline save = %+v, %v, want %+v", got, err, want)
	}
}

func TestPanelAndDirectoryPreserveJSONWineDebug(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	d := &downloads{screen: app.New(), store: settings.New(path)}
	var req *graphicsSave
	d.screen.OnChangeEndfieldGraphics(func(state app.EndfieldGraphicsState) { req = d.stageGraphics(state) })
	view := ui.NewTester(d.screen.View, 1080, 700)
	click := func(label string) {
		t.Helper()
		if err := view.Click(label); err != nil {
			t.Fatal(err)
		}
		view.Frame()
	}
	save := func(label string) {
		t.Helper()
		req = nil
		click(label)
		if req == nil {
			t.Fatalf("%s did not stage a change", label)
		}
		if err := d.saveGraphics(req); err != nil {
			t.Fatal(err)
		}
		d.graphicsSaved(req, nil)
		view.Frame()
	}
	click("更多选项")
	click("图形与性能")
	save("DX11 (DXMT)")
	save("60 FPS")
	prefs, err := d.store.Load()
	if err != nil || prefs.Games.EndfieldGraphics.Backend != "dxmt" || *prefs.Games.EndfieldGraphics.FrameCap != 60 || prefs.Games.EndfieldGraphics.WineDebug {
		t.Fatalf("initial panel save = %+v, %v", prefs.Games.EndfieldGraphics, err)
	}
	const edited = `{"schema_version":2,"games":{"endfield_graphics":{"backend":"dxmt","frame_cap":60,"metalfx":"spatial","wine_debug":true}}}`
	if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	saved, err := d.saveDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.directorySaved(saved)
	prefs, err = d.store.Load()
	raw := &settings.EndfieldGraphics{Backend: "dxmt", FrameCap: new(60), MetalFX: "spatial", WineDebug: true}
	if err != nil || prefs.Downloads.Directory != dir || !reflect.DeepEqual(prefs.Games.EndfieldGraphics, raw) {
		t.Errorf("directory change overwrote JSON edits: %+v, %v", prefs.Games.EndfieldGraphics, err)
	}
	for _, label := range []string{"Metal 性能浮层（HUD）", "恢复推荐默认"} {
		save(label)
		prefs, err = d.store.Load()
		want := settings.DefaultEndfieldGraphics()
		want.WineDebug = true
		if label != "恢复推荐默认" {
			want.Backend, want.FrameCap, want.MetalHUD = "dxmt", 60, true
		}
		if err != nil || !reflect.DeepEqual(prefs.Games.EndfieldGraphics, want.Persisted()) {
			t.Errorf("%s saved %+v, %v", label, prefs.Games.EndfieldGraphics, err)
		}
		if snapshot, ok := d.graphicsSnapshot(); !ok || !snapshot.WineDebug {
			t.Errorf("%s lost wine_debug in launch snapshot", label)
		}
	}
}

func TestDirectorySavesPendingGraphicsWithDiskWineDebug(t *testing.T) {
	d := &downloads{screen: app.New(), store: settings.New(filepath.Join(t.TempDir(), "settings.json"))}
	state := app.DefaultEndfieldGraphicsState()
	state.FrameCap = 60
	pending := d.stageGraphics(state)
	disk := settings.DefaultEndfieldGraphics()
	disk.WineDebug = true
	if err := d.store.UpdateEndfieldGraphics(disk); err != nil {
		t.Fatal(err)
	}
	saved, err := d.saveDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d.directorySaved(saved)
	if err := d.saveGraphics(pending); err != nil {
		t.Fatal(err)
	}
	d.graphicsSaved(pending, nil)
	want := settings.ResolvedEndfieldGraphics(state)
	want.WineDebug = true
	prefs, err := d.store.Load()
	if err != nil || !reflect.DeepEqual(prefs.Games.EndfieldGraphics, want.Persisted()) {
		t.Fatalf("directory saved %+v, %v", prefs.Games.EndfieldGraphics, err)
	}
	if snapshot, ok := d.graphicsSnapshot(); !ok || !reflect.DeepEqual(snapshot, want.Persisted()) {
		t.Fatalf("pending launch snapshot = %+v", snapshot)
	}
}

func TestGraphicsInvalidEnumRepair(t *testing.T) {
	for _, action := range []string{"DX11 (DXMT)", "恢复推荐默认"} {
		t.Run(action, func(t *testing.T) { checkGraphicsRepair(t, action) })
	}
}

func checkGraphicsRepair(t *testing.T, action string) {
	d := &downloads{screen: app.New(), store: settings.New(filepath.Join(t.TempDir(), "settings.json")), jobs: make(map[string]*downloadJob)}
	if err := d.store.Update(func(p *settings.Settings) error {
		p.Games.EndfieldGraphics = &settings.EndfieldGraphics{
			Backend: "bad", FrameCap: new(60), MetalFX: "spatial", RetinaMode: new(false), MetalHUD: true, WineDebug: true,
		}
		p.Games.ArknightsChannel = settings.ArknightsChannelBilibili
		p.Appearance.AccentColor = "#1f7a5a"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	prefs, err := d.loadSettings()
	d.applyLoadedSettings(nil, nil, prefs, err)
	want := app.EndfieldGraphicsState{Backend: "vulkan", FrameCap: 60, MetalFX: "spatial", RetinaMode: false, MetalHUD: true, WineDebug: true}
	if err != nil || d.screen.EndfieldGraphics() != want || d.screen.AccentColor() != "#1f7a5a" {
		t.Fatalf("restore: %+v, %v", d.screen.EndfieldGraphics(), err)
	}
	*prefs.Games.EndfieldGraphics.FrameCap = 120
	snapshot, ok := d.graphicsSnapshot()
	if !ok || snapshot.Backend != "bad" || *snapshot.FrameCap != 60 {
		t.Fatalf("invalid snapshot not isolated: %+v", snapshot)
	}
	v := ui.NewTester(d.screen.View, 1080, 700)
	if err := v.Click("明日方舟"); err != nil || d.screen.SelectedGame() != settings.ArknightsChannelBilibili {
		t.Fatalf("restore channel: %s, %v", d.screen.SelectedGame(), err)
	}
	d.channel.Store(&channelSave{game: settings.ArknightsChannelOfficial})
	d.accent.Store(&accentSave{hex: "#c93b47"})
	if err := d.saveChannel(d.channel.Load()); err != nil {
		t.Fatal(err)
	}
	if err := d.saveAccentColor(d.accent.Load()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	saved, err := d.saveDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.directorySaved(saved)
	got, err := d.store.Load()
	if err != nil || got.Downloads.Directory != dir || got.Games.ArknightsChannel != settings.ArknightsChannelOfficial || got.Appearance.AccentColor != "#c93b47" || !reflect.DeepEqual(got.Games.EndfieldGraphics, snapshot) {
		t.Fatalf("unrelated save: %+v, %v", got, err)
	}
	d.screen.OnChangeEndfieldGraphics(func(state app.EndfieldGraphicsState) { d.stageGraphics(state) })
	v = ui.NewTester(d.screen.View, 1080, 700)
	for _, label := range []string{"明日方舟：终末地", "更多选项", "图形与性能", action} {
		if err := v.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if d.graphics.Load() == nil {
		t.Fatal("invalid settings did not enable repair")
	}
	if err := d.saveGraphics(d.graphics.Load()); err != nil {
		t.Fatal(err)
	}
	if action == "DX11 (DXMT)" {
		want.Backend = "dxmt"
	} else {
		want = app.DefaultEndfieldGraphicsState()
		want.WineDebug = true
	}
	if state := d.screen.EndfieldGraphics(); state != want {
		t.Fatalf("after %s: %+v, want %+v", action, state, want)
	}
	got, err = d.store.Load()
	if err != nil || !reflect.DeepEqual(got.Games.EndfieldGraphics, settings.ResolvedEndfieldGraphics(want).Persisted()) {
		t.Fatalf("repair: %+v, %v", got.Games.EndfieldGraphics, err)
	}
}

func TestGraphicsDirectoryRecovery(t *testing.T) {
	for _, edited := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited=%t", edited), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			d := &downloads{screen: app.New(), store: settings.New(path)}
			prefs, err := d.loadSettings()
			d.applyLoadedSettings(nil, nil, prefs, err)
			v := ui.NewTester(d.screen.View, 1080, 700)
			if !v.HasText("图形设置无效") {
				t.Fatal("missing corrupt settings warning")
			}
			want := settings.DefaultEndfieldGraphics()
			var req *graphicsSave
			if edited {
				d.screen.OnChangeEndfieldGraphics(func(state app.EndfieldGraphicsState) { req = d.stageGraphics(state) })
				for _, label := range []string{"更多选项", "图形与性能", "DX11 (DXMT)"} {
					if err := v.Click(label); err != nil {
						t.Fatal(err)
					}
				}
				want.Backend = "dxmt"
				if req == nil {
					t.Fatal("missing graphics selection")
				}
				err = d.saveGraphics(req)
				if err == nil {
					t.Fatal("graphics edit overwrote corrupt JSON")
				}
				d.graphicsSaved(req, err)
				v.Frame()
				if !v.HasText("图形设置未保存") {
					t.Fatal("missing graphics save warning")
				}
			}
			saved, saveErr := d.saveDirectory(t.TempDir())
			if saveErr != nil {
				t.Fatal(saveErr)
			}
			d.directorySaved(saved)
			if edited {
				d.graphicsSaved(req, err)
			}
			v = ui.NewTester(d.screen.View, 1080, 700)
			if v.HasText("图形设置无效") || v.HasText("图形设置未保存") {
				t.Fatal("stale warning after recovery")
			}
			snapshot, ok := d.graphicsSnapshot()
			if !ok || !reflect.DeepEqual(snapshot, want.Persisted()) || d.screen.EndfieldGraphics() != app.EndfieldGraphicsState(want) {
				t.Fatalf("recovery snapshot %+v", snapshot)
			}
			prefs, err = d.store.Load()
			resolved, resolveErr := prefs.Games.EndfieldGraphics.Resolve()
			if err != nil || resolveErr != nil || resolved != want {
				t.Fatalf("recovered graphics %+v, %v, %v", resolved, err, resolveErr)
			}
		})
	}
}

func TestSharedStoreConcurrentDownloadsAndLaunches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := settings.New(path)
	initial := settings.Default()
	initial.Automation.Dir = "/tmp/fw-501"
	if err := store.Save(initial); err != nil {
		t.Fatal(err)
	}

	d := &downloads{store: store}
	l := &launches{
		store: store,
		games: map[string]*gameLaunch{
			"arknights":          {},
			"arknights-bilibili": {},
			"endfield":           {},
		},
	}

	targetDir := t.TempDir()
	const iterations = 20
	errCh := make(chan error, 6*iterations)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range iterations {
			state := settings.DefaultEndfieldGraphics()
			state.MetalHUD = i%2 != 0
			req := &graphicsSave{graphics: state}
			d.graphics.Store(req)
			if err := d.saveGraphics(req); err != nil {
				errCh <- fmt.Errorf("saveGraphics: %w", err)
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for range iterations {
			if _, err := d.saveDirectory(targetDir); err != nil {
				errCh <- fmt.Errorf("saveDirectory: %w", err)
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		channels := []string{settings.ArknightsChannelOfficial, settings.ArknightsChannelBilibili}
		for i := range iterations {
			req := &channelSave{game: channels[i%len(channels)]}
			if i == iterations-1 {
				req = &channelSave{game: settings.ArknightsChannelBilibili}
			}
			d.channel.Store(req)
			if err := d.saveChannel(req); err != nil {
				errCh <- fmt.Errorf("saveChannel: %w", err)
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		accents := []string{"#c46d1b", "#1f7a5a"}
		for i := range iterations {
			req := &accentSave{hex: accents[i%len(accents)]}
			if i == iterations-1 {
				req = &accentSave{hex: "#1f7a5a"}
			}
			d.accent.Store(req)
			if err := d.saveAccentColor(req); err != nil {
				errCh <- fmt.Errorf("saveAccentColor: %w", err)
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for range iterations {
			if err := l.saveMode("arknights", string(settings.LaunchModeAutomation), "1920x1080"); err != nil {
				errCh <- fmt.Errorf("saveMode arknights: %w", err)
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for range iterations {
			if err := l.saveMode("endfield", string(settings.LaunchModeAutomation), "2560x1440"); err != nil {
				errCh <- fmt.Errorf("saveMode endfield: %w", err)
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}

	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := settings.Settings{
		SchemaVersion: settings.CurrentSchemaVersion,
		Downloads:     settings.DownloadsSettings{Directory: targetDir},
		Appearance:    settings.AppearanceSettings{AccentColor: "#1f7a5a"},
		Games: settings.GamesSettings{
			ArknightsChannel: settings.ArknightsChannelBilibili,
			Arknights: settings.GameSettings{
				LaunchMode:          settings.LaunchModeAutomation,
				ScriptingResolution: "1920x1080",
			},
			Endfield: settings.GameSettings{
				LaunchMode:          settings.LaunchModeAutomation,
				ScriptingResolution: "2560x1440",
			},
		},
		Automation: settings.AutomationSettings{Dir: "/tmp/fw-501"},
	}
	graphics := settings.DefaultEndfieldGraphics()
	graphics.MetalHUD = true
	want.Games.EndfieldGraphics = graphics.Persisted()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("concurrent shared-store settings =\n%+v\nwant:\n%+v", got, want)
	}
}

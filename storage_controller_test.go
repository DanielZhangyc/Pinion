package main

import (
	"context"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"
	"pinion/internal/launch"
	"pinion/internal/paths"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const storageChild = "PINION_TEST_STORAGE_LOOP"

// App.Run owns the process's first thread. Use a dedicated test process for
// the native event loop; never run the launcher's main or startup services.
func TestMain(m *testing.M) {
	if os.Getenv(storageChild) != "1" {
		os.Exit(m.Run())
	}
	layout, err := paths.Resolve()
	if err != nil || layout.UserData == "" {
		panic("isolated layout required")
	}
	mygo.App.SetPath(mygo.PathUserData, layout.UserData)
	mygo.App.SetPath(mygo.PathCache, layout.Cache)
	mygo.App.SetPath(mygo.PathLogs, layout.Logs)
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyProhibited)
	mygo.App.OnWindowAllClosed(func() {})
	result := make(chan int, 1)
	mygo.App.WhenReady(func() { go func() { result <- m.Run(); mygo.App.Quit() }() })
	if err := mygo.App.Run(); err != nil {
		panic(err)
	}
	os.Exit(<-result)
}

// Observe the real child context's release at the end of Window.Update. Use
// context's AfterFunc extension point rather than polling or delaying input.
type storageEvents struct {
	context.Context
	released chan struct{}
}

func (e storageEvents) Value(key any) any { return context.WithoutCancel(e.Context).Value(key) }
func (e storageEvents) AfterFunc(fn func()) func() bool {
	stop := context.AfterFunc(e.Context, fn)
	return func() bool {
		ok := stop()
		e.released <- struct{}{}
		return ok
	}
}

func storageOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func runControllerTest(t *testing.T, run func(*testing.T, *mygo.Window, *app.Artwork)) {
	t.Helper()
	if os.Getenv(storageChild) != "1" {
		tmp, err := filepath.EvalSymlinks(t.TempDir())
		storageOK(t, err)
		data := filepath.Join(tmp, "Data")
		storageOK(t, os.Mkdir(data, 0700))
		env := append(os.Environ(), "TMPDIR="+tmp, paths.DataRootEnvironment+"="+data, "GOPROXY=off", "PINION_TEST_STORAGE_OUTPUT="+tmp)
		install := exec.Command("direnv", "exec", ".", "go", "test", "./internal/download", "-count=1", "-run", "^TestStorageUIInstall$")
		install.Env = env
		if out, err := install.CombinedOutput(); err != nil {
			t.Fatalf("install: %v %s", err, out)
		}
		child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=120s")
		child.Env = append(env, storageChild+"=1")
		out, err := child.CombinedOutput()
		t.Logf("%s", out)
		storageOK(t, err)
		return
	}
	// Pair with TestDistributionProcessAttribution's exclusive lock on
	// the same repository inode, including in another linked worktree.
	// An exported source tree without .git shares its read-only go.mod.
	path := "go.mod"
	if _, err := os.Lstat(".git"); !errors.Is(err, os.ErrNotExist) {
		storageOK(t, err)
		common, err := exec.Command("git", "--git-dir=.git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
		storageOK(t, err)
		path = strings.TrimSpace(string(common))
	}
	lock, err := os.Open(path)
	storageOK(t, err)
	defer lock.Close()
	storageOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_SH))
	window := mygo.NewWindow(mygo.WindowOptions{Hidden: true, Width: 860, Height: 560, Content: ui.View(func(*ui.Context) {})})
	defer window.Destroy()
	art, err := app.LoadArtwork()
	storageOK(t, err)
	run(t, window, art)
}

func TestStorageController(t *testing.T) {
	runControllerTest(t, testStorageController)
}

func testStorageController(t *testing.T, window *mygo.Window, art *app.Artwork) {
	for _, tc := range []struct {
		name string
		w, h int
		dark bool
	}{
		{"light-small", 860, 560, false}, {"dark-small", 860, 560, true}, {"light-large", 1080, 700, false}, {"dark-large", 1080, 700, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newStorageView(t, window, art, tc.name, tc.w, tc.h, tc.dark)
			v.settingsAfterCleanupFailure(t)
			v = newStorageView(t, window, art, tc.name, tc.w, tc.h, tc.dark)
			v.uninstallChannels(t)
		})
	}
	t.Run("locks", func(t *testing.T) {
		v := newStorageView(t, window, art, "locks", 860, 560, false)
		v.locks(t)
	})
	t.Run("checking", func(t *testing.T) {
		v := newStorageView(t, window, art, "checking", 860, 560, false)
		v.checking(t)
	})
}

type storageView struct {
	*ui.Tester
	d        *downloads
	name     string
	w, h     int
	launched string
}

func newStorageView(t *testing.T, window *mygo.Window, art *app.Artwork, name string, w, h int, dark bool) *storageView {
	screen := app.New()
	screen.SetArtwork(art)
	screen.SetRuntime(app.RuntimeState{Stage: "ready"})
	dir := filepath.Join(os.Getenv("PINION_TEST_STORAGE_OUTPUT"), name, "Downloads")
	d := &downloads{screen: screen, window: window, ctx: t.Context(), directory: dir, choosing: true, jobs: make(map[string]*downloadJob)}
	v := &storageView{d: d, name: name, w: w, h: h}
	screen.OnLaunch(func(game string) { v.launched = game })
	screen.OnChooseDirectory(d.chooseDirectory)
	for _, game := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		key := string(game)
		record := storageInstallRecord(t, dir, game)
		d.nextToken++
		job := &downloadJob{token: d.nextToken, state: app.DownloadState{Updating: game == download.Arknights}}
		d.jobs[key] = job
		d.finish(key, job.token, nil, record, false)
		mygo.RunOnMain(func() {})
		if job.state.Stage != "completed" || job.installed.CleanupWarning != record.CleanupWarning || !screen.GameLaunchable(key) || job.checkCancel != nil {
			t.Fatalf("finish %s: %+v", game, job.state)
		}
	}
	v.Tester = ui.NewTester(screen.View, w, h)
	v.SetDark(dark)
	v.Advance(400 * time.Millisecond)
	return v
}

func storageInstallRecord(t *testing.T, dir string, game download.GameID) download.Record {
	t.Helper()
	record, err := download.New(dir).LoadRecord(game)
	storageOK(t, err)
	warning, err := os.ReadFile(filepath.Join(filepath.Dir(dir), string(game)+".warning"))
	storageOK(t, err)
	record.CleanupWarning = errors.New(string(warning))
	return record
}

func (v *storageView) need(t *testing.T, text string) {
	t.Helper()
	if !v.HasText(text) {
		t.Fatalf("missing %q in %v", text, v.Texts())
	}
}
func (v *storageView) box(t *testing.T, label string) ui.Rect {
	t.Helper()
	r, ok := v.Find(label)
	if !ok {
		t.Fatalf("missing %q in %v", label, v.Texts())
	}
	return r
}
func (v *storageView) align(t *testing.T, label string, y float32) {
	t.Helper()
	r := v.box(t, label)
	mygo.RunOnMain(func() {
		v.Scroll(float32(v.w)*.7, float32(v.h)/2, 0, r.Y-y)
		v.Advance(360 * time.Millisecond)
	})
}
func (v *storageView) visible(t *testing.T, label string) {
	t.Helper()
	r := v.box(t, label)
	if r.Y < 65 || r.Y+r.H > float32(v.h)-15 {
		v.align(t, label, float32(v.h)/2)
		r = v.box(t, label)
	}
	if r.X < 0 || r.Y < 44 || r.X+r.W > float32(v.w) || r.Y+r.H > float32(v.h) || r.W <= 0 || r.H <= 0 {
		t.Fatalf("%q clipped: %+v", label, r)
	}
}
func (v *storageView) click(t *testing.T, label string) {
	t.Helper()
	v.visible(t, label)
	var err error
	mygo.RunOnMain(func() {
		err = v.Click(label)
		v.Advance(360 * time.Millisecond)
	})
	storageOK(t, err)
}

func (v *storageView) settingsAfterCleanupFailure(t *testing.T) {
	for _, game := range []string{"endfield", "arknights", "arknights-bilibili"} {
		switch game {
		case "arknights":
			v.click(t, "明日方舟")
		case "arknights-bilibili":
			v.click(t, "B 服")
		}
		if v.HasText("仍有残留下载包") || v.HasText("存储空间") {
			t.Errorf("%s cleanup guidance still visible: %v", game, v.Texts())
		}
		v.click(t, "启动游戏")
		if v.launched != game {
			t.Fatalf("launch %s dispatched %s", game, v.launched)
		}
	}
	repairs := 0
	v.d.screen.OnRuntimeRepair(func() { repairs++ })
	v.click(t, "设置")
	for _, label := range []string{"通用", "游戏下载目录", "运行环境", "启动缓存", "修复启动环境"} {
		v.need(t, label)
	}
	for _, label := range []string{"存储空间", "按需查看 Pinion 数据占用与下载缓存", "Pinion 数据总占用", "清理所选", "确认清理下载缓存"} {
		if v.HasText(label) {
			t.Errorf("obsolete settings entry %q", label)
		}
	}
	if _, ok := v.Find("展开"); ok {
		t.Error("manual storage toggle still available")
	}
	v.settingsShot(t)
	v.click(t, "修复启动环境")
	if repairs != 1 {
		t.Fatal("runtime repair action unavailable")
	}
	v.d.screen.SetDownloadDirectory(v.d.directory, false, nil)
	v.Frame()
	v.visible(t, "更改目录")
	if v.HasText("存储空间") {
		t.Error("storage settings present with download directory")
	}
}

func (v *storageView) uninstallChannels(t *testing.T) {
	d := v.d
	d.choosing = false
	d.screen.SetDownloadDirectory(d.directory, false, nil)
	d.screen.OnDownload(d.act)
	d.screen.OnUninstall(d.prepareUninstall)
	v.Frame()
	for _, game := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		exe := "Arknights.exe"
		switch game {
		case download.Endfield:
			exe = "Endfield.exe"
		case download.Arknights:
			v.click(t, "明日方舟")
		case download.ArknightsBilibili:
			v.click(t, "B 服")
		}
		id := string(game)
		if d.screen.SelectedGame() != id {
			t.Fatal("wrong channel", d.screen.SelectedGame())
		}
		program := filepath.Join(d.jobs[id].installed.Directory, exe)
		v.uninstallMenu(t)
		v.finalShot(t, id+"-menu")
		v.click(t, "卸载游戏")
		v.finalShot(t, id+"-confirm")
		v.click(t, "取消")
		if !d.screen.GameLaunchable(id) {
			t.Fatal("cancel disabled launch", game)
		}
		if game == download.Endfield {
			lock, err := os.Open(filepath.Join(d.directory, id, ".lock"))
			storageOK(t, err)
			defer lock.Close()
			storageOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			v.uninstallMenu(t)
			v.click(t, "卸载游戏")
			v.click(t, "确认卸载")
			v.awaitController(t, func() bool { return v.HasText("游戏运行中或正在下载更新，暂不可卸载") })
			v.finalShot(t, id+"-busy")
			storageOK(t, lock.Close())
			v.click(t, "取消")
		}
		v.uninstallMenu(t)
		v.click(t, "卸载游戏")
		v.click(t, "确认卸载")
		v.awaitController(t, func() bool { return v.HasText("下载游戏") })
		v.visible(t, "下载游戏")
		v.finalShot(t, id+"-removed")
		if _, err := download.New(d.directory).LoadRecord(game); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("channel record survived", game, err)
		}
		for _, name := range []string{program, cachePack(d.directory, game)} {
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(name, err)
			}
		}
	}
}

func (v *storageView) finalShot(t *testing.T, state string) {
	t.Helper()
	if os.Getenv("PINION_FINAL_SHOTS") == "1" {
		v.writeShot(t, filepath.Join("final", v.name), state)
	}
}

func (v *storageView) settingsShot(t *testing.T) {
	t.Helper()
	v.finalShot(t, "settings")
	if os.Getenv("PINION_SETTINGS_SHOTS") == "1" {
		v.writeShot(t, "settings-4", v.name)
	}
}

func (v *storageView) writeShot(t *testing.T, group, state string) {
	t.Helper()
	if v.d != nil && v.d.directory != "" {
		if r, ok := v.Find(v.d.directory); ok && r.W > 0 && r.H > 0 && r.Y+r.H > 0 && r.Y < float32(v.h) {
			t.Fatalf("private path visible: %v", r)
		}
	}
	dir := filepath.Join(".local", "uninstall-review", group)
	storageOK(t, os.MkdirAll(dir, 0700))
	f, err := os.OpenFile(filepath.Join(dir, state+".png"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	storageOK(t, err)
	storageOK(t, errors.Join(png.Encode(f, v.Image()), f.Close()))
}

func (v *storageView) locks(t *testing.T) {
	dir := v.d.directory
	v.d.choosing = false
	official, err := launch.LockForUpdate(download.Arknights, dir)
	storageOK(t, err)
	defer official.Close()
	if lock, err := launch.LockForUpdate(download.Arknights, dir); !errors.Is(err, launch.ErrAlreadyRunning) || lock != nil {
		t.Fatalf("launch lock not respected: %v", err)
	}
	file, err := os.Open(filepath.Join(dir, "endfield", ".lock"))
	storageOK(t, err)
	defer file.Close()
	storageOK(t, syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	v.idleCleanup(t, time.Now())
	for _, game := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		_, err := os.Stat(filepath.Join(dir, string(game), "versions", "2.0", "cache", "package.zip.002"))
		if game == download.ArknightsBilibili {
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Bilibili cleanup: %v", err)
			}
		} else {
			storageOK(t, err)
		}
		_, err = download.New(dir).LoadRecord(game)
		storageOK(t, err)
		if !v.d.screen.GameLaunchable(string(game)) {
			t.Fatal("maintenance changed launch state", game)
		}
	}
	storageOK(t, file.Close())
	storageOK(t, official.Close())
	v.idleCleanup(t, time.Now().Add(2*time.Minute))
	for _, game := range []download.GameID{download.Endfield, download.Arknights} {
		if _, err := os.Stat(cachePack(dir, game)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s did not retry after lock release: %v", game, err)
		}
	}
}

func cachePack(dir string, game download.GameID) string {
	return filepath.Join(dir, string(game), "versions", "2.0", "cache", "package.zip.002")
}

func (v *storageView) idleCleanup(t *testing.T, now time.Time) {
	t.Helper()
	mygo.RunOnMain(func() { v.d.maintainCaches(now) })
	v.awaitController(t, func() bool { return v.d.maintenance == nil })
}

func (v *storageView) checking(t *testing.T) {
	// ResolveUpdate reads the ownership marker before any network access.
	// Rendezvous with that open via a FIFO. EOF fails resolution offline.
	marker := filepath.Join(v.d.directory, "arknights", ".gryph-download.json")
	storageOK(t, os.Rename(marker, marker+".saved"))
	storageOK(t, syscall.Mkfifo(marker, 0600))
	job := v.d.jobs["arknights"]
	v.d.choosing = false
	job.state.Stage = "ready"
	// Observe only this action. Other maintenance workers own independent
	// child contexts and must not satisfy the release assertion below.
	events := storageEvents{v.d.ctx, make(chan struct{}, 1)}
	v.d.ctx = events
	v.d.act("arknights")
	v.d.ctx = events.Context
	if job.cancel == nil || !job.started || !job.state.Updating || job.state.Stage != "checking" {
		t.Fatal("update did not start")
	}
	writer, err := os.OpenFile(marker, os.O_WRONLY, 0)
	storageOK(t, err)
	defer writer.Close()
	storageOK(t, os.Rename(marker+".saved", marker))
	v.d.chooseDirectory()
	if v.d.choosing || v.d.directory == "" || v.d.screen.GameLaunchable("arknights") {
		t.Fatal("active update allowed a directory change or launch")
	}
	v.idleCleanup(t, time.Now())
	if _, err := os.Stat(cachePack(v.d.directory, download.Arknights)); err != nil {
		t.Fatalf("cleaned during update resolution: %v", err)
	}
	if _, err := os.Stat(cachePack(v.d.directory, download.ArknightsBilibili)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unrelated channel not cleaned: %v", err)
	}
	v.d.choosing = true
	storageOK(t, writer.Close())
	select {
	case <-events.released:
	case <-time.After(10 * time.Second):
		t.Fatal("update did not release its context")
	}
	v.awaitController(t, func() bool { return job.cancel == nil })
	if job.cancel != nil || !strings.Contains(job.state.Error, "ownership marker mismatch") {
		t.Fatalf("unexpected update outcome: %+v", job.state)
	}
	if !v.d.screen.GameLaunchable("arknights") || job.installed.CleanupWarning == nil {
		t.Fatal("failed update lost the previous installation")
	}
}

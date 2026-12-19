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
			v.exercise(t)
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
	for _, action := range []string{"leave", "collapse", "switch"} {
		t.Run(action, func(t *testing.T) {
			v := newStorageView(t, window, art, action, 860, 560, false)
			v.interrupt(t)
		})
	}
}

type storageView struct {
	*ui.Tester
	d        *downloads
	events   storageEvents
	name     string
	w, h     int
	launched string
}

func newStorageView(t *testing.T, window *mygo.Window, art *app.Artwork, name string, w, h int, dark bool) *storageView {
	screen := app.New()
	screen.SetArtwork(art)
	screen.SetRuntime(app.RuntimeState{Stage: "ready"})
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	events := storageEvents{ctx, make(chan struct{}, 1)}
	dir := filepath.Join(os.Getenv("PINION_TEST_STORAGE_OUTPUT"), name, "Downloads")
	d := &downloads{screen: screen, window: window, ctx: events, directory: dir, choosing: true, jobs: make(map[string]*downloadJob)}
	v := &storageView{d: d, events: events, name: name, w: w, h: h}
	screen.OnLaunch(func(game string) { v.launched = game })
	screen.OnStorage(d.storage)
	screen.OnChooseDirectory(d.chooseDirectory)
	for _, game := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		key := string(game)
		record := storageInstallRecord(t, dir, game)
		d.nextToken++
		job := &downloadJob{token: d.nextToken, state: app.DownloadState{Updating: game == download.Arknights}}
		d.jobs[key] = job
		d.finish(key, job.token, nil, record, false)
		mygo.RunOnMain(func() {})
		if job.state.Stage != "completed" || job.state.CleanupWarning == "" || job.checkCancel != nil {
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
func (v *storageView) wait(t *testing.T) {
	t.Helper()
	select {
	case <-v.events.released:
	case <-time.After(10 * time.Second):
		t.Fatal("storage job did not release its context")
	}
	mygo.RunOnMain(func() {
		v.Frame()
		v.Advance(360 * time.Millisecond)
	})
}
func (v *storageView) request(t *testing.T, label string) {
	t.Helper()
	v.visible(t, label)
	var err error
	mygo.RunOnMain(func() { err = v.Click(label) })
	storageOK(t, err)
	v.wait(t)
}
func (v *storageView) shot(t *testing.T, state string) {
	t.Helper()
	if os.Getenv("PINION_STORAGE_SHOTS") != "1" {
		return
	}
	if r, ok := v.Find(v.d.directory); v.d.directory != "" && ok && r.W > 0 && r.H > 0 && r.Y+r.H > 0 && r.Y < float32(v.h) {
		t.Fatalf("private path visible: %v", r)
	}
	dir := filepath.Join(".local", "storage-041-shots", v.name)
	storageOK(t, os.MkdirAll(dir, 0700))
	f, err := os.Create(filepath.Join(dir, state+".png"))
	storageOK(t, err)
	storageOK(t, errors.Join(png.Encode(f, v.Image()), f.Close()))
}
func (v *storageView) pack(game download.GameID) string {
	name := "package.zip.002"
	if v.name == "collapse" && game == download.Arknights {
		name = "package.zip.001"
	}
	return filepath.Join(v.d.directory, string(game), "versions", "2.0", "cache", name)
}

func (v *storageView) exercise(t *testing.T) {
	const install = "安装已完成，仍有残留下载包，可在设置「存储空间」清理"
	const update = "更新已完成，仍有残留下载包，可在设置「存储空间」清理"
	v.need(t, install)
	v.visible(t, install)
	v.shot(t, "01-installed")
	v.click(t, "启动游戏")
	if v.launched != "endfield" {
		t.Fatal("launch action unavailable")
	}
	v.click(t, "明日方舟")
	v.need(t, update)
	v.visible(t, update)
	v.shot(t, "02-updated")
	v.click(t, "设置")
	v.need(t, "通用")
	v.need(t, "按需查看 Pinion 数据占用与下载缓存")
	if v.HasText("Pinion 数据总占用") {
		t.Fatal("not collapsed")
	}
	v.shot(t, "03-entry")
	v.d.directory = ""
	v.request(t, "展开")
	v.need(t, "未选择游戏下载目录，仅显示共享运行环境与应用数据")
	v.shot(t, "04-no-directory")
	v.click(t, "收起")
	v.d.directory = filepath.Join(os.Getenv("PINION_TEST_STORAGE_OUTPUT"), v.name, "Downloads")
	v.d.screen.SetDownloadDirectory(v.d.directory, false, nil)
	v.Frame()
	v.visible(t, "展开")
	var err error
	mygo.RunOnMain(func() {
		err = v.Click("展开")
		v.Scroll(float32(v.w)*.7, 300, 0, 170)
		v.Advance(360 * time.Millisecond)
	})
	storageOK(t, err)
	v.need(t, "正在扫描存储空间…")
	v.shot(t, "05-scanning")
	v.wait(t)
	v.need(t, "Pinion 数据总占用")
	v.align(t, "Pinion 数据总占用", 143)
	before := v.box(t, "Pinion 数据总占用")
	v.visible(t, "存储空间")
	v.shot(t, "06-select")
	v.failures(t)
	v.click(t, "明日方舟（官服）")
	v.need(t, "已选 1 项")
	v.click(t, "明日方舟（B 服）")
	v.need(t, "已选 2 项")
	v.click(t, "全选")
	v.need(t, "已选 3 项")
	v.click(t, "取消全选")
	v.need(t, "已选 0 项")
	v.click(t, "清理所选")
	if v.HasText("确认清理下载缓存") {
		t.Fatal("empty selection reached confirm")
	}
	v.click(t, "全选")
	var estimate string
	for _, label := range v.Texts() {
		if amount, ok := strings.CutPrefix(label, "已选 3 项，预计释放 "); ok && amount != "" {
			estimate = "预计可释放 " + amount + "。"
		}
	}
	if estimate == "" {
		v.need(t, "已选 3 项，释放量未知")
		estimate = "预计释放量未知。"
	}
	v.click(t, "清理所选")
	v.need(t, "将清理 明日方舟（官服）、明日方舟（B 服）、明日方舟：终末地 的已完成下载分卷，"+estimate)
	v.need(t, "不会删除游戏本体、存档或进行中的下载。")
	v.visible(t, "确认清理")
	if r := v.box(t, "Pinion 数据总占用"); int(r.Y+.5) != int(before.Y+.5) {
		t.Fatalf("totals moved on confirmation: %v -> %v", before, r)
	}
	v.shot(t, "07-confirm")
	v.click(t, "取消")
	v.need(t, "已选 3 项")
	v.shot(t, "08-cancel")
	for _, game := range []download.GameID{download.Arknights, download.ArknightsBilibili, download.Endfield} {
		_, err := os.Stat(v.pack(game))
		storageOK(t, err)
	}
	v.click(t, "清理所选")
	mygo.RunOnMain(func() { err = v.Click("确认清理") })
	storageOK(t, err)
	v.need(t, "正在清理已完成下载缓存…")
	v.shot(t, "08-cleaning")
	v.wait(t)
	v.need(t, "已清理 3 个分卷")
	v.need(t, "暂无可清理的已完成下载缓存")
	v.visible(t, "已清理 3 个分卷")
	v.shot(t, "09-cleaned")
	for _, game := range []download.GameID{download.Arknights, download.ArknightsBilibili, download.Endfield} {
		if _, err := os.Lstat(v.pack(game)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("left volume", game, err)
		}
		_, err = download.New(v.d.directory).LoadRecord(game)
		storageOK(t, err)
		if v.d.jobs[string(game)].state.CleanupWarning != "" {
			t.Fatal("warning retained", game)
		}
	}
	v.request(t, "刷新")
	v.need(t, "暂无可清理的已完成下载缓存")
	v.shot(t, "10-empty")
	v.click(t, "明日方舟（官服）")
	if v.HasText("清理所选") {
		t.Fatal("empty channel selectable")
	}
	v.click(t, "明日方舟")
	if v.HasText(update) || !v.HasText("启动游戏") {
		t.Fatal("update warning not cleared")
	}
	v.click(t, "明日方舟：终末地")
	if v.HasText(install) || !v.HasText("启动游戏") {
		t.Fatal("installation warning not cleared")
	}
	v.shot(t, "11-launch")
	t.Log("finish installation/update → launch actions → cancel retained 3 → cleaned 3 → rediscovered 3, warnings cleared")
}

func (v *storageView) failures(t *testing.T) {
	// A failed path resolution must show a retry action without scanning
	// a default user directory.
	data := os.Getenv(paths.DataRootEnvironment)
	t.Setenv(paths.DataRootEnvironment, "relative")
	v.request(t, "刷新")
	v.need(t, "扫描存储空间失败")
	if v.d.jobs["arknights"].state.CleanupWarning == "" {
		t.Fatal("failed scan cleared the update warning")
	}
	v.shot(t, "12-scan-failed")
	t.Setenv(paths.DataRootEnvironment, data)
	v.request(t, "重试")
	v.need(t, "Pinion 数据总占用")
	marker := filepath.Join(v.d.directory, "endfield", ".gryph-download.json")
	storageOK(t, os.Rename(marker, marker+".saved"))
	storageOK(t, os.Symlink(filepath.Base(marker)+".saved", marker))
	v.request(t, "刷新")
	v.need(t, "部分目录读取失败，已显示其余统计")
	if v.d.jobs["endfield"].state.CleanupWarning == "" {
		t.Fatal("unreadable channel lost its warning")
	}
	v.need(t, "未知")
	v.shot(t, "13-partial")
	storageOK(t, os.Remove(marker))
	storageOK(t, os.Rename(marker+".saved", marker))
	v.request(t, "刷新")
	lock, err := os.Open(filepath.Join(v.d.directory, "endfield", ".lock"))
	storageOK(t, err)
	defer lock.Close()
	storageOK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	v.request(t, "刷新")
	v.need(t, "下载、更新或游戏运行中，暂不可清理")
	v.click(t, "全选")
	v.need(t, "已选 2 项")
	v.shot(t, "14-busy")
	storageOK(t, lock.Close())
	target := v.pack(download.Arknights)
	storageOK(t, syscall.Chflags(target, 2))
	t.Cleanup(func() {
		if _, err := os.Stat(target); err == nil {
			storageOK(t, syscall.Chflags(target, 0))
		}
	})
	v.request(t, "刷新")
	v.click(t, "明日方舟（官服）")
	v.click(t, "清理所选")
	v.need(t, "将清理 明日方舟（官服） 的已完成下载分卷")
	v.request(t, "确认清理")
	v.need(t, "清理失败，请重新选择后清理")
	v.visible(t, "清理失败，请重新选择后清理")
	if v.d.jobs["arknights"].state.CleanupWarning == "" {
		t.Fatal("warning lost after failed retry")
	}
	v.shot(t, "15-clean-failed")
	storageOK(t, syscall.Chflags(target, 0))
	v.request(t, "刷新")
}

func (v *storageView) locks(t *testing.T) {
	v.d.screen.SetDownloadDirectory(v.d.directory, false, nil)
	v.Frame()
	v.click(t, "设置")
	v.request(t, "展开")
	lock, err := launch.LockForUpdate(download.Arknights, v.d.directory)
	storageOK(t, err)
	defer lock.Close()
	file, err := os.Open(filepath.Join(v.d.directory, "endfield", ".lock"))
	storageOK(t, err)
	defer file.Close()
	storageOK(t, syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	v.click(t, "全选")
	v.click(t, "清理所选")
	v.request(t, "确认清理")
	v.need(t, "已清理 1 个分卷，2 个未清理，可重新选择后清理")
	v.align(t, "Pinion 数据总占用", 143)
	v.visible(t, "已清理 1 个分卷，2 个未清理，可重新选择后清理")
	v.shot(t, "16-locked")
	v.checkBusyRow(t, "明日方舟（官服）")
	v.checkBusyRow(t, "明日方舟：终末地")
	v.click(t, "明日方舟（官服）")
	if v.HasText("已选 1 项") || v.HasText("清理所选") {
		t.Error("locked channels still selectable after busy cleanup")
	}
	v.need(t, "下载、更新或游戏运行中，暂不可清理")
	for _, g := range []download.GameID{download.Endfield, download.Arknights} {
		_, err := os.Stat(v.pack(g))
		storageOK(t, err)
		if v.d.jobs[string(g)].state.CleanupWarning == "" {
			t.Fatalf("busy channel %s lost its warning", g)
		}
	}
	if _, err := os.Stat(v.pack(download.ArknightsBilibili)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	t.Log("launch lock retained official, .lock retained Endfield, Bilibili cleaned")
	storageOK(t, lock.Close())
	storageOK(t, file.Close())
	v.request(t, "刷新")
	v.click(t, "明日方舟（官服）")
	v.click(t, "清理所选")
	target := v.pack(download.Arknights)
	storageOK(t, os.Rename(target, target+".saved"))
	storageOK(t, os.WriteFile(target, []byte("later writer"), 0600))
	v.request(t, "确认清理")
	v.need(t, "下载缓存已变化，已重新扫描，请重新确认")
	data, err := os.ReadFile(target)
	storageOK(t, err)
	if string(data) != "later writer" {
		t.Fatal("replacement changed")
	}
	v.align(t, "Pinion 数据总占用", 143)
	v.shot(t, "16-changed")
	v.click(t, "明日方舟（官服）")
	v.need(t, "已选 0 项")
	v.click(t, "明日方舟")
	v.visible(t, "启动游戏")
	v.shot(t, "17-changed-launch")
	if v.HasText("仍有残留下载包") || v.d.jobs["arknights"].state.CleanupWarning != "" {
		t.Error("official update warning survived automatic rescan after the last volume was replaced")
	}
	v.click(t, "启动游戏")
	if v.launched != "arknights" {
		t.Fatalf("official launch action dispatched %q", v.launched)
	}
	v.click(t, "明日方舟：终末地")
	v.need(t, "安装已完成，仍有残留下载包，可在设置「存储空间」清理")
	v.click(t, "设置")
	v.request(t, "展开")
	v.align(t, "Pinion 数据总占用", 143)
	for _, action := range []string{"directory", "page", "collapse"} {
		v.visible(t, "刷新")
		mygo.RunOnMain(func() {
			err = v.Click("刷新")
			if err != nil {
				return
			}
			switch action {
			case "directory":
				v.d.screen.SetDownloadDirectory("", false, nil)
			case "page":
				err = v.Click("明日方舟")
			case "collapse":
				err = v.Click("收起")
			}
		})
		storageOK(t, err)
		v.wait(t)
		if action == "page" {
			v.click(t, "设置")
		}
		if v.HasText("Pinion 数据总占用") || v.HasText("正在扫描存储空间…") {
			t.Fatalf("stale after %s", action)
		}
		v.d.screen.SetDownloadDirectory(v.d.directory, false, nil)
		v.Frame()
		v.request(t, "展开")
		v.need(t, "Pinion 数据总占用")
	}
	t.Log("replacement retained; directory switch, leave and collapse cancelled scans")

	// No cleanup request here. A refresh alone should reconcile the warning
	// once the only remaining volume has been moved out of the cache.
	last := v.pack(download.Endfield)
	moved := filepath.Join(filepath.Dir(v.d.directory), "moved.zip.002")
	storageOK(t, os.Rename(last, moved))
	v.request(t, "刷新")
	v.need(t, "暂无可清理的已完成下载缓存")
	v.click(t, "明日方舟：终末地")
	v.visible(t, "启动游戏")
	if v.HasText("仍有残留下载包") || v.d.jobs["endfield"].state.CleanupWarning != "" {
		t.Error("Endfield install warning survived refresh after the last volume was moved away")
	}
	_, err = os.Stat(moved)
	storageOK(t, err)
	data, err = os.ReadFile(target)
	storageOK(t, err)
	if string(data) != "later writer" {
		t.Fatal("replacement changed after refresh")
	}
}

// Find the status in this row, ignoring a matching global feedback message
// and the identical Endfield label in the sidebar.
func (v *storageView) checkBusyRow(t *testing.T, name string) {
	t.Helper()
	var status string
	labels := v.Texts()
	for i, label := range labels {
		if label == name && i+1 < len(labels) {
			status = labels[i+1]
		}
	}
	if status != "下载、更新或游戏运行中，暂不可清理" {
		t.Errorf("%s row should be busy, got %q", name, status)
	}
}

func (v *storageView) checking(t *testing.T) {
	// ResolveUpdate reads the ownership marker before any network access.
	// Rendezvous with that open via a FIFO, then restore the real marker
	// for the independent storage scan. EOF fails resolution offline.
	marker := filepath.Join(v.d.directory, "arknights", ".gryph-download.json")
	storageOK(t, os.Rename(marker, marker+".saved"))
	storageOK(t, syscall.Mkfifo(marker, 0600))
	job := v.d.jobs["arknights"]
	v.d.choosing = false
	job.state.Stage = "ready"
	v.d.act("arknights")
	if job.cancel == nil || !job.started || !job.state.Updating || job.state.Stage != "checking" {
		t.Fatal("update did not start")
	}
	writer, err := os.OpenFile(marker, os.O_WRONLY, 0)
	storageOK(t, err)
	defer writer.Close()
	storageOK(t, os.Rename(marker+".saved", marker))
	v.d.screen.SetDownloadDirectory(v.d.directory, false, nil)
	v.Frame()
	v.click(t, "设置")
	v.request(t, "展开")
	v.checkBusyRow(t, "明日方舟（官服）")
	v.click(t, "明日方舟（官服）")
	if !v.HasText("已选 0 项") {
		t.Error("active update selectable during ResolveUpdate")
	}
	v.click(t, "全选")
	if !v.HasText("已选 2 项") {
		t.Error("select all should include only the other two channels")
	}
	v.click(t, "清理所选")
	if !v.HasText("将清理 明日方舟（B 服）、明日方舟：终末地 的已完成下载分卷") {
		t.Error("active channel not excluded from confirmation")
	}
	v.click(t, "取消")
	storageOK(t, writer.Close())
	v.wait(t)
	if job.cancel != nil || !strings.Contains(job.state.Error, "ownership marker mismatch") {
		t.Fatalf("unexpected update outcome: %+v", job.state)
	}
}

func (v *storageView) interrupt(t *testing.T) {
	v.d.screen.SetDownloadDirectory(v.d.directory, false, nil)
	v.Frame()
	v.click(t, "设置")
	v.request(t, "展开")
	v.align(t, "Pinion 数据总占用", 143)
	v.click(t, "全选")
	v.click(t, "清理所选")
	v.visible(t, "确认清理")
	v.visible(t, "收起")
	// The second unlink proves that the first CleanChannel succeeded.
	// Hold the UI thread through both unlinks so no queued Window.Update
	// can run before the navigation event. The last channel remains locked.
	lock, err := launch.LockForUpdate(download.Endfield, v.d.directory)
	storageOK(t, err)
	defer lock.Close()
	f, err := os.Open(v.pack(download.ArknightsBilibili))
	storageOK(t, err)
	defer f.Close()
	q, err := syscall.Kqueue()
	storageOK(t, err)
	defer syscall.Close(q)
	changes := []syscall.Kevent_t{{Ident: uint64(f.Fd()), Filter: syscall.EVFILT_VNODE, Flags: syscall.EV_ADD | syscall.EV_ONESHOT, Fflags: syscall.NOTE_DELETE}}
	_, err = syscall.Kevent(q, changes, nil, nil)
	storageOK(t, err)
	action := "明日方舟"
	official := v.pack(download.Arknights)
	_, err = os.Stat(official)
	storageOK(t, err)
	endfield := v.pack(download.Endfield)
	next := filepath.Join(os.Getenv("PINION_TEST_STORAGE_OUTPUT"), "next", "Downloads")
	var record download.Record
	if v.name == "switch" {
		record = storageInstallRecord(t, next, download.Arknights)
	}
	if v.name == "collapse" {
		action = "收起"
	}
	mygo.RunOnMain(func() {
		if err = v.Click("确认清理"); err != nil {
			return
		}
		var events [1]syscall.Kevent_t
		var n int
		n, err = syscall.Kevent(q, nil, events[:], &syscall.Timespec{Sec: 10})
		if err != nil {
			return
		}
		if n != 1 || events[0].Fflags&syscall.NOTE_DELETE == 0 {
			err = errors.New("no second volume deletion")
			return
		}
		if v.name == "switch" {
			// Same channel and version, independent installation and warning.
			v.d.setDirectory(next)
			v.d.nextToken++
			job := v.d.jobs["arknights"]
			job.token = v.d.nextToken
			job.state.Updating = true
			v.d.finish("arknights", job.token, nil, record, false)
			return
		}
		err = v.Click(action)
	})
	storageOK(t, err)
	v.wait(t)
	if _, err := os.Lstat(official); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("official volume still present: %v", err)
	}
	_, err = os.Stat(endfield)
	storageOK(t, err)
	if v.name == "leave" {
		v.click(t, "设置")
	}
	v.request(t, "展开")
	if v.HasText("已清理 2 个分卷") {
		t.Error("stale result reopened after navigation")
	}
	v.click(t, "明日方舟")
	if v.name == "switch" {
		_, err = os.Stat(v.pack(download.Arknights))
		storageOK(t, err)
		v.need(t, "更新已完成，仍有残留下载包，可在设置「存储空间」清理")
		return
	}
	if v.d.jobs["arknights"].state.CleanupWarning != "" || v.HasText("更新已完成，仍有残留下载包") {
		t.Error("official volume removed but launch warning remains after " + v.name + " and rescan")
	}
	v.click(t, "明日方舟：终末地")
	v.need(t, "安装已完成，仍有残留下载包，可在设置「存储空间」清理")
}

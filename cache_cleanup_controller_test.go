package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"
	"pinion/internal/launch"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const testSettingsDisplayDir = "/Users/example/Games/Pinion"

func TestSettingsCacheCleanup(t *testing.T) {
	runControllerTest(t, func(t *testing.T, window *mygo.Window, art *app.Artwork) {
		for _, tc := range []struct {
			name string
			w, h int
			dark bool
		}{
			{"light-large", 1080, 700, false},
			{"dark-large", 1080, 700, true},
			{"light-small", 860, 560, false},
			{"dark-small", 860, 560, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				v := newCacheCleanupView(t, window, art, tc.name, tc.w, tc.h, tc.dark)
				v.verifySettingsCacheCleanupFlow(t)
			})
		}
		for _, tc := range []struct {
			name     string
			scenario string
			w, h     int
			dark     bool
		}{
			{"busy-skip-large", "locks", 1080, 700, false},
			{"busy-skip-small", "next", 860, 560, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				v := newCacheCleanupView(t, window, art, tc.scenario, tc.w, tc.h, tc.dark)
				v.verifySettingsCacheBusySkip(t)
			})
		}
	})
}

func newCacheCleanupView(t *testing.T, window *mygo.Window, art *app.Artwork, scenario string, w, h int, dark bool) *storageView {
	t.Helper()
	v := newStorageView(t, window, art, scenario, w, h, dark)
	mygo.RunOnMain(func() {
		v.d.choosing = false
		v.d.screen.OnCleanCache(v.d.cleanCaches)
		// Display a non-private path so the button is enabled without exposing host paths in screenshots.
		v.d.screen.SetDownloadDirectory(testSettingsDisplayDir, false, nil)
		v.Frame()
	})
	return v
}

type preservedChannelFiles struct {
	exePath  string
	exeInfo  os.FileInfo
	exeData  []byte
	savePath string
	saveInfo os.FileInfo
	saveData []byte
}

func seedPersonalFiles(t *testing.T, d *downloads) map[download.GameID]preservedChannelFiles {
	t.Helper()
	preserved := make(map[download.GameID]preservedChannelFiles, 3)
	for _, id := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		job := d.jobs[string(id)]
		if job == nil {
			t.Fatalf("missing job for %s", id)
		}
		exeName := "Arknights.exe"
		if id == download.Endfield {
			exeName = "Endfield.exe"
		}
		exePath := filepath.Join(job.installed.Directory, exeName)
		exeInfo, err := os.Stat(exePath)
		storageOK(t, err)
		exeData, err := os.ReadFile(exePath)
		storageOK(t, err)

		savePath := filepath.Join(job.installed.Directory, "user.save")
		saveData := []byte("personal-save-" + string(id))
		storageOK(t, os.WriteFile(savePath, saveData, 0600))
		saveInfo, err := os.Stat(savePath)
		storageOK(t, err)

		preserved[id] = preservedChannelFiles{
			exePath:  exePath,
			exeInfo:  exeInfo,
			exeData:  exeData,
			savePath: savePath,
			saveInfo: saveInfo,
			saveData: saveData,
		}
	}
	return preserved
}

func verifyPreservedChannelFiles(t *testing.T, d *downloads, preserved map[download.GameID]preservedChannelFiles) {
	t.Helper()
	manager := download.New(d.directory)
	for id, want := range preserved {
		exeInfo, err := os.Stat(want.exePath)
		storageOK(t, err)
		if !os.SameFile(want.exeInfo, exeInfo) {
			t.Fatalf("%s executable replaced", id)
		}
		exeData, err := os.ReadFile(want.exePath)
		storageOK(t, err)
		if !bytes.Equal(exeData, want.exeData) {
			t.Fatalf("%s executable content changed", id)
		}

		saveInfo, err := os.Stat(want.savePath)
		storageOK(t, err)
		if !os.SameFile(want.saveInfo, saveInfo) {
			t.Fatalf("%s personal file replaced", id)
		}
		saveData, err := os.ReadFile(want.savePath)
		storageOK(t, err)
		if !bytes.Equal(saveData, want.saveData) {
			t.Fatalf("%s personal file content changed", id)
		}

		if _, err := manager.LoadRecord(id); err != nil {
			t.Fatalf("%s install record broken: %v", id, err)
		}
		var launchable bool
		mygo.RunOnMain(func() { launchable = d.screen.GameLaunchable(string(id)) })
		if !launchable {
			t.Fatalf("%s became unlaunchable after cache cleanup", id)
		}
	}
}

func (v *storageView) verifyCacheRowGeometry(t *testing.T, wantText string, wantRuntimeY *float32) {
	t.Helper()
	var general, dirLabel, cacheLabel, runtimeHeading, dirBtn, cleanBtn, textRect ui.Rect
	var okGeneral, okDir, okCache, okRuntime, okDirBtn, okCleanBtn, okText bool
	var texts []string
	mygo.RunOnMain(func() {
		v.Frame()
		texts = v.Texts()
		general, okGeneral = v.Find("通用")
		dirLabel, okDir = v.Find("游戏下载目录")
		cacheLabel, okCache = v.Find("下载缓存")
		runtimeHeading, okRuntime = v.Find("运行环境")
		dirBtn, okDirBtn = v.Find("更改目录")
		cleanBtn, okCleanBtn = v.Find("清理缓存")
		textRect, okText = v.Find(wantText)
	})
	if !okGeneral || !okDir || !okCache || !okRuntime || !okDirBtn || !okCleanBtn || !okText {
		t.Fatalf("missing expected settings elements (general=%v dir=%v cache=%v runtime=%v dirBtn=%v cleanBtn=%v text=%v want=%q) texts=%v",
			okGeneral, okDir, okCache, okRuntime, okDirBtn, okCleanBtn, okText, wantText, texts)
	}
	if !(general.Y < dirLabel.Y && dirLabel.Y < cacheLabel.Y && cacheLabel.Y < runtimeHeading.Y) {
		t.Fatalf("settings row order broken: general=%v dir=%v cache=%v runtime=%v",
			general.Y, dirLabel.Y, cacheLabel.Y, runtimeHeading.Y)
	}
	if wantRuntimeY != nil {
		if *wantRuntimeY == 0 {
			*wantRuntimeY = runtimeHeading.Y
		} else if runtimeHeading.Y != *wantRuntimeY {
			t.Fatalf("settings layout shifted vertically: runtime Y %v -> %v", *wantRuntimeY, runtimeHeading.Y)
		}
	}
	if cleanBtn.X+cleanBtn.W != dirBtn.X+dirBtn.W {
		t.Fatalf("clean button right edge %v != directory button right edge %v", cleanBtn.X+cleanBtn.W, dirBtn.X+dirBtn.W)
	}
	if cleanBtn.X < 0 || cleanBtn.Y < 44 || cleanBtn.X+cleanBtn.W > float32(v.w) || cleanBtn.Y+cleanBtn.H > float32(v.h) {
		t.Fatalf("clean button clipped: %+v in %dx%d", cleanBtn, v.w, v.h)
	}
	if textRect.W <= 0 || textRect.H <= 0 || textRect.X < cacheLabel.X+cacheLabel.W || textRect.X+textRect.W > cleanBtn.X {
		t.Fatalf("status text %q (%+v) overlapped label (%+v) or button (%+v)", wantText, textRect, cacheLabel, cleanBtn)
	}
	for _, forbidden := range []string{
		"存储空间", "按需查看 Pinion 数据占用与下载缓存", "Pinion 数据总占用",
		"展开", "全选", "清理所选", "确认清理下载缓存", "重新扫描",
	} {
		for _, got := range texts {
			if strings.Contains(got, forbidden) {
				t.Fatalf("obsolete storage UI text %q found in %q", forbidden, got)
			}
		}
	}
}

func (v *storageView) cacheShot(t *testing.T, state string) {
	t.Helper()
	if os.Getenv("PINION_CACHE_SHOTS") != "1" {
		return
	}
	home := os.Getenv("HOME")
	mygo.RunOnMain(func() {
		v.Move(10, 10)
		v.Advance(200 * time.Millisecond)
		if home != "" {
			for _, text := range v.Texts() {
				if strings.Contains(text, home) {
					t.Errorf("host home path visible in settings: %q", text)
				}
			}
		}
		v.writeShot(t, "settings-cache", state)
	})
}

func (v *storageView) verifySettingsCacheCleanupFlow(t *testing.T) {
	d := v.d
	preserved := seedPersonalFiles(t, d)

	var totalBytes int64
	for _, id := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		info, err := os.Stat(cachePack(d.directory, id))
		storageOK(t, err)
		totalBytes += info.Size()
	}

	v.click(t, "设置")
	var runtimeY float32
	v.verifyCacheRowGeometry(t, "清理安装和更新遗留的下载缓存，不影响游戏与存档", &runtimeY)
	v.cacheShot(t, v.name+"-idle")

	v.click(t, "清理缓存")
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })

	wantCleaned := fmt.Sprintf("已清理 3 个缓存文件，释放 %s", formatCacheBytes(totalBytes))
	v.verifyCacheRowGeometry(t, wantCleaned, &runtimeY)
	for _, id := range []download.GameID{download.Endfield, download.Arknights, download.ArknightsBilibili} {
		if _, err := os.Stat(cachePack(d.directory, id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s cache pack survived cleanup: %v", id, err)
		}
	}
	verifyPreservedChannelFiles(t, d, preserved)
	v.cacheShot(t, v.name+"-cleaned")

	v.click(t, "清理缓存")
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	v.verifyCacheRowGeometry(t, "暂无可清理的下载缓存", &runtimeY)
	verifyPreservedChannelFiles(t, d, preserved)
}

func (v *storageView) verifySettingsCacheBusySkip(t *testing.T) {
	d := v.d
	preserved := seedPersonalFiles(t, d)

	busyPack := cachePack(d.directory, download.Arknights)
	busyData, err := os.ReadFile(busyPack)
	storageOK(t, err)

	var idleBytes int64
	for _, id := range []download.GameID{download.Endfield, download.ArknightsBilibili} {
		info, err := os.Stat(cachePack(d.directory, id))
		storageOK(t, err)
		idleBytes += info.Size()
	}

	lock, err := launch.LockForUpdate(download.Arknights, d.directory)
	storageOK(t, err)
	defer func() {
		if lock != nil {
			_ = lock.Close()
		}
	}()

	v.click(t, "设置")
	var runtimeY float32
	v.verifyCacheRowGeometry(t, "清理安装和更新遗留的下载缓存，不影响游戏与存档", &runtimeY)

	v.click(t, "清理缓存")
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })

	wantSkipped := fmt.Sprintf("已清理 2 个文件，释放 %s，部分渠道正忙已跳过", formatCacheBytes(idleBytes))
	v.verifyCacheRowGeometry(t, wantSkipped, &runtimeY)
	for _, id := range []download.GameID{download.Endfield, download.ArknightsBilibili} {
		if _, err := os.Stat(cachePack(d.directory, id)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("idle channel %s cache pack not cleaned: %v", id, err)
		}
	}
	gotBusy, err := os.ReadFile(busyPack)
	storageOK(t, err)
	if !bytes.Equal(gotBusy, busyData) {
		t.Fatal("busy channel cache pack modified")
	}
	verifyPreservedChannelFiles(t, d, preserved)

	storageOK(t, lock.Close())
	lock = nil

	v.click(t, "清理缓存")
	v.awaitController(t, func() bool { return d.manual == nil && d.maintenance == nil })
	wantFinal := fmt.Sprintf("已清理 1 个缓存文件，释放 %s", formatCacheBytes(int64(len(busyData))))
	v.verifyCacheRowGeometry(t, wantFinal, &runtimeY)
	if _, err := os.Stat(busyPack); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released channel cache pack not cleaned: %v", err)
	}
	verifyPreservedChannelFiles(t, d, preserved)
}

func formatCacheBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n), "B"
	for _, suffix = range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}

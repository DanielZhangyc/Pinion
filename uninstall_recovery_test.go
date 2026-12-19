package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"testing"
	"time"

	"pinion/internal/app"
	"pinion/internal/download"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Window.Update publishes both discovery and uninstall results on the UI thread.
func (v *storageView) awaitController(t *testing.T, ready func() bool) {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for {
		var done bool
		mygo.RunOnMain(func() {
			v.Frame()
			done = ready()
			if done {
				v.Advance(400 * time.Millisecond)
			}
		})
		if done {
			return
		}
		select {
		case <-timeout.C:
			t.Fatalf("controller did not settle: %v", v.Texts())
		default:
		}
	}
}

// Keep the download-package test process alive across both controllers.
// Its private archive metadata never needs to cross the process boundary.
func recoveryInstall(t *testing.T) (string, func()) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	storageOK(t, err)
	binary := filepath.Join(base, "download.test")
	build := exec.Command("direnv", "exec", ".", "go", "test", "-c", "-o", binary, "./internal/download")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build installer: %v %s", err, out)
	}
	cmd := exec.Command(binary, "-test.run=^TestStorageUIInstall$", "-test.timeout=90s")
	cmd.Env = append(os.Environ(), "PINION_TEST_STORAGE_OUTPUT="+base, "PINION_TEST_REINSTALL=1")
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	storageOK(t, err)
	output, err := cmd.StdoutPipe()
	storageOK(t, err)
	storageOK(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			input.Close()
			cmd.Wait()
		}
	})
	reader := bufio.NewReader(output)
	line, err := reader.ReadString('\n')
	if err != nil || line != "installed\n" {
		t.Fatalf("installer not ready: %q %v", line, err)
	}
	return filepath.Join(base, "recovery", "Downloads"), func() {
		t.Helper()
		_, err := io.WriteString(input, "reinstall\n")
		storageOK(t, errors.Join(err, input.Close()))
		out, err := io.ReadAll(reader)
		storageOK(t, err)
		if err := cmd.Wait(); err != nil {
			t.Fatalf("reinstall: %v %s", err, out)
		}
	}
}

func TestUninstallControllerRecovery(t *testing.T) {
	runControllerTest(t, func(t *testing.T, window *mygo.Window, art *app.Artwork) {
		dir, reinstall := recoveryInstall(t)
		const game = "endfield"
		manager := download.New(dir)
		others := map[download.GameID]download.Record{}
		retained := make(map[string][]byte)
		for _, id := range []download.GameID{download.Arknights, download.ArknightsBilibili} {
			other, err := manager.LoadRecord(id)
			storageOK(t, err)
			others[id] = other
			for _, name := range []string{filepath.Join(other.Directory, "Arknights.exe"), cachePack(dir, id)} {
				retained[name], err = os.ReadFile(name)
				storageOK(t, err)
			}
		}
		record, err := manager.LoadRecord(download.Endfield)
		storageOK(t, err)
		save := filepath.Join(record.Directory, "user.save")
		storageOK(t, os.WriteFile(save, []byte("personal"), 0600))
		before, err := os.Stat(save)
		storageOK(t, err)
		// A real immutable retained pack interrupts deletion after the journal
		// is published, leaving a non-launchable installation for the next run.
		pack := filepath.Join(filepath.Dir(record.Directory), "cache", "package.zip.002")
		const immutable = 2 // Darwin UF_IMMUTABLE
		storageOK(t, syscall.Chflags(pack, immutable))
		locked := true
		t.Cleanup(func() {
			if locked {
				storageOK(t, syscall.Chflags(pack, 0))
			}
		})

		var prepared int
		var executed []int
		open := func() (*storageView, context.CancelFunc) {
			ctx, cancel := context.WithCancel(t.Context())
			screen := app.New()
			screen.SetArtwork(art)
			screen.SetRuntime(app.RuntimeState{Stage: "ready"})
			// Suppress online update checks while setDirectory reads all records.
			d := &downloads{window: window, screen: screen, ctx: ctx, choosing: true, jobs: make(map[string]*downloadJob)}
			screen.OnUninstall(func(id string) func() {
				action := d.prepareUninstall(id)
				if action == nil {
					return nil
				}
				prepared++
				n := prepared
				return func() {
					executed = append(executed, n)
					action()
				}
			})
			v := &storageView{d: d, w: 860, h: 560}
			mygo.RunOnMain(func() {
				d.setDirectory(dir)
				v.Tester = ui.NewTester(screen.View, v.w, v.h)
			})
			v.awaitController(t, func() bool {
				for _, job := range d.jobs {
					if job.state.Stage == "loading-record" {
						return false
					}
				}
				d.choosing = false
				return true
			})
			return v, cancel
		}
		v, stop := open()
		defer stop()
		v.uninstallMenu(t)
		v.click(t, "卸载游戏")
		v.click(t, "确认卸载")
		const partial = "部分文件未移除，请重试"
		v.awaitController(t, func() bool { return v.HasText(partial) })
		if v.d.screen.GameLaunchable(game) || !slices.Equal(executed, []int{1}) {
			t.Fatal("unexpected partial state", executed)
		}
		stop()
		storageOK(t, syscall.Chflags(pack, 0))
		locked = false
		v, closeNext := open()
		defer closeNext()
		v.need(t, partial)
		if v.d.screen.GameLaunchable(game) || v.HasText("启动游戏") || v.HasText("下载游戏") {
			t.Fatal("interrupted installation exposed launch or install", v.Texts())
		}
		v.click(t, "重试")
		v.visible(t, "确认卸载")
		v.click(t, "取消")
		if !slices.Equal(executed, []int{1}) || prepared != 2 {
			t.Fatal("cancel ran recovery", prepared, executed)
		}
		if _, err := os.Stat(pack); err != nil {
			t.Fatal("cancel lost the pending volume", err)
		}
		v.click(t, "重试")
		v.click(t, "确认卸载")
		v.awaitController(t, func() bool { return v.HasText("下载游戏") })
		if !slices.Equal(executed, []int{1, 3}) || v.d.screen.GameLaunchable(game) {
			t.Fatal("retry used a stale action or remained launchable", executed)
		}
		if _, err := download.New(dir).LoadRecord(download.Endfield); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("active record survived", err)
		}
		for _, name := range []string{pack, filepath.Join(record.Directory, "Endfield.exe")} {
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(name, err)
			}
		}
		checkRetained := func() {
			t.Helper()
			for name, original := range retained {
				data, err := os.ReadFile(name)
				storageOK(t, err)
				if !slices.Equal(data, original) {
					t.Fatalf("other channel file changed: %s", name)
				}
			}
			for id, original := range others {
				current, err := manager.LoadRecord(id)
				storageOK(t, err)
				if !reflect.DeepEqual(current, original) {
					t.Fatalf("%s installation changed", id)
				}
			}
			after, err := os.Stat(save)
			storageOK(t, err)
			data, err := os.ReadFile(save)
			storageOK(t, err)
			if !os.SameFile(before, after) || string(data) != "personal" {
				t.Fatal("personal file changed")
			}
		}
		checkRetained()
		closeNext()
		reinstall()
		checkRetained()
		installed, err := download.New(dir).LoadRecord(download.Endfield)
		storageOK(t, err)
		if installed.Version != record.Version || installed.ManifestMD5 != record.ManifestMD5 || !installed.CompletedAt.After(record.CompletedAt) {
			t.Fatal("expected a fresh installation of the same version")
		}
		exe, err := os.ReadFile(filepath.Join(installed.Directory, "Endfield.exe"))
		storageOK(t, err)
		v, closeInstalled := open()
		defer closeInstalled()
		if string(exe) != game+" "+record.Version || !v.d.screen.GameLaunchable(game) {
			t.Fatal("reinstalled game not ready")
		}
	})
}

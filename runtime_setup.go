package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pinion/internal/app"
	"pinion/internal/launch"
	"pinion/internal/wine"

	"github.com/egoist/mygo"
)

// Mutable setup state belongs to the UI thread. Workers publish via Update.
type runtimeSetup struct {
	window           *mygo.Window
	screen           *app.App
	ctx              context.Context
	resources        string
	onReady          func()
	pauseMaintenance func() (<-chan struct{}, func())
	cancel           context.CancelFunc
	state            app.RuntimeState
	version          string
	dev              bool
	installed        wine.Runtime
	remote           app.RuntimeUpdateState
	target           *wine.ChannelTarget
	paused           pausedDownload
	damage           *wine.RuntimeDamageError
	checkGeneration  uint64
	workers          sync.WaitGroup
}

type pausedDownload struct {
	target      *wine.ChannelTarget
	done, total int64
}

var errRosettaUnavailable = errors.New("Rosetta 尚不可用")

func startRuntimeSetup(window *mygo.Window, screen *app.App, onReady func(), pauseMaintenance func() (<-chan struct{}, func())) error {
	resources, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(wine.WithAppVersion(context.Background(), mygo.App.Version()))
	r := &runtimeSetup{window: window, screen: screen, ctx: ctx, resources: resources, onReady: onReady, pauseMaintenance: pauseMaintenance}
	r.version = mygo.App.Version()
	r.dev = mygo.IsDev() || r.version == ""
	var drained atomic.Bool
	stop := func() bool {
		if drained.Load() {
			return true
		}
		if ctx.Err() == nil {
			cancel()
			go func() {
				r.waitForWorkers(5 * time.Second)
				drained.Store(true)
				mygo.App.Quit()
			}()
		}
		return false
	}
	window.OnClose(func(e *mygo.CloseEvent) {
		if !stop() {
			e.PreventDefault()
		}
	})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if !stop() {
			e.PreventDefault()
		}
	})
	window.OnClosed(func() { stop() })
	window.OnFocus(func() {
		if r.cancel == nil && r.state.Stage == "rosetta" {
			r.start()
		}
	})
	screen.OnRuntimeAction(r.act)
	screen.OnRuntimeReset(r.reset)
	if !r.dev {
		screen.OnRuntimeCheck(r.check)
		screen.OnRuntimeUpdate(r.updateAction)
		go func() {
			ticker := time.NewTicker(24 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					r.update(r.check)
				}
			}
		}()
	}
	screen.OnRuntimeRepair(r.repair)
	screen.OnInstallRosetta(r.installRosetta)
	r.start()
	return nil
}

func (r *runtimeSetup) waitForWorkers(timeout time.Duration) {
	done := make(chan struct{})
	go func() { r.workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		log.Print("runtime shutdown timed out")
	}
}

func (r *runtimeSetup) update(fn func()) {
	r.window.Update(func() {
		if r.ctx.Err() == nil && !r.window.IsDestroyed() {
			fn()
		}
	})
}

func (r *runtimeSetup) publish(state app.RuntimeState) {
	r.state = state
	r.screen.SetRuntime(state)
}

func (r *runtimeSetup) publishUpdate(state app.RuntimeUpdateState) {
	r.remote = state
	r.screen.SetRuntimeUpdate(state)
}

func (r *runtimeSetup) channel(ctx context.Context, baseline wine.PackageDescriptor) (*wine.ChannelTarget, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return wine.CheckChannel(ctx, "", r.dev, r.version, baseline)
}

func (r *runtimeSetup) check() {
	if r.dev || r.ctx.Err() != nil || r.state.Stage != "ready" || r.remote.Stage == "checking" {
		return
	}
	r.checkGeneration++
	generation := r.checkGeneration
	if !r.remote.Busy() && r.remote.Stage != "paused" && r.remote.Stage != "failed" {
		r.publishUpdate(app.RuntimeUpdateState{Stage: "checking"})
	}
	r.workers.Go(func() {
		baseline, err := wine.ReadPackageDescriptor(filepath.Join(r.resources, "runtime", wine.PackageDescriptorName))
		var target *wine.ChannelTarget
		if err == nil {
			target, err = r.channel(r.ctx, baseline)
		}
		if err != nil && r.ctx.Err() == nil {
			log.Printf("check runtime: %v", err)
		}
		r.update(func() { r.checked(generation, target, err) })
	})
}

func (r *runtimeSetup) checked(generation uint64, target *wine.ChannelTarget, err error) {
	// Even when a transfer owns the UI, CheckChannel can record withdrawals.
	if generation != r.checkGeneration || r.remote.Stage != "checking" || r.state.Stage != "ready" {
		return
	}
	r.target = nil
	switch {
	case err != nil:
		r.publishUpdate(app.RuntimeUpdateState{Stage: "checkFailed", Error: "检查运行环境更新失败"})
	case target != nil && r.installed.OlderThan(target.ID()):
		r.target = target
		r.publishUpdate(app.RuntimeUpdateState{Stage: "available", ID: target.ID()})
	default:
		r.publishUpdate(app.RuntimeUpdateState{Stage: "current"})
	}
}

func (r *runtimeSetup) mandatoryTarget(ctx context.Context, opts *wine.ProvisionOptions) error {
	if r.dev {
		opts.RemoteTarget = nil
		return nil
	}
	baseline, err := wine.ReadPackageDescriptor(filepath.Join(opts.ResourcesDir, wine.PackageDescriptorName))
	if err != nil {
		if opts.RemoteTarget != nil {
			return err
		}
		// Provision permits an already installed runtime without a descriptor.
		log.Printf("read runtime baseline: %v", err)
		return nil
	}
	if opts.RemoteTarget == nil {
		if _, err := os.Lstat(filepath.Join(opts.ResourcesDir, baseline.Archive)); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	current, err := wine.Discover(ctx)
	if err == nil && !current.OlderThan(baseline.ID) {
		opts.RemoteTarget = nil
		return nil
	}
	// Provision will surface S6 after selecting the release to reinstall.
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, wine.ErrRuntimeIncompatible) && !errors.Is(err, wine.ErrRuntimeDamaged) {
		return err
	}
	target, err := r.channel(ctx, baseline)
	if opts.RemoteTarget != nil {
		// Refresh authorization without replacing a pending transfer on failure.
		return err
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("check runtime before preparation: %v", err)
	}
	// Only Provision can distinguish a first install from a resumed delta
	// under the same install lock that protects the download.
	opts.ChannelError = err
	opts.RemoteTarget = target
	return nil
}

func (r *runtimeSetup) act() {
	if r.state.Stage == "ready" {
		return
	}
	if r.cancel != nil {
		if r.state.Stage != "resetting" {
			r.cancel()
			r.state.Stage = "pausing"
			r.publish(r.state)
		}
		return
	}
	r.start()
}

func (r *runtimeSetup) start() {
	r.run(false, nil)
}

func (r *runtimeSetup) updateAction() {
	if r.state.Stage != "ready" || r.target == nil {
		return
	}
	if r.remote.Busy() {
		if r.remote.Stage != "resetting" {
			r.cancel()
			r.remote.Stage = "pausing"
			r.publishUpdate(r.remote)
		}
		return
	}
	if r.remote.Damaged || r.remote.Stage == "checking" {
		return
	}
	r.run(true, nil)
}

const resetBlocked = "请先退出游戏并等待下载结束，再重新安装运行环境。"

func (r *runtimeSetup) reset() {
	if r.damage == nil || r.cancel != nil || r.ctx.Err() != nil {
		return
	}
	optional := r.state.Stage == "ready"
	if !r.screen.RuntimeResetAvailable() {
		if optional {
			r.remote.Error = resetBlocked
			r.publishUpdate(r.remote)
		} else {
			r.state.Error = resetBlocked
			r.publish(r.state)
		}
		return
	}
	r.run(optional, r.damage)
}

type runtimeProgress struct {
	last              time.Time
	state             app.RuntimeState
	downloaded, total int64
}

func (p *runtimeProgress) accept(v wine.ProvisionProgress, now time.Time) bool {
	if v.Stage == "ready" {
		return false
	}
	if v.Stage == "fallback" {
		p.state.Message = v.Message
		p.downloaded, p.total = 0, v.Total
	}
	if v.Stage == "downloading" {
		p.downloaded, p.total = v.Completed, v.Total
	}
	if v.Stage == p.state.Stage && v.Total == p.state.TotalBytes && v.Completed >= p.state.DoneBytes && v.Completed != v.Total && now.Sub(p.last) < 500*time.Millisecond {
		return false
	}
	p.last = now
	p.state.Stage, p.state.DoneBytes, p.state.TotalBytes = v.Stage, v.Completed, v.Total
	return true
}

func (r *runtimeSetup) show(optional bool, s app.RuntimeState) {
	if !optional {
		r.publish(s)
		return
	}
	r.publishUpdate(app.RuntimeUpdateState{Stage: s.Stage, ID: r.remote.ID, DoneBytes: s.DoneBytes, TotalBytes: s.TotalBytes, Error: s.Error, Message: s.Message, Damaged: s.Damaged})
}

func (r *runtimeSetup) run(optional bool, prior *wine.RuntimeDamageError) {
	if r.cancel != nil || r.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	r.cancel = cancel
	r.checkGeneration++
	stage := "checking"
	if optional {
		stage = "starting"
	}
	if prior != nil {
		stage = "resetting"
	}
	r.show(optional, app.RuntimeState{Stage: stage})
	released, resume := r.pauseMaintenance()
	opts := wine.ProvisionOptions{LockIdleGames: lockIdleGames, ResourcesDir: filepath.Join(r.resources, "runtime"), RemoteTarget: r.target}
	r.workers.Go(func() {
		defer cancel()
		var installed wine.Runtime
		var progress runtimeProgress
		report := func(v wine.ProvisionProgress) {
			if !progress.accept(v, time.Now()) {
				return
			}
			s := progress.state
			if optional && s.Stage == "checking" {
				s.Stage = "starting"
			}
			r.update(func() {
				if r.state.Stage != "pausing" && r.remote.Stage != "pausing" {
					r.show(optional, s)
				}
			})
		}
		err := waitForCache(ctx, released)
		if err == nil && prior != nil {
			installed, err = wine.ResetAndProvision(ctx, opts, prior, report)
		} else if err == nil {
			if !optional {
				err = checkTranslation(ctx)
				if err == nil {
					err = r.mandatoryTarget(ctx, &opts)
				}
			}
			if err == nil {
				installed, err = wine.Provision(ctx, opts, report)
			}
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("prepare runtime: %v", err)
		}
		r.update(func() {
			defer resume()
			r.target = opts.RemoteTarget
			r.finish(optional, prior, installed, progress, err)
		})
	})
}

// Activation is committed before cleanup. Launches and MAA must already see
// the new ID when any later cleanup error is displayed.
func (r *runtimeSetup) activated(id string, cleanupErr error) {
	r.target = nil
	r.paused = pausedDownload{}
	r.publishUpdate(app.RuntimeUpdateState{})
	r.publish(app.RuntimeState{Stage: "ready", ID: id})
	if r.onReady != nil {
		r.onReady()
	}
	if cleanupErr != nil {
		r.state.Error = cleanupErr.Error()
		r.publish(r.state)
	}
}

func (r *runtimeSetup) finish(optional bool, prior *wine.RuntimeDamageError, installed wine.Runtime, progress runtimeProgress, err error) {
	r.cancel = nil
	r.damage = nil
	if installed.ID() != "" {
		r.installed = installed
		r.activated(installed.ID(), err)
		if !optional {
			r.check()
		} else {
			r.publishUpdate(app.RuntimeUpdateState{Stage: "current"})
		}
		return
	}
	s := app.RuntimeState{Stage: "failed", Message: progress.state.Message, Error: err.Error()}
	if progress.total > 0 {
		r.paused = pausedDownload{target: r.target, done: progress.downloaded, total: progress.total}
	}
	if r.paused.target != r.target || errors.Is(err, wine.ErrCorruptDownloadRemoved) {
		r.paused = pausedDownload{}
	}
	resetFailed := prior != nil && progress.state.Stage == ""
	if resetFailed {
		s.Error = fmt.Sprintf("无法重置损坏的运行环境：%s", err)
	}
	switch {
	case errors.Is(err, context.Canceled):
		s.Stage, s.Error = "paused", ""
		s.DoneBytes, s.TotalBytes = r.paused.done, r.paused.total
	case errors.Is(err, errRosettaUnavailable):
		s.Stage, s.Error = "rosetta", "点击“安装 Rosetta”，在终端中按 Apple 提示完成安装，再返回 Pinion。"
	case errors.Is(err, wine.ErrReleaseWithdrawn) || errors.Is(err, wine.ErrRuntimeIncompatible):
		r.target = nil
		r.paused = pausedDownload{}
		if optional {
			r.publishUpdate(app.RuntimeUpdateState{Stage: "withdrawn", Error: s.Error})
			return
		}
	case resetFailed:
		r.damage = prior
		if errors.Is(err, launch.ErrAlreadyRunning) || errors.Is(err, wine.ErrPrefixBusy) || errors.Is(err, wine.ErrProvisionBusy) {
			s.Error = resetBlocked
		}
	case optional && errors.Is(err, wine.ErrCorruptDownloadRemoved):
		s.Error = "运行环境更新包校验失败，已清理损坏的下载缓存，请点击“重试更新”重新下载。"
	}
	if !resetFailed {
		errors.As(err, &r.damage)
	}
	s.Damaged = r.damage != nil
	if optional && s.Damaged && r.damage.Kind == wine.DamageCurrent {
		// The current installation itself cannot launch. Keep the signed
		// target for reset but move the rest of this job to mandatory setup.
		r.publishUpdate(app.RuntimeUpdateState{})
		optional = false
	}
	r.show(optional, s)
}

// Running a system Intel binary detects translation availability, including
// systems that support it without a separately installed package receipt.
func checkTranslation(ctx context.Context) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("此运行环境需要 Apple Silicon Mac")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, "/usr/bin/sw_vers", "-productVersion").Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("检查 macOS 版本：%w", err)
	}
	major, err := strconv.Atoi(strings.SplitN(strings.TrimSpace(string(version)), ".", 2)[0])
	if err != nil {
		return fmt.Errorf("读取 macOS 版本：%w", err)
	}
	if major < 15 {
		return errors.New("此 FineWine 运行环境需要 macOS 15 或更新版本")
	}
	output, err := exec.CommandContext(ctx, "/usr/bin/arch", "-x86_64", "/usr/bin/true").CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%w：%v %s", errRosettaUnavailable, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (r *runtimeSetup) installRosetta() {
	if r.state.Stage != "rosetta" || r.cancel != nil {
		return
	}
	go func() {
		if err := mygo.Shell.OpenPath(filepath.Join(r.resources, "install-rosetta.command")); err != nil {
			r.update(func() {
				if r.state.Stage != "rosetta" || r.cancel != nil {
					return
				}
				r.publish(app.RuntimeState{Stage: "rosetta", Error: fmt.Sprintf("无法打开 Rosetta 安装程序：%v。可在终端执行 softwareupdate --install-rosetta。", err)})
			})
		}
	}()
}

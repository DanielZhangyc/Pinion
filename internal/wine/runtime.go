// Package wine manages the launcher's independent Wine runtime and prefixes.
package wine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"pinion/internal/paths"
)

var ErrPrefixBusy = errors.New("Wine 容器仍有运行中的进程，无法准备或升级")
var errFileDigestMismatch = errors.New("组件 SHA-256 与安装清单不一致")

type Runtime struct {
	Root string
	id   string
}

// ID returns the version read from a validated runtime manifest.
func (r Runtime) ID() string { return r.id }

type manifest struct {
	Schema       int               `json:"schema"`
	ID           string            `json:"id"`
	Architecture string            `json:"architecture"`
	Backends     []string          `json:"backends"`
	Files        map[string]string `json:"files"`
}

// Discover only reads the launcher's installed runtime. It does not execute
// Wine, search applications, or select a different runtime after a failure.
func Discover(ctx context.Context) (Runtime, error) {
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	layout, err := paths.Resolve()
	if err != nil {
		return Runtime{}, err
	}
	return inspectCurrent(ctx, filepath.Join(layout.Data, "Runtime"), "")
}

// Open validates an explicitly selected runtime, including staged builds used by
// developer probes. Production launch always uses Discover's installed path.
func Open(ctx context.Context, root string) (Runtime, error) {
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	if !filepath.IsAbs(root) {
		return Runtime{}, errors.New("Wine 运行环境路径必须是绝对路径")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Runtime{}, fmt.Errorf("读取独立 Wine 运行环境，请先安装 FineWine：%w", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "runtime.json"))
	if err != nil {
		return Runtime{}, fmt.Errorf("读取 Wine 运行环境清单：%w", err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Runtime{}, fmt.Errorf("解析 Wine 运行环境清单：%w", err)
	}
	if m.Schema != 1 || !validRuntimeID(m.ID) || m.Architecture != "x86_64" || !slices.Contains(m.Backends, "dxmt") || !slices.Contains(m.Backends, "vulkan") || len(m.Files) == 0 {
		return Runtime{}, errors.New("Wine 运行环境清单版本、架构或图形后端不符合要求")
	}
	for path, digest := range m.Files {
		decoded, err := hex.DecodeString(digest)
		if !filepath.IsLocal(path) || path == "." || strings.Contains(path, "\\") || err != nil || len(decoded) != sha256.Size {
			return Runtime{}, fmt.Errorf("Wine 运行环境清单包含无效文件或 SHA-256：%q", path)
		}
	}
	// Hash the launch path's critical binaries once per discovery, away from
	// rendering and process polling.
	for _, path := range []string{
		"bin/wine", "bin/wineserver", "lib/libMoltenVK.dylib", "libexec/gst-plugin-scanner",
		"lib/wine/x86_64-unix/wine",
		"lib/wine/x86_64-unix/ntdll.so", "lib/wine/x86_64-unix/winemac.so", "lib/wine/x86_64-unix/winevulkan.so",
		"lib/wine/x86_64-windows/ntdll.dll", "lib/wine/x86_64-windows/kernel32.dll", "lib/wine/x86_64-windows/wineboot.exe",
		"lib/wine/x86_64-windows/reg.exe", "lib/wine/x86_64-windows/cmd.exe",
		"lib/wine/x86_64-windows/winevulkan.dll", "lib/wine/x86_64-windows/ntoskrnl.exe", "lib/wine/x86_64-windows/lsass.exe",
		"lib/wine/x86_64-windows/wineusb.sys", "lib/wine/x86_64-unix/wineusb.so",
		"lib/wine/x86_64-unix/winemetal.so", "lib/wine/x86_64-windows/d3d10core.dll",
		"lib/wine/x86_64-windows/d3d11.dll", "lib/wine/x86_64-windows/dxgi.dll", "lib/wine/x86_64-windows/winemetal.dll",
	} {
		if err := ctx.Err(); err != nil {
			return Runtime{}, err
		}
		expected, ok := m.Files[path]
		if !ok {
			return Runtime{}, fmt.Errorf("Wine 运行环境清单缺少必需组件：%s", path)
		}
		if err := verifyFile(filepath.Join(root, filepath.FromSlash(path)), expected, strings.HasPrefix(path, "bin/") || strings.HasPrefix(path, "libexec/") || path == "lib/wine/x86_64-unix/wine"); err != nil {
			return Runtime{}, fmt.Errorf("检查 Wine 组件 %s：%w", path, err)
		}
	}
	for _, path := range []string{"share/wine", "share/wine/nls", "lib/gstreamer-deps", "lib/gstreamer-1.0"} {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return Runtime{}, fmt.Errorf("检查 Wine 数据目录 %s：%w", path, err)
		}
		if !info.IsDir() {
			return Runtime{}, fmt.Errorf("Wine 数据目录无效：%s", path)
		}
	}
	return Runtime{Root: root, id: m.ID}, nil
}

func validRuntimeID(id string) bool {
	if id == "" || len(id) > 128 || id == "current" || !(id[0] >= 'a' && id[0] <= 'z' || id[0] >= 'A' && id[0] <= 'Z' || id[0] >= '0' && id[0] <= '9') {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.') {
			return false
		}
	}
	return true
}

func verifyFile(path, expected string, executable bool) (resultErr error) {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || executable && info.Mode()&0111 == 0 {
		return errors.New("组件不是普通文件或缺少执行权限")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), expected) {
		return errFileDigestMismatch
	}
	return nil
}

type LaunchOptions struct {
	// GameLock is held by the launcher for cross-version prefix recovery.
	GameLock   *os.File
	Backend    string
	FrameCap   int
	MetalFX    string
	RetinaMode *bool
	MetalHUD   bool
	WineDebug  bool
}

func (o LaunchOptions) Validate() error {
	if o.Backend != "dxmt" && o.Backend != "vulkan" {
		return fmt.Errorf("不支持的 Wine 图形后端：%s", o.Backend)
	}
	switch o.FrameCap {
	case 0, 60, 120:
	default:
		return fmt.Errorf("invalid Wine frame_cap: %d", o.FrameCap)
	}
	switch o.MetalFX {
	case "", "off", "spatial", "nvext":
	default:
		return fmt.Errorf("invalid Wine metalfx: %q", o.MetalFX)
	}
	return nil
}

func (o LaunchOptions) retina() string {
	if o.RetinaMode != nil && !*o.RetinaMode {
		return "n"
	}
	return "y"
}

const wineDebugChannels = "err+all,fixme-all"

func (o LaunchOptions) debug() string {
	if o.WineDebug {
		return wineDebugChannels
	}
	return "-all"
}

func (o LaunchOptions) LogSummary(graphicsArg string) string {
	if o.Backend == "vulkan" {
		o.FrameCap, o.MetalFX = 0, "off"
	} else if o.MetalFX == "" {
		o.MetalFX = "off"
	}
	return fmt.Sprintf("backend=%s arg=%s frame_cap=%d metalfx=%s retina=%s metal_hud=%t winedebug=%s",
		o.Backend, graphicsArg, o.FrameCap, o.MetalFX, o.retina(), o.MetalHUD, o.debug())
}

func (r Runtime) environment(prefix string, opts LaunchOptions) ([]string, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	env := r.baseEnvironment(prefix, opts.debug())
	if opts.MetalHUD {
		env = append(env, "MTL_HUD_ENABLED=1")
	}
	if opts.Backend == "dxmt" {
		if opts.FrameCap > 0 {
			env = append(env, fmt.Sprintf("DXMT_CONFIG=d3d11.preferredMaxFrameRate=%d", opts.FrameCap))
		}
		switch opts.MetalFX {
		case "spatial":
			env = append(env, "DXMT_METALFX_SPATIAL_SWAPCHAIN=1")
		case "nvext":
			env = append(env, "DXMT_ENABLE_NVEXT=1")
		}
	}
	return env, nil
}

func (r Runtime) gstPlugins() string {
	return filepath.Join(r.Root, "lib", "gstreamer-1.0")
}

func gstRegistry(prefix string) string {
	return filepath.Join(prefix, ".gryph-gstreamer-registry-x86_64.bin")
}

func (r Runtime) baseEnvironment(prefix, debug string) []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		polluted := false
		for _, family := range []string{"AWS_", "R2_", "CX_", "WINE", "FINEWINE_", "DYLD_", "GST_", "DXVK_", "DXMT_", "VK_", "MVK_", "D3DMETAL_", "METAL_", "MTL_", "MESA_", "PROTON_", "ROSETTA_", "__GL_"} {
			if strings.HasPrefix(key, family) {
				polluted = true
				break
			}
		}
		if !polluted {
			env = append(env, entry)
		}
	}
	return append(env,
		"WINEPREFIX="+prefix,
		"WINEARCH=win64",
		"WINELOADER="+filepath.Join(r.Root, "bin", "wine"),
		"WINESERVER="+filepath.Join(r.Root, "bin", "wineserver"),
		"WINEDLLPATH="+filepath.Join(r.Root, "lib", "wine"),
		"DYLD_FALLBACK_LIBRARY_PATH="+filepath.Join(r.Root, "lib")+":"+filepath.Join(r.Root, "lib", "wine", "x86_64-unix")+":/usr/lib",
		"GST_PLUGIN_SYSTEM_PATH_1_0="+r.gstPlugins(),
		"GST_PLUGIN_PATH_1_0="+r.gstPlugins(),
		"GST_PLUGIN_SCANNER_1_0="+filepath.Join(r.Root, "libexec", "gst-plugin-scanner"),
		"GST_REGISTRY_1_0="+gstRegistry(prefix),
		"WINEMSYNC=1", "ROSETTA_ADVERTISE_AVX=1", "WINEDEBUG="+debug,
	)
}

// Schema 2 requires prefix-wide RetinaMode in addition to the original settings.
const prefixSchema = 2

type prefixProfile struct {
	Schema           int    `json:"schema"`
	Backend          string `json:"backend"`
	RetinaMode       string `json:"retinaMode,omitempty"`
	RetinaPending    bool   `json:"retinaPending,omitempty"`
	RuntimeID        string `json:"runtimeId"`
	Ready            bool   `json:"ready"`
	PendingRuntimeID string `json:"pendingRuntimeId,omitempty"`
}

// Prepare initializes or migrates only a launcher-owned prefix.
// It never imports, resets, or terminates an existing CrossOver bottle.
func (r Runtime) Prepare(ctx context.Context, prefix string, opts LaunchOptions, output io.Writer) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(prefix) || !filepath.IsAbs(r.Root) || r.id == "" {
		return errors.New("Wine 运行环境未验证，或容器路径不是绝对路径")
	}
	if err := opts.Validate(); err != nil {
		return err
	}
	marker := filepath.Join(prefix, "gryph-prefix.json")
	if info, err := os.Lstat(prefix); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(prefix, 0700); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Wine 容器必须是独立的普通目录")
	}
	lock, err := os.OpenFile(filepath.Join(prefix, ".gryph-prepare.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err := lock.Close(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return ErrPrefixBusy
		}
		return fmt.Errorf("锁定 Wine 容器准备流程：%w", err)
	}
	var configured prefixProfile
	data, err := os.ReadFile(marker)
	newPrefix := errors.Is(err, os.ErrNotExist)
	if newPrefix {
		entries, err := os.ReadDir(prefix)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Name() != ".gryph-prepare.lock" {
				return errors.New("现有 Wine 容器缺少 Pinion 容器标记（gryph-prefix.json），无法自动采用；请迁移用户数据至独立容器")
			}
		}
		configured = prefixProfile{Schema: prefixSchema, Backend: opts.Backend, RuntimeID: r.id}
	} else if err != nil {
		return err
	} else if err := json.Unmarshal(data, &configured); err != nil {
		return fmt.Errorf("读取 Wine 容器标记：%w", err)
	}
	if (configured.Schema != 1 && configured.Schema != prefixSchema) || !validRuntimeID(configured.RuntimeID) ||
		configured.Backend != "dxmt" && configured.Backend != "vulkan" ||
		configured.RetinaMode != "" && configured.RetinaMode != "y" && configured.RetinaMode != "n" ||
		configured.PendingRuntimeID != "" && (configured.Ready || !validRuntimeID(configured.PendingRuntimeID) || configured.PendingRuntimeID == configured.RuntimeID) {
		return fmt.Errorf("Wine 容器标记或后端无效，当前为 %q，需要 %s", configured.Backend, opts.Backend)
	}
	if id := configured.PendingRuntimeID; id != "" && id != r.id {
		if opts.GameLock == nil {
			return fmt.Errorf("Wine 容器尚未完成升级至 %q，请使用该版本重试；当前为 %q", id, r.id)
		}
		if err := syscall.Flock(int(opts.GameLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return err
		}
		if err := idlePrefix(prefix); err != nil {
			return err
		}
		unavailable := fmt.Errorf("Wine 容器尚未完成向 %s 的升级，且该版本运行环境已不可用；请先恢复 %s 运行环境后重试，Pinion 已保留原容器数据。", id, id)
		if compareNatural(id, r.id) >= 0 {
			return unavailable
		}
		layout, err := paths.Resolve()
		if err != nil {
			return err
		}
		root := filepath.Join(layout.Data, "Runtime")
		dir := filepath.Join(root, id)
		for _, path := range []string{root, dir} {
			info, err := os.Lstat(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err != nil || !info.IsDir() {
				return unavailable
			}
		}
		pending, err := openManaged(ctx, root, id)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || pending.ID() != id {
			return unavailable
		}
		if err := pending.prepareLocked(ctx, prefix, opts, output, &configured, false); err != nil {
			return err
		}
	}
	if err := r.prepareLocked(ctx, prefix, opts, output, &configured, newPrefix); err != nil {
		return err
	}
	return r.warmGStreamer(ctx, prefix, output)
}

func (r Runtime) warmGStreamer(ctx context.Context, prefix string, output io.Writer) error {
	data, err := os.ReadFile(gstRegistry(prefix))
	if err == nil && bytes.Contains(data, []byte(r.gstPlugins())) {
		return ctx.Err()
	}
	if err == nil || errors.Is(err, os.ErrNotExist) {
		cmd := exec.CommandContext(ctx, filepath.Join(r.Root, "libexec", "gst-inspect-1.0"), "--gst-disable-registry-fork", "--version")
		cmd.Env, cmd.Stdout, cmd.Stderr = r.baseEnvironment(prefix, wineDebugChannels), output, output
		err = cmd.Run()
	}
	if err != nil && ctx.Err() == nil {
		logger := log.Default()
		if output != nil {
			logger = log.New(output, "", 0)
		}
		logger.Printf("GStreamer registry warmup: %v", err)
	}
	return ctx.Err()
}

func (r Runtime) prepareLocked(ctx context.Context, prefix string, opts LaunchOptions, output io.Writer, configured *prefixProfile, newPrefix bool) error {
	marker := filepath.Join(prefix, "gryph-prefix.json")
	upgrading := configured.RuntimeID != r.id
	preparing := !configured.Ready || upgrading
	desiredRetina := opts.retina()
	currentRetina := configured.RetinaMode
	if currentRetina == "" {
		currentRetina = "y"
	}
	retinaChanged := configured.Schema < prefixSchema || configured.RetinaPending || currentRetina != desiredRetina
	updating := preparing || retinaChanged || configured.Backend != opts.Backend
	if updating {
		if err := idlePrefix(prefix); err != nil {
			return err
		}
	}
	if newPrefix {
		if err := writeProfile(marker, *configured); err != nil {
			return err
		}
	} else if upgrading {
		configured.Ready = false
		configured.PendingRuntimeID = r.id
		if err := writeProfile(marker, *configured); err != nil {
			return fmt.Errorf("记录 Wine 容器待升级状态：%w", err)
		}
	} else if !preparing && retinaChanged && !configured.RetinaPending {
		// A partial registry write needs reconciliation even if the user reverts the option.
		configured.RetinaPending = true
		if err := writeProfile(marker, *configured); err != nil {
			return err
		}
	}
	if preparing || retinaChanged {
		for _, args := range prepareCommands(preparing, upgrading, desiredRetina) {
			cmd := exec.CommandContext(ctx, filepath.Join(r.Root, "bin", "wine"), args...)
			cmd.Env, cmd.Stdout, cmd.Stderr = r.baseEnvironment(prefix, wineDebugChannels), output, output
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("准备独立 Wine 容器（%s）失败，初始化尚未完成，可重试：%w", args[0], err)
			}
		}
		if err := r.verifyRegistry(ctx, prefix, desiredRetina, output); err != nil {
			return err
		}
		// Registry commands update wineserver's in-memory hive. Wait for the
		// initialization services to exit and persist it before inspecting files
		// or publishing Ready; a fast first boot may not have system.reg yet.
		if err := r.Wait(ctx, prefix, output); err != nil {
			return err
		}
	}
	for _, name := range []string{"system.reg", "user.reg", "drive_c/windows/system32/cmd.exe", "drive_c/windows/system32/reg.exe", "drive_c/windows/system32/ntdll.dll", "drive_c/windows/system32/drivers/wineusb.sys", "drive_c/windows/inf/wineusb.inf"} {
		info, err := os.Stat(filepath.Join(prefix, name))
		if err != nil {
			return fmt.Errorf("Wine 容器不完整（%s）：%w", name, err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("Wine 容器文件无效：%s", name)
		}
	}
	root, err := filepath.EvalSymlinks(filepath.Join(prefix, "dosdevices", "z:"))
	if err != nil {
		return fmt.Errorf("读取 Wine Z: 映射：%w", err)
	}
	if root != "/" {
		return errors.New("Wine 容器的 Z: 映射已更改，无法访问游戏目录")
	}
	if updating {
		configured.Backend = opts.Backend
		configured.RetinaMode = desiredRetina
		configured.RetinaPending = false
		configured.Schema = prefixSchema
		configured.RuntimeID = r.id
		configured.PendingRuntimeID = ""
		configured.Ready = true
		if err := writeProfile(marker, *configured); err != nil {
			return fmt.Errorf("记录 Wine 容器准备完成状态：%w", err)
		}
	}
	return nil
}

var wineServerRoot = fmt.Sprintf("/tmp/.wine-%d", os.Getuid())

// Match server/request.c's server directory and POSIX byte-range lock. Querying
// F_GETLK neither connects to Wine nor changes its lock or process lifetime.
func idlePrefix(prefix string) (resultErr error) {
	var stat syscall.Stat_t
	if err := syscall.Stat(prefix, &stat); err != nil {
		return err
	}
	path := filepath.Join(wineServerRoot, fmt.Sprintf("server-%x-%x", uint64(stat.Dev), uint64(stat.Ino)), "lock")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		if err := file.Close(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: int16(io.SeekStart), Len: 1}
	if err := syscall.FcntlFlock(file.Fd(), syscall.F_GETLK, &lock); err != nil {
		return err
	}
	if lock.Type != syscall.F_UNLCK {
		return ErrPrefixBusy
	}
	return nil
}

func expectedRegistry(retina string) []struct{ key, name, expected string } {
	return []struct{ key, name, expected string }{
		{`HKCU\Software\Wine`, "Version", "win11"},
		{`HKCU\Software\Wine\DllOverrides`, "d3d11", "builtin"},
		{`HKCU\Software\Wine\DllOverrides`, "dxgi", "builtin"},
		{`HKCU\Software\Wine\Mac Driver`, "RetinaMode", retina},
	}
}

func prepareCommands(preparing, upgrading bool, retina string) [][]string {
	var commands [][]string
	if preparing {
		boot := "--init"
		if upgrading {
			boot = "--update"
		}
		commands = append(commands, []string{"wineboot.exe", boot})
	}
	for _, value := range expectedRegistry(retina) {
		if preparing || value.name == "RetinaMode" {
			commands = append(commands, []string{"reg.exe", "add", value.key, "/v", value.name, "/t", "REG_SZ", "/d", value.expected, "/f"})
		}
	}
	return commands
}

func (r Runtime) verifyRegistry(ctx context.Context, prefix, retina string, output io.Writer) error {
	for _, query := range expectedRegistry(retina) {
		captured, err := r.queryRegistry(ctx, prefix, query.key, query.name, output)
		if err != nil {
			return fmt.Errorf("验证 Wine 注册表设置 %s：%w", query.name, err)
		}
		found := false
		for _, line := range strings.Split(string(captured), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 3 && strings.EqualFold(fields[0], query.name) && fields[1] == "REG_SZ" && fields[2] == query.expected {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("Wine 注册表设置 %s 未生效，需要 %s", query.name, query.expected)
		}
	}
	return nil
}

func (r Runtime) queryRegistry(ctx context.Context, prefix, key, name string, output io.Writer) (data []byte, resultErr error) {
	captured, err := os.CreateTemp("", "gryph-wine-registry-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, captured.Close(), os.Remove(captured.Name()))
	}()
	// Wine services can inherit stdout beyond reg.exe's lifetime. A real file
	// avoids an exec copy pipe whose EOF would depend on those services exiting.
	cmd := exec.CommandContext(ctx, filepath.Join(r.Root, "bin", "wine"), "reg.exe", "query", key, "/v", name)
	cmd.Env, cmd.Stdout, cmd.Stderr = r.baseEnvironment(prefix, wineDebugChannels), captured, output
	runErr := cmd.Run()
	data, readErr := os.ReadFile(captured.Name())
	var outputErr error
	if output != nil {
		// Run has finished copying stderr, so a caller's writer is never written
		// by stdout and stderr concurrently.
		_, outputErr = output.Write(data)
	}
	return data, errors.Join(runErr, readErr, outputErr)
}

func writeProfile(path string, profile prefixProfile) (resultErr error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".gryph-prefix-*")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			resultErr = errors.Join(resultErr, os.Remove(file.Name()))
		}
	}()
	if err := json.NewEncoder(file).Encode(profile); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	committed = true
	return nil
}

// CheckPrefixIdle returns ErrPrefixBusy if a wineserver currently holds this
// prefix's protocol lock, without starting Wine or altering process lifetime.
func CheckPrefixIdle(prefix string) error {
	return idlePrefix(prefix)
}

// Command deliberately leaves the game's lifetime independent of the launcher.
func (r Runtime) Command(prefix, executable string, args []string, opts LaunchOptions, output io.Writer) (*exec.Cmd, error) {
	return r.CommandWithEnv(prefix, executable, args, nil, opts, output)
}

// CommandWithEnv builds a detached Wine command with scrubbed baseline
// environment plus caller-supplied overrides (used by Scripting Mode for IPC).
func (r Runtime) CommandWithEnv(prefix, executable string, args, extraEnv []string, opts LaunchOptions, output io.Writer) (*exec.Cmd, error) {
	env, err := r.environment(prefix, opts)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(r.Root, "bin", "wine"), append([]string{executable}, args...)...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = filepath.Dir(executable), append(env, extraEnv...), output, output
	return cmd, nil
}

// Wait waits for every process in this prefix without terminating any process.
func (r Runtime) Wait(ctx context.Context, prefix string, output io.Writer) error {
	cmd := exec.CommandContext(ctx, filepath.Join(r.Root, "bin", "wineserver"), "-w")
	cmd.Env, cmd.Stdout, cmd.Stderr = r.baseEnvironment(prefix, wineDebugChannels), output, output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("等待 Wine 容器进程退出：%w", err)
	}
	return nil
}

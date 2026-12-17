package wine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"pinion/internal/paths"
)

// AutomationRuntimeEnvironment optionally pins an explicit IPC-capable runtime
// path (primarily for staged builds and developer probes).
const AutomationRuntimeEnvironment = "PINION_AUTOMATION_RUNTIME"

var ErrAutomationRuntimeUnavailable = errors.New("未找到支持自动化 IPC 的 FineWine 运行环境（需要 finewine-26.3-1.2.5-r5 或更新版本）")

var (
	automationDirMarker  = []byte("FINEWINE_AUTOMATION_DIR")
	automationExesMarker = []byte("FINEWINE_AUTOMATION_EXES")
)

// InspectAutomationIPC checks whether the runtime's winemac.so contains the
// 0013-macdrv-automation-ipc environment hooks.
func InspectAutomationIPC(root string) (bool, error) {
	soPath := filepath.Join(root, "lib", "wine", "x86_64-unix", "winemac.so")
	data, err := os.ReadFile(soPath)
	if err != nil {
		return false, fmt.Errorf("读取 winemac.so：%w", err)
	}
	return bytes.Contains(data, automationDirMarker) && bytes.Contains(data, automationExesMarker), nil
}

// SupportsAutomationIPC reports whether this validated runtime ships the
// 0013-macdrv-automation-ipc hooks required for Scripting Mode.
func (r Runtime) SupportsAutomationIPC() (bool, error) {
	if !filepath.IsAbs(r.Root) || r.id == "" {
		return false, errors.New("Wine 运行环境尚未验证")
	}
	return InspectAutomationIPC(r.Root)
}

// DiscoverAutomation locates a validated FineWine runtime that supports 0013
// automation IPC. It prefers PINION_AUTOMATION_RUNTIME if set, then
// Runtime/current if IPC-capable, and otherwise scans sibling versioned
// runtimes (such as finewine-26.3-1.2.5-r5 coexisting beside current -> r4).
func DiscoverAutomation(ctx context.Context) (Runtime, error) {
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	if override := strings.TrimSpace(os.Getenv(AutomationRuntimeEnvironment)); override != "" {
		rt, err := Open(ctx, override)
		if err != nil {
			return Runtime{}, fmt.Errorf("校验自动化 FineWine 运行环境：%w", err)
		}
		if err := checkCompatibility(ctx, filepath.Dir(rt.Root), rt); err != nil {
			return Runtime{}, err
		}
		ok, err := rt.SupportsAutomationIPC()
		if err != nil {
			return Runtime{}, err
		}
		if !ok {
			return Runtime{}, fmt.Errorf("%w：指定的 %s 不包含自动化 IPC 补丁", ErrAutomationRuntimeUnavailable, rt.ID())
		}
		return rt, nil
	}
	layout, err := paths.Resolve()
	if err != nil {
		return Runtime{}, err
	}
	return discoverAutomationIn(ctx, filepath.Join(layout.Data, "Runtime"))
}

func discoverAutomationIn(ctx context.Context, runtimeRoot string) (Runtime, error) {
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	var currentID string
	if current, err := inspectCurrent(ctx, runtimeRoot, ""); err == nil {
		currentID = current.ID()
		if ok, ipcErr := current.SupportsAutomationIPC(); ipcErr == nil && ok {
			return current, nil
		}
	}

	entries, err := os.ReadDir(runtimeRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Runtime{}, ErrAutomationRuntimeUnavailable
		}
		return Runtime{}, fmt.Errorf("扫描 FineWine 运行环境目录：%w", err)
	}

	var candidates []string
	for _, entry := range entries {
		name := entry.Name()
		if !validRuntimeID(name) || name == currentID {
			continue
		}
		// Only consider real version directories, never symlinks.
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		candidates = append(candidates, name)
	}

	slices.SortFunc(candidates, func(a, b string) int {
		return compareRuntimeIDsDesc(a, b)
	})

	for _, name := range candidates {
		if err := ctx.Err(); err != nil {
			return Runtime{}, err
		}
		rt, err := openManaged(ctx, runtimeRoot, name)
		if err != nil || rt.ID() != name {
			continue
		}
		if ok, ipcErr := rt.SupportsAutomationIPC(); ipcErr == nil && ok {
			return rt, nil
		}
	}

	if currentID != "" {
		return Runtime{}, fmt.Errorf("%w：当前 %s 未启用自动化 IPC", ErrAutomationRuntimeUnavailable, currentID)
	}
	return Runtime{}, ErrAutomationRuntimeUnavailable
}

// compareRuntimeIDsDesc sorts runtime IDs highest-version-first with natural
// numeric token comparison (e.g. finewine-26.3-1.2.5-r10 > finewine-26.3-1.2.5-r5 > r4).
func compareRuntimeIDsDesc(a, b string) int {
	return -compareNatural(a, b)
}

func compareNatural(a, b string) int {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		aNum := a[i] >= '0' && a[i] <= '9'
		bNum := b[j] >= '0' && b[j] <= '9'
		if aNum && bNum {
			iEnd := i
			for iEnd < len(a) && a[iEnd] >= '0' && a[iEnd] <= '9' {
				iEnd++
			}
			jEnd := j
			for jEnd < len(b) && b[jEnd] >= '0' && b[jEnd] <= '9' {
				jEnd++
			}
			va, errA := strconv.ParseUint(a[i:iEnd], 10, 64)
			vb, errB := strconv.ParseUint(b[j:jEnd], 10, 64)
			if errA == nil && errB == nil {
				if c := cmp.Compare(va, vb); c != 0 {
					return c
				}
			} else if c := cmp.Compare(a[i:iEnd], b[j:jEnd]); c != 0 {
				return c
			}
			i, j = iEnd, jEnd
			continue
		}
		if a[i] != b[j] {
			return cmp.Compare(a[i], b[j])
		}
		i++
		j++
	}
	return cmp.Compare(len(a), len(b))
}

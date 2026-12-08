package wine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleWinePlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key>
	<string>iexplore.exe</string>
	<key>CFBundleIdentifier</key>
	<string>dev.yuchenzhang.gryphlauncher.wine.iexplore-2eexe</string>
	<key>NSPrincipalClass</key>
	<string>WineApplication</string>
</dict>
</plist>
`

func setupRepairFixture(t *testing.T) (loader, temp, cache, backups string, loaderData []byte) {
	t.Helper()
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "runtime")
	temp = filepath.Join(root, "temp")
	backups = filepath.Join(root, "logs")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(temp, 0700); err != nil {
		t.Fatal(err)
	}
	loaderData = []byte("fake-wine-loader-binary-for-unit-test")
	loader = filepath.Join(runtimeDir, "wine")
	if err := os.WriteFile(loader, loaderData, 0755); err != nil {
		t.Fatal(err)
	}
	ntdll := filepath.Join(runtimeDir, "ntdll.so")
	if err := os.WriteFile(ntdll, []byte("fake-ntdll"), 0644); err != nil {
		t.Fatal(err)
	}
	resolvedTemp, err := filepath.EvalSymlinks(temp)
	if err != nil {
		t.Fatal(err)
	}
	cache, _, err = loaderCachePath(loader, resolvedTemp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ntdll, filepath.Join(cache, "ntdll.so")); err != nil {
		t.Fatal(err)
	}
	return loader, temp, cache, backups, loaderData
}

func writeBundle(t *testing.T, cache, name string, exe []byte, plist *string, ntdllTarget *string) string {
	t.Helper()
	app := filepath.Join(cache, name+".app")
	contents := filepath.Join(app, "Contents")
	macos := filepath.Join(contents, "MacOS")
	if err := os.MkdirAll(macos, 0700); err != nil {
		t.Fatal(err)
	}
	if exe != nil {
		if err := os.WriteFile(filepath.Join(macos, name), exe, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if plist != nil {
		if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(*plist), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if ntdllTarget != nil {
		if err := os.Symlink(*ntdllTarget, filepath.Join(macos, "ntdll.so")); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func TestRepairLaunchCacheHandlesPrunedExecutablesAndPlists(t *testing.T) {
	loader, temp, cache, backups, loaderData := setupRepairFixture(t)
	plist := sampleWinePlist
	ntdllTarget := "../../../ntdll.so"

	// Complete bundle must remain untouched.
	completeApp := writeBundle(t, cache, "wine", loaderData, &plist, &ntdllTarget)
	completeInfo, err := os.Lstat(completeApp)
	if err != nil {
		t.Fatal(err)
	}

	// Missing Info.plist only (typical dirhelper prune for active executables).
	missingPlist := writeBundle(t, cache, "Endfield.exe", loaderData, nil, &ntdllTarget)
	// Missing both Info.plist and executable, leaving Contents/MacOS/ntdll.so (dirhelper prune for unused helpers like iexplore.exe).
	missingPlistAndExe := writeBundle(t, cache, "iexplore.exe", nil, nil, &ntdllTarget)
	// Missing executable only while Info.plist and ntdll.so remain.
	missingExeOnly := writeBundle(t, cache, "reg.exe", nil, &plist, &ntdllTarget)
	// Only Wine Info.plist remains (both executable and ntdll.so missing).
	onlyWinePlist := writeBundle(t, cache, "rundll32.exe", nil, &plist, nil)
	// Empty Wine directory scaffolding (zero files).
	emptySkeleton := writeBundle(t, cache, "msiexec.exe", nil, nil, nil)

	damaged := []string{missingPlist, missingPlistAndExe, missingExeOnly, onlyWinePlist, emptySkeleton}
	originals := make(map[string]os.FileInfo, len(damaged))
	for _, app := range damaged {
		info, err := os.Lstat(app)
		if err != nil {
			t.Fatal(err)
		}
		originals[filepath.Base(app)] = info
	}

	result, err := repairLaunchCache(context.Background(), loader, temp, backups)
	if err != nil {
		t.Fatalf("repairLaunchCache failed: %v", err)
	}
	if result.Repaired != len(damaged) || result.BackupPath == "" {
		t.Fatalf("unexpected repair result: %+v (want %d repaired)", result, len(damaged))
	}

	for base, before := range originals {
		if _, err := os.Lstat(filepath.Join(cache, base)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("damaged bundle %s still in cache: %v", base, err)
		}
		after, err := os.Lstat(filepath.Join(result.BackupPath, base))
		if err != nil || !os.SameFile(before, after) {
			t.Fatalf("damaged bundle %s not atomically backed up: %v", base, err)
		}
	}

	afterComplete, err := os.Lstat(completeApp)
	if err != nil || !os.SameFile(completeInfo, afterComplete) {
		t.Fatalf("complete bundle was modified: %v", err)
	}

	// Second run must be a no-op.
	again, err := repairLaunchCache(context.Background(), loader, temp, backups)
	if err != nil || again.Repaired != 0 || again.BackupPath != "" {
		t.Fatalf("second repair should be no-op: %+v %v", again, err)
	}
}

func TestRepairLaunchCacheRefusesUntrustedBundles(t *testing.T) {
	ntdllTarget := "../../../ntdll.so"
	badNtdllTarget := "/etc/passwd"
	nonWinePlist := "<plist><dict><key>CFBundleName</key><string>OtherApp</string></dict></plist>"

	cases := []struct {
		name    string
		setup   func(t *testing.T, cache string, loaderData []byte)
		wantErr string
	}{
		{
			name: "mismatched executable digest",
			setup: func(t *testing.T, cache string, loaderData []byte) {
				bad := append([]byte(nil), loaderData...)
				bad[0] ^= 0xff
				writeBundle(t, cache, "iexplore.exe", bad, nil, &ntdllTarget)
			},
			wantErr: "Wine 缓存可执行文件与当前 loader 不符",
		},
		{
			name: "mismatched executable size",
			setup: func(t *testing.T, cache string, loaderData []byte) {
				writeBundle(t, cache, "iexplore.exe", []byte("short"), nil, &ntdllTarget)
			},
			wantErr: "无法确认 Wine 缓存归属",
		},
		{
			name: "unexpected extra file",
			setup: func(t *testing.T, cache string, loaderData []byte) {
				app := writeBundle(t, cache, "iexplore.exe", nil, nil, &ntdllTarget)
				if err := os.WriteFile(filepath.Join(app, "Contents", "notes.txt"), []byte("user"), 0600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "拒绝处理含异常文件或链接的 Wine 缓存",
		},
		{
			name: "bad ntdll symlink target",
			setup: func(t *testing.T, cache string, loaderData []byte) {
				writeBundle(t, cache, "iexplore.exe", nil, nil, &badNtdllTarget)
			},
			wantErr: "Wine 缓存 ntdll 链接异常",
		},
		{
			name: "lone non-Wine Info.plist",
			setup: func(t *testing.T, cache string, loaderData []byte) {
				writeBundle(t, cache, "iexplore.exe", nil, &nonWinePlist, nil)
			},
			wantErr: "无法确认 Wine 缓存归属",
		},
		{
			name: "Info.plist is a directory",
			setup: func(t *testing.T, cache string, loaderData []byte) {
				app := writeBundle(t, cache, "iexplore.exe", nil, nil, &ntdllTarget)
				if err := os.Mkdir(filepath.Join(app, "Contents", "Info.plist"), 0700); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "拒绝处理含异常文件或链接的 Wine 缓存",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loader, temp, cache, backups, loaderData := setupRepairFixture(t)
			tc.setup(t, cache, loaderData)
			result, err := repairLaunchCache(context.Background(), loader, temp, backups)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got (%+v, %v), want error containing %q", result, err, tc.wantErr)
			}
			if result.Repaired != 0 || result.BackupPath != "" {
				t.Fatalf("refused repair should not move anything: %+v", result)
			}
			if _, statErr := os.Lstat(backups); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("refused repair should not create backup dir: %v", statErr)
			}
		})
	}
}

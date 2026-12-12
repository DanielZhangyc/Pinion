# Pinion Launch Modes Design: Normal Play vs. Automation/Scripting Mode

## 1. Overview & Design Goals

Pinion runs **Arknights** (`Arknights.exe`) and **Arknights: Endfield** (`Endfield.exe`) on Apple Silicon macOS via FineWine. Both games default to D3D11 via DXMT. Endfield also supports Vulkan via MoltenVK.

MAA and MAAEnd require a **16:9 windowed client area** (≥ 1280×720 with exact `round(720 * w / h) == 1280` scaled-width parity) and an active FineWine `winemac.drv` Unix Domain Socket IPC hook (`0013-macdrv-automation-ipc.patch`, shipped in `finewine-26.3-1.2.5-r5`). However, MacBook Pro displays are 16:10 (e.g. `2560×1600`, `3024×1964`), and normal gameplay should retain native fullscreen / high-DPI resolution without any automation IPC surface active.

This design separates **Normal Play (`正常游玩`)** from **Automation/Scripting Mode (`挂脚本`)** on a **per-game** basis while enforcing five hard invariants:

1. **No global 16:9 lock**: Mode and scripting resolution are configured independently for `arknights` and `endfield`. Switching Arknights to Scripting Mode never alters Endfield's launch mode, environment, or registry.
2. **Detached process lifetime preserved**: Pinion remains a non-resident launcher. Closing Pinion never terminates a running game, and no resident proxy process is introduced.
3. **Zero IPC exposure in Normal Play**: Normal Play uses `Runtime/current` and explicitly strips any inherited `FINEWINE_AUTOMATION_DIR` / `FINEWINE_AUTOMATION_EXES` environment variables so `winemac.drv` remains completely dormant (no socket, no background IPC thread, no focus/cursor virtualization).
4. **Non-destructive windowing**: Scripting Mode launches in a validated 16:9 window without permanently clobbering the user's Normal Play resolution or fullscreen preference — even if Pinion is closed while the game is still running.
5. **RetinaMode is independent of launch mode.** In Normal Play and MAA Scripting Mode, `Runtime.Prepare` applies the user's Endfield setting to `HKCU\Software\Wine\Mac Driver\RetinaMode` (`y` by default, `n` when disabled). Both Arknights channels use `y`. Neither `PrepareScriptingScreenmanager` nor `RestorePendingScreenmanager` modifies this value, even when recovering an earlier session's snapshot.

---

## 2. Mode Comparison Matrix

| Dimension | Normal Play (`normal` / 正常游玩) | Automation/Scripting (`automation` / 挂脚本) |
| --- | --- | --- |
| **Default** | Default for all games (backward-compatible) | Explicit per-game opt-in |
| **FineWine Runtime** | `Runtime/current` (e.g. `r4` or latest activated) | IPC-capable runtime (`finewine-26.3-1.2.5-r5` discovery; rejects pre-IPC runtimes) |
| **`FINEWINE_AUTOMATION_DIR`** | Explicitly stripped/unset from child environment | Ensured `0700`, owned, non-symlink, `len(dir) + 25 < 104` (default `/tmp/fw-<uid>`) |
| **`FINEWINE_AUTOMATION_EXES`** | Explicitly stripped/unset from child environment | Per-game allowlist: `Arknights.exe` or `Endfield.exe` |
| **Unity CLI Flags** | `-force-d3d11` by default, optionally `-force-vulkan` for Endfield | Same graphics flag followed by `-screen-fullscreen 0 -screen-width <W> -screen-height <H>` |
| **`user.reg` `Screenmanager*`** | Untouched (auto-restores pending snapshot if present) | Atomic snapshot → 16:9 windowed override → atomic restore on exit / next Normal launch |
| **`Mac Driver\RetinaMode`** | Arknights `y`, Endfield `y` (default) or `n` | Same as Normal Play |
| **Launcher Close Behavior** | Game keeps running detached | Game keeps running detached; snapshot persists for recovery |

---

## 3. Windowing Mechanics: Why Dual-Layer (Unity CLI + Atomic `user.reg` Snapshot/Restore)?

Three approaches were evaluated for Wine + Unity windowing:

1. **Wine Virtual Desktop (`explorer /desktop=...`) — Rejected**:
   - Wraps the game inside a Wine explorer desktop window, breaking native Retina backing scale, Metal swapchain sizing, and window-chrome geometry expected by `ScreenCaptureKit` + `winemac.drv`.
2. **Unity CLI flags alone (`-screen-fullscreen 0 -screen-width W -screen-height H`) — Insufficient alone**:
   - Unity PlayerPrefs on Windows persists the active window dimensions back to `HKCU\Software\HyperGryph\<Game>\Screenmanager*` when the game exits. Passing CLI flags alone would still permanently overwrite the user's Normal Play 16:10 fullscreen resolution after a scripting session.
3. **Dual-Layer Per-Launch Override + Atomic `user.reg` Snapshot/Restore — Adopted**:
   - **CLI Layer**:
     - Arknights receives `-screen-fullscreen 0 -screen-width <W> -screen-height <H>` directly alongside `-force-d3d11`.
     - Endfield uses `endfield-bootstrap` v3 (`tools/endfield-bootstrap/main.c`). After the parent executable, game executable and working directory, the fourth argument (`argv[4]`) must be `-force-d3d11` or `-force-vulkan`. Optional Unity `-screen-*` arguments for Scripting Mode start at `argv[5]`.
   - **Registry Layer (`internal/launch/screenmanager.go`)**:
     - Operates on `<prefix>/user.reg` only while the prefix is idle (verified via launch lock + `wineserver` POSIX lock check).
     - Strict **UTF-8 LF (no BOM)** parser/serializer: rejects UTF-8/UTF-16 BOM or invalid headers (`WINE REGISTRY Version 2`), and preserves all unrelated sections, timestamps, `#meta` lines, comments, and multiline `hex:` values byte-for-byte.
     - Matches active `Screenmanager Is Fullscreen mode*` (`0` = legacy windowed), modern Unity `Screenmanager Fullscreen mode*` (`3` = `UnityEngine.FullScreenMode.Windowed`, NOT `0` which is `ExclusiveFullScreen`), `Screenmanager Resolution Width*`, `Screenmanager Resolution Height*`, `Screenmanager Resolution Window Width/Height*`, `Screenmanager Resolution Use Native*` (`0`), and Endfield's own Graphics Manager PlayerPrefs (`video_full_screen_h*` = `0`, `video_resolution_width_h*` = `W`, `video_resolution_height_h*` = `H`), while **preserving exact Unity DJB2 `_h*` suffixes** and **strictly excluding `Default` and `Default_h*` keys** (e.g. `Screenmanager Resolution Width Default` / `Default_h*`). All of these keys are captured in the snapshot and atomically restored on exit or next Normal Play launch.
     - **Atomic persistence**: every write to `user.reg` and `.pinion-screenmanager-snapshot.json` uses `os.CreateTemp` in the same directory → `Write` → `Sync` → `Close` → `os.Rename`.
     - **Tamper-checked snapshot**: `.pinion-screenmanager-snapshot.json` stores `key_path`, `section_existed`, exact `keys` map, and a SHA-256 payload digest so corrupted snapshots fail safely without modifying `user.reg`.
     - **Detached lifecycle recovery**:
       - Before Scripting Mode starts: if `.pinion-screenmanager-snapshot.json` does **not** already exist, capture the current Normal Play `Screenmanager*` values and save the snapshot atomically. If a snapshot already exists (from an earlier scripting run where Pinion was closed early), **keep the existing Normal Play snapshot intact** so consecutive scripting runs never overwrite Normal Play settings with `1280×720`.
       - On normal `Session.Wait()` completion (after `wineserver -w` guarantees Wine has flushed `user.reg` and exited): atomically restore the snapshot into `user.reg` and remove `.pinion-screenmanager-snapshot.json`.
       - If the user closed Pinion while scripting (game stayed alive detached): the snapshot stays on disk. On the next **Normal Play** launch (once the prefix is idle), Pinion detects `.pinion-screenmanager-snapshot.json`, atomically restores the saved Normal Play `Screenmanager*` values into `user.reg`, removes the snapshot, and launches Normal Play at native resolution.

---

## 4. Settings Schema & Validation (`settings.json`)

`internal/settings` persists `settings.json` using versioned **`schema_version: 2`** grouped sections (`downloads`, `appearance`, `games`, `automation`). `schema_version` is always serialized, while empty sections are omitted (`omitzero`), so a fresh default configuration serializes as `{"schema_version": 2}` with every game defaulting to `"normal"`:

```json
{
  "schema_version": 2,
  "downloads": {
    "directory": "/Users/example/Games"
  },
  "appearance": {
    "accent_color": "auto"
  },
  "games": {
    "arknights_channel": "arknights-bilibili",
    "arknights": {
      "launch_mode": "automation",
      "scripting_resolution": "1280x720"
    },
    "arknights-bilibili": {
      "launch_mode": "normal"
    },
    "endfield": {
      "launch_mode": "normal",
      "scripting_resolution": "1920x1080"
    },
    "endfield_graphics": {
      "backend": "dxmt",
      "frame_cap": 120,
      "metalfx": "off",
      "retina_mode": true
    }
  },
  "automation": {
    "dir": "/tmp/fw-501"
  }
}
```

### Schema Versioning, Stepwise Migration & Safety

- **Stepwise `v0 -> v1 -> v2` Migration**:
  - Historical flat configs (`schema_version` absent or `0`, as well as `schema_version: 1`) migrate stepwise in memory and on disk through frozen wire definitions:
    - **`v0 -> v1`**: Stamps `schema_version: 1`, validates launch/automation/appearance fields, and coerces unrecognized legacy `arknights_channel` values to `""`.
    - **`v1 -> v2`**: Strictly validates `arknights_channel` (`""`, `"arknights"`, `"arknights-bilibili"`), regroups `download_directory` → `downloads.directory`, `accent_color` → `appearance.accent_color`, and `arknights_channel` → `games.arknights_channel`, and drops the unused `automation.allowed_exes` field.
  - Unknown top-level JSON keys on disk are tolerated on load and reported (sorted) in `LoadResult.UnknownFields`; unknown nested keys are tolerated silently. Canonical `Save` emits only current `v2` fields.
- **Read-Only Load, Startup Migration & Pre-Migration Backups**:
  - `Store.Load()` and `Store.LoadResult()` are strictly read-only and never create directories, files, or backups.
  - At startup, Pinion shares a single mutex-protected `*settings.Store` across controllers and runs a non-fatal `Store.Migrate()`. If a write occurs before `Migrate()` has run on an older on-disk file, `Save` / `Update*` also writes the pre-migration backup first.
  - Before replacing an older `settings.json`, Pinion writes the exact raw original bytes with mode `0600` using atomic no-clobber creation and `Sync()` to `<data-dir>/settings.json.v<old>.bak`. If a backup already exists with identical bytes, it is reused idempotently; if different, a timestamped `settings.json.v<old>.<YYYYMMDD-HHMMSS>.bak` (with `-1`, `-2`, … on same-second collisions) is created so earlier backups are never overwritten. Any backup failure aborts migration and leaves `settings.json` untouched.
- **Future-Version Guard**:
  - `schema_version` must be a non-negative base-10 JSON integer; malformed values return `ErrInvalidSchemaVersion`.
  - Files with `schema_version > 2` return `*UnsupportedVersionError` (`errors.Is(..., ErrUnsupportedVersion)`) across `Load`, `LoadResult`, `Migrate`, `Save`, `Update`, and `UpdateOrRecover`. Pinion refuses to overwrite future-version configs or write backups for them, and surfaces an upgrade notice in the UI instead of resetting the file.

### Validation Rules (Fail-Fast Before Touching Runtime or Registry)

- **`games.endfield_graphics`** applies to both Endfield modes. Unsupported backend or MetalFX names and out-of-range integer frame caps block only Endfield launches. Arknights and downloads remain available. Malformed JSON or a wrong field type, such as the string `"60"` for `frame_cap`, prevents the entire `settings.json` file from decoding.
  - DXMT supports frame caps of `0` (unlimited), `60` or `120` and MetalFX modes `off`, `spatial` or `nvext`. Vulkan ignores these DXMT options. The `Options` line in `wine.log` records the effective values for each launch.
- **`games.arknights_channel`**: Must be `""`, `"arknights"`, or `"arknights-bilibili"` (coerced to `""` only during `v0 -> v1` migration; strictly rejected in `v1` and `v2`).
- **`launch_mode`**: Must be `""` (defaults to `"normal"`), `"normal"`, or `"automation"`. Invalid values return explicit validation errors rather than silently enabling automation.
- **`scripting_resolution`**: Supported presets: `1280x720` (default), `1920x1080`, `2560x1440` (or any custom `<W>x<H>` satisfying `W >= 1280`, `H >= 720`, `W > H`, `|W/H - 16/9| / (16/9) <= 0.02`, AND exact scaled-width parity `round(720 * W / H) == 1280`). Non-16:9 (`1600x1000`, `800x600`), portrait (`720x1280`), sub-720p, and drift resolutions (`1360x768`, where `round(720*1360/768) == 1275 != 1280`) are rejected before modifying `user.reg` or generating CLI args.
- **`automation.dir` (`FINEWINE_AUTOMATION_DIR`)**:
  - macOS `struct sockaddr_un.sun_path` is **104 bytes** (max 103 usable bytes + NUL).
  - Because `winemac.drv` binds `<dir>/winemac-<pid>.sock` and `libfinewine_bridge` enforces `len(dir) + 25 < 104` (i.e. `len(dir) <= 78` bytes), deep paths under `~/Library/Application Support/Gryph Launcher/...` (> 104 bytes) are **rejected**.
  - Default path: `/tmp/fw-<uid>` (e.g. `/tmp/fw-501`, 11 bytes → socket path ~32 bytes ≪ 104 bytes).
  - Before launch in Scripting Mode, Pinion creates (if absent) and verifies via `lstat` that the directory is **not a symlink**, **is a directory**, **owned by `geteuid()`**, and has exact permissions **`0700`**.

---

## 5. Runtime Discovery & Environment Isolation (`internal/wine`)

- **Environment isolation.** `Runtime.environment(prefix, opts)` removes inherited `FINEWINE_`, `WINE`, `CX_`, `DYLD_`, `DXMT_` and related overrides before applying graphics options. Only Scripting Mode adds `FINEWINE_AUTOMATION_DIR` and `FINEWINE_AUTOMATION_EXES` via `Runtime.CommandWithEnv`.
- **IPC Runtime Discovery (`wine.DiscoverAutomation`)**:
  1. If `PINION_AUTOMATION_RUNTIME` is set, opens that absolute path via `wine.Open` (full manifest + SHA-256 verification) and verifies `lib/wine/x86_64-unix/winemac.so` contains both `FINEWINE_AUTOMATION_DIR` and `FINEWINE_AUTOMATION_EXES`.
  2. Otherwise checks `<Data>/Runtime/current` first; if valid and IPC-capable, uses it directly.
  3. If `Runtime/current` is pre-IPC (e.g. `finewine-26.3-1.2.5-r4`), scans sibling versioned directories under `<Data>/Runtime/` in descending revision order (discovering `finewine-26.3-1.2.5-r5` automatically), validates manifest & SHA-256 via `wine.Open`, and selects the first IPC-capable runtime.
  4. If no IPC-capable runtime is installed, returns `wine.ErrAutomationRuntimeUnavailable` — never silently running Scripting Mode on a pre-IPC runtime.
- **Per-Game `FINEWINE_AUTOMATION_EXES`**: Scripting Mode injects `FINEWINE_AUTOMATION_EXES=Arknights.exe` when launching Arknights and `FINEWINE_AUTOMATION_EXES=Endfield.exe` when launching Endfield, preventing launchers, bootstrap helpers, or ACE services in the same prefix from binding sockets.
- **Prefix Compatibility**: `Runtime.Prepare` preserves its existing `gryph-prefix.json` lock and `wineboot --update` transition safety whenever a game switches between `r4` (Normal) and `r5` (Automation), requiring the game's prefix to be idle (`ErrPrefixBusy` if active). Once `r5` becomes `Runtime/current`, both modes share `r5` with zero `wineboot --update` overhead while Normal Play keeps IPC dormant.

---

## 6. User Interface Design (`internal/app`)

- **Per-Game Launch Card**: When a game is downloaded, a compact two-option segmented control (**`正常游玩`** | **`挂脚本`**) sits directly above the launch actions, disabled while that game is preparing/running/stopping.
  - Selecting **`正常游玩`** keeps the launch card minimal and launches with native resolution and no automation hook.
  - Selecting **`挂脚本`** reveals a compact 16:9 resolution preset selector (`1280×720` / `1920×1080` / `2560×1440`) and a concise status line indicating the discovered IPC runtime (e.g. `finewine-26.3-1.2.5-r5`) and automatic resolution restore on exit — or an explicit warning if no IPC-capable runtime is installed (disabling Scripting launch without blocking Normal Play).
- **Settings Page**: Adds a concise **自动化与脚本模式** section displaying the detected IPC runtime ID, the active `FINEWINE_AUTOMATION_DIR` socket path (for configuring MAA / MAAEnd), and per-game mode status.

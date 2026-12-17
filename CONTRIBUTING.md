# 贡献指南

开始前请阅读 [AGENTS.md](AGENTS.md)。AI 辅助贡献还须遵守 [LLM_POLICY.md](LLM_POLICY.md)。问题、功能建议和 Pull Request 请使用仓库提供的模板，不提交游戏文件、存档、账号信息或本机日志。

## 开发环境

- macOS 与完整的 Xcode 26 或更新版本。分层应用图标需要 Xcode 的 `actool`，仅安装 Command Line Tools 不够。
- direnv、Go 和 MinGW-w64（提供 `x86_64-w64-mingw32-gcc`）。
- Go 版本由 `.envrc` 固定，MyGo 版本由 `go.mod` 固定。

`make assets` 同时使用 `xcrun clang` 编译差分合成组件，固定上游版本与许可证见 `third_party/hdiffpatch/`。该 arm64 组件最低支持 macOS 15，构建时签名并内嵌到应用，使用时无需安装编译工具；Go 仍以 `CGO_ENABLED=0` 构建。

Go 命令通过 `direnv exec .` 或 Makefile 执行：

```sh
direnv allow .
direnv exec . go mod download
make dev
make check
```

`make check` 执行默认测试、Go vet 和 MyGo 静态检查，不启动游戏。网络与 Wine 集成测试由各测试文件中的 `GRYPH_*` 环境变量显式启用；仅在独立测试目录运行。

## 构建应用

默认构建只需要仓库跟踪的 `resources/runtime/runtime-package.json`，无需本机 Wine。若曾构建旧版，请先把 `resources/runtime/` 中的旧归档移到 `resources/` 外。运行 `make verify-runtime` 可离线检查描述符和资源目录。开发模式跳过远程通道检查，缺少运行环境时仍可能下载描述符指定的基线包。

无需维护者签名证书的本地构建：

```sh
make verify-runtime assets icon
direnv exec . go tool mygo build -platform darwin/arm64 -skip-dmg -sign - -o build/local
```

产物为 `build/local/darwin-arm64/Pinion.app`。持有 `mygo.json` 中签名证书时，可运行 `make build`，产物为 `build/darwin-arm64/Pinion.app`。

`make release` 另生成同目录下小于 30 MB 的签名 DMG 和 `SHA256SUMS`。版本号从 `mygo.json` 读取，更新检查使用 `DanielZhangyc/Pinion` 的最新稳定版 Release，标签使用 `v0.4.0` 这样的语义版本号。构建不会提交公证或上传 GitHub。

### 内置运行环境的离线包

显式指定带有 `runtime.json` 的完整 FineWine 目录。打包只读取源目录，在独立暂存目录生成描述符和归档。普通 Wine 或仅供 CrossOver 替换的模块补丁包不能直接使用。

```sh
make build-bundled RUNTIME_SOURCE="/完整运行环境的绝对路径"
make release-bundled RUNTIME_SOURCE="/完整运行环境的绝对路径"
```

产物位于 `build/bundled/darwin-arm64/`。离线包集成测试会运行 Wine，仅在隔离环境中显式设置 `GRYPH_WINE_INTEGRATION=1` 和 `GRYPH_WINE_BUNDLED_RESOURCES`，后者须为该应用内 `Contents/Resources/runtime` 的绝对路径。

### 正式发布与公证

维护者先运行 `make release`，再用已配置的钥匙串配置名运行 `make notarize NOTARY_PROFILE=pinion`。此目标将现有轻量 DMG 提交 Apple，等待 Accepted 后装订票据，校验装订、Gatekeeper 和应用签名，再更新校验和。发布时使用装订后的文件，在产物目录执行 `shasum -a 256 -c SHA256SUMS` 复核。不要提交或打印凭证。

FineWine 使用独立签名通道。用 `direnv exec . go build -o build/runtime-publish ./tools/runtime-publish` 编译发布工具。先以 `-offline -archive <完整归档> -min-app-version 0.4.0` 验证，按需追加最多三次 `-delta-from <历史归档>`。获授权后仅向发布子进程注入 R2 凭证，将 `-offline` 换成 `-publish-channel` 发布，或换成 `-verify-only` 复验。仅在需要提高随应用分发的基线时追加 `-write-descriptor resources/runtime/runtime-package.json`。已有通道不得重新初始化或重新生成签名密钥。

## 目录结构

| 路径 | 用途 |
| --- | --- |
| 根目录 Go 文件 | 应用入口与下载、启动、运行环境的协调 |
| `internal/` | UI、下载、Wine、游戏启动及媒体处理 |
| `assets/` | 应用图标与标志的源文件 |
| `resources/` | 随应用交付的资源、运行包和第三方许可 |
| `tools/` | Windows 启动辅助程序及相关检查工具 |
| `docs/screenshots/` | README 使用的界面截图 |
| `.github/` | Issue 与 Pull Request 模板 |

构建产物放在 `build/`，本机调试笔记、验证记录和设计探索稿放在 `.local/`；二者均由 Git 忽略，不作为发布内容。`resources/` 会整体打包，因此只放应用需要的文件。图标修改后运行 `make icon`；macOS 分层图标源文件为 `assets/AppIcon.icon`。

## 独立调试

应用数据保留历史目录名 `Gryph Launcher`，以兼容已有安装：配置和容器位于 `~/Library/Application Support/Gryph Launcher/`，启动日志位于 `~/Library/Logs/Gryph Launcher/`。更改应用显示名称时不要搬移这些目录。

可用绝对路径 `PINION_DATA_ROOT` 隔离配置、运行环境、容器、缓存和日志，游戏资源目录仍在界面中选择：

```sh
isolation_root="$(mktemp -d /tmp/pinion-first-run.XXXXXX)"
PINION_DATA_ROOT="$isolation_root" \
  ./build/local/darwin-arm64/Pinion.app/Contents/MacOS/Pinion
```

请使用专用测试资源目录，不复用正式容器或账号配置。这个选项不改变当前 macOS 和 Rosetta 的安装状态。

<p align="center">
  <img src="resources/icon.png" width="128" height="128" alt="Pinion 三片羽翼图标">
</p>
<h1 align="center">Pinion</h1>
<p align="center">为 macOS 设计的鹰角游戏启动器</p>
<p align="center">
  <a href="https://awesomemygo.dev/apps/pinion"><img src="https://awesomemygo.dev/badge.svg" alt="Listed on Awesome MyGo"></a>
</p>

Pinion 是面向 Apple Silicon Mac 的非官方启动器，目前支持《明日方舟》（官服与 B 服）和《明日方舟：终末地》的国服官方 Windows 客户端。

## 目录

- [实机截图](#实机截图)
- [安装指引](#安装指引)
- [MAA 与 MAAEnd](#maa-与-maaend)
- [路线图](#路线图)
- [技术](#技术)
- [常见问题](#常见问题)
- [贡献指南](#贡献指南)
- [致谢](#致谢)
- [许可证](#许可证)

## 实机截图

| 明日方舟 | 明日方舟：终末地 |
| --- | --- |
| ![明日方舟启动页](docs/screenshots/arknights-launcher.png) | ![终末地启动页与视频背景](docs/screenshots/endfield-launcher.png) |

## 安装指引

需要 **Apple Silicon Mac、macOS 15 或更新版本，以及 Rosetta 2**。

从 [GitHub Releases](https://github.com/DanielZhangyc/Pinion/releases/latest) 下载 DMG，将 `Pinion.app` 拖入“应用程序”目录即可使用。如需从源码构建，请见[构建指南](CONTRIBUTING.md#构建应用)。

1. 首次打开时，按提示完成 Rosetta 2 与 FineWine 安装。首次下载 FineWine 约 463 MiB，建议预留至少 2 GB 可用空间。
2. 在设置中选择游戏下载目录，再进入对应游戏页下载游戏。明日方舟可在游戏页切换官服或 B 服。
3. 下载完成后点击“启动游戏”。首次启动会完成初始化，终末地首次启动需要联网。

启动器与已安装游戏会自动检查更新，游戏支持官方差分更新、完整更新和断点续传。

更新 FineWine 请在“设置 → 运行环境”点击“检查更新”，发现新版本后点击“更新运行环境”。

## MAA 与 MAAEnd

Pinion 提供 **MAA 模式**，启动游戏时会自动开启后台桥接并切换为 16:9 窗口，退出或切回正常游玩后自动恢复原分辨率。官方原版暂不支持该桥接，请使用对应的 Fork 版本。

- **明日方舟**：[DanielZhangyc/MaaMacGui](https://github.com/DanielZhangyc/MaaMacGui)（[Releases](https://github.com/DanielZhangyc/MaaMacGui/releases)）
- **明日方舟：终末地**：[DanielZhangyc/MaaEnd](https://github.com/DanielZhangyc/MaaEnd)（[Releases](https://github.com/DanielZhangyc/MaaEnd/releases)）

使用前请为 MAA / MAAEnd 授予 macOS 屏幕录制权限。运行明日方舟时，还需在游戏设置中将 UI 缩放设为 `100%`。

## 路线图

- [x] 明日方舟 / 明日方舟：终末地启动
- [x] Retina 分辨率
- [x] 全量包下载、断点续传与解压校验
- [x] FineWine 首次运行自动配置与独立增量更新
- [x] 安装包发布与启动器更新检查
- [x] 游戏更新自动检查、官方差分更新与完整更新安装
- [x] 明日方舟 B 服
- [x] MAA / MAAEnd 模式支持
- [ ] 国际服
- [ ] 泡姆泡姆
- [ ] Mod 加载支持
- [ ] ARM 版终末地适配（等待官方发布）
- [ ] 游戏更新自动下载安装与预下载

## 技术

| 游戏 | 图形路径 |
| --- | --- |
| 明日方舟（官服 / B 服） | D3D11 → DXMT → Metal |
| 明日方舟：终末地 | Vulkan → MoltenVK → Metal（默认，可在终末地启动菜单切换为 D3D11 → DXMT → Metal） |

## 常见问题

**能复用已有游戏吗？**

可以在设置中选择已有的 Pinion 下载根目录。暂不支持导入其他启动器的游戏，也不支持接管现有 Wine 或 CrossOver 容器。

**明日方舟官服和 B 服可以同时安装吗？**

可以。两个渠道分别安装在下载目录的 `arknights` 和 `arknights-bilibili` 中，容器与登录状态相互独立，其中一个运行时不影响另一个更新。B 服使用游戏内的 B 站账号登录。

**没看到 B 服登录窗口怎么办？**

首次登录或登录失效时可能出现此情况。三指上滑打开调度中心，或按 `⌘ + Tab` 切到 B 站登录窗口，完成登录后再返回游戏。

**下载中断需要重下吗？**

不需要。游戏与 FineWine 下载均支持暂停和续传，保留原目录重新打开继续即可。

**支持自动更新游戏吗？**

支持自动检查更新，点击“更新游戏”后可安装官方差分包或完整包。差分更新异常时可手动改用完整更新。自动下载安装与预下载尚未支持。

**可以离线准备运行环境吗？**

可以，按[离线包构建指南](CONTRIBUTING.md#内置运行环境的离线包)制作内置 FineWine 的应用包即可。

**运行环境准备或游戏启动失败怎么办？**

先检查网络、磁盘空间和 Rosetta 2。环境准备失败可在设置中重试，游戏启动失败可点击“查看日志”排查。

若点启动后立即失败，请先退出游戏，在“设置 → 运行环境”的启动缓存一行点击“修复启动环境”。该操作会移开损坏的 Wine 启动缓存并在下次启动时重建，不删除游戏文件和存档。仍无法解决时，请附上日志提交 Issue。

## 贡献指南

开发需要 macOS、Xcode 26 或更新版本、direnv、Go 和 MinGW-w64。在项目根目录依次运行以下命令启动开发版本。

```sh
direnv allow .
direnv exec . go mod download
make dev
```

提交前运行 `make check`。构建、目录说明与调试方法见 [CONTRIBUTING.md](CONTRIBUTING.md)，AI 辅助贡献请遵守 [LLM 使用政策](LLM_POLICY.md)。欢迎提交 Issue 或 Pull Request。

## 致谢

- [MyGo](https://github.com/egoist/mygo)：Go 原生 UI 与应用构建工具。
- [FineWine](https://github.com/stoicswe/Endfield_FineWine) / [Wine](https://github.com/wine-mirror/wine)：Windows 游戏运行环境与兼容补丁。
- [DXMT](https://github.com/3Shain/dxmt) / [MoltenVK](https://github.com/KhronosGroup/MoltenVK)：图形转换组件。
- [HDiffPatch](https://github.com/sisong/HDiffPatch)：官方二进制差分的原生合成组件。
- [Vercel Geist](https://github.com/vercel/geist-font) / [Reicon](https://reicon.dev) / [Radix Colors](https://github.com/radix-ui/colors)：界面字体、图标与色板参考。
- 游戏标志与背景的来源见[第三方声明](resources/licenses/third-party.md)。

## 许可证

项目采用 [GPL-3.0-only](LICENSE)。第三方组件和素材遵循各自许可。

Pinion 与鹰角网络及其发行方没有隶属关系。游戏名称、标志和官方素材的权利属于各自权利人。

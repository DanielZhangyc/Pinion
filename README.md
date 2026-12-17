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

从 [GitHub Releases](https://github.com/DanielZhangyc/Pinion/releases/latest) 下载 DMG，将 `Pinion.app` 拖入“应用程序”目录即可使用。也可按[构建指南](CONTRIBUTING.md#构建应用)从源码构建。

如果 macOS 提示“应用已损坏”或阻止打开，确认安装包来自本仓库 Release 后，在终端执行：

```sh
xattr -dr com.apple.quarantine /Applications/Pinion.app
```

1. 首次打开时，Pinion 会复用兼容的 FineWine 运行环境。全新安装需联网下载约 463 MiB 的运行包，建议预留至少 2 GB 可用空间。下载中断后可以继续。缺少 Rosetta 时，按应用提示安装。
2. 在设置中选择游戏下载目录，进入游戏页下载所需游戏。明日方舟可在游戏页切换官服或 B 服。
3. 下载完成后点击“启动游戏”。首次启动会自动创建容器；终末地还会联网准备官方启动组件。

启动器与已安装游戏均会自动检查更新。游戏支持官方差分更新、完整更新和断点续传。

FineWine 可独立更新。在“设置 → 游戏运行环境”中点击“检查运行环境更新”，有新版本时可选择更新、暂停或继续。Pinion 会验证签名和文件内容，适用时只下载增量包。可选更新失败时仍可使用当前版本。需要离线准备运行环境时，可按[构建指南](CONTRIBUTING.md#构建应用)制作内置运行包的版本。

## MAA 与 MAAEnd

Pinion 提供 **MAA 模式**，可在启动游戏时自动启用 FineWine 后台桥接与 16:9 窗口（退出或切回正常游玩时自动恢复原分辨率）。由于官方原版暂不支持该桥接，需配合对应的 Fork 版本使用：

- **明日方舟**：[DanielZhangyc/MaaMacGui](https://github.com/DanielZhangyc/MaaMacGui)（[Releases](https://github.com/DanielZhangyc/MaaMacGui/releases)）
- **明日方舟：终末地**：[DanielZhangyc/MaaEnd](https://github.com/DanielZhangyc/MaaEnd)（[Releases](https://github.com/DanielZhangyc/MaaEnd/releases)）

使用时请为 MAA / MAAEnd 授予 macOS 屏幕录制权限；明日方舟需在游戏设置中将 UI 缩放设为 `100%`。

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

可在设置中选择已有的 Pinion 下载根目录。暂不支持导入其他启动器的安装，也不支持接管现有 Wine / CrossOver 容器。

**明日方舟官服和 B 服可以同时安装吗？**

可以。两个渠道分别安装在下载目录的 `arknights` 和 `arknights-bilibili` 中，使用各自的游戏容器和登录状态；一个渠道运行时，不影响另一个渠道更新。B 服使用游戏内的 B 站账号登录。

**没看到 B 服登录窗口怎么办？**

可通过三指上滑打开调度中心或 `⌘ + Tab` 切换到 B 站登录窗口，完成登录后再返回游戏。首次登录或登录状态失效时可能出现此情况。

**下载中断需要重下吗？**

保留原下载目录，重新打开后继续即可。

**支持自动更新游戏吗？**

支持自动检查游戏版本，并在点击“更新游戏”后安装官方差分包或完整包；差分异常时可手动切换为完整更新。自动下载安装和预下载尚未支持。

**运行环境准备或游戏启动失败怎么办？**

先检查网络、磁盘空间和 Rosetta。环境准备失败可在设置中重试；游戏启动失败可点击“查看日志”查看原因。如果点启动后立即失败，可在退出游戏后进入“设置 → 游戏运行环境”，点击“修复启动环境”。此功能会备份移开损坏的 Wine 启动缓存，由下次启动重建；游戏文件和存档会保留。

如无法解决问题，可附上日志提交 issue 反馈。

## 贡献指南

开发需要 macOS、Xcode 26 或更新版本、direnv、Go 和 MinGW-w64。在项目根目录运行：

```sh
direnv allow .
direnv exec . go mod download
make dev
```

提交前运行 `make check`。构建、目录说明和调试方法见 [CONTRIBUTING.md](CONTRIBUTING.md)；AI 辅助贡献请遵守 [LLM 使用政策](LLM_POLICY.md)。欢迎通过 Issue 反馈问题或提出建议，也欢迎提交 Pull Request。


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

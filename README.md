# 真果鉴 · 多站源短剧客户端

<p align="center">
  <strong>一个 App，七个短剧站源；全部在手机本地解析与播放，不依赖任何服务器。</strong><br>
  Android 8.0+（arm64-v8a） · 三版独立安装 · 正式证书签名
</p>

[![最新版本](https://img.shields.io/github/v/release/kuoluoss/zhenguojian?label=release&style=flat-square)](https://github.com/kuoluoss/zhenguojian/releases/latest)
[![Platform](https://img.shields.io/badge/platform-Android%208.0%2B%20arm64--v8a-3ddc84?style=flat-square)]()
[![License](https://img.shields.io/badge/license-GPL--3.0-blue?style=flat-square)](LICENSE)

---

## 现在是什么版本

| 版本 | 站源 | 当前版本 | 包名 | 下载 |
| --- | --- | --- | --- | --- |
| **真果鉴** | 全部 7 个站源（含蓝果） | `0.9.8+92` | `com.zhenguojian.app` | [zhenguojian-0.9.8+92-arm64-v8a.apk](https://github.com/kuoluoss/zhenguojian/releases/latest) |
| **蓝果鉴** | 仅蓝果 | `0.9.5+87` | `com.languojian.app` | [languojian-0.9.5+87-arm64-v8a.apk](https://github.com/kuoluoss/zhenguojian/releases/latest) |
| **红果鉴** | 仅红果 | `0.9.3+86` | `com.hongguojian.app` | [hongguojian-0.9.3+86-arm64-v8a.apk](https://github.com/kuoluoss/zhenguojian/releases/latest) |

> 三个版本包名各自独立，**可以同时安装**；版本号各自独立（记在 `versions.json`），更新时按安装包文件名里的版本号判断，互不影响。

## 这次更新（0.9.8）

- **修复红果播放偶尔失败**：接口限流时自动等待并重试，不再长时间报错
- **蓝果源封面恢复**：列表和发现页正常显示封面，旧缓存自动补齐
- **三版各自换了新图标**：真果鉴暖金、蓝果鉴澄蓝、红果鉴莓红

完整公告见 [v0.9.8 Release](https://github.com/kuoluoss/zhenguojian/releases/tag/v0.9.8)。

## 下载与安装

1. 打开 [Releases](https://github.com/kuoluoss/zhenguojian/releases/latest)，下载与你需要的版本对应的 APK：
   - `zhenguojian-<版本>-arm64-v8a.apk`（全部站源）
   - `languojian-<版本>-arm64-v8a.apk`（仅蓝果）
   - `hongguojian-<版本>-arm64-v8a.apk`（仅红果）
2. 在手机上安装（需允许「安装未知来源应用」）。
3. 打开即用；之后有新版本时，App 内会提示更新。

**要求**：Android 8.0 及以上、64 位（arm64-v8a）。若提示 `INSTALL_FAILED_NO_MATCHING_ABIS`，说明设备架构与安装包不匹配。

> ⚠️ **从旧版升级请注意签名变化**
>
> - **0.9.7 起改用正式发布证书签名**，旧版（≤0.9.0）不能覆盖安装：请先在旧版「设置与备份 → 导出备份」，卸载旧版，安装新版后再「恢复备份」。
> - 从 0.9.7 及之后版本升级到 0.9.8，可直接覆盖安装，数据保留。
> - 旧版（`com.duanju.duanju_app`，≤0.9.0）升级到独立包名的新版，同样需要先导出备份、装好后恢复。

## 功能

| 模块 | 能力 |
| --- | --- |
| 浏览 | 首页竖滑刷剧；发现页分类、榜单、排序与筛选（名称 / 季号 / 上线日期 / 热度 / 播放量、连载状态）；VIP 过滤（仅黄豆） |
| 搜索 | 黄剧在线搜索；其余站源在已加载内容内筛选 |
| 详情与选集 | 剧集资料、追剧、每 50 集一组翻页、输入集数跳转 |
| 播放 | 竖滑切集、双击暂停、长按 3 倍速、预加载下一集、清晰度 / 倍速 / 选集、全屏横屏手势 |
| 剧库更新 | 自动更新（可关闭）+ 手动一键更新；补集数与简介；超时自动分批续跑 |
| 下载与合并 | 批量下载、暂停 / 继续 / 重试、合并成分集视频、本地播放 |
| Emby 导出 | 生成 Emby 可识别的目录结构与海报 |
| 局域网 | 追剧同步、推送播放（把一台设备正在看的内容推到另一台） |
| 用户与权限 | 本机多用户、按用户开放站源与下载权限 |
| 外观 | 浅色 / 深色 / 跟随系统；三版独立图标 |

### 站源一览

| 站源 | 说明 |
| --- | --- |
| 红果 | 短剧 · 漫剧 · AI 剧；官方推荐流、搜索联想、榜单；片源为 CENC 加密 MP4，播放器内置密钥解密 |
| 黄豆 | 目录分页；支持 VIP 标记过滤 |
| 黄剧 | 目录 + 在线搜索 |
| 黄果剧场 | 原「黄果视频」；直连较慢，走代理更快 |
| 黄果 AI（黄果短剧） | 公开 JSON 接口；镜像域名轮换，内置自动发现，可用 24 小时缓存；需较稳定网络或代理 |
| 黄果旧版 | 直连正常；代理出口 IP 可能触发限流 |
| 蓝果 | 标准 HLS，无需签名；**国内需开 VPN / 代理**，开启后播放正常 |

- 在「站源管理」里勾选要用的站源；勾选多个时首页混合推荐。
- **真果鉴** = 全部 7 个站源；**蓝果鉴** = 仅蓝果；**红果鉴** = 仅红果。

## 手势速查

### 竖屏

| 操作 | 效果 |
| --- | --- |
| 上滑 / 下滑 | 下一集 / 上一集（首页为下一部 / 上一部剧） |
| 单击 | 显示 / 隐藏控件 |
| 双击 | 播放 / 暂停 |
| 长按 | 3 倍速，松开恢复 |
| 顶部约 60px 内滑动 | 交给系统（拉通知栏），不切集 |

### 全屏横屏

| 操作 | 效果 |
| --- | --- |
| 左右滑动 | 调整进度（拖动时显示目标时间，松手生效） |
| 左侧 1/3 上下滑 | 画面亮度 |
| 右侧 1/3 上下滑 | 音量 |
| 中间 1/3 上下滑 | 上一集 / 下一集 |
| 单击 / 双击 / 长按 | 与竖屏一致 |

亮度与音量都是应用内的，不改系统亮度、不抢系统音量。

## 常见问题

**Q：为什么有三个版本？该下哪个？**
A：三个版本共用一套代码，站源范围不同——真果鉴包含全部站源，蓝果鉴只看蓝果，红果鉴只看红果。看全部就下真果鉴，只要某个源就下对应的独立版；三者可以同时装。

**Q：怎么升级？数据会不会丢？**
A：App 内检测到新版本会提示，按提示下载安装即可。0.9.7 及之后的版本签名一致，直接覆盖安装，数据保留。只有从 ≤0.9.0 的旧签名版本升级，才需要「先导出备份 → 卸载旧版 → 装新版 → 恢复备份」。

**Q：红果/蓝果为什么有时打不开？**
A：蓝果在国内需要开 VPN / 代理；红果在接口限流时会自动等待重试，少数情况仍失败就稍后重试。黄果几个源属于网络可达性问题，换网络或开代理通常能恢复。

**Q：为什么只提供 64 位安装包？**
A：目标设备（手机与投影仪）都是 arm64；32 位构建脚本保留，但不再发版。

**Q：需要登录吗？支持电视/电脑吗？**
A：不需要登录，没有云端账号。Android TV 适配已暂停；Windows 版源码保留但当前不构建；iOS 未实施（工程保留）。

## 平台状态

| 平台 | 状态 |
| --- | --- |
| Android 手机（arm64-v8a） | **当前交付**，持续发版 |
| Android TV | 暂停（代码保留，不删除） |
| Windows x64 | 源码保留，暂停构建 |
| iOS | 未实施（工程与构建脚本保留） |

## 待办

- Android TV 重新适配（遥控焦点与电视布局）。
- Windows / iOS 平台恢复构建与验收。
- 黄果三源网络可达性优化（等实测后确定范围）。
- 黄豆默认源、黄剧连接偶发失败的跟进处理。

## 开发与构建

环境：Flutter `3.47.4`、Dart `3.12+`、Go `1.24.1+`、Python `3.10+`；Android 需 JDK 17、SDK 36、NDK `28.2.13676358`。

```sh
# 真果鉴（全部站源，含蓝果）
python3 scripts/build_android.py --abi arm64-v8a --edition all
# 蓝果鉴（仅蓝果）
python3 scripts/build_android.py --abi arm64-v8a --edition languo
# 红果鉴（仅红果）
python3 scripts/build_android.py --abi arm64-v8a --edition hongguo
```

- **必须在纯英文路径下构建**（中文路径会导致工具链失败）；构建时不要设 HTTP 代理。
- 产物在 `dist/android/`，`SHA256SUMS.txt` 为校验清单。
- **版本号独立**：记在 `versions.json`（按包名 slug 分别记 `version` 与 `build`），构建时由脚本传 `--build-name` / `--build-number` 并注入 `APP_VERSION`；谁改了谁递增自己的号。
- 产物名 `<slug>-<version>+<build>-<abi>.apk`，如 `zhenguojian-0.9.8+92-arm64-v8a.apk`；更新按文件名里的「主.次.修+构建号」判断，不依赖 Release tag；一轮更新只建一个 Release，放本轮实际要发的包即可。
- **图标**：三版各自独立，`android/app/src/main/res/mipmap-*/ic_launcher_{zhenguo,languo,hongguo}.png`，由 `build.gradle.kts` 按 `EDITION` 选择；替换图标只需更新这三组 PNG。
- **签名**：正式发布密钥不入库，仅保存在发布者本地；仓库只提交源码，不含构建产物、签名文件与任何密钥。

源码结构：

| 目录 | 内容 |
| --- | --- |
| `lib/` | 页面、播放器、本地用户、FFI、下载与媒体处理 |
| `native/core/`、`native/bridge/` | Go 站源核心、缓存、下载与 C ABI |
| `android/`、`windows/`、`ios/` | 平台工程与必要资源 |
| `scripts/` | 构建、打包、同步与校验脚本 |
| `test/`、`integration_test/` | 自动化与设备回归 |

播放器使用 [media_kit](https://github.com/media-kit/media-kit) / libmpv，合并与导出使用 [FFmpegKit min-gpl](https://github.com/sk3llo/ffmpeg_kit_flutter)（含 FFmpeg、x264 / x265 等 GPL 组件，适用上游许可证）。

## 版本历史（摘要）

| 版本 | 日期 | 主要变化 |
| --- | --- | --- |
| 0.9.8 | 2026-12-26 | 红果限流修复；蓝果封面修复；三版独立新图标（真果鉴 0.9.8+92 / 蓝果鉴 0.9.5+87 / 红果鉴 0.9.3+86） |
| 0.9.7 | 2026-12-25 | 三版各自独立版本号与按版本号更新；恢复红果鉴；正式发布签名 |
| 0.9.6 | 2026-12-24 | 恢复红果站源（CENC 流解密播放）；站源 6→7 |
| 0.9.5 | 2026-12-24 | 黄果 AI 自动发现加固 |
| 0.9.0 | 2026-11-18 | 独立包名可共存；修复应用内更新选错安装包 |
| 0.8.0 | 2026-11-17 | 多版本打包；蓝果源；最近观看按源区分 |
| 0.7.x | 2026-10 | 播放手势、全屏、预加载、亮度音量、多源兜底等系列改进 |

更早版本与每个版本的完整说明见 [Releases](https://github.com/kuoluoss/zhenguojian/releases)。

## 致谢与声明

- 原始项目：[Topkill/guoapp3](https://github.com/Topkill/guoapp3)（原作者），本改版：[kuoluoss/zhenguojian](https://github.com/kuoluoss/zhenguojian)
- 本应用不提供、不存储、不分发任何视频内容；所有内容来自各站源公开接口，版权归原站点与版权方所有。
- 仅供个人学习与技术研究使用，请勿用于商业用途。

### 开源协议（GPL-3.0）

- 本项目采用 **GNU General Public License v3.0**（简称 **GPL-3.0**），协议全文见仓库根目录 [LICENSE](LICENSE)。
- **你可以**：自由使用、修改、再分发本项目（包括自己编译成 APK 给别人），也可以收费。
- **你必须**：在把修改后的版本分发给别人时，**一并提供完整源代码**，并同样以 GPL-3.0 授权；**不能闭源**，也不能把本项目代码合进闭源软件。
- **不需要**：你自己本地使用、自己改着玩，不对外分发，则不受上述开源义务约束。
- 本项目所用第三方组件（Flutter、media_kit、ffmpeg 等）仍遵循各自的原始协议。

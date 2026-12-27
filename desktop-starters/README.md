# TGW Desktop · v0.5 发行候选版

桌面程序启动随包的本机网关并打开 TGW 看板。安装包用户无需另开终端、启动服务器或在浏览器找地址。Electron 自带 Chromium，Tauri 使用系统 WebView。两者运行同一份 React 看板和 Go 服务，保留浏览器与命令行入口。选其中一种使用，切换时先退出另一种。

## Windows 单文件便携版

在仓库根目录执行 `npm --prefix desktop-starters run electron:portable`，会构建并更新根目录的 `TGW Desktop.exe`。首次构建前先按下文安装依赖。只需复制这一个 EXE，双击即可启动，不用安装 Node、Go 或 Electron。

根目录的程序正在运行时，最后一步复制会失败。这时分两步执行：先 `npm --prefix desktop-starters run prepare:desktop`，再在 `desktop-starters` 目录运行 `npx electron-builder --config electron-builder.json --win portable --publish never`，产物留在 `desktop-starters/dist/electron/`。

启动器把运行库、网关和工作台侧车临时解压到系统临时目录，正常退出后自动清理。请预留解压空间。用户配置和任务仍保存在下方的工作区，不随 EXE 移动。仓库忽略根目录的便携程序及 NSIS 临时目录，解包版目录中的同名 EXE 仍需其配套资源。

## 日常操作

- 再次启动同一应用会恢复并聚焦原窗口。下次打开时恢复窗口大小、位置和最大化状态。
- 按 **Ctrl+K** 或 macOS 的 **⌘K**，输入页面名或路径，如“任务”或 `projects`。用方向键选择，回车打开，Esc 收起。左侧按钮可后退、前进和刷新。
- 顶栏“复制 API 地址”复制当前实例的 OpenAI 兼容基址，默认 `http://127.0.0.1:8787/v1`。配置 Anthropic 客户端时使用不带 `/v1` 的服务地址。复制内容不含 Key。
- 关闭窗口时选“最小化”可让网关和任务继续运行。选“退出网关”会停止本次启动的服务，正在运行的任务在下次启动时按调度器的恢复规则处理。点“取消”留在当前窗口。

## 数据和端口

首次启动会创建独立工作区。桌面版和普通服务默认都用 8787，请先停掉原服务再启动桌面版。原有上游、Key、项目和任务不会自动导入桌面工作区。两种桌面入口共用以下目录中的 `.tgw`、`.tmp` 和工作区引导文件。原生窗口偏好由桌面壳分别保管。

| 系统 | 默认工作区 |
| --- | --- |
| Windows | `%AppData%\TGW Desktop` |
| macOS | `~/Library/Application Support/TGW Desktop` |
| Linux | `$XDG_CONFIG_HOME/TGW Desktop`，未设置时用 `~/.config/TGW Desktop` |

桌面网关只监听 `127.0.0.1`。本机能够访问该地址的程序仍可能访问看板。不要将端口暴露到外网。首次配置可参考[项目说明](../README.md#配置第一个模型)，客户端地址以桌面顶栏为准。

端口已被占用时，桌面应用会报错并退出。先确认已有的桌面窗口是否正在运行，也可退出应用后给新进程设置 `TGW_DESKTOP_PORT`（1–65535）。要另建工作区，可设置 `TGW_DESKTOP_HOME` 为可写的绝对路径。常规服务的 `TGW_LISTEN`、`TGW_DATA_DIR` 对桌面入口无效。不要让多个实例共用正在写入的数据目录。

## 从源码运行

在仓库根目录操作。Windows x64 的 Electron 构建需要先用 Python 3.12 运行 `.\scripts\workbench-build.ps1`，默认从 `dist/workbench/` 取组件。自定义产物目录时设置 `TGW_WORKBENCH_DIST` 指向该工作台目录。准备 Go 1.26.11+、Node.js 22.12+ 与 npm，在目标系统上使用架构一致的 x64 或 arm64 工具链。第一次需要联网下载依赖和运行时，打开已经打好的应用无需在线下载看板。系统代理、模型调用和实际任务的联网要求沿用 TGW。

```sh
npm --prefix desktop-starters ci
npm --prefix desktop-starters run electron
```

Tauri 还需 Rust、Cargo 及[官方平台依赖](https://v2.tauri.app/start/prerequisites/)。Windows 需 WebView2 和对应的本机编译工具，macOS 需 Xcode 命令行工具，Linux 需 WebKitGTK 4.1 等开发包和桌面会话。安装上面的 npm 依赖后可直接运行另一入口。

```sh
npm --prefix desktop-starters run tauri
```

两个命令都会先构建看板，生成图标并把网关编到 `desktop-starters/runtime/`，保留仓库根目录原有的网关程序。v0.5 起旧受管 Rust 引擎已退役删除，准备步骤不再复制它；OpenWorker 任务工作台侧车由 `scripts/workbench-build.ps1` 产出并按工作台打包流程随包。Tauri 使用 `externalBin`，按 Rust 目标三元组准备 `tgw-desktop-gateway`。桌面壳只通过管道判断网关就绪和关停，网页不需要 Node 或 Tauri 命令权限。

## 本机打包与检查

| 目的 | 仓库根目录命令 |
| --- | --- |
| Electron 解包目录 | `npm --prefix desktop-starters run electron:package -- --dir` |
| Electron 安装包 | `npm --prefix desktop-starters run electron:package` |
| Tauri 本机调试程序 | `npm --prefix desktop-starters run tauri:package -- --debug --no-bundle --ci` |
| Tauri 安装包 | `npm --prefix desktop-starters run tauri:package` |
| Electron 地址与来源检查 | `npm --prefix desktop-starters test` |
| 准备两套入口的测试文件 | `npm --prefix desktop-starters run prepare:desktop -- --tauri` |
| Tauri 地址与来源检查 | `cargo test --locked --manifest-path desktop-starters/src-tauri/Cargo.toml` |
| Electron 真实窗口测试 | `npm --prefix desktop-starters run smoke` |

Electron 产物在 `desktop-starters/dist/electron/`，Windows、macOS、Linux 分别配置了 NSIS、DMG、AppImage。解包版本应保留整个目录。Tauri 默认在 `desktop-starters/src-tauri/target/release/bundle/` 生成目标系统的安装包。只测 Electron 时，准备命令可省去 `-- --tauri`。真实窗口测试使用临时数据和空闲端口，需要图形桌面，设置 `TGW_SMOKE_APP` 为已打包 Electron 程序的绝对路径可检查解包版。

不能联网下载 Electron 运行时时，给 electron-builder 加 `--config.electronDist=<已解压的 Electron 目录>`，版本须与 `package.json` 的 electron 一致；本机不签名时加 `--config.win.signExecutable=false`。

Windows x64 Electron 包在 `resources/gateway/workbench/` 随附工作台，在 `resources/licenses/workbench/` 随附许可。Tauri、macOS 和 Linux 暂不随包提供该侧车。旧任务与旧项目不迁移。请先备份工作区，详见[升级说明](../README.md#工作台与升级)。

### 工作台闭环验证

设置 `TGW_BIN` 指向 `resources/gateway/tgw.exe`、`TGW_SMOKE_APP` 指向解包目录的 `TGW Desktop.exe`。先运行 `npm --prefix desktop-starters run smoke`，再运行 `node desktop-starters/tests/workbench.mjs --desktop`。测试使用空数据目录、临时端口与回环假上游。系统浏览器可改用 `--browser`，设置 `TGW_E2E_CHANNEL=msedge` 或 `chrome`。

候选包未签名。正式分发前需在目标平台核验运行库、安装与卸载、签名及离线运行。详见[工作台验证指引](../specs/008-openworker-workbench/quickstart.md)。

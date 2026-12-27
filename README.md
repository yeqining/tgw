<p align="center">
  <img src="assets/logo/tgw-readme.png" width="192" alt="TGW 项目标志">
</p>

<h1 align="center">TGW · Token &amp; Task Gateway</h1>

TGW 在本机运行，把多家大模型 API 接到一个地址，提供统一的模型名、调用计量和可选的任务工作台。v0.5 的任务由随包 OpenWorker 侧车保存和调度。你可以只用网关，也可以在同一个看板里管理任务、查看调用记录和验收交付。

[快速开始](#快速开始) · [接入客户端](#接入客户端) · [提交任务](#提交任务) · [使用指南](docs/usage.md) · [开发与验证](docs/development.md) · [Apache-2.0](LICENSE)

| 你想做什么 | TGW 如何处理 |
| --- | --- |
| 切换服务商，保留客户端配置 | 把多个上游放进一个 Token 组，对外使用统一模型名。上游不可用时，网关按规则切换到组内其他成员。 |
| 控制调用频率 | 给上游或对外 Key 设置窗口阈值，例如每 5 小时最多 300 次。阈值按请求次数计算，不能限制实际账单。 |
| 让长任务在额度恢复后继续 | 调度器按优先级排队。识别到额度不足时释放执行位，到重试时间再续接原会话。 |
| 验收一批有依赖的任务 | 从项目规范拆分任务，选择自动检查、人工确认或两者结合。前置任务全部验收通过后，后续任务才可执行。 |

## 快速开始

Windows x64 发行候选版可直接运行便携程序，或完整解压独立 ZIP 后运行 `tgw.exe`。请保留同级的 `workbench/` 和 `licenses/`。首次使用或从旧版升级前，请先阅读[工作台与升级](#工作台与升级)。

从源码构建网关需准备 Git、Go 1.26.11 或更高版本，以及带 npm 的 Node.js（推荐 22.13+ 的 22.x 或 24.x）。按系统选择 [Windows](#windows) 或 [macOS](#macos) 的命令。已有源码时，在仓库根目录跳过前两行。

### Windows

在 PowerShell 中运行构建脚本。首次构建会自动安装看板依赖。

```powershell
git clone https://github.com/yeqining/tgw.git
cd tgw
.\scripts\build.ps1
.\tgw.exe
```

### macOS

在「终端」中依次构建看板和网关。Apple Silicon 和 Intel Mac 使用相同的命令，Go 默认按本机架构编译。

```sh
git clone https://github.com/yeqining/tgw.git
cd tgw
npm --prefix web ci
npm --prefix web run build
go build -ldflags '-s -w' -o ./tgw ./cmd/tgw
./tgw
```

看板已嵌入可执行文件，下次在仓库根目录运行 `./tgw` 即可。若只想启动服务，使用 `./tgw --no-browser`。

### 使用桌面窗口（v0.5）

Windows、macOS 和 Linux 可选 [TGW Desktop](desktop-starters/README.md)。应用会启动本机网关，支持窗口恢复、快速跳转、复制 API 地址和最小化继续运行。桌面版使用独立工作区，默认端口也是 8787。切换前请先停止原服务，或用 `TGW_DESKTOP_PORT` 为桌面版另选端口。首次使用需在桌面工作区配置上游和项目。Windows x64 的 Electron 便携版随附工作台。本地候选包未签名，验收进度见[验证记录](specs/008-openworker-workbench/checklists/requirements.md)。

### 打开看板

启动后保持终端打开。若浏览器没有自动打开，请访问[本机看板](http://127.0.0.1:8787)。在运行服务的终端按 `Ctrl+C` 可停止 TGW。

> [!WARNING]
> **看板没有登录保护。** 请保留默认的本机监听地址。能打开看板的人可以创建对外 Key、使用上游额度。
> 自动重试和切换上游可能产生额外费用，也可能将请求发送给不同服务商。请在服务商侧设置预算，并确认数据可以发往组内各上游。

### 配置第一个模型

1. 打开 **上游 → 新增上游**，填写服务商的 API 根地址、协议、Key 和模型。例如 `https://api.openai.com/v1`，无需附加 `/chat/completions`。
2. 打开 **Token组**，创建一个组并加入上游模型。给组取一个对外模型名，例如 `my-model`。
3. 为外部客户端[创建对外 Key](#接入客户端)，或在[任务工作台](#提交任务)选择该组并启用工作台专属 Key。

## 接入客户端

在 **对外 Key** 页面创建 Key，立即保存只显示一次的完整值。点击 **接入方式** 查看配置示例。客户端使用 TGW 签发的 Key 和上一步设置的模型名，服务商的 Key 留在网关中。

| 客户端 | 填写的基础地址 | TGW 接收的请求 |
| --- | --- | --- |
| Claude Code | `http://127.0.0.1:8787` | `POST /v1/messages` |
| OpenAI Chat 兼容客户端 | `http://127.0.0.1:8787/v1` | `POST /v1/chat/completions` |
| Codex | `http://127.0.0.1:8787/v1` | `POST /v1/responses` |

发送一次请求，打开 **调用日志** 查看所选上游、协议转换情况和调用结果。上游支持 Chat Completions 和 Messages，Responses 请求都会经过转换，部分参数可能丢失。详见[客户端配置示例](docs/usage.md#接入-agent)和[已知限制](docs/usage.md#已知限制)。

## 为长对话选择调度策略

在 **Token组 → 编辑 → 调度策略** 中选择。升级后的已有组保留「上游粘滞（旧版）」，同一上游的多个模型仍可能轮换。新建组默认使用「会话优先」。

| 策略 | 选路方式 |
| --- | --- |
| 会话优先 | 新会话按权重选择上游和模型，成功后绑定。成员不可用时切换并在成功后改绑，原成员恢复时不主动回切。 |
| 缓存优先 | 先复用会话。新会话优先选择近期有相同长前缀的成员，其次考虑使用同一个 Key 的同项目任务，最后按权重分配。 |
| 加权随机 | 每次请求独立选择，适合相互无关的短请求。 |
| 主备模式 | 优先选择权重最高的可用成员，同权按上游编号和模型名排序。主成员恢复正常后会回切。 |

所有策略都保留同协议优先、健康检查、限流退避和阈值限制。自定义客户端可在同一对话的每次请求中发送相同的 `X-TGW-Session-ID`，不同对话使用不同值。会话绑定空闲 60 分钟过期，公共前缀和项目偏好保留 5 分钟。网关重启后这些内存记录会清空。前缀按 16、64、256 和 512 KiB 分层比较，不保存提示词正文。

在 **总览 → 缓存分析** 按时间和 Token 组比较上游模型。先看读取统计覆盖率，再看缓存 Token 命中率。缓存未命中量只统计上报了读取量的请求，用这些请求的总输入减去缓存读取量。写入量单独统计，显示「未上报」时仍可能命中缓存。会话粘滞率反映是否复用了原成员。点开 **调用日志** 的一条记录，可查看会话来源、脱敏摘要、选路和切换原因，以及每次尝试的缓存读取、未命中和写入量。

看板用 K 表示千、M 表示百万。例如 2,500,000 个 Token 显示为 2.50M。把鼠标停在缩写上，或用 Tab 键聚焦，即可查看完整数值。

## 提交任务

1. 打开看板的 **任务工作台**，选择可用的 Token 组，阅读费用和授权说明后确认启用。空工作区需要先配置上游与 Token 组。
2. 在工作台对话、查看待办或安排计划。调用模型会消耗所选组的额度。只授权可信项目和检查预设，检查在副本中执行，仍具有当前用户的系统权限。
3. 从任务详情查看执行轮次、预算与验收记录。退回时填写原因，再提交返工。仅重检不重新调用模型。前置任务验收通过后，依赖它的任务才能开始。

在 Windows 独立目录中也可使用命令行。将示例地址换成运行中看板的地址，将任务号换成提交返回的 `ow-` 编号。

```powershell
.\tgw.exe task submit "列出本轮交付前需要确认的问题" --no-spec --request-id review-001 --url http://127.0.0.1:8787
.\tgw.exe task list --all --url http://127.0.0.1:8787
.\tgw.exe task show ow-示例编号 --url http://127.0.0.1:8787
```

重发同一请求可沿用原请求号。需要人工处理时，打开命令行给出的工作台链接。退出桌面应用会停止本机服务，后台运行可选择最小化。

## 工作台与升级

- 先退出旧服务，保留旧程序，备份整个工作区及配套加密材料。在工作区副本上试用新版，避免新旧进程同时打开同一数据库。
- 沿用同一工作区可保留网关设置和调用历史。桌面版默认使用独立目录。旧任务、计划、待办和项目不会自动进入新版工作台，旧数字任务号不能操作新任务。需要回退时使用旧程序和升级前的备份。
- 工作台未启用或组件损坏时，网关仍可使用。请完整解压匹配版本，确认 `workbench/manifest.json` 和 `openworker-server.exe` 位于工作台目录，再重试启用。停用后重新启用可查看原 v0.5 任务。
- 在源码目录仅执行 `scripts/build.ps1` 可单独构建网关。Windows x64 完整版还需要 Python 3.12 和工作台构建依赖，首次构建会下载依赖。在仓库根目录按下面顺序运行，确保 Go 编译时能嵌入工作台界面。

```powershell
.\scripts\workbench-build.ps1
.\scripts\build.ps1 -Output dist\tgw.exe
.\scripts\package.ps1
```

## 常用文档

| 场景 | 入口 |
| --- | --- |
| 配置网关 | [启动选项与监听地址](docs/usage.md#启动选项) · [网关 API](specs/001-token-gateway/contracts/gateway-api.md) · [Responses API](specs/002-task-scheduler/contracts/gateway-responses.md) |
| 管理任务 | [工作台与升级](#工作台与升级) · [接口与命令行](specs/008-openworker-workbench/contracts/workbench-api.md) · [验收记录](specs/008-openworker-workbench/checklists/requirements.md) |
| 管理项目 | [数据目录、升级与备份](docs/usage.md#项目工作区与系统配置) · [Spec Kit 与草稿队列](docs/usage.md#项目规范与草稿队列) · [项目记忆与知识库](docs/usage.md#项目记忆与知识库) |
| 参与开发 | [开发环境](docs/development.md#开发环境) · [测试与演练](docs/development.md#验证) · [设计与接口文档](docs/development.md#文档入口) · [协作约定](AGENTS.md) |

## 许可证与责任限制

Copyright 2026 yeqining

TGW 采用 [Apache License 2.0](LICENSE)，允许在遵守许可条款的前提下商用、修改和再分发。第三方组件及资料按各自的许可条款使用，详见[第三方组件与版权声明](THIRD_PARTY_NOTICES.md)。

再分发时，请将 `LICENSE`、`THIRD_PARTY_NOTICES.md` 和完整的 [licenses/](licenses/) 目录与 `tgw.exe` 一起分发。随附工作台时还需包含[上游 MIT 声明和依赖许可](third_party/openworker/app/licenses/README.md)。

> **软件按现状提供，不提供担保。除适用法律要求或另有书面约定外，作者及其他贡献者不对使用或无法使用本软件造成的直接、间接或其他损失承担赔偿责任。**
>
> 再分发者如自行提供担保或承担额外责任，只能代表自己，并须就由此引起的责任或索赔为各贡献者提供抗辩、赔偿并使其免受损害。

以上为中文摘要，完整条款见 [LICENSE 第 7 至 9 条](LICENSE#L143-L175)。

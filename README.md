<p align="center">
  <img src="assets/logo/tgw-readme.png" width="192" alt="TGW 项目标志">
</p>

<h1 align="center">TGW · Token &amp; Task Gateway</h1>

TGW 在本机运行，把多家大模型 API 接到一个地址，也能调度 Claude Code、Codex 与随包受管引擎 OpenWorker 在本地项目中执行任务。你可以只用网关，也可以在同一个看板里管理任务、查看调用记录和验收交付。

[快速开始](#快速开始) · [接入客户端](#接入客户端) · [提交任务](#提交任务) · [使用指南](docs/usage.md) · [开发与验证](docs/development.md) · [Apache-2.0](LICENSE)

| 你想做什么 | TGW 如何处理 |
| --- | --- |
| 切换服务商，保留客户端配置 | 把多个上游放进一个 Token 组，对外使用统一模型名。上游不可用时，网关按规则切换到组内其他成员。 |
| 控制调用频率 | 给上游或对外 Key 设置窗口阈值，例如每 5 小时最多 300 次。阈值按请求次数计算，不能限制实际账单。 |
| 让长任务在额度恢复后继续 | 调度器按优先级排队。识别到额度不足时释放执行位，到重试时间再续接原会话。 |
| 验收一批有依赖的任务 | 从项目规范拆分任务，选择自动检查、人工确认或两者结合。前置任务全部验收通过后，后续任务才可执行。 |

## 快速开始

准备好 Git、Go 1.26.11 或更高版本，以及带 npm 的 Node.js（推荐 22.13+ 的 22.x 或 24.x）。按系统选择 [Windows](#windows) 或 [macOS](#macos) 的命令。已有源码时，在仓库根目录跳过前两行。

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

### 使用桌面窗口（v0.4 开发版）

Windows、macOS 和 Linux 可选 [TGW Desktop](desktop-starters/README.md)。应用会启动本机网关，支持窗口恢复、快速跳转、复制 API 地址和最小化继续运行。桌面版使用独立工作区，默认端口也是 8787。切换前请先停止原服务，或用 `TGW_DESKTOP_PORT` 为桌面版另选端口。首次使用需在桌面工作区配置上游和项目。Windows 单文件便携版另随包 OpenWorker 引擎，可以在桌面版里启用受管任务；它未签名，不代替发行包验收。

### 打开看板

启动后保持终端打开。若浏览器没有自动打开，请访问[本机看板](http://127.0.0.1:8787)。在运行服务的终端按 `Ctrl+C` 可停止 TGW。

> [!WARNING]
> **看板没有登录保护。** 请保留默认的本机监听地址。能打开看板的人可以创建对外 Key、使用上游额度。
> 自动重试和切换上游可能产生额外费用，也可能将请求发送给不同服务商。请在服务商侧设置预算，并确认数据可以发往组内各上游。

### 配置第一个模型

1. 打开 **上游 → 新增上游**，填写服务商的 API 根地址、协议、Key 和模型。例如 `https://api.openai.com/v1`，无需附加 `/chat/completions`。
2. 打开 **Token组**，创建一个组并加入上游模型。给组取一个对外模型名，例如 `my-model`。
3. 选择下一步。已有客户端可[创建对外 Key](#接入客户端)。要让 TGW 启动本机 agent，可直接[提交任务](#提交任务)，TGW 会为启用的 agent 创建专属 Key。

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

> [!CAUTION]
> **无人值守的 agent 会跳过权限确认，可以执行命令、修改或删除文件。** 请只在可信、可回退的项目中启用，先备份重要数据，并在隔离环境中以最小权限运行。

1. **启用 agent**。安装 Claude Code 或 Codex 后，在看板打开 **agent → 扫描本机**，选择可执行文件，配置 Token 组并启用。
2. **准备规范**。在目标项目中准备 `specs/<编号-名称>/spec.md`，或在 **提交任务 → 辅助编写 SPEC** 中生成、审阅并保存。生成和修订会把输入内容发往所选上游，并消耗额度。
3. **提交并验收**。可直接在看板提交，也可在 TGW 根目录另开 PowerShell，按下面的示例提交。请将项目目录和规范路径换成你的实际路径。

```powershell
.\tgw.exe task submit "按规范实现 CSV 导出" `
  --cwd "D:\code\demo" `
  --spec "D:\code\demo\specs\001-export\spec.md" `
  --acceptance manual --criteria "导出的 CSV 包含表头，中文内容可正常读取" `
  --follow
```

`--follow` 跟踪到执行结束。上例选择了人工验收，还需在 **总览 → 任务待办** 核对文件并确认通过或退回。按 `Ctrl+C` 仅停止跟踪，任务会继续运行。

## 受管引擎 OpenWorker 与发行包（v0.4）

完整 v0.4 发行包在 `tgw.exe` 同目录附带受管宿主 `tgw-openworker.exe`、runner `openworker-harness.exe` 与发行清单 `openworker-manifest.json`，并随附 `LICENSE`、`THIRD_PARTY_NOTICES.md`、`licenses/`、`软件物料清单.md` 与 `使用说明.md`。

- **启用与费用**：看板「agent」页扫描/登记 `openworker` 并确认风险后启用；引擎的每次推理经本机 TGW 回环网关记账并扣执行预算，工具结果、附件文本与知识库命中会经 TGW 发往推理上游；开启知识库时查询词/候选片段可能发往已配置的嵌入或重排服务（未配置嵌入时只走本地关键词）。停用后不再启动新受管进程，旧任务不改派。
- **资料范围**：只有项目普通任务与草稿能选择本项目未分配的文本附件（≤4 MiB UTF-8）和本项目/全局知识库；上传与授权分开，预览确认后冻结，可收紧授权（无法撤回已外发内容）；缓存清理跳过被使用的受保护附件；旧 agent 附件行为不变。
- **发行物检查与回退**：运行 `tgw.exe --version`（0.4.0）、`tgw-openworker.exe --version` 与 `--self-test`，并核对 `openworker-manifest.json` 中两个引擎文件的 SHA-256 与包外 `.zip.sha256`。升级前停止并备份 `.tgw/`（含 `master.key`）与 `.tmp/`；迁移只向前，回退时在空目录恢复旧程序与升级前备份，勿让旧程序直接打开新库。详见[使用指南的受管引擎一节](docs/usage.md#受管引擎-openworker-v04)与[包内使用说明模板](docs/release-usage.md)。
- **当前验证范围**：完整包已在 Windows amd64 本机用回环假上游、真实受管宿主与浏览器核对；真实付费上游与全新干净机器安装尚未验证。

## 常用文档

| 场景 | 入口 |
| --- | --- |
| 配置网关 | [启动选项与监听地址](docs/usage.md#启动选项) · [网关 API](specs/001-token-gateway/contracts/gateway-api.md) · [Responses API](specs/002-task-scheduler/contracts/gateway-responses.md) |
| 管理任务 | [命令行参数](specs/002-task-scheduler/contracts/cli.md) · [让路与重试](docs/usage.md#让路与重试的规则) · [验收与返工](docs/usage.md#如何验收交付) |
| 管理项目 | [数据目录、升级与备份](docs/usage.md#项目工作区与系统配置) · [Spec Kit 与草稿队列](docs/usage.md#项目规范与草稿队列) · [项目记忆与知识库](docs/usage.md#项目记忆与知识库) |
| 参与开发 | [开发环境](docs/development.md#开发环境) · [测试与演练](docs/development.md#验证) · [设计与接口文档](docs/development.md#文档入口) · [协作约定](AGENTS.md) |

## 许可证与责任限制

Copyright 2026 yeqining

TGW 采用 [Apache License 2.0](LICENSE)，允许在遵守许可条款的前提下商用、修改和再分发。第三方组件及资料按各自的许可条款使用，详见[第三方组件与版权声明](THIRD_PARTY_NOTICES.md)。

构建脚本只生成可执行文件。打包发布时，请将 `LICENSE`、`THIRD_PARTY_NOTICES.md` 和完整的 [licenses/](licenses/) 目录与 `tgw.exe` 一起分发。

> **软件按现状提供，不提供担保。除适用法律要求或另有书面约定外，作者及其他贡献者不对使用或无法使用本软件造成的直接、间接或其他损失承担赔偿责任。**
>
> 再分发者如自行提供担保或承担额外责任，只能代表自己，并须就由此引起的责任或索赔为各贡献者提供抗辩、赔偿并使其免受损害。

以上为中文摘要，完整条款见 [LICENSE 第 7 至 9 条](LICENSE#L143-L175)。

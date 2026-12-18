# Token 网关 TGW

本机运行、带看板的大模型 Token 网关。把多家厂商的 token API（含订阅制 Token / Coding Plan 的 Key）登记为上游，
打包成 token group 对外提供一个 Key 和一个模型名；上游不可用时自动下架并切换、调用方无感知，恢复后自动上架；
支持挂在上游和对外 Key 上的窗口阈值；全部配置与调用情况都在本机浏览器的看板里查看和操作。

## 当前阶段

规格、技术计划与任务清单已完成，程序已实现：单元测试、进程内集成测试、看板的组件测试与冒烟测试、端到端的故障演练都已通过。
验收用的测量结果记在 [spec.md](specs/001-token-gateway/spec.md) 的 Success Criteria 下方（「实测记录」），完整输出在
[`research/drill-2026-12-05.txt`](specs/001-token-gateway/research/drill-2026-12-05.txt)。

还有两项需要真实环境的人工验证没有做：用真实的 Claude Code 走一遍 quickstart 的 S9（任务 T052），
以及在 WSL 或容器里的 agent 能否访问网关（任务 T079）。实现所用的机器上没有这两种环境。

| 已确认事项 | 说明 |
| --- | --- |
| 产品形态 | 本机运行，通过 localhost 在浏览器中打开看板查看和操作；所有功能在看板可见 |
| 代理对象 | 大模型推理 API；上游是各厂商的 API Key，含订阅制 Token / Coding Plan |
| 核心能力 | token group、健康判定与自动上下架、无感切换、窗口阈值 |
| 阈值 | 同时作用于上游与对外 Key；每条阈值可选窗口语义（首次调用起算 / 滑动 / 日历对齐） |
| 协议 | 入站与上游都是 OpenAI Chat Completions 和 Anthropic Messages；两种协议可以互相转换；Codex 首版无法直接接入 |
| 后端 | Go 1.26.10 或更高；SQLite 单文件存储 |
| 看板 | React + TypeScript + Vite，静态文件嵌入可执行文件 |
| 协议转换 | 复用 CLIProxyAPI 的公开入口 `sdk/translator`（MIT，钉死 v8.1.15） |
| 访问范围 | 默认只监听本机回环地址；可在设置页或用环境变量改为 WSL 或容器可达的地址 |

## 构建与运行

需要 Go 1.26.10 或更高、Node.js 20 或更高。

```powershell
# 完整构建：先构建看板的静态文件，再编译出单个可执行文件 tgw.exe
.\scripts\build.ps1

# 运行。数据写到指定的数据目录（默认是 .\data）
.\tgw.exe --data-dir .\data
```

启动后终端会打印看板地址，默认 `http://127.0.0.1:8787`。首次打开是引导页，照着做四步就能用：

1. **上游**：登记厂商的接口地址、Key、协议与它能提供的模型。
2. **模型**（token group）：把属性相近的上游放进一组，调用方只用一个模型名。
3. **对外 Key**：网关签发给 agent 的凭据。完整明文只在创建时显示一次，页面同时给出接入示例。
4. **阈值**（可选）：例如「每 5 小时最多 300 次」，可以挂在上游上，也可以挂在对外的 Key 上。

上游的**接口地址**填厂商的 API 根地址，TGW 在后面接上协议端点：以版本号结尾的地址照原样填
（例如 `https://open.bigmodel.cn/api/paas/v4`、`https://api.openai.com/v1`），不带版本号的会自动补上 `/v1`
（例如 `https://api.anthropic.com`）。

**监听地址**：默认只监听 `127.0.0.1:8787`，可以在设置页修改，重启后生效。也可以在启动时用环境变量
`TGW_LISTEN` 指定（例如 `127.0.0.1:9000` 或 `0.0.0.0:9000`），它优先于设置页里的地址，适合固定端口部署、
同时运行多个实例，或者给测试工具用；设置页会说明情况。

**开发时**不用每次构建：运行 `.\scripts\dev.ps1`，或者一个终端 `go run ./cmd/tgw`、另一个终端 `npm --prefix web run dev`，
Vite 会把 `/api` 与 `/v1` 代理到网关，改了看板代码浏览器自动刷新。

### 本机现状（2026-12-05）

这台机器上有几处与默认安装不同，换机器时可以忽略：

- Go 1.26.11 是便携包，装在 `D:\tools\go`，不在 PATH 上。每个 shell 先加载环境：Git Bash 里 `source scripts/go-env.sh`，
  PowerShell 里 `. .\scripts\go-env.ps1`。它把 GOPATH 与两个缓存放到了 D 盘，并使用国内代理 `goproxy.cn`。
- `scripts/build.ps1` 与 `scripts/check.ps1` 自己会加载这个环境；运行 PowerShell 脚本用
  `powershell -NoProfile -File scripts\<名字>.ps1`。
- Playwright 自带的浏览器没有下载。看板的冒烟测试用本机已安装的 Chrome：`web` 下
  `$env:TGW_E2E_CHANNEL = 'chrome'; npm run test:e2e`。要改用自带浏览器，先 `npx playwright install chromium`。
- 机器上没有 WSL，也没有容器运行时。

## 接入 agent

在「对外 Key」页点「接入方式」，页面上有现成的配置，把 Key 换成自己的即可。

Claude Code（Anthropic Messages 协议）：

```sh
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787
export ANTHROPIC_AUTH_TOKEN=<对外 Key>
export ANTHROPIC_MODEL=<模型名>
```

OpenAI 兼容的客户端（Cline、OpenCode、aider 等）：接口地址填 `http://127.0.0.1:8787/v1`，API Key 填对外 Key，模型名填看板上的模型名。

### 让 WSL 或容器里的 agent 访问

回环地址只有本机能访问。WSL 或容器里的 agent 要经过宿主机的地址访问网关，需要三步：

1. 在设置页把监听地址改成 `0.0.0.0`（或用 `TGW_LISTEN=0.0.0.0:8787` 启动），重启 TGW。页面会提示风险。
2. agent 里的接口地址填宿主机的地址（WSL 或容器里通常是宿主机在虚拟网卡上的 IP），不能填 `0.0.0.0`。
3. 在系统防火墙里只放行需要的来源。监听在 `0.0.0.0` 时，能访问到这台机器的设备都能打开看板，
   而打开看板就等于拿到了所有上游的额度。

这一点只在实现所用的机器上验证了一半：监听在 `127.0.0.1` 时经由本机的其他地址（如 `192.168.x.x`）连接被拒绝，
改成 `0.0.0.0` 后可以访问（端到端演练里的 `TestListenAddressScope`）。真实的 WSL 与容器环境没有测过，
把结果补到任务 T079 即可。改回 `127.0.0.1` 并重启后，其他地址就又连不上了。

## 验证

| 命令 | 做什么 | 耗时 |
| --- | --- | --- |
| `.\scripts\check.ps1` | 格式、vet、Go 的单元与集成测试、看板的 lint 与组件测试 | 约 4 分钟 |
| `.\scripts\check.ps1 -WithDrill` | 再加上端到端的故障演练：构建并启动真实的 TGW 进程，断言规格里的成功标准 | 再约 4 分钟 |
| `web` 下 `npm run test:e2e` | 真实浏览器里的冒烟测试：从零配置、实时刷新、跨站写请求被拒绝 | 约 20 秒，先运行 `scripts/build.ps1` |

场景、步骤与预期结果见 [quickstart.md](specs/001-token-gateway/quickstart.md)。给代理看的工作说明（先读什么、怎么验证、
本机环境的坑）在 [AGENTS.md](AGENTS.md)。

## 已知限制

- **协议范围**：入站与上游只支持 OpenAI Chat Completions 和 Anthropic Messages。OpenAI Responses（Codex 专用）与 Gemini
  协议不在首版，所以 Codex 不能直接接入。
- **跨协议转换有损失**：组内有同协议成员时优先选它，只有在没有时才转换。转换由第三方库完成：
  思考签名与提示缓存不保证保留，OpenAI 请求里的 `temperature` 在转成 Anthropic 请求时没有映射。
  OpenAI 请求不带 `max_tokens` 时，转出的 Anthropic 请求会用转换库的默认值 32000；上游模型的输出上限比它小时会返回 400，
  这时请让客户端自己带上 `max_tokens`。
- **阈值按调用次数计量**：一次请求计 1 次，不按 token 或金额。
- **单用户、单进程**：没有登录体系，打开看板即视为可信使用者；看板的接口只拒绝来自其他网页的跨站请求与域名形式的 Host。
  多实例部署需要先修订规格。
- **配额耗尽的识别**依赖厂商公开的错误码与文案。已内置 MiniMax、智谱、阿里云百炼、OpenAI 的规则；
  其他厂商可以在上游的编辑页配置自定义规则，识别不到的限流按瞬时限流处理。
- **订阅制 Key 的条款**由使用者自行确认，TGW 只做标识。
- **日历对齐**的窗口长度不超过一天，且必须能整除 24 小时；更长的窗口用另外两种语义。
- **超时与窗口有下限**：各类超时不小于 1 秒，窗口长度是整分钟数。
- **测量数据的来源**：首字节时延、恢复间隔这些数字是在本机回环网络上测的，真实上游的网络时延比它大得多。

## 文档入口

- [项目宪章](.specify/memory/constitution.md)：五条原则与项目约束。
- [功能规格](specs/001-token-gateway/spec.md)：用户场景、功能需求、验收目标与实测记录（2026-12-05 审阅通过）。
- [调研记录](specs/001-token-gateway/research.md)：开源实现的事实、设计依据与技术决策；原始证据在 `specs/001-token-gateway/research/`。
- [技术计划](specs/001-token-gateway/plan.md)：技术栈、宪章检查、项目结构与实施后的修订。
- [数据模型](specs/001-token-gateway/data-model.md)：表、约束、上游状态迁移与统计口径。
- 接口契约：[对外网关接口](specs/001-token-gateway/contracts/gateway-api.md)、[看板后端接口](specs/001-token-gateway/contracts/dashboard-api.md)。
- [验证指南](specs/001-token-gateway/quickstart.md)：12 个演练场景与自动化测试命令。
- [任务清单](specs/001-token-gateway/tasks.md)：83 条任务，按用户故事分组，末尾有实施落地说明。
- [需求质量清单](specs/001-token-gateway/checklists/requirements.md)、[领域检查清单](specs/001-token-gateway/checklists/gateway.md)。

## 继续使用 Spec Kit

项目使用 Spec Kit 1.4.0 的 Claude Code 集成：技能在 `.claude/skills/speckit-*/SKILL.md`，
脚本在 `.specify/scripts/powershell/`。当前功能目录是 `specs/001-token-gateway`，记录在 `.specify/feature.json`。
改需求时从 `/speckit-specify` 或 `/speckit-clarify` 开始，规格更新后再 `/speckit-plan`、`/speckit-tasks`、`/speckit-implement`。

需要从终端运行 Specify CLI 时，可以用本机已有的 `uv` 隔离执行，无需全局安装：

```powershell
$env:UV_TOOL_DIR = Join-Path $env:TEMP 'tgw-speckit-uv-tools'
$env:UV_CACHE_DIR = Join-Path $env:TEMP 'tgw-speckit-uv-cache'
uvx --from 'specify-cli==1.4.0' specify --version
```

## 约定

- 文档默认中文，保留英文术语和配置项原名。
- 上游凭据与对外 Key 的明文不进仓库；运行时数据目录默认是 `data/`，已在 `.gitignore` 里。
- `.research-scratch/` 是调研用的只读源码副本（已忽略、约 640M），可随时删除；对应的 commit 记录在 `specs/001-token-gateway/research/_meta/clone-manifest-2026-11-28.txt`。

## 后续方向

OpenAI Responses 入站（让 Codex 直接接入）、Gemini 协议、按 token 或金额的阈值、多实例部署。
这些都需要先修订或另立规格。

## 许可证与责任限制

Copyright 2026 yeqining

TGW 采用 [Apache License 2.0](LICENSE)，允许在遵守许可条款的前提下商用、修改和再分发。第三方组件及资料按各自的许可条款使用，详见[第三方组件与版权声明](THIRD_PARTY_NOTICES.md)。

构建脚本只生成可执行文件。打包发布时，请将 `LICENSE`、`THIRD_PARTY_NOTICES.md` 和完整的 [licenses/](licenses/) 目录与 `tgw.exe` 一起分发。

> **软件按现状提供，不提供担保。除适用法律要求或另有书面约定外，作者及其他贡献者不对使用或无法使用本软件造成的直接、间接或其他损失承担赔偿责任。**
>
> 再分发者如自行提供担保或承担额外责任，只能代表自己，并须就由此引起的责任或索赔为各贡献者提供抗辩、赔偿并使其免受损害。

以上为中文摘要，完整条款见 [LICENSE 第 7 至 9 条](LICENSE#L143-L175)。

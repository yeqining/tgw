# 008 调研 · 引入 OpenWorker 桌面应用作为任务工作台

**核对日期**　2026-12-26　｜　[规格](spec.md) · [验收矩阵](checklists/requirements.md) · [一手调研（基于旧基线 5cc16c2）](../001-token-gateway/research/openworker-workbench-2026-12-26.md)

## 结论

按 2026-12-26 用户决定，引入 OpenWorker **桌面应用**（Python 后端 `coworker/` + React/Tauri 前端 `surfaces/gui/`）接管任务工作台。上游提供定时计划、会话、收件箱、审批与权限梯度、技能与记忆，可以复用；但上游在「谁领取、谁能执行、何时算交付」上不满足 TGW 的要求——定时运行对写工具自动放行、模型报错仍记成功、手动「立即运行」绕过调度器，且没有优先级、并发上限、让路、依赖、预算预扣与验收——这些一律以 TGW 扩展接入同一任务主体，参数见规格。

以下行号均以新基线快照为准（`D:\tmp\gw-go-temp\ow-v05\src-main\`，临时目录，不入库）。

### 2026-12-27 收尾复核

继续使用已核对的 [OpenWorker 固定快照](https://github.com/andrewyng/openworker/tree/388767af406ce95e714aff6b99e2c2ff0a481066)，本轮不切换基线。上游调度与任务运行的差异见第 4 节。已锁定的 [python-dateutil](https://github.com/dateutil/dateutil/blob/master/src/dateutil/tz/tz.py) 4.0.0 提供 datetime_exists、datetime_ambiguous，结合 [Python 3.12 zoneinfo](https://github.com/python/cpython/blob/3.12/Lib/zoneinfo/_zoneinfo.py) 和包内 tzdata 2026.6 校验跳时与重时。复现为纽约春季 02:30 与秋季 01:30，无偏移时直接附加时区会静默选定一个时间。[Electron webRequest](https://github.com/electron/electron/blob/main/docs/api/web-request.md) 能区分 webSocket 资源，沿用已锁定 Electron 45.8.2 的请求钩子及 Node URL，以独立测试验证端口和路径。以上均在本机运行，沿用已有依赖、许可与离线分发方式。

## 1. 基线与版本

- **新基线** `388767af406ce95e714aff6b99e2c2ff0a481066`（main，2026-12-22，PR #1090「sdk-beta10-typescript-services」）。旧基线 `5cc16c2`（2026-12-16）之后的 107 个提交里：`harness/` 42、`workerbots/` 16、`coworker/` 14、`surfaces/gui/` 8、`skills/` 5、`tests/` 36、`packaging/` 1。
- **未变文件**：`coworker/server/*`、`coworker/automation/*`、`inbox.py`、`risk.py`、`permissions.py`、`sessions.py`、`secrets.py`、`providers/router.py`、`providers/openai_provider.py`、`surfaces/gui/src/{App.tsx,api.ts,routes.ts,i18n.ts,tauri.ts}`、`packaging/build_windows.ps1`、`openworker-server.spec`、`.github/workflows/release.yml` 在两个基线间没有变化，[一手调研](../001-token-gateway/research/openworker-workbench-2026-12-26.md)在这些文件上的行号继续有效。
- **变化文件（19 个）**：`coworker/{agent,compaction,config,conversations,engine,projects}.py`、`coworker/headless/{runner,trajectory}.py`、`coworker/providers/{model_catalog.json,registry.py}`、`surfaces/gui/src/components/{InboxConfigure,Markdown,Transcript}.tsx`、`Transcript.rerender.test.tsx`、`surfaces/gui/e2e/inbox-configure-long-titles.spec.ts`、`surfaces/gui/src-tauri/{build.rs,src/lib.rs}`、`packaging/setup_dev_env.sh`、`.github/workflows/{observe-private-packages,rust-sdk}.yml`。本文引用这些文件的数字均取自新快照。
- **发行状态**：最后一个标签 v0.3.4（2026-10-06，`73132ef`），此后 main 领先 **956 个提交**；`pyproject.toml`、`tauri.conf.json` 版本仍写 0.3.4，`surfaces/gui/package.json` 为 0.0.0，`src-tauri/Cargo.toml` 为 0.1.0。GitHub 上最新的正式 Release 是 v0.3.1（2026-10-05），另有预发行 `skills-v0.1.0-beta.2`（2026-11-07）。
- **许可**：MIT（`LICENSE`，Copyright (c) 2024 Andrew Ng；`pyproject.toml:10`），仓库没有 NOTICE / THIRD_PARTY 文件。依赖见第 4 节第 17 行。
- **快照核对**：归档 48,054,301 字节，SHA-256 `891102b8113d73be35720ed520073a9ff5180cf5b01775fda9a801afe0dc2c4f`；解包 1535 个文件逐个与 GitHub 目录树的 blob SHA 比对一致。

## 2. 上游的两条产品线

- **OpenWorker Desktop App**：Python 引擎 `coworker/` + React 界面 + Tauri 壳 `surfaces/gui/`。README:144：「The Desktop App uses a Python agent engine. The OpenWorker harness SDK provides a separate Rust engine for applications you build.」桌面壳启动 `openworker-server` 侧车，把地址与每次启动的令牌注入页面（`surfaces/gui/src-tauri/src/lib.rs:4-10,800-870`）。下载页标注 open beta，支持自动更新（README:37）。
- **OpenWorker harness SDK**（Rust）：`harness/` 下的 server、service-ui（服务管理界面）、console、task-desk（单操作者任务示例）、desktop-starters（Electron/Tauri 脚手架）、typescript-sdk、observe 等，`harness/README.md:9` 标注「Under active development」。其中没有现成的任务工作台：service-ui 是服务管理界面（`harness/service-ui/README.md:1-4`），task-desk 是「a small, single-operator application on the existing OpenWorker server API」，并声明「There is no second agent loop, database adapter, or tool execution」（`harness/task-desk/README.md:3-6`）。

## 3. 维护活动与风险（截至 2026-12-22，`git rev-list --count --since`）

| 窗口 | 总提交 | `coworker/` | `surfaces/gui/` | `harness/` | `skills/` |
| --- | --- | --- | --- | --- | --- |
| 近 30 天 | 363 | 19（server 1、automation 0） | 8 | 185 | 25 |
| 近 90 天 | 1104 | 397（server 132、automation 1） | 207 | 292 | 40 |
| 近 6 个月 | 1624 | 707 | 416 | 292 | 40 |

最后修改日期（`git log -1 --format=%cd`）：`coworker/automation/scheduler.py` 2026-07-31；`automation/models.py` 2026-10-25；`coworker/server/app.py`、`manager.py`、`surfaces/gui/src/App.tsx`、`api.ts`、`zh.json` 2026-11-25；`inbox.py` 2026-11-02；`engine.py` 2026-12-04；`packaging/build_windows.ps1` 2026-07-25；`release.yml` 2026-10-05。

近一个月上游把提交集中在 Rust harness（185/363），Python 桌面应用的提交降到近 90 天前段的约二十分之一，并且自 v0.3.4 起 11 周没有新发行版。本规格按用户决定仍引入 Python 桌面应用；风险与重新评估条件记在规格「实施与发布时核对」第 1 条。

## 4. 能力对照（TGW 现有能力 → 上游现状 → 结论）

| # | TGW 能力 | 上游现状与证据（路径:行） | 结论 |
| --- | --- | --- | --- |
| 1 | 定时计划 | `automation/scheduler.py:29` 默认 30 秒 tick；`:63-66` 启动首轮 catch-up（错过多次只补一次，`:121-127` 跑完以当前时刻重算下次时间）；`:38,96-101` 用进程内 `_running_ids` 防重叠；`:77-89` 所有到期任务并发 `create_task`，没有并发上限；`automation/store.py:57-68` 未知时区静默回退本机；`:133-140` 删计划连带删运行记录；`models.py:70-77,117-143,236-247` 只有时间、启用、`max_runs`、运行状态（running/ok/error/skipped）与触发（schedule/manual/catchup），无优先级、依赖、并发、预算、超时字段 | 复用调度与运行记录；扩建事务领取、停机/重叠/停用规则、时区校验、重启时清理遗留「运行中」记录（FR-707、FR-708） |
| 2 | 执行成败判定 | `server/manager.py:9698-9712` 迭代 `engine.run()` 正常结束即 `run.status = "ok"`；`engine.py:1398-1427` provider 异常转成 ERROR 事件后 `return`，不抛出，定时运行因此记为 `ok`；手动收尾 `manager.py:10052-10072` 对 running 的运行无条件置 `ok`，读不到会话也照做 | 不得以迭代结束判成功；必须经 TGW 的交付核对与验收（FR-717） |
| 3 | 手动「立即运行」 | `server/app.py:2945-2952` 与 `manager.py:9892-9917` 直接建 run，不经调度器领取；前端驱动首轮、收尾失败被忽略（`App.tsx:1303-1310,1338-1352,2029-2035`） | 改为服务端受理并运行，与定时共用领取与防重（FR-706、FR-707） |
| 4 | 优先级、提权、额度让路、自动重试 | 未找到（搜索 `quota`、`rate.?limit`、`too many requests`、`429`、`pause`、`backoff`、`yield`、`priority`）。最接近的是 headless CLI 的重试退避（`headless/runner.py:248-334`），只被 `cli.py:83` 调用，定时任务不走它 | 全部为 TGW 扩展（FR-709、FR-710） |
| 5 | 全局/项目并发上限、目录互斥、全局暂停 | `coworker/automation/` 内未找到；团队唤醒的每小时上限（`manager.py:3049`）与模型额度无关 | TGW 扩展（FR-709） |
| 6 | 多前置依赖门控 | `teams/model.py:64-68` 有 `parent/blocks/verifies` 链接，但 `teams/store.py:1070-1089` 只对 parent 查环，`:872-893` 的状态迁移不读 links，`claim()` 只要求 open 且无负责人；blocks 仅用于团队唤醒（`manager.py:3862-3866,3892-3893`）与看板显示；`automation` 不引用 teams | TGW 扩展（FR-716） |
| 7 | 权限、审批与收件箱 | `inbox.py:32-48` 七类待办、`inbox.json` 持久化、首个决定生效（`:410-419`）；权限模式与硬底线在 `permissions.py`（自保护文件、延迟执行文件、疑似密钥外发等 `human_only`）；会话授权持久在 `sessions.py:27-30`；**定时运行自动放行写工具与名字白名单**（`manager.py:8755-8756`，`risk.py:27` 的 `WRITE_TOOLS`），审查者在已到场或「代答」时才启用（`engine.py:296-308,2131-2148`） | 复用收件箱单据与界面；经 TGW 核权，在工作台决定一次：定时写入逐次批准，关闭审查者与代答（FR-711、FR-712） |
| 8 | 预算与时限 | `config.py:42` 每回合 `max_iterations = 150`；单条命令超时 120 秒、上限 600 秒（`sandbox/runner/executor.py:43-46`）；headless 另有 `--max-iterations`、`--timeout-seconds`（默认 1800，`headless/runner.py:120-174`）；未找到最大工具调用数、整轮超时或费用上限（`sessions.py:50-53` 注释「No dollars anywhere; budgets are a later pass」）；用量按会话与回合账本记录（`conversations.py:410`、`observability/store.py:76-89`） | 预扣、时限与追加整份为 TGW 扩展（FR-713） |
| 9 | 中断恢复 | 收件箱持久、在线唤醒 / 重建引擎 `resume`（`manager.py:2091-2146`）；resume 跳过已有结果的调用，不重复执行（`engine.py:1261-1343`）；工具结果未知时插入错误提示让模型决定是否重发，不自动重放（`engine.py:1283-1317`）；定时运行崩溃后遗留的 running 记录无启动清理（`manager.py:9986-9987` 只扫手动运行） | 沿用收件箱恢复；回执与待核对按 006 补齐（FR-714） |
| 10 | 模型接入 | `providers/registry.py:491-1162` 共 41 个提供方描述；OpenAI 兼容自定义端点必填 `api_key` 与 `base_url`，端点限 HTTPS 或 localhost/私网（`manager.py:137-156`、`registry.py:458-464,503-509`）；**Anthropic 无自定义 `base_url`**（`anthropic_provider.py` 全文无 `base_url`，`registry.py:565-567` 只有 API key）；按提供方前缀路由（`providers/router.py:22-112`）；无通用重试，只有参数修正重发（`openai_provider.py:129-169,293-302` 等） | 工作台只配置一个指向本机网关的 OpenAI 兼容端点 + TGW 专属 Key；Anthropic 系模型经网关接口转换（FR-704、FR-705、FR-723） |
| 11 | 凭据存储 | `secrets.json` 明文 0600 JSON（`secrets.py:7-8,232-233`），Windows 用 icacls 限当前用户；服务令牌 `X-OpenWorker-Token` 来自环境或端口令牌文件（`run.py:136-141`、`app.py:238-255`）；无系统 keyring | 工作台不保存上游凭据，只持有 TGW 签发的 Key（FR-705、FR-723） |
| 12 | 外联清单 | 自动更新（`tauri.conf.json:48-51`；`UpdateBanner.tsx:26-27` 启动 15 秒后首查、每 30 分钟复检）；遥测 `{cloud_base_url}/v1/telemetry/events`，登录后默认开（`cloud.py:329-331,376-377`）；云账户与 OAuth broker（`config.py:120-126`）；托管连接器 relay（`config.py:127-133`）；云端机器（`config.py:138`）；第三方 OAuth 直连（`codex_auth.py:39-57`、`openrouter_auth.py:17`）；模型与工具下载（`llamacpp_setup.py:49`、`toolchain.py:17-18`、`sandbox/setup_cmd.py:48`）；联网搜索默认 ddgs（`config.py:117`、`web/providers.py:59`）；观测导出默认 off（`observability/export.py:39`） | v0.5 全部不开放、不发起（FR-723） |
| 13 | 记忆与知识 | `coworker/memory/*`：SQLite `memories` 表（`sqlite_store.py:25`）+ FTS5 与 LIKE 回退（`:53,202`），作用域 global/workspace/session（`base.py:16-19`），工具 `remember`、`memory_read`、`memory_update`、`memory_forget`、`memory_search`，注入系统提示（`agent.py:579-586`，8000 字符以上转索引模式 `base.py:86`）；无向量检索、无脱敏；工作区规则只读全局与项目根 `AGENTS.md`（`project.py:20`）；技能为 `SKILL.md` 目录（`skills/base.py:3,64`，`agent.py:208-210`） | 上游记忆与技能用于个人偏好与复用做法；项目记忆（脱敏归档、摘要注入）与知识库（FTS5、向量、重排）保留为 TGW 扩展（FR-715） |
| 14 | 外部 coding agent | 未找到对 Claude Code、Codex 等本机 CLI 的调用；只有子 agent，且仅 Code 角色有工作目录时注册（`coworker/agents/code.py:79`、`coworker/agent.py:461-486`）：`explore`（只读、plan 模式、10 轮、免审批，`tools/subagent.py:41,72`）与异步 `spawn_agent`（最多 3 个活跃、25 轮，默认 `read_only` 或 `inherit` 继承父权限与父审批流，`tools/agent_tasks.py:7-23,51-52,441-470`）；外部 agent 只能经 team-board MCP 加入团队看板（`teams/mcp_server.py:3-4`） | 本机 agent 执行器不纳入（FR-718，2026-12-26 用户决定）；上游内置子 agent 保留并受 FR-711 约束（2026-12-26 用户决定：explore 只读免审批，inherit 进 TGW 收件箱等人工，请求与工具计入父任务轮次）；团队看板与外部 agent 接入不纳入 |
| 15 | Spec Kit 与规范拆解 | 未找到（搜索 `speckit`、`spec-kit`、`specify`、`plan.md`、`tasks.md`） | TGW 扩展（003、004；FR-715、FR-716） |
| 16 | 验收与返工 | 未找到冻结检查预设与验收轮次；团队看板有 review 状态与发布工件（`docs/team-board-evidence.md`） | TGW 扩展（004、006；FR-717） |
| 17 | 界面 | hash 路由一次捕获（`routes.ts:1-16,21-50,58-139`：`#/s/{id}`、`#/settings/{page}?m={id}`、`#/activity/…`、`#/approve/…`）；中英文与语言记忆（`i18n.ts:14-31`），中文有效键覆盖 100%（`locales/zh.json` 4072 键对英文 4152 键，差的 80 个是英文 `_one` 复数）；基址与令牌（`api.ts:17-35,64-103`，默认 `http://127.0.0.1:8765`）；品牌 `OpenWorker` 出现在 216 行、30 个文件（中英词条各 70/71 行，Slack 说明 15 行），产品名、标题、主题色硬编码（`tauri.conf.json:3`、`index.html:6`、`styles.css:80-81,151-152`），没有配置项 | 复用界面与中文资源；基址与令牌改为同源接入，替换品牌，补导航与深链（FR-701、FR-717 的 SC） |
| 18 | 打包与测试 | `build_windows.ps1`：PyInstaller onedir → Tauri sidecar → NSIS/MSI，Python 版本未固定（CI 用 3.12）；`openworker-server.spec` onedir 与收集清单；`release.yml` 只构建不跑测试；`ci.yml` pytest 3.12 / GUI Node 20 单元与 e2e；测试规模：pytest 281 文件 3755 个用例，GUI 单元 94 文件约 616 个用例，e2e 107 文件约 350 个用例（hermetic，模拟 `/v1` 与 WS） | 复用 PyInstaller 冻结方法随 TGW 便携版带 Python 运行时；不用上游 Tauri 壳、安装器与更新器（FR-720）；上游测试作回归基线 |
| 19 | 许可与依赖 | MIT；`pyproject.toml:12-41`：openai、anthropic、google-genai、google-auth、textual、fastapi、uvicorn、aisuite、docstring_parser、pyyaml、pydantic、mcp（`>=1.28.1,<2`，避开已修漏洞）、httpx、websockets、cryptography、ddgs、croniter、pypdf、pypdfium2（BSD pdfium，注释说明不选 AGPL 的 PyMuPDF）、Windows 的 tzdata、Python 3.10 的 tomli | 随包保留 MIT 与依赖许可清单；逐项核对 Python 解释器、二进制轮子、前端包与字体（FR-722） |

## 5. 对一手调研（基于 5cc16c2）的复核

逐条核对了一手调研里的 15 条关键断言（路由静态统计 272 处、令牌与端口文件、WS 鉴权、计划 8 个路由、会话 tasks、三处存储分离、手动运行与 finalize、提供方注入、引擎装配、行数、调度行为），在 `388767a` 上**全部成立**。一处措辞需要修正：FastAPI 启动时对本地模型的活动是停掉遗留的 llama-server、按 autostart 启动上次的模型，不是健康检查（`server/app.py:210-235`、`providers/llamacpp_setup.py:823-840`）。引用旧调研的行号时，只对第 1 节列出的未变文件继续有效。

## 6. 未核实与待验证

- 运行与分发（2026-12-27）。构建清单中冻结侧车 1200 个文件，界面 15 个文件。补丁 0015 的工作台测试子集在 Windows 运行，侧车 13 个文件 190 通过、1 跳过，Vitest 9 个文件 67 项、Playwright 29 项通过。单文件便携版在中文空格路径与最小 PATH 下含解包时间 58.0 秒就绪。首次发现外部命令解释器依赖，0015 在工作台模式不再创建该执行器，受信检查仍从 TGW 发起。没有测量干净断网快照与峰值内存，也未跑上游全量用例。
- 人工提问（2026-12-27）。沿用已评估的 [OpenWorker 基线](#1-基线与版本)。在该基线中 `coworker/agent.py` 只在传入 `question_asker` 时注册工具。普通会话已有 `inbox_question_asker`，TGW 任务装配未传入。复用同一个函数和现有决定校验，不引入其他引擎、权限或依赖。见[补丁 0016](contracts/patches.md#0016-任务提问与人工答复)。
- 随包运行时组件（Python 解释器、二进制轮子、前端依赖、字体）的许可证未逐项核对：**部分核实（2026-12-27）**。`licenses/python.md` 82 条对应 `requirements-lock.txt` 82 条与 `licenses/python/` 82 个目录，`licenses/npm.md` 355 条对应 `licenses/npm/` 355 个目录，OpenWorker MIT 原文与随包副本 SHA-256 一致（见 `third_party/openworker/app/licenses/README.md` 与 `THIRD_PARTY_NOTICES.md` v0.5 小节）；PDF 沿用 BSD 许可的 `pypdfium2`，该包未附全文、以元数据声明为准。Python 解释器、字体等二进制件未逐项核对记录。
- provider SDK（openai、anthropic）默认重试次数来自库默认值，属推断：**已核实（2026-12-27）**。补丁 `0005-tgw-model` 关闭 SDK 自动重试、只对被 4xx 拒绝的参数改一次并按模型记住；`tests/test_tgw_model.py` 在审计脚本里与 outbound/shell 共 63 项 pytest 通过（`/d/tmp/wb-audit-t746.out`）。同时核实了 Windows 上 httpx 会把发往回环网关的请求交给系统代理（T709 记录），网关客户端已改为不读环境代理。
- 上游 CI 只在 ubuntu 跑 pytest（`ci.yml:8-28`），Windows 上的测试结果未验证：**部分核实（2026-12-27）**。Windows Server 2022 上 TGW 侧车测试在补丁 0015 运行 13 文件 190 通过、1 跳过；上游相关文件子集存在 Windows 预存失败（`tests/test_toolchain.py` 4 项、`tests/test_remote_home.py` 2 项、`tests/test_llamacpp_setup.py` 4 项，见 T711 记录），不是 TGW 改动引入；上游 CI 本身未改，也未跑上游全量。
- GitHub 上的发行、标签与提交以 2026-12-26 的查询为准（`git ls-remote` 与 REST API）：**2026-12-27 未重新查询**，上游基线仍固定 `388767a`。

## 7. 方案取舍

- **引入哪条线**：选 Python 桌面应用——功能完整（定时、收件箱、记忆、技能、中文界面）；Rust harness SDK 上游更活跃，但没有现成的任务工作台（service-ui 是服务管理界面，task-desk 是单操作者示例）。按用户 2026-12-26 决定执行，风险见第 3 节。
- **桌面壳**：不用上游 Tauri 壳、安装器与更新器；界面静态资源由 TGW 同源提供，Electron 桌面与浏览器共用（沿用 006 桌面契约的窗口约束）。
- **模型**：工作台只配置一个指向本机 TGW 网关的 OpenAI 兼容自定义端点与 TGW 签发的专属 Key；不提供厂商 Key 入口。
- **改动方式**：`third_party/` 固定快照 + 补丁 + 清单（沿用 006 的规则），升级按 FR-722 重放并复核。

## 8. 计划期取舍（Phase 0）

**2026-12-26 用户修订**　只沿用 Token 网关数据。下表所称 TGW 扩展包含运行在 OpenWorker 内的补丁。按第 4 节的 TaskStore、运行记录和原生收件箱复用现成存储，不在网关库建任务表。旧 TGW 的 [草稿和附件](../../internal/store/migrations/005_workspace.sql) 绑定旧 tasks 外键，不能直接填写工作台新号。取消跨库交接与旧任务查询，使用独立新项目空间及侧车本地引用。[数据模型](data-model.md) 为准。

| 议题 | 决定 | 理由 | 考虑过的替代 |
| --- | --- | --- | --- |
| 上游导入范围 | 只导入桌面应用的最小集（`coworker/`、`surfaces/gui/`、`tests/`、打包 spec 与 `server_entry.py`、`LICENSE`、`pyproject.toml`），到 `third_party/openworker/app/` | 不引入不用的 `harness/`（52 MB）等目录；保留上游测试作回归基线 | 全仓库导入（体积大、含已退役的 Rust 线）；只导入 `coworker/`（失去上游界面与测试） |
| 进程模型 | `internal/workbench` 启动并守护 `openworker-server.exe` 侧车，回环端口 + 每次启动随机令牌（只存内存，不落盘）；状态在 `<数据目录>/.tgw/workbench/` | 上游桌面壳正是该模型（`lib.rs` 启侧车并注入令牌）；令牌不落盘，浏览器不接触 | 复用上游 Tauri 壳（TGW 桌面是 Electron，两套壳并存）；让侧车直接服务界面（增加鉴权面） |
| 界面托管 | 上游界面以 Vite 构建为静态资源，由 TGW 在 `/workbench/` 同源托管；`/workbench/api/*` 与 `/workbench/ws*` 由 TGW 反向代理到侧车，代理层注入侧车令牌并套用看板访问保护 | 单一来源、复用 TGW 会话与 Host/Origin 校验；上游 hash 路由与 TGW 路径路由互不干扰 | 让浏览器直连侧车端口（暴露令牌或另做鉴权）；iframe 嵌入（路由与样式冲突更多） |
| 任务主体与放行 | OpenWorker 持久化和调度。TGW 只提供规则计算、授权、网关调用与检查证据 | 只沿用网关数据，取消两边任务交接与镜像；侧车在同库判重、占位、预扣与收尾 | TGW 另建任务库再与侧车对账会形成两个状态来源 |
| 模型统一 | 侧车只配一个 OpenAI 兼容自定义端点指向 `http://127.0.0.1:<端口>/v1` 与 TGW 专属 Key；请求带执行标识头；关闭 SDK 自动重试与修参重发（2026-12-26 实施时细化为只对被 4xx 拒绝的参数改发一次，并发现 httpx 在 Windows 上把回环请求也交给系统代理，细则见 `contracts/patches.md` 的 `0005`） | 上游自定义端点允许 localhost HTTP（`manager.py:137-156`）；Anthropic 无自定义端点，经网关转换；避免输出后重放 | 给上游加 Anthropic base URL 补丁（改动提供方客户端，收益小） |
| 扩展接缝 | 全部走对上游源码的补丁（`contracts/patches.md` 列挂点），配合同机回环内部接口；不 fork 上游 | 沿用 006 的补丁 + 清单规则，可重放、可升级 | fork 后直接改（无法复核、升级断档） |
| 打包 | PyInstaller onedir 冻结侧车（Python 3.12），界面静态嵌入 `tgw.exe`，侧车放 `resources/gateway/workbench/` 或 `tgw.exe` 旁；构建期需要 Node 与 Python，运行期离线 | 上游 `openworker-server.spec` 已验证收集清单；Electron 便携版已有随包资源模式 | 要求用户自装 Python（违反便携要求）；单文件 onefile（每次启动解压慢） |
| 退役 | 阶段四删除旧任务系统的包、页面、测试与发行文件；`tgw task` 改写为工作台客户端 | 规格 FR-721、SC-714 的单一任务主体要求 | 保留旧调度并行（两套状态机） |

### 2026-12-27 独立目录发行核对（T716、T745）

仓库的 scripts/package.ps1 原来只提示旧引擎已退役。沿用 desktop-starters/scripts/workbench-package.mjs 的逐文件核对和 scripts/workbench-manifest.py 的补丁重放。ZIP 使用构建环境已有的 [CPython 3.12.10 zipfile](https://github.com/python/cpython/blob/v3.12.10/Lib/zipfile/__init__.py) 和 [标准库测试](https://github.com/python/cpython/blob/v3.12.10/Lib/test/test_zipfile/test_core.py) 所覆盖的逐项归档与 testzip。选择标准库可直接限定文件集合、复查 CRC 与路径，无需引入外部打包器或联网。打包脚本只在构建端调用，下发的侧车运行时仍按其 [Python 许可清单](../../third_party/openworker/app/licenses/python.md) 分发。桌面便携版继续使用已锁定的 Electron Builder。

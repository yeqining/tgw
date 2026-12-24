# Implementation Plan: 长任务调度平台——把 agent 当作可调度的执行单元

**Branch**: `v0.2`（从 `v0.1` 建立） | **Date**: 2026-12-12 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/002-task-scheduler/spec.md`

**Note**: 本计划按 `/speckit-plan` 的流程撰写；调研记录在 [research/](research/)，设计取舍与理由在本文「设计」一节各小节，尚未验证的事项集中在「风险与开放问题」。

## Summary

v0.2 在 v0.1 的网关之上叠加一个调度器：使用者用命令行把任务交给 TGW，TGW 在本机找到可用的 agent 命令行工具，
按优先级与并发上限启动 agent 进程去执行，盯着它的额度与结果，额度不够时等一会儿再续接同一个会话重试，
全部任务与 agent 的状态在看板上查看和操作。

技术上分四块，全部落在现有的单进程里。**调度器**是一个单一 goroutine 拥有的状态机，所有任务状态变更都经它排队执行，
状态持久化在 SQLite（新迁移 `004_tasks.sql`），进程重启后恢复。**执行器**为每次执行启动一个 agent 进程，
用环境变量给它注入指向 TGW 的地址、对外 Key 与一个本次执行的标识，读它的输出、等它退出。
**额度判定**不看 agent 的输出文本，而是拿本次执行的标识去查 v0.1 的调用记录：网关在请求入口读出标识并写进 `calls` 表，
执行结束后调度器按标识取这次执行期间的调用结果，据此区分「额度不足」与其他失败。
**命令行**是同一个可执行文件 `tgw` 的子命令，通过与看板相同的 `/api` 接口提交任务，所以访问保护（会话凭证、来源校验）原样适用。

agent 侧只做一件事：把使用者提示词与默认的无人值守说明拼好发给它，并用它自己的会话续接能力（Claude Code 的 `--resume`、Codex 的 `exec resume`）接着上次的上下文。
TGW 不解析 agent 的思维过程，只以进程退出码、输出流里 agent 自己的完成标志与网关调用记录判断结果。
两种 agent 都接在网关的推理端点上（Claude Code 走 `/v1/messages`，Codex 走 v0.2 新增的 `/v1/responses`），额度不足与否只看网关的调用记录。

## Technical Context

**Language/Version**: Go 1.26.11 或更高（沿用 v0.1）；TypeScript 5.9 与 React 18（看板）

**Primary Dependencies**: 复用 `modernc.org/sqlite` 与 CLIProxyAPI。按[开源方案复核](../001-token-gateway/research/2026-12-24-reuse.md)保留单一调度循环，避免建立第二套与现有让路、重启状态脱节的作业队列。
agent 适配通过启动子进程与环境变量完成，不依赖任何 agent 的 SDK。

**Storage**: SQLite 单文件 `data/tgw.db`。v0.2 新增迁移 `004_tasks.sql`（agent 定义、agent 两档配置、任务、执行、任务事件五张表），
调度设置复用 v0.1 的 `settings` 表并新增几个键。`calls` 表新增一列 `task_run_id`，把调用记录关联到任务执行。

**Testing**: 调度器的单元与集成测试用可推进的假时钟加一个假 agent（`tools/fakeagent`，按脚本决定退出码、
调用网关的次数与每次调用的结果）；看板用组件测试与端到端冒烟；真实 Claude Code 的冒烟作为发布前的最后一道验证。
对真实 agent 的两项验证（tasks.md 的 T101、T102）已于 2026-12-12 完成，结论都成立（research 第 7.1、8 节）：
Claude Code 的自定义请求头、事件结构与子 agent 模型变量都如预期；Codex 的无人值守、续接与自定义请求头都可行，
但它**只讲 OpenAI 的 Responses API**，所以网关要新增 `POST /v1/responses`（设计见第 12 节；规格 FR-147、FR-148）。

**Target Platform**: 与 v0.1 相同（Windows、Linux、macOS 的 64 位桌面系统，单个可执行文件）。
启动子进程、终止进程组、扫描 PATH 的代码按平台各写一份（`_windows.go` 与 `_other.go`）。

**Project Type**: web-service（本机常驻进程加单页看板，外加同一可执行文件的命令行子命令）

**Performance Goals**: 提交命令 2 秒内返回（P95）；任务状态变化 5 秒内出现在看板；默认 3 个并发执行；
调度器单次决策（挑选、让路判断）在 10 毫秒内完成，与任务数量无关（任务数按数千设计）。

**Constraints**: 单进程、单用户（沿用 v0.1）。agent 的凭据由 TGW 提供并通过环境变量注入，不写入 agent 自己的配置文件。
任务、执行记录、agent 输出里不出现对外 Key 的明文。agent 以跳过权限确认的方式运行，必须由使用者明确确认后才能启用。

**Scale/Scope**: 单台机器；已启用的 agent 数个；同时存在的任务数百个，每天新增数十到数百个；
agent 输出只保留最近 2000 行，执行记录随 v0.1 的日志保留期清理。

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| 宪章条目 | 结果 | 本计划中的落实 |
| --- | --- | --- |
| I. 密钥不出本机 | 通过 | agent 用的对外 Key 只在创建时展示一次，此后只显示掩码（复用 v0.1）；启动 agent 进程时 Key 经环境变量传入子进程，不写入任务、执行记录、agent 输出与日志；任务详情展示的提示词里的 Key 以掩码替代（FR-130、FR-137）；监听地址沿用 v0.1 的默认回环 |
| II. 故障切换对调用方透明 | 通过 | agent 的调用仍走 v0.1 的转发路径，成员切换对 agent 透明，本计划不改转发逻辑；调度器只读取切换后的最终调用结果 |
| III. 上架与下架只依据证据 | 通过 | 不改健康状态机；调度器通过网关调用记录的 `outcome` 得知「组内无可用成员」，不自行判断上游健康 |
| IV. 阈值计数精确且持久 | 通过 | 不改阈值引擎；每个 agent 一个对外 Key（FR-105），父、子两档共用它，阈值、用量按 agent 区分；某一档的用量按调用记录的 `token_group_id` 归集（FR-146）；调度器只读调用记录，不读写阈值。阈值按 Key 生效、无法只限一档，这是已知限制（规格 Assumptions） |
| V. 看板是唯一的查看与操作入口 | 通过（有一处需要说明） | 全部任务、agent、调度设置都在看板上查看和操作；命令行只是多一个**提交**入口，它走与看板相同的 `/api` 接口，受同一套访问保护；命令行能做的每件事（提交、列出、查看、取消）看板上都能做（FR-112 与 FR-131 到 FR-136）。详见下方说明 |
| 开发与验证流程 | 通过 | agent 无人值守参数、会话续接、额度不足表现的依据都来自 research/2026-12-11-probe.md 的实测；T101、T102 两项验证都已在实现之前完成且结论成立。T102 带来一项范围变更（网关新增 `/v1/responses`），已先改规格（FR-147、FR-148）与本计划第 12 节，再在 tasks.md 里补任务实现 |

**关于第 V 条与命令行的说明**：v0.1 的规格把命令行视为网关的调用方接口，没有「操作入口」的含义。
v0.2 用户明确要求「支持通过命令行的方式给 agent 下发任务」。本计划的取舍是：命令行是看板接口的另一个客户端，
不另开后门——它必须先取会话凭证、受来源校验，与浏览器里的页面等价；看板仍是查看的唯一入口（命令行的「查看」只输出摘要）。
这样既满足用户要求，也不削弱「所有可配置项都能在看板上改、所有状态都能在看板上看到」的约束。

## Project Structure

### Documentation (this feature)

```text
specs/002-task-scheduler/
├── plan.md                      # 本文件
├── research/2026-12-11-probe.md # 本机 agent 的实测记录（无人值守参数、会话续接、额度不足表现）
├── data-model.md                # 任务状态机、实体、调度规则的形式化定义
├── contracts/
│   ├── dashboard-api.md         # v0.2 新增的看板接口（任务、agent、调度设置）
│   ├── gateway-responses.md     # v0.2 新增的网关端点 POST /v1/responses
│   └── cli.md                   # 命令行子命令的接口约定
├── quickstart.md                # 实现后的验证步骤
└── tasks.md                     # 任务清单
```

规格本身在 `spec.md`；v0.1 的契约文档（`specs/001-token-gateway/contracts/`）不改，v0.2 的接口写在本目录下。
`contracts/gateway-responses.md` 只写 `/v1/responses` 自己的约定；鉴权、请求标识、可重试提示、「透传与切换的边界」
沿用 v0.1 的 `specs/001-token-gateway/contracts/gateway-api.md` 第 1、3、4.3、7 节。

### Source Code (repository root)

```text
cmd/tgw/              程序入口。v0.2 新增子命令分发：无参数为启动服务，`tgw task ...` 为命令行
internal/scheduler/   调度器：任务状态机、排队与挑选、让路规则、重试计时、额度判定、重启恢复
internal/agent/       agent 定义、本机扫描（PATH 与常见安装位置）、启动命令行模板、各 agent 的适配器
internal/store/       v0.1 的存储层。v0.2 在这里新增迁移 004 与任务、执行、任务事件、agent 定义的读写
                      （与 calls、issued_keys 共用同一个 SQLite 连接与事务；不另拆包）
internal/taskexec/    执行器：启动 agent 进程、注入环境变量、采集输出、等待退出、超时终止
internal/admin/       看板后端接口。v0.2 新增 /api/tasks、/api/agents、调度设置
internal/gateway/     v0.1 的转发编排。v0.2 加两处：从请求头读出执行标识写进调用记录；入站多一种协议 responses（第 12 节）
internal/convert/     v0.1 的转换层。v0.2 只加一个格式映射（responses → 转换库的 openai-response）与样本测试
internal/cli/         命令行子命令的实现（提交、列出、查看、取消、跟随）
tools/fakeagent/      测试与演练用的假 agent（按脚本决定退出码与调用结果）
tools/fakeupstream/   v0.1 的假上游，不改：Responses 入站的演练里它扮演的仍是上游（OpenAI 或 Anthropic 协议）
tests/integration/    进程内的集成测试（假时钟 + 假 agent）
tests/drill/          端到端演练（真实 TGW + 假上游 + 假 agent，真实时钟）
web/src/pages/        新增 Tasks.tsx（任务看板）与 Agents.tsx（agent 配置页）；Settings.tsx 加调度设置
                      Calls.tsx 的入站协议标签多一个取值（responses）
```

**Structure Decision**: 调度器是唯一修改任务状态的组件。`admin` 与 `cli` 都只通过 `scheduler` 暴露的几个方法
（提交、取消、暂停、继续、重试、改优先级）递交变更，这些方法把变更放进调度器的事件队列后立即返回，
所以接口响应时间不依赖调度器当时的忙碌程度（FR-109 的 2 秒目标由此保证）。
`taskexec` 只负责「启动一个进程并盯着它」，不知道任务状态机；它把进程退出、输出行、超时报告给 `scheduler`。
`gateway` 对执行标识的处理只有三行（读请求头、写进 `call`），不让网关依赖调度器。

任务的读写放在现有的 `store` 包里而不是另拆一个：五张新表（agent 定义、agent 两档配置、任务、执行、任务事件）与 `calls`、`issued_keys`、`settings` 在同一个数据库文件里，
状态迁移要和事件插入在同一个事务里完成，agent 的 Key 留存要复用 `store.keys` 的创建逻辑。拆开只会带来重复的连接管理或循环依赖。

## 设计

### 1. 任务状态机

```text
                       提交
                        │
                        ▼
     ┌──────────── 排队中 ◀──────────────┐
     │              │                    │
     │ 调度器选中，有空闲执行位            │ 使用者点「继续」；让路解除；重试时刻到
     │              ▼                    │
     │           执行中 ────────────────┤
     │              │                    │
   │  ┌────────────┼────────────┬────────┤─────────────┐
   │  │            │            │        │             │
   │  │ 进程退出码 0 │ 额度不足    │ 其他失败 │ 使用者暂停   │ 使用者取消
   │  │            │            │        │             │
   │  ▼            ▼            ▼        ▼             ▼
已完成        等待额度      自动重试一次  已暂停       已取消
                 │            │        │
                 │ 重试时刻到   │ 仍失败    │ 继续
                 │            ▼        │
                 │          失败 ◀─────┘（超过等待上限）
                 │
                 │ 更高优先级任务触发让路
                 ▼
              让路中 ──让路解除──▶ 排队中（原本在等待额度的回到等待额度）
```

状态集合与迁移的完整定义在 data-model.md 第 2 节。终态是「已完成、失败、已取消」；只有「失败」可以被手动重试回到「排队中」。

### 2. 调度循环

调度器是一个单一 goroutine，循环做三件事：

1. **收取变更**：从事件队列取出使用者操作（提交、取消、暂停、继续、重试、改优先级、改设置）与执行器的报告（进程退出、超时）。
2. **重新判断**：对每个受影响的任务按状态机迁移；然后跑一遍**让路判断**（见第 4 节）。
3. **挑选并启动**：在「排队中」且此刻可运行的任务里按排序规则挑选，直到执行位用完或没有可运行的任务。

「此刻可运行」的条件（全部满足）：

- 全局：执行中的任务数 < 全局并发数；「全部暂停」开关关闭。
- 该任务指定的 agent（或默认 agent）已启用，且该 agent 的执行中任务数 < 它的并发上限（为空则不限）。
- 同一工作目录没有别的任务在执行（设置里开了互斥时）。
- 该任务不处于「让路中」。
- 该任务的下次重试时刻已到（「等待额度」回到「排队中」时才有）。

**排序规则**（稳定的，依次比较）：

1. 有效优先级，高在前。有效优先级 = 任务自己的优先级，除非任务在「排队中」已连续等待超过「低优先级最长等待时间」，此时按中优先级计（FR-116）。处于「让路中」的时间不计入这段等待。
2. 进入排队的时间，早在前。

「进入排队的时间」在任务从其他状态回到「排队中」时**不重置**，保留它最初进入排队的时间——这样等待了很久的低优先级任务不会因为被让路而失去公平性加成。
手动「重试」一个失败的任务时重置这个时间（它是一次新的尝试）。

### 3. 并发

全局并发数默认 3（FR-113），存放在调度设置里。执行位按「执行中的任务数」计，不区分 agent。
并发数被改小时，正在执行的任务继续跑完，调度器只是不再启动新的执行，直到数量降到新上限以下。
agent 级的并发上限是附加约束：某个 agent 的上限为 2 时，即使全局有空位，该 agent 最多同时跑 2 个。

### 4. 让路规则（先让路，再暂停）

让路的触发者称为**阻塞任务**：一个因额度不足而带有有效阻塞标记的任务，包括其重新排队及运行期间。
任意时刻可能有多个阻塞任务。

**第一步（让路）**：任务 T 因额度不足进入「等待额度」的那一刻，所有优先级比 T 低的任务，
若处于「排队中」或「等待额度」，转为「让路中」，记下「在给谁让路」（T 的编号）与让路开始的时刻。

**第二步（暂停）**：T 的重试时刻到了，调度器启动它，它**再次**因额度不足被打断。这说明光是停止低优先级任务的重试还不够，
正在跑的低优先级任务仍在消耗额度。此时调度器对所有正在执行的、优先级比 T 低的任务发出暂停：终止 agent 进程、保留会话，
转为「让路中」。没有可暂停的对象时什么都不做。

第二步至多执行一次（每个阻塞任务）：之后 T 再被打断，就只按重试间隔继续等。

**解除**：按[数据模型第 3.3 节](data-model.md)在终态清标记，暂停、停用或转等人工时重算。重新启动本身不清标记。对每个「让路中」的任务，
如果阻塞集合里已经没有比它优先级高的任务，它回到「排队中」（原本是从「等待额度」来的，回到「等待额度」，下次重试时刻不变）。

**重启**：进程启动时，阻塞集合按持久化的状态重建——恢复中断的执行并保留阻塞标记，纳入等待额度、重新排队和运行的有效阻塞任务；
然后对每个「让路中」的任务重新判断一次是否该解除。

**边界**：优先级相同的不互让；被让路的任务可以取消；手动点「继续」时先放回「排队中」，调度前再判断一次，
仍有阻塞任务比它高就再次转为「让路中」并写明原因（看板据此提示）。

让路的时间不计入「等待额度累计时长」，也不计入「低优先级最长等待」（FR-145）。实现上是把时长拆成两段分别累计：
`waitQuotaMS`（等待额度）与 `yieldMS`（让路），进入与离开状态时累加到对应的字段。

### 5. 额度不足的判定

调度器不解析 agent 的输出。判定依据是网关调用记录，链路如下：

1. 调度器为每次执行生成一个执行标识（`runID`，随机 16 字节的十六进制）。
2. 执行器启动 agent 时设置环境变量 `ANTHROPIC_CUSTOM_HEADERS="X-TGW-Task-Run: <runID>"`
   （Anthropic SDK 的标准变量）。**已实测成立**（research 第 7.1 节，T101）：每个请求都带出，子 agent 的请求也带，多行写法（同时带多个请求头）也支持。
   Codex 用它自己的配置项（`model_providers.<名>.env_http_headers`，指向一个环境变量名；research 第 2.1 节，T102 已实测），
   翻译表见第 8 节。Codex 的请求走网关的 `/v1/responses`（第 12 节），那个端点同样在 `parseMeta` 里读这个请求头。
3. 网关在 `parseMeta` 里读 `X-TGW-Task-Run`，写进调用记录的新列 `calls.task_run_id`。
4. agent 进程退出后，调度器按 `runID` 查这次执行的调用记录，按下表判定。

| 这次执行的调用记录 | 判定 | 依据 |
| --- | --- | --- |
| 最后一条模型调用是 `rejected_threshold` | 额度不足（Key 阈值） | FR-119 第 1 项 |
| 最后一条模型调用是 `unavailable` | 额度不足（无可用上游） | FR-119 第 3 项 |
| 最后一条模型调用是 `failed`，且它的全部 attempt 都是 `rate_limited` 或 `quota_exhausted` | 额度不足（上游配额或限流） | FR-119 第 2 项 |
| 最后一条模型调用是 `failed`，含 `failure` 或 `credential_fail` 的 attempt | 其他失败 | 不是额度问题 |
| 最后一条模型调用成功，或这次执行没有任何调用记录 | 以 agent 报告的结果为准（见第 6 节） | agent 自己决定完成或失败 |

「最后一条模型调用」指推理端点（`/v1/messages`、`/v1/chat/completions`、`/v1/responses`）的调用里开始时间最晚的一条（`/v1/models` 不计）。
取最后一条而不是「有没有额度不足的记录」，是因为一次执行里可能先有被拒的调用、随后成功——规格边界情况写明以进程结束前
最后一条额度不足的信号为准，而「最后一条调用是额度不足」正是它的实现含义。

**为什么不用进程退出码判断额度不足**：research 的实测显示，Claude Code 被阈值拒绝时退出码为 1、`is_error` 为真，
但 `subtype` 仍是 `success`，输出文本里也没有稳定的机器可读标记。其他失败（代码写错）同样是退出码 1。两者无法靠退出码区分。

**不再需要降级方案**：T101 验证了请求头方案成立。原先备用的「会话标识 + 时间窗反查」不采用——实测还发现子 agent 请求的
`metadata.user_id` 里带的是**父会话**的标识，靠会话标识分不开父、子调用（research 第 7.1 节）。

**一个影响超时取值的实测事实**：agent 的上游如果发完流式事件后不终止响应体，Claude Code **不报错、也不结束**，而是一直等到空闲超时
（本机版本的 `idleDeadlineMs` 是 300 秒）。所以调度器不能只靠 agent 自己退出，最长运行时长（FR-122）必须真正起作用；
假 agent（T109）与假上游在模拟流时要发结束块，否则集成测试会误判。

### 6. 失败的分类与自动重试

一次执行结束，调度器按下面的顺序判定结果：

```text
被调度器终止（暂停、取消、让路）    → 按终止原因迁移
超过最长运行时长                   → 其他失败（超时）
退出码非 0，按第 5 节判定为额度不足  → 任务「等待额度」，记下次重试时刻
其余                              → 看 agent 是否报告完成（下表）
```

**agent 是否报告完成**（规格 Assumptions「agent 的成败不能只看进程退出码」）。T102 实测到 Codex 在配置错误时
（例如 `wire_api` 写了不支持的值）**退出码是 0** 却没有 `turn.completed` 事件（research 第 8.3 节）；Claude Code 被阈值拒绝时
退出码为 1 但事件的 `subtype` 仍是 `success`（research 第 7.1 节）。两个 agent 的「退出码」与「完成」各缺一头，所以两者都要看：

| 退出码 | 输出流里 agent 自己的完成标志 | 判定 |
| --- | --- | --- |
| 0 | 有（Claude Code：`type: "result"` 且 `is_error` 为假；Codex：最后一行是 `turn.completed`） | 成功，任务「已完成」 |
| 0 | 没有，或明确是失败（`is_error` 为真、最后一行是 `turn.failed`） | 其他失败，`failure_reason` 写明「agent 没有报告完成」 |
| 非 0 | 任意 | 退出码非 0 一律不算成功（规格 US3）；额度不足的判定在前一步已完成，到这里都是其他失败 |

也就是说完成标志只用来拦「退出码 0 却没做成」这一种假成功，不会把非 0 退出码翻成成功。

「完成标志」由各 agent 的适配器从输出流里识别（第 8 节）；适配器识别不出任何标志时（输出格式随版本变了）退回只看退出码，
并在执行记录上标明「未能从输出确认完成」。假 agent（T109）按脚本决定给不给完成标志，两种都要能模拟。

「其他失败」触发自动重试（FR-144）：任务的 `autoRetryCount` 为 0 时，把它置 1，任务立刻回到「排队中」（不占重试间隔），
下次执行时续接会话并在执行记录上标明是自动重试；`autoRetryCount` 已为 1 时任务转「失败」。
自动重试的那一次如果赶上额度不足，不消耗机会：`autoRetryCount` 保持原值（调度器在判定为额度不足时不改这个字段，
而是在**判定为其他失败且准备重试**时才递增）。

手动重试一个「失败」的任务时 `autoRetryCount` 清零。进程重启不改这个字段。

### 7. 持久化与重启恢复

任务状态在每次迁移时写入 SQLite（迁移与状态变更在同一个事务里），事件队列里的变更处理完一项就落盘一项。
进程正常退出时，调度器先终止所有 agent 进程、把「执行中」的任务标为「排队中」（保留会话标识），再关闭。

非正常退出（崩溃、断电）后启动：`task_runs` 里「开始已记、结束未记」的执行视为被重启打断，
补写结束原因为「进程重启」，对应任务回到「排队中」。这与 v0.1 启动时 `FailStaleCalls` 的做法一致。
然后按第 4 节重建阻塞集合并判断让路。

### 8. agent 扫描与启动

**扫描**（FR-101 到 FR-103）：对每个已知 agent 种类，查 PATH 与常见安装位置（Claude Code：`%APPDATA%\npm`、`~/.local/bin`；
Codex：`%APPDATA%\npm`、`/usr/local/bin`），对每个候选可执行文件做一次最小调用取版本号（`claude --version`、`codex --version`），
超时 5 秒。同名的多个候选取 PATH 顺序里第一个能运行的。只有配置目录没有可执行文件的不会被列出。
agent 种类登记在一张表里，新增一种 agent 就是加一行（名称、版本命令、候选位置、适配器），为后续的 Gemini CLI 等留出扩展点。

**启动**：每种 agent 一个适配器，负责把一次执行翻译成命令行与环境变量。Claude Code 的翻译（依据 research 的实测）：

| 用途 | 参数或环境变量 |
| --- | --- |
| 非交互单次执行 | `-p`，提示词经**标准输入**传入（不作为命令行位置参数，避免 Windows 下 `cmd.exe /c claude.cmd` 在首个换行符处截断多行提示词；写完后立即关闭标准输入 EOF，已实测完整保留全部内容） |
| 输出格式 | `--output-format stream-json --verbose`（逐行 JSON 事件，便于采集工具调用与结果；已实测：首个事件是 `system/init`，顶层字段 `session_id`，research 第 7.1 节） |
| 续接会话 | `--resume <session-id>`（首次执行不带；`-p` 下保留上下文已实测） |
| 跳过权限确认 | `--dangerously-skip-permissions` |
| 隔离配置 | `CLAUDE_CONFIG_DIR` 指向 `data/agents/<agent名>/config`（已实测可用） |
| 指向 TGW | `ANTHROPIC_BASE_URL=http://127.0.0.1:<port>`、`ANTHROPIC_AUTH_TOKEN=<对外 Key>`（已实测可用） |
| 执行标识 | `ANTHROPIC_CUSTOM_HEADERS=X-TGW-Task-Run: <runID>`（已实测：每个请求都带出，子 agent 的请求也带；多行写法可同时带多个请求头。research 第 7.1 节） |
| 父 agent 的模型 | `ANTHROPIC_MODEL=<主配置组的模型名>`（同时设 `ANTHROPIC_DEFAULT_OPUS_MODEL` 等同名，避免按档位回落） |
| 子 agent 的模型 | `CLAUDE_CODE_SUBAGENT_MODEL=<子 agent 配置组的模型名>`；未配置子 agent 配置时不设（已实测：子 agent 请求的 `model` 是这个名字，父 agent 的仍是主配置组的模型名，research 第 7.1 节） |
| 工作目录 | 进程的当前目录设为任务的工作目录 |

会话标识从输出流的第一个 `system/init` 事件里取（顶层字段 `session_id`，已实测），记在任务上，供 `--resume` 使用。
对外 Key 经环境变量进入子进程，不出现在命令行里（命令行可能被其他进程看到），也不写进 agent 的配置文件。

**子 agent 在输出流里的样子**（已实测，research 第 7.1 节）：本机版本里派生工具叫 **`Agent`**（不是旧文档里的 `Task`），
所以默认提示词与用户文档用 `Agent` 这个名字。子 agent 的请求上多一个请求头 `x-claude-code-agent-id`，父 agent 的请求没有；
网关不依赖它（一条调用走哪一档看 `calls.token_group_id`），但排查问题时可以用它核对父子调用。

**父、子两档如何交给 agent（FR-146）**：agent 只有一个对外 Key，Key 同时绑定两档的 token group。父 agent 与子 agent 在同一个进程里、
共用同一组环境变量，所以**不可能给子 agent 另一个 Key**；能让它们走到不同组的是模型名——v0.1 的网关先按模型名找 token group，
再检查 Key 是否绑定了这个组（data-model.md 2.2b）。所以适配器只做两件事：把主配置组的模型名放进父 agent 用的变量，
把子 agent 配置组的模型名放进子 agent 用的变量。一条调用走了哪一档，看调用记录的 `token_group_id`，不需要额外的标识。
这一点已实测成立（research 第 7.1 节）：设置 `CLAUDE_CODE_SUBAGENT_MODEL` 后子 agent 请求的 `model` 换成了另一个名字，
父、子请求的 `Authorization` 是同一个 Key。
**Codex 没有对应的子 agent 模型配置**（research 第 8.3 节：它的 `multi_agent_v1` 工具与模型选择不在 v0.2 能控制的范围），
所以 Codex 的 agent 不能设置子 agent 配置——接口返回 `422`，`code = subagent_unsupported`（contracts/dashboard-api.md 2.4），
看板按 agent 的 `kind` 灰掉这一档（规格 Assumptions）。

**Codex 的翻译**（依据 research 第 2.1、8 节的实测，codex-cli 0.166.0）。全部配置经 `-c key=value` 传入，值按 TOML 解析，
**不写 `config.toml`、不落盘**；Key 只出现在环境变量里：

| 用途 | 参数或环境变量 |
| --- | --- |
| 非交互单次执行 | `exec --skip-git-repo-check --json -c … -`，提示词经**标准输入**传入（用 `-` 从标准输入读提示词，避免 Windows 下 `cmd.exe /c codex.cmd` 在换行符处截断多行提示词；子进程标准输入在写完后立即关闭 EOF，不会挂住） |
| 输出格式 | `--json`（逐行 JSON 事件；第一行是 `{"type":"thread.started","thread_id":"<UUID>"}`） |
| 续接会话 | `exec resume --skip-git-repo-check --json -c … <thread_id> -`（首次执行不带 `resume`；提示词同样经标准输入传入；`thread_id` 不变已实测） |
| 跳过权限确认 | `-c approval_policy="never"` |
| 不加沙箱 | `-c sandbox_mode="danger-full-access"` |
| 允许在 Git 仓库外运行 | `--skip-git-repo-check`（任务的工作目录未必是仓库） |
| 隔离配置 | `CODEX_HOME` 指向 `data/agents/<agent名>/config`（已实测：里面只会多出 `config.toml` 的 `[projects.'…'] trust_level` 一项，没有 `auth.json`） |
| 选定 provider 与模型 | `-c model_provider="tgw"`、`-c model="<主配置组的模型名>"` |
| 指向 TGW | `-c model_providers.tgw.name="TGW"`、`-c model_providers.tgw.base_url="http://127.0.0.1:<port>/v1"`（Codex 自己在后面接 `/responses`）、`-c model_providers.tgw.wire_api="responses"`、`-c model_providers.tgw.requires_openai_auth=false` |
| 凭据 | `-c model_providers.tgw.env_key="TGW_AGENT_KEY"` 加环境变量 `TGW_AGENT_KEY=<对外 Key>`（`env_key` 的值是**环境变量的名字**；请求头是 `Authorization: Bearer <它的值>`） |
| 执行标识 | `-c model_providers.tgw.env_http_headers={"X-TGW-Task-Run"="TGW_AGENT_RUN_ID"}` 加环境变量 `TGW_AGENT_RUN_ID=<runID>`（同样是环境变量的名字；已实测每个请求都带出） |
| 不让 Codex 自己重试 | `-c model_providers.tgw.stream_max_retries=0`、`-c model_providers.tgw.request_max_retries=0`（默认分别是 5 与 4；实测设 0 后遇到 429 只发 1 个请求就以 `turn.failed` 结束——重试由调度器按重试间隔统一掌握） |
| 工作目录 | `-C <目录>`，并把进程的当前目录也设为它 |

会话标识从输出流第一行的 `thread.started.thread_id` 取，记在任务上，供 `exec resume` 使用。

**怎么判断 Codex 这次执行成没成**（research 第 8.3 节，四条都已实测）：

1. `--json` 的事件流里**会有 `type: "error"` 的条目而执行其实是成功的**——模型不在 Codex 内嵌的模型目录里时，它每次都发一条
   「Model metadata for `X` not found. Defaulting to fallback metadata」。所以**不能按「有没有 error 条目」判成败**。
2. 看最后一行：`turn.completed` 是成功，`turn.failed` 是失败。
3. 配置错误时**退出码是 0**，也没有 `turn.completed`——按第 6 节的表判为其他失败。
4. 上游发完流式事件后不终止响应体时，Codex 以 `turn.failed` 结束（`stream disconnected before completion: idle timeout waiting for SSE`），
   不像 Claude Code 那样挂住；默认的空闲超时是 300 秒（`stream_idle_timeout_ms`）。

适配器据此实现：逐行解析输出，记下第一行的会话标识与最后一行的类型；`type: "error"` 的条目原样留在输出里供人查看，
不当成失败信号。调试需要时可以加 `-c model_catalog_json="<文件>"` 消除第 1 条的提示（文件的字段见 research 第 8.5 节），
v0.2 不默认提供。

**凭据为什么走环境变量而不是 `--settings`**：`--settings` 需要写一个 JSON 文件，Key 会落盘；环境变量只存在于子进程的内存里。
任务详情里「实际发给 agent 的提示词」不包含环境变量，但为防万一仍对 Key 的格式做一次掩码替换（FR-130）。

### 9. 默认提示词

发给 agent 的提示词在任务受理时生成并固定下来（之后改模板不影响已受理的任务，FR-129）：

```text
<默认无人值守说明（模板，可在设置页修改）>

## 任务

<使用者的任务描述>

## 规格文档

请严格按照 <规格文档绝对路径> 完成任务。
```

默认模板的全文写在 data-model.md 第 9 节，覆盖 FR-128 要求的全部要点；模板里的 `{{subagent}}` 占位符在 agent 配置了子 agent 配置时展开为
子 agent 指示（交给子 agent 做简单工作、做完后父 agent 必须自己检查），没有配置时展开为空（FR-128）。
`--no-spec` 提交的任务省略第三段，并在任务上标记「无规格文档」。

### 10. 命令行

同一个可执行文件：`tgw`（无参数）启动服务，`tgw task <子命令>` 是命令行。

```text
tgw task submit [任务描述] [--cwd DIR] [--priority high|medium|low] [--agent NAME]
                        [--spec PATH] [--no-spec] [--prompt-file PATH] [--follow]
tgw task list [--status ST] [--priority P] [--agent NAME]
tgw task show <编号> [--tail N]
tgw task cancel <编号>
tgw task retry <编号>
```

命令行通过 `http://127.0.0.1:<port>/api/...` 访问运行中的 TGW。端口这样取得：命令行用与服务相同的规则解析数据目录
（`--data-dir`、环境变量 `TGW_DATA_DIR`、默认 `./data`），以只读方式打开同一个 SQLite，读出 `settings` 表里的 `listen`。
v0.1 的监听地址本来就持久化在这张表里，所以不需要新增任何文件；启动时用 `TGW_LISTEN` 覆盖了端口的场合，
命令行也接受同名环境变量（或 `--url`）显式指定，覆盖从数据库读到的值。
连不上时命令行明确报错并提示先启动 TGW（FR-110），不静默失败。
`--follow` 用 v0.1 已有的 SSE 流（`/api/stream`）等任务到达终态，按结果退出；Ctrl+C 只断开跟随。
完整的参数、输出格式与退出码见 contracts/cli.md。

### 11. 安全

- 对外 Key 的明文只在 agent 启用时展示一次（与 v0.1 创建 Key 的做法一致），此后看板只显示掩码。
- 启用 agent 必须勾选「我了解 agent 将跳过权限确认运行」的确认（FR-107），未确认的不启用。
- agent 输出在写入数据库前做一次 Key 格式的掩码替换（`sk-tgw-` 开头的串），防止 agent 自己把环境变量打印出来。
- 工作目录必须是本机存在的目录；看板上只能从最近使用过的目录里选或手填路径，不提供目录树浏览（FR-138）。
- 换组只改 Key 绑定哪些 token group，不换 Key、不动密文，所以不需要处理旧 Key 的失效（FR-146）。每个写操作后保持不变式：Key 绑定的组恰好等于 `agent_tiers` 各行 `token_group_id` 的集合。

### 12. 网关的 Responses 入站端点

**为什么要有**：Codex 只讲 OpenAI 的 Responses API（`wire_api` 只有 `responses` 一个取值，research 第 2.1 节），
而 v0.1 的网关只有 `/v1/chat/completions` 与 `/v1/messages`。用户已于 2026-12-12 决定在 v0.2 新增 `POST /v1/responses`（规格 FR-147、FR-148）。
接口约定见 `contracts/gateway-responses.md`。

**改动为什么小**：v0.1 的 `serve` 只在三个地方用到入站协议——`pick`（同协议优先）、`forward`（转换）、`WriteError`（错误体）。
鉴权、按模型名找 token group、Key 阈值、上游阈值、成员切换、健康判定、调用记录都不看入站协议，新增一种入站协议时原样复用。
TGW 的上游只有 openai 与 anthropic 两种，所以 Responses 入站**一定经过协议转换**，永远不会走同协议直通的分支。

**协议枚举**：`model.Protocol` 加一个取值 `ProtocolResponses = "responses"`，表示「入站是 OpenAI Responses」。
它**只是入站协议，不能当上游协议**：`Protocol.Valid()` 现在只被 `store/upstreams.go` 用来校验上游协议，
改成只认 openai 与 anthropic，`responses` 被拒绝（否则看板上能建出一个没法调用的上游）。前端同理——
`Protocol` 类型拆成两层：入站协议（三个取值，调用日志用）与上游协议（两个取值，上游页的下拉框用它生成，不能出现 `responses`）。

**逐处的改法**（文件与函数以 v0.1 的代码为准）：

| 位置 | 现状 | 改法 |
| --- | --- | --- |
| `gateway.go` `ServeHTTP` | 两个推理路径 | 加 `POST /v1/responses` → `serve(w, r, model.ProtocolResponses)`；非 POST 时 `WriteError` 也用 Responses 格式 |
| `convert.go` `format()` | anthropic → `claude`，其余 → `openai` | 加 `responses` → `sdk.FormatOpenAIResponse`。转换库里 `openai-response → openai/claude` 的请求、流式、非流式三个方向的转换器都已注册（research 第 8.4 节实测） |
| `protocol/errors.go` `WriteError` | Anthropic 与 OpenAI 两种错误体 | 加第三种：`{"error":{"type":…,"code":…,"message":…,"param":null}}`，`type`/`code` 沿用 `e.OpenAI` 里的值（与 OpenAI 方向相同——Responses 的错误体就是这种形状）。响应头（`Retry-After` 等可重试提示、`x-should-retry`）不变 |
| `protocol/errors.go` `WriteStreamError` | Anthropic 发 `event: error`，OpenAI 发裸 `data:` 段 | Responses 发一帧 `event: error` + `data: {"type":"error","code":"server_error","message":"…","param":null}`，不发 `response.completed` |
| `forward.go` `relay.write` | 看 `"message_stop"`（Anthropic）或 `[DONE]`（OpenAI）判结束 | Responses 看 `response.completed`（结束标记按入站协议取，三种各一个） |
| `forward.go` `relay.ensureEnd` | 缺结束事件时补 `message_stop` 或 `[DONE]` | Responses **不补**。原因见下 |
| `forward.go` `forward` 第 119 行 | 上游拒绝 `stream_options` 时，用**原始入站请求体**调 `rewriteBody` 去掉注入再发一次 | Responses 入站时原始请求体是另一种协议，`rewriteBody` 会把错误的字段改坏（现有代码对 Responses 入站一定会走错：它拿原始体重新生成请求，等于把转换结果丢掉）。改成对**已转换的请求** `sent` 操作：解析 JSON、删掉 `stream_options` 键、重新序列化，不重新转换。**实现时发现这条重试路径从 v0.1 起就不可达**：`exchange` 对调用方错误写完 400 响应就置 `final`，而重试的条件第一个就是 `!final`；v0.1 契约第 5 节写的也是「不再重试」。按契约 `gateway-responses.md` 2.3 定为：跨协议时重发（请求体整个是 TGW 构造的），同协议直通保持 v0.1 的「400 原样返回」 |
| `gateway.go` `parseMeta` | 会话标识取 `x-session-id` → `metadata.user_id` → `user` | Responses 请求体没有前两者；`user` 字段在 Responses 里有别的含义，不能沿用。Responses 入站时取 `session-id` 请求头，没有再取请求体的 `prompt_cache_key`（两者 Codex 都发，值相同，research 第 8.2 节） |
| `gateway.go` `parseMeta` 的模型与流 | 读 `model`、`stream` | Responses 请求体也是顶层 `model` 与 `stream`，不用改 |

**结束标记为什么是 `response.completed`，以及为什么不补**：实测（research 第 8.4 节与本节的补充探测）转换器在上游流**完整**时
最后一个事件恒为 `response.completed`；上游流**缺结束事件**时（Anthropic 少了 `message_delta`/`message_stop`、OpenAI 少了 `finish_reason`/`[DONE]`）
转换器**不会**自己造出 `response.completed`，最后一个事件停在 `output_text.delta` 或 `output_item.done`。
这正好符合现有的判定：`Watch` 观察的是**上游**的流，`SawFinish`/`SawDone` 仍按上游协议判定；两者都没有就走「流不完整」
→ `WriteStreamError`，调用方收到错误帧而不是一个伪造的完成。所以 `ensureEnd` 对 Responses 什么都不做——
`response.completed` 里带着完整输出与用量，网关没有能力凭空补一个，补了反而是假的。

**实现时纠正的一处前提**：上面说「`SawFinish` 按上游协议判定」对 OpenAI 上游原本不成立——`observeOpenAI` 只要数据段里有
`choices` 就置 `SawFinish`，不看 `finish_reason`。上游发出第一段内容后就断开时，最后一个数据段也带 `choices`，流被判成完整的：
调用方拿到一个没有 `response.completed` 的流，调用记录却是 `success`（T170 的 (d) 测出来的）。已改为只认非空的 `finish_reason`。
Anthropic 上游一直是对的（`SawFinish` 只在 `message_delta`）。v0.1 的两个入站端点在这条路径上有 `ensureEnd` 兜底，调用方看到的是
补上的结束事件而不是错误，所以此前没有暴露；收紧后 OpenAI 上游中途断开、入站是 OpenAI/Anthropic 的调用会多出一帧流内错误，
这本来就是 v0.1 契约 4.4 约定的行为。

**前奏与提交时机**：转换器在上游第一个事件（`message_start` 或首个 `chat.completion.chunk`）到达时就一口气产出
`response.created`、`response.in_progress`、`response.output_item.added`、`response.content_part.added` 四个事件，之后才是内容。
这四个是**前奏**，网关在首个内容事件之前不提交（现有逻辑：`Watch` 判定的 `EventContent` 仍是上游的内容事件，与入站协议无关），
所以「首个内容之前上游出错 → 仍可切换成员」的行为对 Responses 原样成立。前奏共约 1 KB，远低于 `maxPending`（1 MB）。

**转换器不输出上游的流内错误事件**：实测 Anthropic 上游在 `message_start` 之后发 `event: error`，转换器的输出里只有
`response.created` 与 `response.in_progress`，**没有错误帧**（OpenAI 上游的流内错误没有单独测，但它走的是同一段代码路径）。
这不是问题——`relay.event` 里 `Watch.Observe` **先于**转换执行，看到错误事件就走 `upstreamError`：未提交时交给编排循环切换成员，
已提交时由 `WriteStreamError` 发 Responses 格式的错误帧。集成测试要把 OpenAI 上游的流内错误也覆盖到（`data: {"error":…}` 紧跟首个数据段之后）。

**用量**：`Watch` 与 `ExtractUsage` 读的是上游协议的响应，不用改。实测转换后的 `response.completed` 里 `response.usage` 的
`input_tokens`/`output_tokens`/`total_tokens` 与上游样本一致（两种上游都是；样本是 v0.1 留下的固定流，`message_start` 带输入用量、
`message_delta` 带输出用量）。OpenAI 上游 → Anthropic 方向那个「用量恒为 0」的已知损失在 Responses 方向没有出现，
所以不需要类似 `patchDeltaUsage` 的补丁；集成测试里对两种上游各断言一次调用记录的 `input_tokens`/`output_tokens` 非空。

**模型名**：流式输出里转换器已经用入站请求的 `model`（token group 的模型名）；非流式输出里仍是上游的模型名，
现有的 `renameModel`（`forward.go:204`）会把它换掉，两条路径都已覆盖。`renameModel` 是整段字节替换，
`response.completed` 里回带的 `tools` 定义若恰好含上游模型名字符串也会被替换——实际不会发生（工具定义里不出现模型名），不特殊处理。

**转换库的两个行为，记入已知限制、不改**：(1) 转 Anthropic 时 `max_tokens` 被补成 `32000`（Responses 请求没有这个字段，
转换器取的默认值）；上游模型的上限低于它时由上游拒绝，按「调用方请求错误」原样返回。(2) 非流式的 Responses 响应会把请求里的
`tools` 定义原样回带（Codex 的工具描述约 19 KB），流式的 `response.completed` 里也回带。这是库的行为，Codex 能正常消费。

**会话粘滞**：`parseMeta` 取到的会话标识喂给 `pick` 做会话粘滞（同会话尽量同一成员）。Responses 入站的标识来自
`session-id` 请求头或 `prompt_cache_key`，Codex 两者都发且值相同（research 第 8.2 节），所以 Codex 的续接请求会粘在同一成员上，
与 Claude Code 的行为对等。

**假上游与测试**：`tools/fakeupstream` **不改**——Responses 入站的测试里它扮演的仍是上游（OpenAI 或 Anthropic 协议）。
测试分三层：`internal/convert` 用 Codex 的真实请求体加上 v0.1 留下的固定流样本做 golden 样本（两个上游方向 × 纯文本与工具调用），
并用 `openai-go` 官方 SDK 的 Responses 流解析器消费转换结果（与 T054 的做法相同，字段拼错自家的断言看不出来）；
`internal/protocol` 测三种错误体与结束标记；集成测试起真实转发链路，覆盖两种上游、流式与非流式、四种 TGW 错误（401、404、429、503）、
上游中途断开、`stream_options` 被拒后的重试。

**真实 Codex 的端到端验证**（规格 SC-117）要等端点做出来才能跑，放在 Phase 8（T163），需要消耗真实额度，做之前征得用户同意。

## 风险与开放问题

| 风险 | 影响 | 应对 |
| --- | --- | --- |
| Claude Code 升级后行为变化：`ANTHROPIC_CUSTOM_HEADERS` 不再随请求带出、`CLAUDE_CODE_SUBAGENT_MODEL` 不再生效、`system/init` 事件改了字段名 | 分别导致：额度判定无法按执行标识关联调用记录；子 agent 配置失效；续接失败 | 这三项在 2.1.325 上已实测成立（research 第 7.1 节）。适配器的单元测试把实测的样例事件固定下来；`X-TGW-Task-Run` 取不到时调用记录的 `task_run_id` 为空、调度器退回以进程退出码为准；会话标识取不到时续接从头开始并记录（FR-123） |
| Codex 升级后行为变化：`-c` 配置键改名、`wire_api` 多出取值、`--json` 事件结构变化、`env_http_headers` 不再生效 | Codex 适配器失效：连不上 TGW、续接失败、执行标识带不出 | 适配器的单元测试把 0.166.0 上实测的配置组合与样例事件固定下来（research 第 8 节）；`thread.started` 取不到时续接从头开始（同 Claude Code）；执行标识带不出时同上退回退出码。真实 Codex 的冒烟（T163）是最后一道验证 |
| **agent 退出码 0 却没做成**：Codex 配置错误时退出码 0、没有 `turn.completed`；Claude Code 被阈值拒绝时 `subtype` 仍是 `success` | 任务被记成「已完成」，实际什么都没做——无人值守场景下这是最坏的错误 | 两个信号都要看（第 6 节）：退出码 0 且输出流里有 agent 自己的完成标志才算成功。假 agent 两种情形都能模拟，集成测试覆盖；适配器识别不出标志时标明「未能从输出确认完成」 |
| **转换库的 Responses 转换保真度**（`openai-response → openai/claude`）：工具调用往返、多轮 `function_call_output`、`reasoning` 与 `include` 字段、`store: false` 的语义 | Codex 经 TGW 时工具调用对不上、上下文丢失，或某些请求被上游拒绝 | 已验证的：请求侧用 Codex 的真实请求体（65 KB、8 个工具含 `namespace` 类型与 `developer` 角色）转换后不丢东西；响应侧两种上游 × 纯文本/工具调用的流与非流式都成功、用量正确（research 第 8.4 节）。**没验证的**：多轮工具往返的完整链路、`reasoning.encrypted_content` 的处理、真实上游——这些只能在端点做出来后由真实 Codex 验证（SC-117，T163）。转换库钉死 v8.1.15，Responses 方向加 golden 样本，升级时重跑 |
| 一-Key 两档下阈值只能按 Key 生效 | 一档的用量打满 Key 的阈值时，另一档的调用也被拒 | 这是 v0.1 阈值属主只有上游与 Key 决定的，v0.2 不扩展；如实写进规格 Assumptions 与用户文档，agent 页的阈值提示说明「两档共用」 |
| agent 的输出格式随版本变化（事件字段改名） | 会话标识取不到，续接失败 | 适配器对事件解析做容错：取不到会话标识时任务仍可执行，只是续接会从头开始并记录这一事实（FR-123） |
| 终止 agent 进程后子进程残留（agent 启动的 shell、测试进程） | 占用资源，或继续消耗额度 | 按平台用进程组/job object 终止整棵进程树；在假 agent 里启动一个长 sleep 的子进程来验证 |
| 使用者自己也在用同一个 agent（同一个可执行文件） | 不冲突：TGW 启动的执行用独立的 `CLAUDE_CONFIG_DIR` 与注入的环境变量，使用者自己的登录状态与会话不受影响 | 已在 research 中实测；写进用户文档 |
| 让路规则在多个阻塞任务、优先级反复修改时出现状态不一致 | 低优先级任务该恢复时没恢复 | 让路判断写成纯函数（输入：全部任务的状态与优先级；输出：每个任务应有的状态），每次变更后整体重算，而不是增量修改；用表驱动的单元测试覆盖场景组合 |
| 数千个任务时调度循环变慢 | 状态变化超过 5 秒才可见 | 挑选时只扫描非终态任务并按「进入排队时间」建索引；调度器单次决策目标 10 毫秒 |

## Complexity Tracking

无宪章违规项。

有两项需要说明：

1. 命令行是 v0.1 没有的入口。本计划把它实现为看板接口的另一个客户端，而不是新的后门，
   所以不违反「看板是唯一的查看与操作入口」——理由见宪章检查第 V 条下方的说明。
2. 网关新增入站协议 `responses`（第 12 节）是对 v0.1 转发路径的一次扩展。它没有改动鉴权、阈值、选路、切换与健康判定
   （这些都不看入站协议），只多了一个路由分支、一个转换格式映射、一种错误体和一个结束标记；
   上游协议的取值不变。宪章第 II 条「故障切换对调用方透明」与第 III 条「上架与下架只依据证据」不受影响。

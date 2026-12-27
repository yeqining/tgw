# 数据模型：长任务调度平台

**Date**: 2026-12-12 | **Spec**: [spec.md](spec.md) | **Plan**: [plan.md](plan.md) | **接口**: [contracts/](contracts/)

本文定义 v0.2 新增的实体、字段与状态迁移。v0.1 的实体（上游、token group、对外 Key、阈值、调用记录）见
`specs/001-token-gateway/data-model.md`，本篇只写 v0.2 对它的唯一一处改动（`calls` 表加一列）。
时间一律是 Unix 毫秒；布尔在 SQLite 里存 0/1；可空的整数列存 NULL。

## 1. 约定

- **任务 Task**：一次交给 agent 的完整工作。到达终态后不再变化，除非使用者手动重试。
- **执行 Run**：为一个任务启动一次 agent 进程。每次执行有独有的 `run_id`，它随该进程的每个模型请求进入网关。
- **会话 Session**：agent 自己维护的上下文，用 `session_id` 标识。同一个任务的多次执行尽量续接同一个会话。
- **阻塞任务**：因额度不足触发让路且当前仍在阻塞集合的任务。它是否仍在阻塞由标记 `quota_blocked` 表示，精确定义见第 3.3 节。
- **优先级**：`high`、`medium`、`low` 三档，序号 3、2、1。
- **有效优先级**：任务自己的优先级；除非它在 `queued` 上连续等待的时长（不含让路）超过 `low_max_wait_ms` 且自己的优先级是 `low`，此时有效优先级为 `medium`（FR-116）。

## 2. 实体与字段

### 2.1 settings 里新增的调度设置

复用 v0.1 的 `settings` 表（`key`、`value` 两列），v0.2 新增一个键 `schedule`，值为一个 JSON 对象：

| 字段 | 类型 | 默认 | 取值范围 | 对应规格 |
| --- | --- | --- | --- | --- |
| `maxConcurrent` | 整数 | 3 | ≥ 1 | FR-113 |
| `retryIntervalMs` | 整数 | 1 800 000（30 分钟） | ≥ 60 000 | FR-121 |
| `quotaWaitMaxMs` | 整数 | 43 200 000（12 小时） | ≥ `retryIntervalMs` × 2 | FR-124 |
| `lowMaxWaitMs` | 整数 | 3 600 000（1 小时） | ≥ 0 | FR-116 |
| `workdirExclusive` | 布尔 | true | — | 边界情况 |
| `promptTemplate` | 字符串 | 第 9 节的默认模板 | 非空 | FR-129 |
| `scanPaths` | 字符串数组 | 内置的常见安装位置 | — | FR-103 |
| `pauseAll` | 布尔 | false | — | FR-118 |

`promptTemplate` 与 `scanPaths` 体量较大或因别的理由需要单独存放时，可以拆成独立的键（`schedule_prompt`、`schedule_scan`），
但对使用者而言它们同属调度设置；具体拆不拆由实现决定，接口层始终作为一个对象呈现。

### 2.2 agent_profiles（agent 定义）

| 列 | 类型 | 说明 |
| --- | --- | --- |
| `id` | 整数，主键 | |
| `kind` | 文本 | agent 种类：`claude-code`、`codex` |
| `name` | 文本，唯一 | 使用者看到的名字，默认取种类名 |
| `exe_path` | 文本 | 可执行文件的绝对路径 |
| `version` | 文本 | 最近一次扫描取得的版本 |
| `enabled` | 0/1 | 是否启用（FR-104） |
| `unattended_ack` | 0/1 | 使用者是否已确认无人值守的风险（FR-107）；为 0 时不能启用 |
| `cmd_template` | 文本 | 启动命令行模板，默认由适配器给出 |
| `max_run_ms` | 整数，可空 | 单次执行的最长运行时长；空表示不限 |
| `max_concurrent` | 整数，可空 | 该 agent 的并发上限；空表示只受全局上限约束 |
| `key_id` | 整数，可空 | 该 agent 的对外 Key（`issued_keys.id`）；启用时创建。**一个 agent 只有这一个 Key**，它同时绑定两档的 token group（见 2.2b） |
| `key_secret_ct`、`key_secret_nonce` | blob，可空 | 对外 Key 明文的密文（理由见第 7 节）；AAD 为 `"agent-key:" + id` |
| `base_url` | 文本 | 交给 agent 的接入地址（`http://127.0.0.1:<port>`） |
| `created_at`、`updated_at` | 整数 | |

对外 Key 的关联：一个 agent **一个** Key，存在 `agent_profiles.key_id` 与 `key_secret_*` 里；两档各绑定哪个 token group 存在下一节的 `agent_tiers` 里。

### 2.2b agent_tiers（agent 的两档配置：各绑定哪个 token group）

一个 agent 至多两行：`tier = 'main'`（主配置，父 agent 用）必有；`tier = 'subagent'`（子 agent 配置）可以没有。

| 列 | 类型 | 说明 |
| --- | --- | --- |
| `agent_id` | 整数 | 所属 agent |
| `tier` | 文本 | `main` 或 `subagent`；与 `agent_id` 合为主键 |
| `token_group_id` | 整数 | 这档使用的 token group（`token_groups.id`） |
| `created_at`、`updated_at` | 整数 | |

**一个 agent 一个 Key，Key 绑两个组，父、子靠模型名分流**。这是由两件事共同决定的：

1. 网关选组的方式（v0.1）：先按请求里的**模型名**找到 token group，再检查 Key 是否绑定了这个组（`GroupByModel` → `KeyAllowsGroup`）。
   模型名全局唯一，所以没有歧义。
2. 父 agent 与子 agent 在**同一个进程**里（子 agent 是 Claude Code 自己用 `Agent` 工具派生的），它们共用同一组环境变量，
   所以只能拿到同一个 Key。能让子 agent 走另一条路的是「让子 agent 用另一个模型名」——设置 `CLAUDE_CODE_SUBAGENT_MODEL` 后
   子 agent 请求的模型名换成该值、父 agent 的不变，已在本机 Claude Code 2.1.325 上实测成立（research 第 7.1 节）。

所以做法是：agent 的那一个 Key 同时绑定主配置和子 agent 配置的两个组；父 agent 用主配置那个组的模型名，子 agent 用子 agent 配置那个组的模型名。
两条路在网关里自然分开。**一条调用走的是哪一档，看 `calls.token_group_id`**（v0.1 已有的列，每次调用都记），不需要额外的标识。

**换组不换 Key**：修改某一档绑定的 token group 时，只是改这一行的 `token_group_id` 并更新 Key 的绑定（`key_groups`），
Key 本身不变，所以正在执行的任务不受影响，也不需要处理旧 Key 的失效。

**子 agent 配置为空**：没有 `tier = 'subagent'` 的行，Key 只绑主配置的组。此时子 agent 与父 agent 用同一个模型名、同一个组，
提示词里不出现关于子 agent 的指示（FR-128）。

**停用与删除**：停用 agent 时清除密文、吊销 Key（先由调度器暂停它的全部执行，见规格 FR-104），`agent_tiers` 的行保留以便重新启用时沿用；
再次启用时签发新 Key 并按保留的两行重新绑定。删除 agent 时吊销 Key 并删除两行。

### 2.3 tasks（任务）

| 列 | 类型 | 说明 |
| --- | --- | --- |
| `id` | 整数，主键 | 任务编号，命令行与看板都用它 |
| `title` | 文本 | 标题，默认取使用者提示词的第一行 |
| `cwd` | 文本 | 工作目录，规范化的绝对路径 |
| `priority` | 文本 | `high` / `medium` / `low`（FR-111） |
| `agent_id` | 整数，可空 | 指定的 agent；空表示默认 agent（第一个已启用的） |
| `user_prompt` | 文本 | 使用者的任务描述 |
| `full_prompt` | 文本 | 实际发给 agent 的完整提示词（受理时生成并固定，FR-130） |
| `spec_path` | 文本，可空 | 规格文档的绝对路径；`--no-spec` 时为空 |
| `spec_no_spec` | 0/1 | 是否用 `--no-spec` 跳过了规格引导（看板醒目提示） |
| `spec_modified_at` | 整数，可空 | 执行期间发现规格文档被修改的时刻 |
| `state` | 文本 | 第 3.1 节的状态 |
| `session_id` | 文本，可空 | agent 会话标识，供续接 |
| `queued_at` | 整数，可空 | 进入排队的时刻（公平性的起点；手动重试时重置） |
| `state_since` | 整数 | 进入当前状态的时刻 |
| `next_retry_at` | 整数，可空 | 下次重试时刻（`waiting_quota` 时有效） |
| `wait_quota_ms` | 整数 | 累计等待额度的时长（不含让路，FR-145） |
| `yield_ms` | 整数 | 累计让路的时长 |
| `yielding_to` | 整数，可空 | 正在给哪个任务让路（`tasks.id`）；`yielding` 时有效 |
| `yield_since` | 整数，可空 | 本次让路开始的时刻 |
| `yield_pause_done` | 0/1 | 阻塞任务是否已经执行过「暂停低优先级」这一步（第 3.3 节，至多一次） |
| `quota_blocked` | 0/1 | 本次额度阻塞是否尚未解除，跨重试运行保留，有效集合见第 3.3 节 |
| `resume_state` | 文本，可空 | 让路前的状态（`queued` 或 `waiting_quota`），让路解除时回到它 |
| `yield_ms_since_queue` | 整数 | 自当前 `queued_at` 起累计的让路时长；计算有效优先级时扣除（第 3.2 节），`queued_at` 重置时清零 |
| `auto_retry_count` | 整数 | 自动重试计数，0 或 1（FR-144） |
| `manual_retry_count` | 整数 | 手动重试的次数 |
| `failure_reason` | 文本，可空 | 失败原因 |
| `input_tokens`、`output_tokens` | 整数 | 累计用量（按执行的调用记录汇总） |
| `created_at` | 整数 | |

`state_since`、`wait_quota_ms`、`yield_ms` 三者配合计算时长：任务离开 `waiting_quota` 时把「现在 − `state_since`」加到 `wait_quota_ms`，
离开 `yielding` 时加到 `yield_ms`。展示「已等待多久」时用 `wait_quota_ms`（在 `waiting_quota` 中再加上「现在 − `state_since`」）。

### 2.4 task_runs（执行）

| 列 | 类型 | 说明 |
| --- | --- | --- |
| `run_id` | 文本，主键 | 执行标识，随机 16 字节的十六进制；随请求进入网关 |
| `task_id` | 整数 | 所属任务 |
| `seq` | 整数 | 该任务的第几次执行，从 1 起 |
| `is_auto_retry` | 0/1 | 是否为自动重试 |
| `resumed` | 0/1 | 是否续接了会话 |
| `started_at` | 整数 | |
| `finished_at` | 整数，可空 | 空表示尚未结束（重启后据此找出被打断的执行） |
| `end_reason` | 文本，可空 | `success`、`quota`、`agent_failed`、`timeout`、`paused`、`yielded`、`cancelled`、`restart` |
| `exit_code` | 整数，可空 | 进程退出码；被信号终止时为空 |
| `quota_kind` | 文本，可空 | 额度不足的细分：`key_threshold`、`no_upstream`、`upstream_quota` |
| `input_tokens`、`output_tokens` | 整数，可空 | 本次执行的用量 |
| `output_tail` | 文本 | agent 输出的最后若干行（默认 2000 行，FR-139） |

### 2.5 task_events（任务事件）

与 v0.1 的 `events` 表同构，但独立成表：`id`、`task_id`、`at`、`from_state`、`to_state`、`reason`（文本）、
`source`。任务详情里的「状态变化历史」读这张表。

`source` 记这次迁移是谁触发的，三个取值：
`user`（使用者的操作：提交之外的暂停、继续、重试、取消、改优先级）、
`restart`（进程重启：正常退出时的回排队，与非正常退出后启动时的恢复——它不是重试，见 3.1）、
`auto`（其余全部：调度器启动执行、额度不足、自动重试、到点重试、让路及其解除、等待上限到期、提交受理）。
看板显示为「人工」「重启」「自动」三类。另有一种不改状态的事件（例如「会话已丢失，重新开始」），
它的 `from_state` 与 `to_state` 相同，`source` 为 `auto`。

### 2.6 calls 表的改动（v0.1 的唯一改动）

新增一列 `task_run_id TEXT`，默认 NULL，并建索引 `idx_calls_task_run ON calls (task_run_id)`。
网关从请求头 `X-TGW-Task-Run` 读出后写入；不是由调度器发起的调用（使用者自己用 Key、主动探测）这一列为 NULL。
迁移文件为 `004_tasks.sql` 的一部分，对旧数据不回填（旧调用早于 v0.2，没有对应的执行）。

## 3. 状态迁移

### 3.1 任务的状态

`queued`（排队中）、`running`（执行中）、`waiting_quota`（等待额度）、`yielding`（让路中）、`paused`（已暂停）、
`done`（已完成）、`failed`（失败）、`cancelled`（已取消）。终态是 `done`、`failed`、`cancelled`。

| 当前 | 触发 | 之后 | 附带效果 | 规格 |
| --- | --- | --- | --- | --- |
| （新提交） | 提交被受理 | `queued` | `queued_at = 现在`；生成并固定 `full_prompt` | FR-109 |
| `queued` | 调度器选中它，且执行位与 agent、工作目录约束都满足 | `running` | 新建一条 `task_runs`；生成 `run_id`，保留 `quota_blocked`，有 `session_id` 则按恢复规则续接 | FR-113、FR-123 |
| `running` | agent 进程退出码为 0，且输出流里 agent 报告了完成（第 4 节） | `done` | 执行的 `end_reason = success` | — |
| `running` | 进程非 0 退出，按第 4 节判定为额度不足 | `waiting_quota` | `end_reason = quota`；`next_retry_at = 现在 + retryIntervalMs`；触发让路判断（3.3） | FR-119、FR-120 |
| `running` | 超过 agent 的 `max_run_ms` | 按「其他失败」处理 | 终止进程；`end_reason = timeout` | 边界情况 |
| `running` | 其他失败，且 `auto_retry_count = 0` | `queued` | `auto_retry_count = 1`；下次执行 `is_auto_retry = 1` | FR-144 |
| `running` | 其他失败，且 `auto_retry_count = 1` | `failed` | `failure_reason` 写退出码与输出末尾 | FR-144 |
| `running` | 正常退出时被调度器终止，或非正常退出后启动时被发现仍在执行（第 5 节） | `queued` | **不是重试**：`auto_retry_count` 保持不变、不受它的约束；`queued_at` 不变；执行记录写 `end_reason = restart`；保留 `session_id`。事件的 `source = restart` | FR-126 |
| `running` | 使用者暂停 | `paused` | 终止进程；`end_reason = paused`；保留 `session_id` | FR-117 |
| `queued` | 使用者暂停 | `paused` | 没有进程可终止；`queued_at`、`quota_blocked` 保持不变 | FR-117 |
| `waiting_quota` | 使用者暂停 | `paused` | 累加 `wait_quota_ms`；**`next_retry_at` 清空**（已暂停的任务没有「下次重试」）；`quota_blocked` 保持不变 | FR-117 |
| `yielding` | 使用者暂停 | `paused` | 累加 `yield_ms`；清空 `yielding_to`、`yield_since`；`quota_blocked` 保持不变。这是使用者压过了让路规则：之后点「继续」时让路规则仍生效的话，它再次转为 `yielding`（下一行 `paused → queued` 与 3.3 节） | FR-117、FR-143 |
| `running` | 使用者取消 | `cancelled` | 终止进程；`end_reason = cancelled` | FR-117 |
| `running` | 被阻塞任务暂停（让路的第二步） | `yielding` | 终止进程；`end_reason = yielded`；`yielding_to`、`yield_since` | FR-141 |
| `waiting_quota` | 到达 `next_retry_at`，重新参与调度 | `queued` | 把这段时长累加进 `wait_quota_ms`；`next_retry_at` 清空；若仍被更高优先级阻塞则转 `yielding`（见 3.3） | FR-121 |
| `waiting_quota` | `wait_quota_ms` 达到 `quotaWaitMaxMs` | `failed` | `failure_reason` 写「额度不足，已等待 N 小时」 | FR-124 |
| `waiting_quota` | 使用者点「立即重试」 | `queued` | 累加时长；`next_retry_at` 清空 | FR-125 |
| `waiting_quota` | 更高优先级任务触发让路 | `yielding` | `resume_state = waiting_quota`；`next_retry_at` 与 `quota_blocked` 保持不变 | FR-140 |
| `queued` | 更高优先级任务触发让路 | `yielding` | `resume_state = queued`；`quota_blocked` 保持不变（若它原本在阻塞集合里） | FR-140 |
| `waiting_quota` | 使用者取消 | `cancelled` | | US3 场景 9 |
| `yielding` | 让路解除，原本是 `queued` | `queued` | 把这段时长累加进 `yield_ms`；清空 `yielding_to`、`yield_since` | FR-142 |
| `yielding` | 让路解除，原本是 `waiting_quota` | `waiting_quota` | 累加 `yield_ms`；`next_retry_at` 不变；若已过时刻则下一次调度判断时转 `queued` | US3b 场景 15 |
| `yielding` | 使用者点「继续」 | `queued` | 累加 `yield_ms`；调度前重新判断让路，仍被阻塞则再次转 `yielding` 并记原因 | FR-143 |
| `yielding` | 使用者取消 | `cancelled` | | US3b 场景 10 |
| `paused` | 使用者点「继续」 | `queued` | `queued_at` 保持不变（不算新的尝试）；立即参与调度，**不等重试时刻**——与「立即重试」（FR-125）同一语义：使用者明确要它现在跑 | FR-117 |
| `paused` | 使用者取消 | `cancelled` | | |
| `failed` | 使用者点「重试」 | `queued` | `auto_retry_count = 0`；`manual_retry_count` 加 1；`queued_at = 现在` | FR-144 |
| `queued`、`waiting_quota`、`yielding` | 使用者取消 | `cancelled` | | FR-117 |
| `done`、`cancelled` | 使用者点「重试」 | 拒绝 | 不迁移 | US4 场景 7 |

**时长累加的规则**：任务每离开一个状态，就把「现在 − `state_since`」加到该状态对应的累计字段上
（`waiting_quota` → `wait_quota_ms`，`yielding` → `yield_ms`），然后 `state_since = 现在`。
这样累计值在任何时刻都可以加上「当前状态已持续的时长」得到展示值，且让路的时间永远不会进 `wait_quota_ms`。

**关于 `waiting_quota` → `queued`**：规格 FR-121 的表述是「进入等待的时刻 + 重试间隔之后重新参与调度」。
实现上把它拆成两步：到了时刻先从 `waiting_quota` 转 `queued`（由调度循环在每次唤醒时检查，不需要为每个任务设定时器），
然后在 `queued` 里按优先级与其他任务一起排序（US3 场景 4：不因到了时间而插队）。两步对使用者表现为一个状态变化，
看板的状态历史里记为 `waiting_quota → queued`，原因「重试时刻已到」。

### 3.2 公平性与有效优先级

`queued` 的任务按（有效优先级降序，`queued_at` 升序）排序。有效优先级在挑选时现算，不落盘：
`low` 且「现在 − `queued_at` − `yield_ms_since_queue`」> `lowMaxWaitMs` 时取 `medium`。
`yield_ms_since_queue` 在任务每次离开 `yielding` 时与 `yield_ms` 一起累加，在 `queued_at` 重置时清零，
这样「让路的时间不计入低优先级最长等待」（FR-116）才成立。

### 3.3 让路规则

让路判断是一个**纯函数**，每次任务状态或优先级变化后整体重算：

```text
输入：全部非终态任务（状态、优先级、quota_blocked、yield_pause_done）
输出：哪些任务应处于 yielding、各自 yielding_to 是谁
```

**阻塞集合** B = { t | t.quota_blocked = 1 且 t.state ∈ {waiting_quota, queued, running} 且其指定 agent 未被停用 }。

进入 `waiting_quota` 置 1，到期或立即重试、运行、重启恢复、失败自动重排均保留。执行终态清零，返工另起。手动暂停、停用与被更高优先级抢占期间不在 B，保留原标记，恢复时重算。006 的待批准、待回答、待核对（含预算和安全）清空本次额度阻塞及其升级标记，答复不恢复旧阻塞。重新因额度不足中断才开始新一轮让路。

重算要在分配下一执行位前达到稳定状态。被高优先级释放的中优先级任务若恢复后仍带标记，先恢复它的阻塞作用，再挑选低优先级任务。启动时保留标记是 FR-142 的要求，旧实现在此清零的偏差由 [T504a](../006-openworker-execution/tasks.md) 修正。

对每个非终态任务 x，令 H = { t ∈ B | 优先级(t) > 优先级(x) }（用任务自己的优先级比较，不用有效优先级；H 用严格大于，所以优先级相等的任务互不让路）：

1. H 非空：x **应**让路——无论 x 自己是不是阻塞任务。一个中优先级任务可以既在等待额度、又给高优先级的阻塞任务让路（US3b 场景 15）。
   `yielding_to` 取 H 中优先级最高、最早进入 `waiting_quota` 的那个（只用于展示）。
   - x 当前是 `queued` 或 `waiting_quota` → 转 `yielding`，`resume_state` 记下让路前的状态。
   - x 当前是 `running` → 见下方「暂停」（不是在这里直接暂停）。
   - x 当前是 `yielding` → 保持；若 `yielding_to` 变了则更新。
   - x 当前是 `paused` → 不动（使用者已经暂停了它，不替使用者改变决定）。
2. H 为空：x **不应**让路。x 当前是 `yielding` → 解除，回到 `resume_state`（按 3.1 的两行迁移回去）。

注意处于 `yielding` 的任务本身不在 B 里（其状态是 `yielding`），但它的 `quota_blocked` 仍为 1：
让路解除后它回到 `waiting_quota` 或 `queued` 时，就重新成为阻塞任务，可以继续阻塞比它低的任务。

**暂停（让路的第二步）**：只有在「阻塞任务 t 被调度器启动过、再次因额度不足被打断」这一事件上触发，而不是每次重算都触发。
事件发生时，若 `t.yield_pause_done = 0`，则对所有 `running` 且优先级低于 t 的任务执行 `running → yielding`
（终止进程、保留会话、`resume_state = queued`），然后 `t.yield_pause_done = 1`。没有可暂停的任务时同样置 1（表示这一步已经做过）。
`t.yield_pause_done` 随本次额度阻塞解除时清零，下次它再进入 `waiting_quota` 时重新来。

**为什么不在第一次被打断时就暂停**：这是用户确认的取舍（「先让路，再暂停」）。第一次被打断时只停止低优先级任务的重试与调度，
正在跑的不动；只有高优先级任务重试后仍被额度挡住，才说明正在跑的任务确实在挤占额度，这时才暂停它们。这样一次偶发的额度不足
不会无谓地打断正在推进的低优先级任务。

**解除**：阻塞任务到达终态或被取消后自动离开 B，下一次重算时 H 为空的 `yielding` 任务就回到 `resume_state`。
多个阻塞任务并存时（US3b 场景 7），只要 H 仍非空就让路持续。暂停与停用期间排除阻塞任务，不能基于停用 agent 的待调度任务永久阻塞无关队列。

**重启**：`quota_blocked`、`yielding_to`、`yield_pause_done` 都落盘。启动时先按第 5 节恢复中断的执行，
再跑一次让路重算：`yielding` 的任务若 H 已为空则解除；其余保持。

**改优先级**：任务的优先级被修改后立即重算（US3b 场景 14、16）。阻塞任务被改成更低优先级后，
原本给它让路的任务可能不再需要让路，重算会解除它们；但它若仍在 `waiting_quota`，`quota_blocked` 仍为 1，仍可能阻塞更低优先级的任务。

## 4. 一次执行的结果如何判定

调度器在 agent 进程退出后判定，依据是进程退出码、输出流里 agent 自己的完成标志，以及该次执行的调用记录（`calls.task_run_id = run_id`）。

「最后一条模型调用」= 该 `run_id` 下路径为 `/v1/messages`、`/v1/chat/completions` 或 `/v1/responses` 的调用里 `started_at` 最大的一条。

「agent 报告完成」由适配器从输出流里识别（规格 Assumptions「agent 的成败不能只看进程退出码」）：Claude Code 是 `type: "result"`
且 `is_error` 为假；Codex 是最后一行为 `turn.completed`。实测到两个反例：Codex 配置错误时退出码 0 却没有 `turn.completed`；
Claude Code 被阈值拒绝时退出码 1 而事件的 `subtype` 仍是 `success`。所以完成标志只用来拦「退出码 0 却没做成」这一种假成功，
不会把非 0 的退出码翻成成功。适配器识别不出任何标志时（输出格式随版本变了）退回只看退出码，执行记录上标明「未能从输出确认完成」。

**父、子 agent 的调用在同一次执行里**：子 agent 是 agent 进程自己派生的，不是 TGW 另起的一个执行，所以它们与父 agent 的调用
共用同一个 `task_run_id`，也共用同一个 `key_id`（一个 agent 一个 Key）。区别在 `token_group_id`——父 agent 的调用走主配置那个组，
子 agent 的走子 agent 配置那个组（2.2b）。上面的判定表不区分两者：不管最后一条被额度挡住的调用是哪一档发出的，这一次执行都算额度不足。
任务的累计 token 用量把两档加在一起；按档拆分的用量按 `token_group_id` 汇总，在 agent 页显示（规格 SC-116）。

| 顺序 | 条件 | 结论 | `end_reason` / `quota_kind` |
| --- | --- | --- | --- |
| 1 | 进程是被调度器终止的（暂停、取消、让路） | 按终止原因 | `paused` / `cancelled` / `yielded` |
| 2 | 超过 `max_run_ms` | 其他失败 | `timeout` |
| 3 | 退出码为 0，**且** agent 报告完成 | 成功 | `success` |
| 4 | 退出码非 0，最后一条模型调用 `outcome = rejected_threshold` | 额度不足 | `quota` / `key_threshold` |
| 5 | 退出码非 0，最后一条模型调用 `outcome = unavailable` | 额度不足 | `quota` / `no_upstream` |
| 6 | 退出码非 0，最后一条模型调用 `outcome = failed`，且它的全部 attempt 都是 `rate_limited` 或 `quota_exhausted` | 额度不足 | `quota` / `upstream_quota` |
| 7 | 其余 | 其他失败 | `agent_failed` |

规则 7 覆盖的情形：退出码为 0 但 agent 没有报告完成（Codex 配置错误；`failure_reason` 写「agent 没有报告完成」）、
agent 启动失败（没有调用记录）、代码写错或测试没过（调用都成功，agent 自己以非 0 退出）、
上游 5xx（`failed` 且含 `failure` attempt）、凭据失效（含 `credential_fail` attempt）。

attempt 的 outcome 取值见 v0.1 data-model.md 第 2.11 节（`success`、`failure`、`rate_limited`、`quota_exhausted`、
`credential_fail`、`model_not_found`、`caller_error`、`cancelled`、`midstream_failure`）。

**边界：额度不足与真实失败同时出现**：agent 在一次执行里可能先遇到工具报错、随后额度耗尽。
按「最后一条调用」判定即以最后的额度信号为准（规格边界情况），额度恢复后 agent 续接会话可以接着处理那个工具报错。

**为什么不在进程运行中实时判定**：调度器不在运行中轮询调用记录。agent 被额度拒绝后会自行退出
（research 的实测：Claude Code 不重试被拒请求，`x-should-retry: false` 时直接结束），所以等进程退出再判定足够，
并且避免了「agent 还在用别的方式推进，调度器却提前把它判为额度不足」的误判。

## 5. 持久化与重启恢复

每次状态迁移与对应的字段修改、`task_events` 的插入在**同一个 SQLite 事务**里完成。
调度器处理完事件队列里的一项变更就落盘一项，不批量攒。

**正常退出**：调度器收到关闭信号后，对每个 `running` 的任务终止 agent 进程，把任务置为 `queued`（保留 `session_id`），
执行记录写 `end_reason = restart`，然后关闭。这次迁移不是重试：`auto_retry_count` 不变，事件 `source = restart`（3.1）。

**非正常退出后启动**：

1. `task_runs` 里 `finished_at IS NULL` 的记录视为被打断的执行：补写 `finished_at = 现在`、`end_reason = restart`。
2. 这些执行所属的任务若 `state = running`，置为 `queued`（`queued_at` 不变）。`quota_blocked` 为 1 的任务保持——
   它们是「启动后被重启打断」的，仍然在阻塞集合里，重启后会被重新调度。
3. 跑一次让路重算（3.3）。`yielding` 的任务若已没有更高优先级的阻塞任务则解除。
4. `next_retry_at`、`wait_quota_ms`、`yield_ms`、`auto_retry_count` 都保持（FR-126；重启不消耗自动重试机会）。
   会话标识也保持：进程是被重启打断的，不是它自己退出的，旧会话仍然有效，下一次执行续接它（见下方「会话标识」）。
   这一条能成立的前提是标识**在进程退出之前就已经落库**——见下文「会话标识何时写入」。

**启动后必须由调度器自己跑第一轮调度**，不能等事件。调度循环空闲时阻塞着等事件，而上面这些恢复动作
（任务回到排队、等待额度的任务在关机期间已过重试时刻、让路解除）都**不产生事件**。不主动跑一轮的话，
它们要等到下一次提交或使用者的操作才被处理——重启后队列里只有它们时，就一直躺在库里不动。
同理，agent 进程启动失败后任务回到排队，也要立刻再跑一轮（本轮挑选用的是启动前的排队列表，不会重来）。

**会话标识何时算丢失**（FR-123 的「会话不可用」）：agent 在输出流里报告了会话标识，就以它为准（续接成功时标识可能已变）。
没有报告时分三种情形——
(a) 这次执行是带着旧标识续接的，且进程是**自己退出**的：续接没有成功，会话已丢失。清空任务上的标识，
下一次执行从头开始，写一条不改状态的事件「会话已丢失，重新开始」。
(b) 进程是**被调度器终止**的（暂停、让路、重启、超时）：不算丢失。输出流可能没来得及报标识，
旧会话仍然有效，保留它以便之后续接。
(c) 这次执行本来就不是续接：保持为空，什么都不记。

**会话标识何时写入**：输出流里**一取到就落库**，不等这次执行结束。原因是非正常退出：进程报出标识之后
TGW 可能被杀（崩溃、断电、被使用者结束进程），没有收尾流程；若标识只在收尾时才写，库里就仍是空的，
恢复后的执行只能从头开始，之前已做的工作全部丢掉——这与上面第 4 条「会话标识也保持」相悖。
取到之后再报出新的标识（续接成功时标识可能已变）同样立即覆盖。收尾时仍按上面的规则 (a)(b)(c) 处理，
与迁移、执行记录的结束在同一个事务里：解析器里最终的标识再写一次（幂等），或按 (a) 清空。

## 6. 校验规则（来自规格）

| 对象 | 规则 | 规格 |
| --- | --- | --- |
| `priority` | 必须是 `high`、`medium`、`low` 之一 | FR-111 |
| `cwd` | 必须是本机存在的目录；保存为规范化的绝对路径 | FR-110、FR-138 |
| `user_prompt` | 去除首尾空白后非空 | 边界情况 |
| `agent_id` | 提交时必须指向一个已启用的 agent；默认 agent 也必须存在 | FR-110 |
| `spec_path` | 默认必须存在（`specs/**/spec.md`）；多份且未指定时拒绝；`--no-spec` 可跳过 | FR-127 |
| `schedule.maxConcurrent` | ≥ 1 | FR-113 |
| `schedule.retryIntervalMs` | ≥ 60 000 | FR-121 |
| `schedule.quotaWaitMaxMs` | ≥ `retryIntervalMs` × 2；冲突时提示 | 边界情况 |
| `schedule.lowMaxWaitMs` | ≥ 0；0 表示关闭公平性提升 | FR-116 |
| `schedule.promptTemplate` | 非空 | FR-129 |
| `agent_profiles.max_concurrent` | 空或 ≥ 1 | FR-106 |
| `agent_profiles.max_run_ms` | 空或 ≥ 1 000 | FR-106 |
| `agent_profiles.enabled` | 为 1 时 `unattended_ack` 必须为 1、`key_id` 必须非空，且 `agent_tiers` 里必须有 `tier = 'main'` 的一行 | FR-107 |
| `agent_tiers.token_group_id` | 必须指向一个存在的 token group；同一 agent 的两档可以指向同一个组 | FR-105、FR-146 |
| `agent_profiles.key_id` | 必须指向一个 `active` 的对外 Key，且该 Key 绑定的组恰好等于该 agent `agent_tiers` 里各行的 `token_group_id`（不多不少） | FR-146 |

## 7. 对外 Key 的留存：对 v0.1 的一处必要扩展

**v0.1 的规则**：对外 Key 的明文只在创建时展示一次，数据库里只存指纹（宪章 I）。
这条规则的前提是「Key 交给外部的调用方使用，TGW 自己不需要再知道它」。

**v0.2 的新情况**：agent 用的 Key 是 TGW 替使用者创建的，TGW 自己要在每次启动 agent 进程时把明文交给它。
所以 TGW 必须能在之后重新拿到明文。这是使用方式的变化带来的必要扩展，不是对规则的疏忽。

**做法**：明文用主密钥 AES-256-GCM 加密后存在 `agent_profiles.key_secret_ct` 与 `key_secret_nonce`，
AAD 用 `UpstreamAAD` 同样的构造方式加一个 agent 专属的前缀（`"agent-key:" + id`），使这份密文不能被挪到别的 agent 上解密。
v0.1 的 `crypto.Seal` / `Open` 直接复用，不引入新的加密手段。

**边界（保持宪章 I 的精神）**：

- 密文只属于 agent 定义，与 `issued_keys` 里那条 Key 记录通过 `key_id` 对应；Key 被吊销或 agent 被停用后，密文随之作废（停用时清除）。
- 明文只在两个地方出现：签发时展示给使用者的那一次；启动 agent 进程时写入它的环境变量。不写日志、不进任务与执行记录、不进 agent 输出（输出落库前对 `sk-tgw-` 开头的串做掩码）。
- 看板永远只返回掩码；接口层没有任何途径读出明文。
- v0.2 不提供「让使用者把自己已有的 Key 指定给 agent」的功能：TGW 没有那个 Key 的明文，无法在启动 agent 时交给它。agent 的 Key 一律由 TGW 签发。
- **一个 agent 一个 Key，它可以绑两个组**：这是 v0.1 对外 Key 的正常用法（一个 Key 绑多个 token group，按模型名选组），不是新机制。
  父、子 agent 共用这个 Key 而走不同的组，靠的是模型名不同（2.2b）；一条调用属于哪一档由 `calls.token_group_id` 决定。

## 8. 保留与清理

- `task_runs.output_tail`：每个执行保留最后 2000 行（约 200 KB 以内），在写入时截断（FR-139）。
- 已到达终态的任务及其执行、事件：默认保留 30 天，随 v0.1 的日志保留期一起清理（复用 `log_retention_days`）。
  清理时按任务的 `created_at` 判断，而不是执行的 `finished_at`。
- `calls.task_run_id` 不影响 v0.1 的调用记录清理；任务被清理后这一列成为悬空标识，无害（不建外键）。

## 9. 默认提示词模板

`schedule.promptTemplate` 的默认值（FR-128 要求的全部要点都在其中；括号里的编号对应规格的要件）：

```text
【无人值守说明】
我现在已经休息了，不会再回复你的任何消息（1）。
从现在起，这个任务由你自主决策（2），不要向我提问，也不要等待我的确认（4）。
请严格按照规格文档来完成这个任务（3）。
你做的每一个操作都要仔细小心，先看清楚现状再动手（5）：
- 不使用会丢失已有工作的操作（例如强制重置、强制检出、清理未提交的改动）；
- 修改前先读懂已有的实现，改动要做到可以回归验证；
- 遇到不确定的地方，选择风险更小的做法，并把你的判断和理由写进工作记录。
{{subagent}}这个任务非常重要（6），请把它完整做完。
```

**`{{subagent}}` 占位符**按 agent 是否配置了子 agent 配置展开（FR-128、规格 US5 场景 5 到 7）：

- **配置了子 agent 配置**，展开为下面三行（末尾留一个空行，与下文隔开）：

  ```text
  【关于子 agent】
  简单、机械的工作（例如批量修改、跑测试、整理文件）交给子 agent 去做，这样更省额度；需要判断和决策的工作你自己做。
  子 agent 做完后，你必须自己检查它的结果再继续：确认它做的正是你要的、没有改坏别的地方。不检查就不要采信它的结论。
  ```

- **没有配置子 agent 配置**，展开为空（一个字符都不留）。此时模板里不出现任何关于子 agent 的字样，
  否则 agent 会徒劳地尝试派生子 agent。

使用者修改模板时可以保留或删除 `{{subagent}}`；删掉了就两种情况都不含子 agent 指示。模板里不写「子 agent 用哪个模型」——
那由 agent 的子 agent 配置决定，不是提示词的事。

任务受理时，最终的 `full_prompt` 为：

```text
<模板>

## 任务

<user_prompt>

## 规格文档

请严格按照这个规格文档完成任务：<spec_path 的绝对路径>
```

`--no-spec` 的任务没有最后一段。

## 任务验收扩展（2026-12-16）

[004](../004-task-acceptance/plan.md) 扩展。仅调度器的返工命令可将尚未通过验收的 done 任务送回 queued 并开启新一轮，原 retry 不变。前置未通过的排队任务不参与挑选与公平性提权。全部前置通过时重置排队计时。

## v0.4 受管执行增量

仅对 OpenWorker 使用[执行契约第 3 节](../006-openworker-execution/contracts/execution.md)细分运行结束原因、等待人工和安全恢复。任务的八个状态与 `task_runs.end_reason` 枚举保持不变。[新增表](../006-openworker-execution/data-model.md)与任务共用 SQLite 事务。

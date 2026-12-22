# 接口契约：v0.2 看板后端接口（任务、agent、调度设置）

**Date**: 2026-12-12 | **Spec**: [spec.md](../spec.md) | **Plan**: [plan.md](../plan.md) | **数据模型**: [data-model.md](../data-model.md)

本文只写 v0.2 新增的接口。基本约定、访问保护、错误格式、分页、实时变更的既有机制全部沿用
`specs/001-token-gateway/contracts/dashboard-api.md` 第 1、2、11 节，这里不重复。字段含义以 data-model.md 为准。

## 0. 写操作的语义：受理而非完成

任务的状态由调度器异步变更。本篇所有改变任务状态的写接口（提交、取消、暂停、继续、重试、改优先级）
都是把变更**递交**给调度器后立即返回：

- 返回码 `202`，响应体是该任务**此刻**的状态。绝大多数情况下它已经反映了这次操作（调度器在同一个进程里，
  通常在毫秒内处理完），但调用方不应依赖这一点。
- 调用方想确认最终状态，用 `GET` 再查一次，或订阅 `tasks.changed` 事件（第 6 节）。
- 递交本身被拒绝（任务不存在、当前状态不允许这个操作、校验不通过）时同步返回 4xx，不返回 202。

这样接口的响应时间不依赖调度器当时的忙碌程度（规格 FR-109 的 2 秒目标）。

## 1. 任务

| 方法与路径 | 说明 |
| --- | --- |
| `POST /api/tasks` | 提交任务（命令行与看板共用） |
| `GET /api/tasks` | 列表，支持筛选与分页 |
| `GET /api/tasks/{id}` | 任务详情（含执行列表、事件历史、最近输出） |
| `POST /api/tasks/spec/draft` | 看板会话内用指定组起草或修订。请求 `{groupId, requirement, constraints?, acceptance?, draft?, feedback?}`，文本字段为字符串，200 返回 `{content}`。不落盘，不创建任务。参数或组无效 422，无可用成员 503，推理失败或无有效正文 502，超时 504。 |
| `POST /api/tasks/spec/save` | 请求 `{cwd, title, content}`，在已有工作目录下新建规范。201 返回相对路径 `{specPath}`，参数或目录无效 422，目录冲突 409，写入失败 500。禁止指定目标文件或覆盖已有目录。 |
| `POST /api/tasks/{id}/cancel` | 取消 |
| `POST /api/tasks/{id}/pause` | 暂停 |
| `POST /api/tasks/{id}/resume` | 继续（对 `paused` 或 `yielding` 的任务） |
| `POST /api/tasks/{id}/retry` | 重试（对 `failed` 的任务）；对 `waiting_quota` 的任务等同「立即重试」 |
| `PATCH /api/tasks/{id}` | 修改优先级（目前只允许改 `priority`） |
| `GET /api/tasks/{id}/prompt` | 实际发给 agent 的完整提示词（Key 已掩码） |

### 1.1 提交任务

`POST /api/tasks` 的请求体：

```json
{
  "cwd": "D://code//demo",
  "prompt": "实现规格里的 FR-101 到 FR-103",
  "priority": "high",
  "agentId": 1,
  "specPath": "D://code//demo//specs//001-demo//spec.md",
  "noSpec": false,
  "title": "可选；默认取 prompt 的第一行"
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `cwd` | 是 | 工作目录，本机存在的目录；服务端规范化为绝对路径 |
| `prompt` | 是 | 任务描述，去除首尾空白后非空 |
| `priority` | 否 | `high` / `medium` / `low`，默认 `medium` |
| `agentId` | 否 | 指定的 agent；省略表示默认 agent（第一个已启用的） |
| `specPath` | 否 | 规格文档；省略时服务端在工作目录的 `specs/` 下找 `spec.md`，恰好一份则用它 |
| `noSpec` | 否 | 为 `true` 时跳过规格引导，任务标记「无规格文档」 |
| `title` | 否 | 展示用 |

被拒绝的情况（都是 `422`，`error.message` 里说明原因与下一步）：

| 情形 | `error.code` | 说明 |
| --- | --- | --- |
| 没有任何 agent 已启用 | `no_agent_enabled` | 提示先到 agent 页启用 |
| `agentId` 不存在或未启用 | `agent_unavailable` | 附带当前可用的 agent 列表 |
| `cwd` 不存在或不是目录 | `cwd_invalid` | |
| `prompt` 为空 | `prompt_empty` | |
| 没有规格文档且未带 `noSpec` | `spec_missing` | 附带该 agent 对应的 spec kit 生成指引 |
| 工作目录下有多份规格文档且未指定 `specPath` | `spec_ambiguous` | 附带候选列表 |

响应 `202`：

```json
{"id": 7, "state": "queued", "priority": "high", "agentId": 1, "specPath": "…", "createdAt": 0}
```

### 1.2 任务对象

```json
{
  "id": 7, "title": "", "cwd": "", "priority": "high",
  "effectivePriority": "high",
  "state": "queued",
  "stateSince": 0, "nextRetryAt": null,
  "waitQuotaMs": 0, "yieldMs": 0,
  "yieldingTo": null,
  "agent": {"id": 1, "name": "claude-code"},
  "specPath": "", "noSpec": false, "specModifiedAt": null,
  "sessionId": null,
  "autoRetryCount": 0, "manualRetryCount": 0,
  "failureReason": null,
  "inputTokens": 0, "outputTokens": 0,
  "createdAt": 0, "queuedAt": 0,
  "currentRun": {"runId": "", "seq": 1, "startedAt": 0, "isAutoRetry": false}
}
```

`state` 的取值见 data-model.md 第 3.1 节（`queued`、`running`、`waiting_quota`、`yielding`、`paused`、`done`、`failed`、`cancelled`）。
`effectivePriority` 由服务端现算（data-model.md 第 3.2 节），便于看板直接显示。
`currentRun` 只在 `running` 时非空。看板需要的「已运行或已等待的时长」由前端用 `waitQuotaMs`、`yieldMs`、`stateSince` 与当前时间算出。

### 1.3 列表

`GET /api/tasks?state&priority&agentId&cwd&q&page&pageSize&includeFinished`

- `state` 可重复（`state=queued&state=running`）；`priority`、`agentId` 同理。
- `includeFinished` 省略或为 `false` 时，不返回**到达终态超过 24 小时**的任务（规格 US4 场景 11）；为 `true` 时全部返回。
  **例外**：带了 `state` 筛选时不做这条隐藏，按筛选条件原样返回——`state=done` 就列出全部已完成的任务，不论多久以前完成。
  否则「查某个昨天完成的任务」会查不到。隐藏只针对不带 `state` 的默认列表，也就是看板打开时的那一屏。
- `state`、`priority` 里取值不合法的项被忽略，不报错：看板的筛选项是固定的一组，手写的 URL 里写错一个不该让整个列表失败。
  `agentId` 同理，解析不出正整数的项被忽略。
- **页面地址与接口地址**：看板页面的路径是 `/tasks/<任务编号>`，打开时自动弹出该任务的详情抽屉（命令行提交后打印的「查看详情」就是这个地址，
  见 [cli.md](cli.md) 4.1）。本接口 `GET /api/tasks` 与它无关；`/tasks/<编号>` 里编号不是正整数时按 `/tasks` 处理，不打开抽屉。
- `q` 对 `title` 与 `cwd` 做子串匹配。
- 排序固定：非终态在前（按有效优先级降序、`queuedAt` 升序），其后终态任务按到达终态的时间降序。
- 响应：`{"items": [任务对象…], "total": 0}`。列表里的任务对象不含 `currentRun` 以外的执行信息。

### 1.4 详情

`GET /api/tasks/{id}` 返回任务对象，另加：

```json
{
  "userPrompt": "", "fullPrompt": "",
  "runs": [
    {"runId": "", "seq": 1, "isAutoRetry": false, "resumed": false,
     "startedAt": 0, "finishedAt": null, "endReason": null, "exitCode": null,
     "quotaKind": null, "inputTokens": 0, "outputTokens": 0}
  ],
  "events": [
    {"at": 0, "fromState": "queued", "toState": "running", "reason": "", "source": "auto"}
  ],
  "outputTail": "最近一次执行的 agent 输出，最后 N 行"
}
```

`outputTail` 默认 200 行，用 `?tailLines=N` 调整（上限 2000）。`fullPrompt` 里的 Key 已掩码。
详情不包含 agent 与模型之间的完整请求与响应正文（规格 US4 场景 10）。
`runs` 与 `events` 恒为数组：刚受理、还没有任何执行记录的任务返回 `"runs": []`，**不是** `null`
（看板直接读 `runs.length`；实现此前在没有行时序列化成 `null`，打开一个尚未被执行的任务会让详情整页崩溃）。

`events[].source` 三个取值：`user`（人工）、`restart`（进程重启）、`auto`（自动），显示为「人工」「重启」「自动」
（data-model 2.5 节）。`restart` 的迁移不是重试，看板不要把它算进「自动重试」。
`fromState` 与 `toState` 相同的事件不改状态，只记录执行期间发生的事实（例如「会话已丢失，重新开始」），
同样出现在这个列表里。`runs[].endReason = restart` 表示这次执行被进程重启打断。

### 1.5 操作

| 操作 | 允许的当前状态 | 被拒绝时 |
| --- | --- | --- |
| `cancel` | 任何非终态 | 终态 → `409`，`code = already_finished` |
| `pause` | `queued`、`running`、`waiting_quota`、`yielding` | 其余 → `409` |
| `resume` | `paused`、`yielding` | 其余 → `409` |
| `retry` | `failed`、`waiting_quota` | `done`、`cancelled` → `409`，`code = not_retryable` |
| `PATCH priority` | 任何非终态 | 终态 → `409` |

`resume` 一个 `yielding` 的任务时，若让路规则仍然生效，它会在被调度前再次转为 `yielding`；
响应是递交时刻的状态，调用方应稍后重新查询（规格 FR-143）。看板据此提示「仍在给任务 #N 让路」。

`retry` 对 `waiting_quota` 的任务等同于「立即重试」：清空 `nextRetryAt`，立刻回到排队（规格 FR-125）。
对 `failed` 的任务：`autoRetryCount` 清零、`queuedAt` 重置、续接会话（规格 FR-144、US4 场景 6）。

## 2. agent

| 方法与路径 | 说明 |
| --- | --- |
| `POST /api/agents/scan` | 扫描本机；同步返回扫描结果（可能需要几秒） |
| `GET /api/agents` | 已登记的 agent 列表（含未启用的） |
| `POST /api/agents` | 把扫描结果里的一个登记进来（不启用） |
| `GET /api/agents/{id}` | 详情 |
| `PATCH /api/agents/{id}` | 修改名称、启动参数、并发上限、最长运行时长 |
| `POST /api/agents/{id}/enable` | 启用；请求体必须带 `ackUnattended: true` 与主配置的 `mainGroupId`；响应含 Key 明文（仅此一次） |
| `POST /api/agents/{id}/disable` | 停用；先暂停该 agent 正在执行的任务，吊销它的 Key |
| `PUT /api/agents/{id}/subagent` | 设置子 agent 配置（指定子 agent 用的 token group）；只改 Key 的绑定，不换 Key |
| `DELETE /api/agents/{id}/subagent` | 清除子 agent 配置；子 agent 回到使用主配置 |
| `PUT /api/agents/{id}/main-group` | 修改主配置的 token group；只改 Key 的绑定，不换 Key |
| `DELETE /api/agents/{id}` | 删除登记；已启用的需先停用；仍有非终态任务指定它时拒绝 |

### 2.1 扫描

`POST /api/agents/scan` 可带 `{"paths": ["…"]}` 覆盖本次扫描范围（默认用设置里的 `scanPaths` 加 PATH）。
响应：

```json
{"found": [{"kind": "claude-code", "name": "claude-code", "exePath": "…\\claude.exe", "version": "2.1.325"}],
 "registered": [1, 2]}
```

`found` 只包含通过了最小调用验证的候选（规格 FR-102）；同一个 agent 有多个候选时只列 PATH 顺序里第一个能运行的（FR-101）。
`registered` 是已登记的 agent 编号，便于前端标出「已登记」。扫描是同步的，每个候选的版本调用最多等 5 秒。

### 2.2 agent 对象

```json
{
  "id": 1, "kind": "claude-code", "name": "claude-code", "supportsSubagent": true,
  "exePath": "", "version": "",
  "enabled": true, "unattendedAck": true,
  "cmdTemplate": "", "maxRunMs": null, "maxConcurrent": null,
  "baseUrl": "http://127.0.0.1:8787",
  "key": {"id": 3, "name": "agent:claude-code", "hint": "sk-tgw-…a1b2", "status": "active"},
  "main":     {"groupId": 1, "groupLabel": "claude-opus-4-6", "modelName": "claude-opus-4-6",
               "usage": {"requests": 120, "inputTokens": 0, "outputTokens": 0}},
  "subagent": {"groupId": 2, "groupLabel": "claude-haiku-4-5", "modelName": "claude-haiku-4-5",
               "usage": {"requests": 830, "inputTokens": 0, "outputTokens": 0}},
  "runningCount": 1,
  "createdAt": 0, "updatedAt": 0
}
```

- **一个 agent 只有一个 `key`**（未启用的 agent 为 `null`）。`key.hint` 是掩码；接口没有任何途径读出 Key 明文（唯一例外是 `enable` 的响应，见 2.3）。
- `main` 是主配置（父 agent 用），已启用的 agent 总是有。`subagent` 是子 agent 配置，没有配置时为 `null`。
- token group 没有独立的名称（v0.1 起就只有 `modelName` 与备注，看板也一直用 `modelName` 当它的显示名）。`groupLabel` 是看板显示这一档用的标签，
  取值为该组的 `modelName`（全局唯一），所以它与 `modelName` 总是相等；单独给一个字段是为了让看板不必区分「组叫什么」和「这档用哪个模型」。
- `kind` 是 agent 的种类（`claude-code`、`codex`），`supportsSubagent` 由种类决定：不是每种 agent 都支持子 agent 配置。v0.2 只有 `claude-code` 支持，
  `codex` 的 `subagent` 恒为 `null`，对它调用 `PUT /api/agents/{id}/subagent` 返回 `422`，`code = subagent_unsupported`（见 2.4）。
- 每一档的 `groupId` 是它使用的 token group；`modelName` 是那个组的模型名——**父、子 agent 就是靠模型名不同而走到不同的组**（data-model.md 2.2b）。
  看板把它显示出来，是为了让使用者知道该给 agent 设哪个模型名；TGW 启动 agent 时会自己注入，使用者不需要手填。
- `usage` 是这一档的累计用量：该 agent 的 Key 下、`token_group_id` 等于这一档 `groupId` 的调用记录之和（父、子分开计，规格 SC-116）。
- `runningCount` 是该 agent 当前执行中的任务数，用于 agent 页显示并发占用（规格 FR-133）。

### 2.3 启用

`POST /api/agents/{id}/enable`，请求体：

```json
{"ackUnattended": true, "mainGroupId": 1}
```

- `ackUnattended` 不为 `true` → `422`，`code = unattended_ack_required`（规格 FR-107）。
- `mainGroupId` 缺省、不存在 → `422`，`code = group_invalid`，`error.message` 附带当前可用的 token group 列表（`error.groups`：编号 `id`、标签 `label`、模型名 `modelName`）。
  数据库里一个 token group 都没有时同样返回这个错误，并提示先到 token group 页建一个。
- 成功时创建对外 Key（名称 `agent:<name>`，**只绑 `mainGroupId` 这一个组**，复用 v0.1 的 Key 机制），把明文加密留存，
  写入 `agent_tiers` 的 `main` 行，置 `enabled = 1`。响应：

```json
{"id": 1, "enabled": true, "baseUrl": "http://127.0.0.1:8787",
 "keyPlaintext": "sk-tgw-…完整明文…", "keyHint": "sk-tgw-…a1b2"}
```

`keyPlaintext` 只在这一个响应里出现一次。看板展示它供使用者核对，不保存。使用者不需要把它填到任何地方——
TGW 启动 agent 时自己注入。

停用后再次启用会创建**新的** Key（旧的已吊销），避免已清除的明文被重新使用。两档绑定的组在停用后保留，重新启用时沿用（但 Key 是新的）。

### 2.4 子 agent 配置与换组

这三个操作都只改「哪一档用哪个 token group」和 Key 的绑定，**不换 Key**，所以正在执行的任务不受影响（它们手里的 Key 仍然有效）。

**设置子 agent 配置**：`PUT /api/agents/{id}/subagent`，请求体 `{"groupId": 2}`。只能对已启用的 agent 操作（否则 `409`，`code = agent_disabled`）。
`groupId` 不存在 → `422`，`code = group_invalid`；与主配置相同 → `409`，`code = group_unchanged`（两档用同一个组没有意义，等于没配）。
agent 的种类不支持子 agent 配置时（v0.2 只有 Claude Code 支持；Codex 没有指定子 agent 模型的配置项，规格 Assumptions）→ `422`，`code = subagent_unsupported`，
`error.message` 说明「这种 agent 不支持子 agent 配置」。看板对这样的 agent 灰掉这一档，正常操作不会碰到这个错误码，它是服务端的兜底。
成功时写入 `agent_tiers` 的 `subagent` 行，并把 `groupId` 加进该 agent Key 的绑定。响应：

```json
{"id": 1, "subagent": {"groupId": 2, "groupLabel": "claude-haiku-4-5", "modelName": "claude-haiku-4-5"}}
```

对已经有子 agent 配置的 agent 再调用一次，等于换组：更新这一行，并把 Key 绑定里的旧组换成新组（旧组若同时是主配置的组则保留）。

**清除子 agent 配置**：`DELETE /api/agents/{id}/subagent`。删除这一行；若子 agent 配置的组不是主配置的组，把它从 Key 的绑定里移除。
没有子 agent 配置时 `404`。清除后之后启动的执行里，子 agent 回到使用主配置的模型；提示词里不再出现子 agent 指示（FR-128）。

**换主配置的组**：`PUT /api/agents/{id}/main-group`，请求体 `{"groupId": 3}`。更新 `main` 行与 Key 的绑定（移除旧的主配置组，除非子 agent 配置还在用它；加上新组），
响应结构同启用但不含 `keyPlaintext`。`groupId` 不存在 → `422`；与当前相同 → `409`，`code = group_unchanged`；与子 agent 配置的组相同 → `409`，`code = group_unchanged` 的另一种情形，
`error.message` 说明「两档不能相同，请先清除或修改子 agent 配置」。

**不变式**：该 agent 的 Key 绑定的组，恰好等于它 `agent_tiers` 里各行 `token_group_id` 的集合（不多不少）。每个写操作完成后都要成立。

## 3. 调度设置

调度设置并入 v0.1 的设置接口（规格 FR-136：不另开页面）。

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/settings` | 响应新增 `schedule` 字段 |
| `PUT /api/settings` | 请求体可带 `schedule`；校验规则见 data-model.md 第 6 节 |

`schedule` 对象的字段与 data-model.md 第 2.1 节一致：`maxConcurrent`、`retryIntervalMs`、`quotaWaitMaxMs`、
`lowMaxWaitMs`、`workdirExclusive`、`promptTemplate`、`scanPaths`、`pauseAll`。

校验失败返回 `422`，`error.code` 为 `schedule_invalid`，`error.message` 说明是哪个字段、允许的范围。
`quotaWaitMaxMs` 小于 `retryIntervalMs` 的 2 倍时拒绝并提示（规格边界情况）。修改对之后启动的执行生效，不终止正在运行的（FR-113）。

`PUT` 沿用 v0.1 的整组保存语义：请求体里给了 `schedule` 就整体替换它，没给就保持不变。

## 4. 最近使用过的工作目录

看板上创建任务时只能从最近使用过的目录里选或手填路径（规格 FR-138）。

`GET /api/tasks/cwds` 返回最近 20 个出现过非终态或近 30 天任务的 `cwd`，按最近使用降序：
`{"items": ["D://code//demo", "D://code//TGW"]}`。不提供浏览目录树的接口。

## 5. 错误码汇总

| `error.code` | HTTP | 含义 |
| --- | --- | --- |
| `no_agent_enabled` | 422 | 没有已启用的 agent |
| `agent_unavailable` | 422 | 指定的 agent 不存在或未启用 |
| `cwd_invalid` | 422 | 工作目录不存在 |
| `prompt_empty` | 422 | 任务描述为空 |
| `spec_missing` | 422 | 没有规格文档且未跳过 |
| `spec_ambiguous` | 422 | 多份规格文档且未指定 |
| `unattended_ack_required` | 422 | 启用 agent 前必须确认无人值守的风险 |
| `group_invalid` | 422 | 启用 agent 时没有指定主配置的 token group，或指定的组不存在 |
| `subagent_unsupported` | 422 | 这种 agent 不支持子 agent 配置（v0.2 的 Codex） |
| `schedule_invalid` | 422 | 调度设置取值不合法 |
| `already_finished` | 409 | 对终态任务做取消或修改 |
| `not_retryable` | 409 | 对已完成或已取消的任务做重试 |
| `invalid_state` | 409 | 当前状态不允许这个操作（暂停、继续等） |
| `agent_in_use` | 409 | 仍有非终态任务指定这个 agent，不能删除 |
| `agent_enabled` | 409 | agent 已启用，需先停用才能删除 |
| `agent_disabled` | 409 | 对未启用的 agent 设置子 agent 配置 |
| `group_unchanged` | 409 | 指定的组与当前相同，或两档指定了同一个组 |
| `pending_decision_required` | 409 | 对有未处理待办的受管任务（v0.4 的 OpenWorker，待批准、待回答、待核对……）做普通的「继续」：待办要先处理，不能被跳过 |

其余错误码与状态码沿用 v0.1。

## 6. 实时变更（在 v0.1 的事件流上新增）

| 事件名 | 数据 | 前端的处理 |
| --- | --- | --- |
| `tasks.changed` | `{"taskIds": [7, 8]}` | 重新拉取这些任务；列表页重新拉取列表 |

任务每次状态迁移、优先级修改、执行结束、token 用量更新后发出；每秒合并一次（与 v0.1 的 `calls.changed` 相同）。
agent 的扫描、启用、停用、参数修改用 v0.1 已有的 `config.changed`（`type = "agent"`）；调度设置的修改用 `config.changed`（`type = "settings"`）。
规格 FR-134 要求的 5 秒内可见由「事件推送 + 收到即拉取」保证。

## 任务验收扩展（2026-12-16）

受管任务的提交、验收动作、详情与筛选以 [004 契约](../../004-task-acceptance/contracts/dashboard-api.md) 为准。保留八种执行状态，done 表示执行成功。验收通过独立计数。

## v0.4 受管执行

新增 `kind=openworker` 的自检、启用限制、提交策略、待办、事件和取消语义按 [006 执行契约第 5 节](../../006-openworker-execution/contracts/execution.md)。待办仍属 `paused`，普通继续返回 409。其他种类的旧请求和返回保持兼容，显式发送非空的受管策略给其他种类返回 422，避免误以为授权已生效。

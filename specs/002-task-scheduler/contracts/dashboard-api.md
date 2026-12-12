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
| `POST /api/agents/{id}/disable` | 停用；清除两档留存的 Key 密文，吊销两档的 Key |
| `PUT /api/agents/{id}/subagent` | 设置子 agent 配置；请求体带 `groupId`；响应含这一档的 Key 明文（仅此一次） |
| `DELETE /api/agents/{id}/subagent` | 清除子 agent 配置；吊销这一档的 Key，子 agent 回到使用主配置 |
| `PUT /api/agents/{id}/main-group` | 修改主配置绑定的 token group；签发新 Key、吊销旧的，响应含新 Key 明文（仅此一次） |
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
  "id": 1, "kind": "claude-code", "name": "claude-code",
  "exePath": "", "version": "",
  "enabled": true, "unattendedAck": true,
  "cmdTemplate": "", "maxRunMs": null, "maxConcurrent": null,
  "baseUrl": "http://127.0.0.1:8787",
  "main": {
    "groupId": 1, "groupName": "高档",
    "key": {"id": 3, "name": "agent:claude-code:main", "hint": "sk-tgw-…a1b2", "status": "active"},
    "usage": {"requests": 120, "inputTokens": 0, "outputTokens": 0}
  },
  "subagent": null,
  "runningCount": 1,
  "createdAt": 0, "updatedAt": 0
}
```

- `main` 是主配置（父 agent 用），总是存在（未启用的 agent 为 `null`）。
- `subagent` 是子 agent 配置；没有配置时为 `null`，结构与 `main` 相同。
- `key.hint` 是掩码；接口没有任何途径读出 Key 明文（唯一例外是签发 Key 的那几个响应，见 2.3、2.4）。
- `usage` 是这一档的累计用量，取该档 Key 的调用记录之和（父、子分开计，规格 SC-116）。
- `runningCount` 是该 agent 当前执行中的任务数，用于 agent 页显示并发占用（规格 FR-133）。

配置了 `subagent` 时它长这样：

```json
"subagent": {
  "groupId": 2, "groupName": "低档",
  "key": {"id": 4, "name": "agent:claude-code:subagent", "hint": "sk-tgw-…c3d4", "status": "active"},
  "usage": {"requests": 830, "inputTokens": 0, "outputTokens": 0}
}
```

### 2.3 启用

`POST /api/agents/{id}/enable`，请求体：

```json
{"ackUnattended": true, "mainGroupId": 1}
```

- `ackUnattended` 不为 `true` → `422`，`code = unattended_ack_required`（规格 FR-107）。
- `mainGroupId` 缺省、不存在 → `422`，`code = group_invalid`，`error.message` 附带当前可用的 token group 列表。
  数据库里一个 token group 都没有时同样返回这个错误，并提示先到 token group 页建一个。
- 成功时为主配置创建对外 Key（名称 `agent:<name>:main`，**只绑 `mainGroupId` 这一个组**，复用 v0.1 的 Key 机制），
  把明文加密留存，写入 `agent_tiers` 的 `main` 行，置 `enabled = 1`。响应：

```json
{"id": 1, "enabled": true, "baseUrl": "http://127.0.0.1:8787",
 "main": {"groupId": 1, "groupName": "高档", "keyPlaintext": "sk-tgw-…完整明文…", "keyHint": "sk-tgw-…a1b2"}}
```

`keyPlaintext` 只在这一个响应里出现一次。看板展示它供使用者核对，不保存。使用者不需要把它填到任何地方——
TGW 启动 agent 时自己注入。

停用后再次启用会创建**新的** Key（旧的保持吊销状态），避免已清除的明文被重新使用。子 agent 配置在停用时一并清除；
再次启用后需要重新设置（规格 US1 场景 11 的吊销语义同样适用于停用）。

### 2.4 子 agent 配置与换组

**设置子 agent 配置**：`PUT /api/agents/{id}/subagent`，请求体 `{"groupId": 2}`。只能对已启用的 agent 操作（否则 `409`，`code = agent_disabled`）。
`groupId` 可以与主配置相同。成功时为这一档创建对外 Key（名称 `agent:<name>:subagent`，只绑这一个组），响应：

```json
{"id": 1, "subagent": {"groupId": 2, "groupName": "低档", "keyPlaintext": "sk-tgw-…完整明文…", "keyHint": "sk-tgw-…c3d4"}}
```

对已经有子 agent 配置的 agent 再调用一次，等于换组：签发新 Key、吊销旧 Key（见下「换组」）。

**清除子 agent 配置**：`DELETE /api/agents/{id}/subagent`。吊销这一档的 Key、删除这一行。没有子 agent 配置时 `404`。
清除后之后启动的执行里，子 agent 回到使用主配置；提示词里不再出现子 agent 指示（FR-128）。

**换组**：`PUT /api/agents/{id}/main-group`，请求体 `{"groupId": 3}`。为主配置签发新 Key（只绑新组）、吊销旧 Key、更新 `main` 行，响应结构同启用。
`groupId` 与当前相同 → `409`，`code = group_unchanged`。

**为什么换组要换 Key**：`agent_tiers` 里的 Key 一律只绑一个 token group（data-model.md 2.2b），这样凭一条调用记录的 `key_id`
就能断定它走的是哪一档、哪个组。如果给旧 Key 换绑，调用记录里新旧两种走法会共用一个 `key_id`，父、子 agent 的用量就分不清了。

**对正在执行的任务**：以上操作都只影响**之后启动**的执行。正在运行的 agent 进程拿着的是启动时的 Key，换组或清除子 agent 配置后它需要继续用旧 Key 跑完。
但 v0.1 里 Key 一旦停用或吊销就立即被拒（FR-007：状态不是 `active` 就拒绝），正在跑的任务会因认证失败而中断——那会被判成「其他失败」并触发自动重试，白白浪费一次机会。
所以旧 Key **不立即吊销**，而是沿用 v0.1 已有的过期时间（FR-006）：把它的 `expiresAt` 设为「该 agent 当前所有执行结束后再加 10 分钟」的预计时刻，
到期之前它仍然可用，到期后鉴权自然拒绝。具体做法：

- 旧 Key 保持 `active`，`expiresAt = now + 宽限时长`。宽限时长取「该 agent 的 `maxRunMs`（为空则取 24 小时）」——这是正在跑的执行最晚结束的时刻。
- 该 agent 的所有执行结束、且已过 10 分钟后，由后台清理把旧 Key 正式吊销（`revoked`）。
- 宽限期间旧 Key 的调用记录仍记在旧 Key 上，用量不会丢；agent 页的「这一档用量」只算当前 Key，旧 Key 的用量并入显示（标注含已更换的 Key）。

这样既不打断正在跑的任务，也不会让换下来的 Key 长期有效。**停用 agent** 时不走宽限：停用的语义就是「不再让它跑」，
所以先由调度器终止该 agent 的全部执行（等同暂停，任务转「已暂停」），再吊销两档的 Key。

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
| `schedule_invalid` | 422 | 调度设置取值不合法 |
| `already_finished` | 409 | 对终态任务做取消或修改 |
| `not_retryable` | 409 | 对已完成或已取消的任务做重试 |
| `invalid_state` | 409 | 当前状态不允许这个操作（暂停、继续等） |
| `agent_in_use` | 409 | 仍有非终态任务指定这个 agent，不能删除 |
| `agent_enabled` | 409 | agent 已启用，需先停用才能删除 |
| `agent_disabled` | 409 | 对未启用的 agent 设置子 agent 配置 |
| `group_unchanged` | 409 | 换组时指定的组与当前相同 |

其余错误码与状态码沿用 v0.1。

## 6. 实时变更（在 v0.1 的事件流上新增）

| 事件名 | 数据 | 前端的处理 |
| --- | --- | --- |
| `tasks.changed` | `{"taskIds": [7, 8]}` | 重新拉取这些任务；列表页重新拉取列表 |

任务每次状态迁移、优先级修改、执行结束、token 用量更新后发出；每秒合并一次（与 v0.1 的 `calls.changed` 相同）。
agent 的扫描、启用、停用、参数修改用 v0.1 已有的 `config.changed`（`type = "agent"`）；调度设置的修改用 `config.changed`（`type = "settings"`）。
规格 FR-134 要求的 5 秒内可见由「事件推送 + 收到即拉取」保证。

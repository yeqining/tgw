# 接口契约：TGW 看板后端接口

**Date**: 2026-12-05 | **Spec**: [spec.md](../spec.md) | **Plan**: [plan.md](../plan.md) | **数据模型**: [data-model.md](../data-model.md)

看板是一个单页应用，通过本接口读写配置、查询调用记录与统计，并订阅实时变更。接口与网关端点在同一个端口上提供。字段含义以 data-model.md 为准，本文不重复定义。

## 1. 基本约定

- **根路径**：`/api`。请求与响应都是 JSON（`/api/stream` 除外）。
- **错误格式**：`{"error": {"code": "...", "message": "..."}}`。状态码：400 请求无法解析，401 缺少或错误的会话凭证，403 来源校验不通过，404 资源不存在，409 名称冲突，422 校验失败。
- **时间**：查询参数 `from`、`to` 用 Unix 毫秒；省略 `to` 表示到当前，省略 `from` 表示最近 24 小时。
- **分页**：`page`（从 1 开始）与 `pageSize`（默认 50，最大 500）；响应里带 `total`。

## 2. 访问保护（Spec FR-058）

| 机制 | 规则 |
| --- | --- |
| 会话凭证 | 每个进程启动时生成一个随机 token。页面通过 `GET /api/session` 取得后，所有写操作（`POST`、`PATCH`、`PUT`、`DELETE`）必须在请求头 `X-TGW-Session` 里带上它 |
| 来源校验 | 写操作若带 `Origin` 头，必须与本请求的 `Host` 同源；带 `Sec-Fetch-Site` 头且取值为 `cross-site` 时直接拒绝 |
| Host 校验 | `Host` 头的主机部分必须是 `localhost` 或 IP 字面量（可带任意端口），域名一律拒绝，用于防御 DNS 重绑定。监听在 `0.0.0.0` 时经由本机的任意地址访问都能通过 |
| 不发 CORS 响应头 | 任何响应都不带 `Access-Control-Allow-*`，其他网页无法读取响应内容 |

读操作也执行 Host 校验。监听地址不是回环地址时，这三项检查照常生效。

## 3. 会话与状态

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/session` | 返回 `{token, version, listenAddress, listenPort, isLoopback, restartRequired, listenOverridden}`。`listenAddress` 与 `listenPort` 是当前进程实际监听的地址；`listenOverridden` 为真表示它来自启动参数（见第 10 节），此时 `restartRequired` 恒为假 |
| `GET /api/health` | 进程存活探针，返回 `{"status":"ok"}`，不需要凭证 |

## 4. 总览与统计

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/overview?from&to` | 总览页数据 |
| `GET /api/stats/series?from&to&bucket&groupId` | 按时间桶的调用量序列；`bucket` 取 `hour` 或 `day`；`groupId` 可选 |

`overview` 的响应：

```json
{
  "range": {"from": 0, "to": 0},
  "totals": {
    "requests": 0, "success": 0, "failed": 0, "unavailable": 0,
    "rejectedAuth": 0, "rejectedThreshold": 0, "cancelled": 0,
    "switched": 0, "inputTokens": 0, "outputTokens": 0
  },
  "upstreams": {"serving": 0, "partial": 0, "ejected": 0, "pinnedOff": 0, "needsManual": 0},
  "models": [
    {"groupId": 0, "modelName": "", "requests": 0, "success": 0, "failed": 0,
     "switched": 0, "inputTokens": 0, "outputTokens": 0}
  ],
  "upstreamStats": [
    {"upstreamId": 0, "upstreamName": "", "requests": 0, "success": 0, "failed": 0,
     "avgDurationMs": null, "inputTokens": 0, "outputTokens": 0}
  ],
  "needsManual": [{"id": 0, "name": ""}]
}
```

`successRate` 由前端计算：`success / (success + failed + unavailable)`（`models` 与 `upstreamStats` 的 `failed` 已汇总全部失败类结果，按 `success / (success + failed)` 计算）。被拒绝与调用方取消的调用计入 `requests`，不计入成功率。`models` 中历史空模型名归一化为 `(模型列表)` 或 `(未指定模型)`；`upstreamStats` 从时间范围内的 `call_attempts` 按 `upstream_id` 聚合，按 `requests` 倒序排列（口径见 data-model.md 第 7 节）。

`stats/series` 返回 `[{bucketStart, requests, success, failed, switched}]`，其中 `failed` 统计 `failed`、`unavailable`、`midstream_failure` 三类结果；同桶内 `requests - success - failed` 为被拒绝、调用方取消或调用方错误的请求数。

`upstreams` 按第 5 节 `runtime.effectiveState` 的取值计数：`serving`、`partial`（部分可用）、`ejected`、`pinnedOff`；`needsManual` 是其中需要人工处理的上游数，与 `needsManual` 数组的长度相同。

## 5. 上游

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/upstreams` | 列表，每项带运行状态、所属 token group 与阈值用量 |
| `POST /api/upstreams` | 新增；请求体含 `credential` 明文，响应不返回明文 |
| `GET /api/upstreams/{id}` | 详情 |
| `PATCH /api/upstreams/{id}` | 修改；带 `credential` 字段时覆盖凭据 |
| `GET /api/upstreams/{id}/delete-impact` | 删除前查询受影响的对外 Key |
| `DELETE /api/upstreams/{id}?confirm=true` | 删除；不带 `confirm` 或仍有引用时拒绝 |
| `POST /api/upstreams/{id}/pin` | 人工下架 |
| `POST /api/upstreams/{id}/unpin` | 人工上架：解除人工下架，并把上游级与全部模型的自动状态重置为在架、清零各计数 |
| `POST /api/upstreams/{id}/relist` | 对「需人工处理」的上游解除标记并上架：上游级与全部模型的自动状态都重置为在架 |
| `POST /api/upstreams/{id}/probe` | 立即检测：对该上游模型列表里的每个模型各探测一次，同步返回逐个模型的结果 |
| `POST /api/upstreams/models` | 读取上游的模型列表，供「能提供的模型」下拉选择；只读，不写库、不改变上游状态、不记入调用记录 |
| `PATCH /api/upstreams/{id}` 的 `quotaRules` | 自定义配额耗尽规则随上游整体替换：提交完整的规则数组；规则的 `id` 为空表示新增 |

上游对象的字段：

```json
{
  "id": 1, "name": "", "baseUrl": "", "protocol": "openai|anthropic",
  "credentialHint": "…7f3a", "isSubscription": false,
  "models": ["model-a"], "connectTimeoutMs": null, "responseTimeoutMs": null, "note": "",
  "quotaRules": [{"id": 1, "name": "", "matchStatus": 429, "matchBodyKeyword": "",
                  "cooldownMs": null, "enabled": true}],
  "runtime": {
    "effectiveState": "serving|partial|ejected|pinned_off", "reason": "", "since": null,
    "recoverAt": null, "backoffUntil": null, "consecutiveFailures": 0,
    "consecutiveEjections": 0, "inRecovery": false, "needsManual": false,
    "lastRequestAt": null, "lastRequestOk": null, "lastRequestOutcome": null, "lastErrorHint": "",
    "models": [
      {"model": "model-a", "effectiveState": "serving|ejected|pinned_off", "reason": "",
       "since": null, "recoverAt": null, "nextTrialAt": null, "backoffUntil": null,
       "consecutiveFailures": 0, "consecutiveEjections": 0, "inRecovery": false,
       "needsManual": false, "lastErrorHint": ""}
    ]
  },
  "groups": [{"id": 1, "modelName": ""}],
  "thresholds": ["第 8 节的阈值对象，含用量"],
  "createdAt": 0, "updatedAt": 0
}
```

`runtime` 是上游级的汇总，`models` 逐个模型给出状态（2026-12-21 起健康判定按「上游 + 模型」进行，规格 FR-013、data-model.md 2.10 节）。

- `effectiveState`：人工下架是 `pinned_off`；整个上游因凭据失效或阈值达到上限被下架是 `ejected`，此时 `reason`、`since`、`recoverAt` 是上游级的。否则由各模型的状态汇总：全部可承接调用（在架且不在限流退避中）是 `serving`，部分可承接是 `partial`，没有任何模型可承接调用（全部下架，或其余都在限流退避中）是 `ejected`（`reason` 取最早下架的模型的原因，都在退避中时为空；2026-12-23 起退避中的模型不计入可承接调用的模型）。
- `partial` 与按模型汇总的 `ejected`：`since`、`recoverAt` 取不可用模型里最早的（退避中的模型贡献它的退避截止时刻）；`consecutiveFailures`、`consecutiveEjections` 取各模型的最大值；`backoffUntil` 是在架模型里最早的退避截止时刻。
- `inRecovery` 表示至少有一个模型处于恢复期；`needsManual` 表示上游级或至少一个模型需要人工处理。
- `models` 覆盖上游模型列表里的每一个模型，顺序与列表一致。上游被人工下架或整个上游被下架时，每个模型的 `effectiveState` 与 `reason` 跟随上游级。
- 模型级的 `nextTrialAt` 只在因配额耗尽下架时出现，是下一次放行试探的时刻；进程重启后到期的试探可以立即进行，此时为空。`lastErrorHint` 是该模型最近一次上游错误的一句话摘要。

`runtime` 里的最近请求结果由真实调用与主动探测共同更新（规格 FR-062），统计范围是该上游的全部模型：`lastRequestAt` 是该次请求的结束时刻，`lastRequestOk` 表示是否成功，`lastRequestOutcome` 是结果类别（取值同调用记录里每次尝试的 `outcome`）。调用方请求错误、调用方断开，以及因阈值达到上限而没有发出的请求不更新它。上游从未被请求过时三个字段都是 `null`。

新增上游的请求体：`name`、`baseUrl`、`protocol`、`credential`、`models` 必填，其余可选。修改时 `credential` 留空表示不修改；`connectTimeoutMs` 与 `responseTimeoutMs` 传 `0` 表示恢复全局默认。修改凭据或模型列表会清除 `needsManual` 并把该上游的全部模型重新上架（Spec 状态迁移表）。

`probe` 的响应：

```json
{"ok": true, "status": 200, "durationMs": 0, "inputTokens": 0, "outputTokens": 0, "errorHint": "",
 "results": [{"model": "model-a", "ok": true, "status": 200, "durationMs": 0,
              "inputTokens": 0, "outputTokens": 0, "errorHint": ""}]}
```

`results` 按上游模型列表的顺序逐个模型给出结果。外层字段是汇总：`ok` 为真表示每个模型都成功；`status` 在全部成功时是 200，否则是第一个不成功的模型的状态码；`durationMs` 与两个 token 数是各模型之和；`errorHint` 是第一个不成功的模型的错误摘要。上游的阈值已达到上限时探测不会发出：外层与尚未检测的模型都是 `ok` 为假、`status` 为 429，`errorHint` 说明原因。

`POST /api/upstreams/models` 的请求体：`baseUrl`、`protocol`、`credential`、`upstreamId` 都可选。新增上游时由表单给出 `baseUrl`、`protocol` 与 `credential`。编辑已有上游时给 `upstreamId`，接口地址、协议与凭据取已保存的值；表单里改过地址或协议时以表单为准，但此时**不会**把已保存的凭据发往新的地址，需要重新填写 `credential`。请求方法是 `GET /v1/models`（接口地址以版本段结尾时是 `/models`），鉴权头与转发推理请求时一致。响应：`{"models": ["glm-4.5-air", "glm-4.6"]}`，已去重并按字母顺序排序。读取失败返回 `422 invalid`，提示里说明上游返回的状态码或连接失败的原因，不含凭据明文；`upstreamId` 不存在返回 `404 not_found`。

**接口地址怎么拼**（`baseUrl`）：它是厂商的 API 根地址，TGW 在后面接上协议端点。

- 地址不以版本段结尾（例如 `https://api.openai.com`、`https://api.anthropic.com`、`https://api.deepseek.com/anthropic`）：接 `/v1/chat/completions` 或 `/v1/messages`。
- 地址以版本段结尾（`v1`、`v4`、`v1beta` 这类，例如 `https://open.bigmodel.cn/api/paas/v4`、`https://dashscope.aliyuncs.com/compatible-mode/v1`）：各家把兼容端点放在自己的版本路径下，只接 `/chat/completions` 或 `/messages`。

对同一家上游，带不带末尾的 `/v1` 得到同一个地址。

## 6. token group

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/groups` | 列表，每项带成员及其运行状态。可选 `selectable=true` 时仅返回当前至少有一个成员可参与选路的组，供看板辅助编写 SPEC 使用。调用时仍重新选路并检查阈值。 |
| `POST /api/groups` | 新增 |
| `GET /api/groups/{id}` | 详情，含调用量、成功率、平均耗时、P95 耗时、切换次数 |
| `PATCH /api/groups/{id}` | 修改模型名、备注、成员 |
| `GET /api/groups/{id}/delete-impact` | 删除前查询受影响的对外 Key |
| `DELETE /api/groups/{id}?confirm=true` | 删除 |

```json
{
  "id": 1, "modelName": "", "note": "",
  "members": [{"upstreamId": 1, "upstreamName": "", "upstreamModel": "", "weight": 1,
               "effectiveState": "serving", "reason": null}],
  "keyCount": 1, "createdAt": 0, "updatedAt": 0
}
```

成员里 `upstreamModel` 不在该上游的模型列表里时返回 422。同一个上游可以作为多条成员出现（各用一个模型，FR-002）；两条成员的 `upstreamId` 与 `upstreamModel` 都相同时返回 422。因此看板不能只用 `upstreamId` 区分成员行。

成员的 `effectiveState` 与 `reason` 按成员（上游 + 模型）给出：上游被人工下架，或整个上游因凭据失效、阈值达到上限被下架时，它的每条成员都是相应的状态与原因；否则是该模型自己的状态——`serving`，或 `ejected` 与该模型的下架原因（`failure`、`quota_exhausted`、`model_not_found`）。同一上游的两条成员因此可以一条在架、一条下架。

## 7. 对外 Key

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/keys` | 列表，只有掩码 |
| `POST /api/keys` | 创建；响应里带一次性的 `key` 明文 |
| `GET /api/keys/{id}`、`PATCH /api/keys/{id}` | 详情、修改名称、绑定与阈值 |
| `POST /api/keys/{id}/disable`、`/enable`、`/revoke` | 停用、启用、吊销 |

```json
{
  "id": 1, "name": "", "keyHint": "sk-tgw-…7f3a", "status": "active",
  "expiresAt": null, "groups": [{"id": 1, "modelName": ""}],
  "thresholds": ["同第 8 节"], "lastUsedAt": null, "createdAt": 0,
  "endpoints": {
    "openai": {"baseUrl": "http://127.0.0.1:8787/v1"},
    "anthropic": {"baseUrl": "http://127.0.0.1:8787"}
  }
}
```

创建响应额外带 `"key": "sk-tgw-…"`，之后再也不会返回。`revoke` 不可逆。

## 8. 阈值

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/thresholds?ownerType&ownerId` | 列表 |
| `POST /api/thresholds` | 新增，挂在 `ownerType` + `ownerId` 指向的对象上 |
| `PATCH /api/thresholds/{id}`、`DELETE /api/thresholds/{id}` | 修改、删除 |

```json
{
  "id": 1, "ownerType": "upstream|issued_key", "ownerId": 1, "ownerName": "",
  "name": "", "unit": "requests|tokens",
  "windowKind": "fixed|sliding|calendar", "windowSizeMs": 18000000, "timezone": null,
  "limitCount": 100, "mode": "enforce|observe",
  "usage": {"used": 0, "remaining": 100, "windowStart": null, "windowEnd": null,
            "resetAt": null, "enforcedSince": null, "lastTriggeredAt": null},
  "createdAt": 0, "updatedAt": 0
}
```

校验（data-model.md 第 5 节）不通过时返回 422，`message` 说明原因。`calendar` 语义的窗口长度不超过 24 小时且能整除 24 小时。

新增与修改可传 `unit`（`requests` 或 `tokens`，缺省 `requests`；修改时不传保持原值）。`unit` 决定 `limitCount`、`usage.used`、`usage.remaining` 的含义：`requests` 是调用次数，`tokens` 是窗口内 token 总量（FR-061）。

`tokens` 语义下 `limitCount` 始终是 token 的个数（整数，不带 K/M 之类的倍率），接口不接受倍率单位。看板表单里的「K token / M token / B token」单位选择（FR-063）只是输入方式，由看板在提交前换算成个数，不改变接口的取值。

## 9. 调用记录与事件

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/calls?from&to&keyId&groupId&upstreamId&taskRunId&workbenchSession&workbenchTask&workbenchRound&outcome&switched&probe&page&pageSize` | 调用日志，按开始时间倒序。`from`/`to` 可传任意起止时间（看板的自选时间精确到分钟）；可选字符串 taskRunId 按单次任务执行编号精确匹配，与其他筛选取交集。工作台归属筛选（v0.5，008 T714）：`workbenchSession`、`workbenchTask`、`workbenchRound` 分别按调用记录的同名字段精确匹配（空字符串不筛选），可单用或组合，与其余筛选取交集；历史调用与普通调用的三列为 NULL，不会被工作台筛选命中 |
| `GET /api/calls/{requestId}` | 详情，含每次尝试与阈值扣减 |
| `GET /api/events?from&to&type&objectType&objectId&page&pageSize` | 事件视图 |

工作台归属（v0.5，008 FR-704、T714）：网关读取请求头 `X-TGW-Workbench-Session`（工作台对话总是带会话）、`X-TGW-Workbench-Task`（计划运行的任务号，形如 `ow-…`）、`X-TGW-Workbench-Round`（轮次），服务端只保留 `[A-Za-z0-9_.:-]` 并截到 128 个字符后写入调用记录的 `workbenchSession`、`workbenchTask`、`workbenchRound`（字符串或 null）。这些请求头只用于记录归属与筛选，不是凭据，不改变鉴权、授权组、阈值、选路或执行配置。既有 `taskRunId` 的含义不变：工作台计划运行另记为 `ow-<任务号>/<轮次>`，普通对话记为 `s-<会话号>`（已是 `s-` 开头则原样），没有工作台请求头时仍取 `X-TGW-Task-Run`。示例：`{"workbenchSession":"sess-1","workbenchTask":"ow-7","workbenchRound":"2","taskRunId":"ow-7/2"}`（三列缺失时为 null）。

每次尝试带 `upstreamModel`（实际发往上游的模型名）与 `errorHint`（错误摘要，成功时为空；升级前的历史记录为空串）。调用记录带每次尝试与阈值扣减。列表项就包含 `attempts`（看板的调用日志要在每条记录上直接看到每次尝试的成员、结果与耗时，规格 FR-045）；`charges` 只在详情里返回：

```json
{
  "attempts": [{"seq": 1, "upstreamId": 1, "upstreamName": "", "upstreamModel": "", "startedAt": 0, "finishedAt": 0,
                "firstByteMs": null, "outcome": "success", "httpStatus": 200,
                "inputTokens": 0, "outputTokens": 0, "errorHint": ""}],
  "charges": [{"thresholdId": 1, "thresholdName": "", "chargedAt": 0, "refundedAt": null}]
}
```

探测也是一条调用记录：`isProbe` 为真，`keyId` 为空，`modelName` 是 `(探测) <上游名称>/<模型>`（探测不属于任何 token group，这样它在统计与日志里不会和真正的模型混在一起；2026-12-21 起一次检测对每个模型各发一条，模型名写在里面），`attempts` 里是那一次探测请求。上游的阈值已达到上限时探测不会发出，`attempts` 为空、结果是 `rejected_threshold`。

事件里针对单个模型的 `upstream_ejected` 与 `upstream_relisted`，`detail` 是 `{"model": "…"}`；针对整个上游的（凭据失效、阈值、人工上下架）`detail` 为空。`probe_finished` 每检测一个模型记一条，`detail` 是 `{"model": "…", "status": 200, "ok": true}`。

响应与请求的正文不在任何接口里出现。

## 10. 设置

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/settings` | 当前设置，含默认值 |
| `PUT /api/settings` | 整体替换提交的设置组 |

```json
{
  "listen": {"address": "127.0.0.1", "port": 8787},
  "health": {
    "failureThreshold": 3, "cooldownBaseMs": 30000, "cooldownMaxMs": 600000, "cooldownJitterMs": 5000,
    "backoffDefaultMs": 60000, "backoffStreakToEject": 5,
    "maxAttemptsPerCall": 3, "timeBudgetMs": 180000,
    "connectTimeoutMs": 10000, "streamFirstByteTimeoutMs": 60000,
    "streamIdleTimeoutMs": 300000, "nonStreamTotalTimeoutMs": 300000,
    "recoverySuccessesRequired": 5, "recoverySharePercent": 20
  },
  "probe": {"enabled": false, "intervalMs": 300000},
  "timezone": "Asia/Shanghai",
  "logRetentionDays": 30
}
```

响应额外带三个字段：

- `effective`：当前进程实际监听的地址与端口。
- `restartRequired`：`listen` 与当前生效值不同时为 `true`。
- `listenOverridden`：监听地址来自启动参数时为 `true`。

**启动参数覆盖监听地址**：环境变量 `TGW_LISTEN`（`host:port`，例如 `127.0.0.1:9000` 或 `0.0.0.0:9000`）优先于设置页里的 `listen`，用于自动化演练、固定端口部署或同时运行多个实例。它存在时设置页里的监听地址不作用于本次运行：`listenOverridden` 为真、`restartRequired` 恒为假，看板说明情况并禁止在设置页修改监听地址。要去掉覆盖，删除这个环境变量后重新启动。格式不对时进程启动即退出并说明原因。

其余设置保存后立即生效。各类超时不得小于 1000 毫秒；`logRetentionDays` 短于某条在用阈值的窗口长度时返回 422。

`health.cooldownMaxMs` 除了是故障冷却的上限，也是配额试探间隔：因配额耗尽下架的模型每满这么久放行一次调用作为试探（规格 FR-020）。取值在下架时确定，之后改设置不影响已经在下架的模型。

## 11. 实时变更

`GET /api/stream` 是一个事件流（`text/event-stream`），前端用 `EventSource` 订阅。

| 事件名 | 数据 | 前端的处理 |
| --- | --- | --- |
| `runtime.changed` | `{"upstreamIds": [1, 2]}` | 重新拉取上游与 token group 的状态 |
| `calls.changed` | `{}` | 刷新统计与调用日志。每一条调用记录写入之后都会发出：成功的、被拒绝的、探测的都算 |
| `thresholds.changed` | `{}` | 刷新阈值用量。调用扣减或退还额度、健康状态变化之后发出 |
| `config.changed` | `{"type": "upstream", "id": 1}` | 重新拉取对应资源 |
| `ping` | 空 | 每 15 秒一次，保持连接 |

`runtime.changed` 与 `config.changed` 在变化发生后立即发出；`calls.changed` 与 `thresholds.changed` 每秒合并发出一次，避免高峰时请求过多。到期的状态迁移（限流退避结束、故障冷却结束、配额或阈值下架到期）由服务端每秒主动推进，不依赖新请求；推进产生的变化同样发出 `runtime.changed`。
连接建立后服务端先发一行 `retry: 2000`，并每 15 秒发一次 `ping`。从状态变化到事件发出在进程内完成，不落盘；前端收到后重新拉取数据。规格要求的变化在 5 秒内可见（Spec FR-049）由「事件推送 + 前端收到即拉取」保证，集成测试 `tests/integration/stream_test.go` 与端到端测试 `web/e2e/dashboard.spec.ts` 各验证一次。

## 缓存分析与组策略

组读写增加 routingStrategy，取 legacy / session / cache / random / primary。创建省略用 session，修改省略保留，非法值返回 422。调用记录增加 sessionSource、sessionHash、routingReason、switchReason、affinityHit、affinityChanged、routingStrategy，尝试含 routingReason。调用和尝试均有可空 cacheReadTokens、cacheWriteTokens。GET /api/stats/cache?from&to&groupId 按成功推理的最终成员汇总 requests、covered、hits、coveredInput、read、written、writesReported、bound、reused、changed；覆盖率分母含未报告调用，Token 和请求命中率仅取报告读取量的样本。

切换原因 switchReason 区分 pinned_off（人工下架）、removed（组成员移除）、recovery（恢复期降份额）、protocol（同协议优先）、rate_limited（退避）、threshold、quota_exhausted、credential_invalid、model_not_found、failure 及旧策略下的 member_changed。若一次请求尝试多次，逐次查看 attempts 的结果和 HTTP 状态。

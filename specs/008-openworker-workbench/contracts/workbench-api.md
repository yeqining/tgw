# 契约 · TGW 工作台接口、代理与内部回调

**状态**　计划草案，2026-12-26　｜　[规格](../spec.md) · [数据模型](../data-model.md) · [侧车](sidecar.md)

## 1. 路由与守卫

| 路径 | 去向 | 守卫 |
| --- | --- | --- |
| `/workbench/` 与静态资源 | 工作台界面构建产物（嵌入 `tgw.exe`） | 与看板相同：会话凭证（`X-TGW-Session` + 会话 Cookie）+ Host/Origin 校验 |
| `/workbench/api/<rest>` | 反向代理到侧车 `/v1/<rest>` | 同上；代理层注入 `X-OpenWorker-Token`，剥离浏览器带来的同名头；不转发侧车 `Set-Cookie` |
| `/workbench/ws/<rest>` | WS 反向代理到侧车 `/ws/<rest>` | 同上；升级请求同样校验 Origin；把子协议里的令牌段替换为侧车令牌，浏览器侧只带 `openworker` |
| 侧车端口 | 只监听 `127.0.0.1`，不向浏览器暴露 | 无直接访问路径 |

未启用工作台时：`/workbench/` 静态仍可打开但提示「工作台未启用」并跳回 TGW 入口；`/workbench/api/*` 返回 503 `workbench_disabled`。看板顶栏与导航始终可达。

**页面集成（2026-12-26 确认）**：`/workbench/` 是上游 GUI 的独立文档，与 TGW 看板同源、同窗口整页切换；看板左侧导航加「任务工作台」入口，工作台加「网关管理」入口返回 `/`。上游 hash 路由原样保留（`#/s/<sessionId>`、`#/settings/<page>?m=<id>`、`#/activity/<log|usage>`、`#/approve/<code>`），另加 `#/task/<taskId>`（补丁 `0009-gui-extensions`）读取 `GET /api/workbench/tasks/{taskId}` 展示 TGW 扩展面板。项目、规范、草稿、验收、记忆、知识库页面留在 TGW 看板；`wb_tasks` 记 `task_id ↔ wb_session_id` 供深链互跳。

**代理拒绝清单（封死绕过）**：`/workbench/api/*` 只透传会话类与只读读取；上游的计划/自动化写入（`/v1/automations` 的创建、修改、删除、立即运行、finalize 等）、模型与提供方凭据写入、云端/连接器/远程/语音/更新相关路径一律 403 `bypass_forbidden`。计划与任务的创建、修改只能经 `/api/workbench/*`（由 TGW 校验后调用侧车）。上游提供方设置只保留指向网关的端点，不可从界面修改。实际路径清单在实现时按上游路由表逐条核对（`coworker/server/app.py` 的 8 个 automation 路由与设置类路由）。

## 2. 管理接口（TGW `internal/admin`，JSON）

沿用看板错误体 `{error:{code,message}}`。写操作要求 `X-TGW-Session`。

| 方法与路径 | 请求 | 响应 |
| --- | --- | --- |
| `GET /api/workbench` | — | `{enabled, components:{ok, version, missing[]}, key:{id, mask}, group:{id, name}}` |
| `POST /api/workbench/enable` | `{groupId, confirm:true}` | `201 {enabled:true}`；已启用幂等 200；缺组件 409 `component_missing`；未确认 400；组不存在或空 404/422 |
| `POST /api/workbench/disable` | — | `202 {enabled:false}`：停止新受理、在途安全暂停、回收侧车 |
| `POST /api/workbench/retry` | — | 重新核对组件并拉起侧车；失败返回原因 |
| `POST /api/workbench/plans` | `{projectId?, kind, cron?/tz?/onceAt?, instruction, priority?, acceptance, budget?, confirm:true}` | `201 {planId, taskId?}`；无效时区、表达式、已过期一次性时间 422；未确认 400 |
| `GET /api/workbench/tasks?state=&projectId=&after=&needsAction=` | — | 任务扩展视图分页（`wb_tasks` 字段 + 等待原因）；`needsAction=1` 返回全部待办（批准、回答、核对、待验收、预算不足、依赖阻塞），是统一待办的唯一来源，工作台 Inbox 分区与看板总览/待办卡片都读它 |
| `GET /api/workbench/tasks/{taskId}` | — | 含轮次、预算、待办、依赖、验收摘要与事件游标 |
| `POST /api/workbench/tasks/{taskId}/decisions` | `{inboxItemId, version, decision, answer?}` | `200` 或 `409`（`version_conflict`、`decision_superseded`、`digest_mismatch`）；同一决定只生效一次 |
| `POST /api/workbench/tasks/{taskId}/acceptance` | `{round, action:"rerun"\|"confirm"\|"reject", reason?, version}` | `200` 或 `409`（轮次/证据漂移）；仅重检不启动模型，退回需原因，供工作台扩展面板与看板项目汇总共用 |
| `POST /api/workbench/tasks/{taskId}/budget/append` | `{round, requestId}` | 追加一整份；重复请求只加一次 |
| `POST /api/workbench/tasks/{taskId}/rework` | `{round, reason}` | 开新一轮并重新准入；必交物漂移 409 |
| `POST /api/workbench/tasks/{taskId}/{priority\|pause\|resume\|cancel}` | `{priority?}` | 立即生效；暂停中的任务释放准入位 |
| `POST /api/workbench/drafts/dispatch` | `{draftIds, confirm:true}` | 批量经同一受理创建任务；前置、版本、权限任一失效整批 409 |

## 3. 内部回调（侧车 → TGW，回环，`X-TGW-Workbench-Token`）

只有侧车与 TGW 之间可达，不经 `/workbench/api` 暴露。

| 方法与路径 | 请求 | 响应 |
| --- | --- | --- |
| `POST /internal/workbench/admit` | `{wbRunId, wbPlanId?, kind, projectId?, manual}` | `{decision:"admit"\|"defer"\|"reject", reason?, taskId}` |
| `POST /internal/workbench/release` | `{wbRunId, outcome}` | `204`；释放准入位并重评等待者 |
| `POST /internal/workbench/budget/consume` | `{taskId, round, kind:"request"\|"tool"\|"check"}` | `204` 或 `409 budget_exhausted`（两项都不扣） |
| `POST /internal/workbench/interactions` | `{taskId, round, inboxItemId, kind, tool, target, beforeDigest, diffDigest}` | `{decisionId}`；禁止或已过期的请求返回 409 |
| `POST /internal/workbench/events` | `{taskId, wbRunId, kind, payload}` | `202`；活动开始/结束、工具调用、待办、终态前摘要 |
| `POST /internal/workbench/deliver` | `{taskId, round, files[], summary}` | `202`；触发交付核对与验收，返回 `verdict: pending\|passed\|failed\|reconcile` |

## 4. 幂等与错误码

- 客户端重复提交由 `requestId` 或唯一键去重，返回原结果；内容不同 409。
- 统一错误码：`workbench_disabled`、`component_missing`、`version_conflict`、`decision_superseded`、`digest_mismatch`、`budget_exhausted`、`dependency_blocked`、`bypass_forbidden`、`not_found`、`upstream_unavailable`。
- 所有写操作拒绝在停用后到达（503），停用前已受理的决定按安全暂停处理。

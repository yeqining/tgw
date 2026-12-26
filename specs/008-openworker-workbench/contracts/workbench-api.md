# 契约 · TGW 工作台接口、代理与内部回调

**状态**　计划草案，2026-12-26　｜　[规格](../spec.md) · [数据模型](../data-model.md) · [侧车](sidecar.md)

## 1. 路由与守卫

| 路径 | 去向 | 守卫 |
| --- | --- | --- |
| `/workbench/` 与静态资源 | 工作台界面构建产物 | 同源导航，校验回环与 Host。静态页面不带业务数据或凭据 |
| `/workbench/api/<rest>` | 代理到侧车 `/v1/<rest>` 的许可路径 | 校验回环、Host、来源及看板会话，覆盖侧车令牌，剥离返回的内部头与 Cookie |
| `/workbench/ws/<rest>` | WS 代理到侧车 `/ws/<rest>` | 升级前单独校验来源与短时会话授权，代理注入内部子协议令牌。受管运行只订阅，不通过帧批准、改模式或重新触发 |
| 侧车端口 | 只监听 `127.0.0.1`，不向浏览器暴露 | 无直接访问路径 |

未启用工作台时：`/workbench/` 可打开，返回 TGW 的「工作台未启用」说明页并链接回看板的工作台入口（`/workbench`，看板的路由）；`/workbench/api/*` 与 `/workbench/ws/*` 返回 503，不伪装成空结果。错误码按原因区分（FR-702）：未启用 `workbench_disabled`，启动中 `not_ready`（带 `Retry-After`），组件缺失、版本不符、摘要不符、启动失败、状态目录被占、进程已退出各用[侧车契约](sidecar.md)第 1 节对应的码。看板顶栏与导航始终可达。

**页面集成（2026-12-26 确认）**：`/workbench/` 是上游 GUI 的独立文档，与 TGW 看板同源、同窗口整页切换；看板左侧导航加「任务工作台」入口，工作台加「网关管理」入口返回 `/`。上游 hash 路由原样保留（`#/s/<sessionId>`、`#/settings/<page>?m=<id>`、`#/activity/<log|usage>`、`#/approve/<code>`），另加 `#/task/<taskId>`（补丁 `0009-gui-extensions`）读取 `GET /api/workbench/tasks/{taskId}` 展示 TGW 扩展面板。项目、规范、草稿、验收、记忆、知识库页面留在 TGW 看板；侧车维护任务号与会话号的对应关系 供深链互跳。

**代理拒绝清单（封死绕过）**　`/workbench/api/*` 默认拒绝，分三层，被拦下的一律 403 `bypass_forbidden`：① 关闭的能力任何方法都不转发——计划与自动化（`/v1/automations` 的 8 条路由：创建、修改、删除、立即运行、finalize、已读等）、提供方与凭据（`/v1/providers*`，设置里的 `model-key`、`default-model`、`models`、`model-config`，`/v1/llamacpp*`）、云账户与 OAuth broker 与遥测（`/v1/cloud*`、`/v1/wallet`）、连接器、远程与机器、消息通道与订阅、MCP、浏览器自动化、联网搜索、团队看板、可观测性导出、侧车自己的 `/v1/chat/completions` 与 `_debug`、权限类设置（`auto-approve*`、`sandbox`、`worktrees`、`scratch-base`、`onboarded`、`experimental-connectors`）、收件箱路由与探活；② 读取（GET、HEAD）只放行对话要用的路径族：会话、收件箱、记忆、偏好设置、角色、技能、最近目录、活动、审计、系统信息；③ 写操作只放行普通对话需要的：会话的改名、置顶、归档与删除，思考与推理力度，问题已读，反馈，PDF 附件的本地检查，偏好记忆与界面偏好。放行的路由按上游路由表（`coworker/server/app.py` 与 `remote/acceptor.py`）逐条核对后固定在 `internal/workbench/testdata/allowed_routes.txt`，由 `TestProxyRouteTableCoversUpstream` 比对——上游新增一条读取默认是拒绝的，核对后才登记。计划与任务的创建、修改只能经 `/api/workbench/*`（由 TGW 校验后调用侧车）；上游提供方只指向网关，不可从界面修改。

**收件箱决定**　`POST /v1/inbox/{id}/resolve` 只放行拒绝与回答：`resolution` 是 `allow`、`once`、`always*`、`always_task`、`this_run`、`readonly_session` 时 403——普通对话没有项目访问权，写入与检查要先创建任务（规格 FR-703）；「以后都允许」一类的持久授权任何情况下都不开放（规格 FR-711）。没有正文或没有 `resolution` 时上游按拒绝处理，照常放行。

**会话授权**　导航先读同源 `GET /api/session`。业务请求带 `X-TGW-Session`。浏览器以受保护的 `POST /api/workbench/ws-ticket {target}` 取得票据（`201 {ticket, expiresInSeconds:30}`）：绑定一个连接地址，30 秒内用一次；经 WS 子协议（`openworker, <票据>`）交给 TGW，代理消费后换成 `openworker, <侧车令牌>`。重连重新取票。可代理的连接只有 `/workbench/ws/session/<会话号>` 与 `/workbench/ws/events`（上游的机器通道不开放）；升级前核对来源（Origin 与 Host 同源，或没有；`Sec-Fetch-Site` 不是 cross-site）。帧权限在代理上执行：浏览器发给侧车的每条消息先检查，普通对话只放行发消息、停止、回答提问、切换模型与拒绝（模型由网关的组授权，切换不会绕过网关）；批准、各类应答、目录授予、模式切换、「仍然允许」与重新触发一律不转发——丢弃并回一条 `input_rejected` 提示（上游界面显示为一条警告），连接保持。事件流只读。单条消息的上限沿用侧车的 16 MiB（超出以 1009 关闭），不符合协议的帧以 1002 关闭。受管任务只订阅，不通过帧批准、重试、改模式或切模型：计划写入打开之前（T721）在连接入口补上按会话的判定。

**设置**　`GET/PATCH /api/workbench/settings` 读写侧车的调度、预算和逐项外联偏好，修改须带版本，开启前须确认具体能力和外发范围。原生直通路径始终关闭。授权后仅经 `POST /api/workbench/features/{feature}/{action}` 分发，逐项校验开关、动作与固定服务范围，禁止自由转发地址，关闭即阻止后续调用。自动更新项仅由 TGW 管理，模型选择不能绕过网关。

## 2. 管理接口（TGW `internal/admin`，JSON）

沿用看板错误体 `{error:{code,message}}`。写操作要求 `X-TGW-Session`。TGW 只管理组件启停和网关授权。任务类接口校验后调用侧车，在同一请求内返回其结果，不向 TGW 库写任务或设重发队列。所有工作台业务写请求携带 `requestId`，变更已有对象带当前版本。任务号形如 `ow-<id>`。

| 方法与路径 | 请求 | 响应 |
| --- | --- | --- |
| `GET /api/workbench` | — | `{enabled, components:{ok, version, missing[]}, key:{id, mask}, group:{id, name}}` |
| `POST /api/workbench/enable` | `{groupId, confirm:true}` | `201 {enabled:true}`；已启用幂等 200；缺组件 409 `component_missing`；未确认 400；组不存在或空 404/422 |
| `POST /api/workbench/disable` | — | `202 {enabled:false}`：停止新受理、在途安全暂停、回收侧车 |
| `POST /api/workbench/retry` | — | 重新核对组件并拉起侧车；失败返回原因 |
| `POST /api/workbench/plans` | `{projectId?, kind, cron?/tz?/onceAt?, instruction, priority?, acceptance, budget?, confirm:true}` | 侧车创建计划，instant 在同一事务生成任务，201 返回 `{planId, taskId?}`。校验失败 422，未确认 400 |
| `PATCH /api/workbench/plans/{id}`、`DELETE /api/workbench/plans/{id}` | 变更内容或 enabled，删除只停未来调度 | 返回新版本或 204，冲突 409，不删运行历史 |
| `POST /api/workbench/plans/{id}/run` | `{requestId,version}` | 返回新任务或未收尾的现有任务，手动运行不推进定时游标 |
| `GET /api/workbench/tasks?state=&projectId=&after=&needsAction=` | — | 侧车任务视图分页。`needsAction=1` 汇总批准、回答、核对、验收、预算不足和依赖阻塞。Inbox 与看板读取同一份结果 |
| `GET /api/workbench/tasks/{taskId}` | — | 含轮次、预算、待办、依赖、验收摘要与事件游标 |
| `POST /api/workbench/tasks/{taskId}/decisions` | `{inboxItemId, version, decision, answer?}` | `200` 或 `409`（`version_conflict`、`decision_superseded`、`digest_mismatch`）；同一决定只生效一次 |
| `POST /api/workbench/tasks/{taskId}/acceptance` | `{round, action:"rerun"\|"confirm"\|"reject", reason?, version}` | `200` 或 `409`（轮次/证据漂移）；仅重检不启动模型，退回需原因，供工作台扩展面板与看板项目汇总共用 |
| `POST /api/workbench/tasks/{taskId}/budget/append` | `{round, requestId}` | 追加一整份；重复请求只加一次 |
| `POST /api/workbench/tasks/{taskId}/rework` | `{round, reason}` | 开新一轮并重新准入；必交物漂移 409 |
| `POST /api/workbench/tasks/{taskId}/{priority\|pause\|resume\|cancel\|retry}` | `{priority?}` | 立即生效；暂停中的任务释放准入位 |
| `POST /api/workbench/drafts/dispatch` | `{draftIds, confirm:true}` | 批量经同一受理创建任务；前置、版本、权限任一失效整批 409 |

## 3. 任务处理与扩展调用

### 工作台内部操作

以下操作由 OpenWorker 进程内执行。取消旧稿的 TGW 准入、释放、扣减、待办登记、事件和交付回写接口。TGW 不另行受理或复制任务。

| 操作 | 工作台处理 | TGW 边界 |
| --- | --- | --- |
| 领取与释放 | 同库核对优先级、并发、依赖、暂停、让路与版本，更新执行位及计划占位 | 可返回排序建议，不保存队列 |
| 预扣 | 运行、尝试、主体、动作号判重后在同一事务登记及扣减。模型与工具执行前完成，检查双扣 | 仅按 001 计网关阈值。工作台请求附任务与轮次标识，普通对话附会话标识，网关不由标识创建任务 |
| 待办和事件 | 侧车保存待办、版本、决定与事件序号，先持久化再通知。断线按游标补取 | 看板按需读取，不落任务副本 |
| 交付 | 侧车核实待办、所有子 agent、检查证据与版本，保存验收及依赖结果 | 仅提供受控检查与项目归档服务 |

### 侧车调用 TGW 的无状态服务

仅回环、每次启动的 `X-TGW-Workbench-Token`、禁止浏览器代理访问。`POST /internal/workbench/evaluate` 接收脱敏候选快照与版本，返回同版本排序或让路建议。`POST /internal/workbench/evidence` 按当前授权和动作号请求调用结果、项目资料或冻结检查证据，仅返回对应类型的脱敏结果。检查结果不明时由工作台停在待核对，禁止自动重跑。项目归档按当前项目和交付版本去重。上述请求均不传输完整任务快照用于存储。服务失联时保留侧车原状态，不据网关日志重建任务。

## 4. 幂等与错误码

- 侧车按操作与 `requestId` 返回原结果，异内容 409。发生超时必须沿用同一请求号核对，不允许在 TGW 另行受理。旧任务路由与数字编号返回 404 `not_found`，CLI 退出 4，不触碰业务库。旧页面链接仅显示退役说明。
- 统一错误码：`workbench_disabled`、`component_missing`、`version_conflict`、`decision_superseded`、`digest_mismatch`、`budget_exhausted`、`dependency_blocked`、`bypass_forbidden`、`not_found`、`upstream_unavailable`。
- 停用或组件不可用时任务查询与写操作均返回 503，不伪装成空列表。组件状态、启用、修复及网关功能仍可用。恢复后由侧车处理 v0.5 本地未决动作。

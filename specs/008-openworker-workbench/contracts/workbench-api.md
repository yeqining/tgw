# 契约 · TGW 工作台接口、代理与内部回调

**状态**　计划草案，2026-12-26　｜　[规格](../spec.md) · [数据模型](../data-model.md) · [侧车](sidecar.md)

## 1. 路由与守卫

| 路径 | 去向 | 守卫 |
| --- | --- | --- |
| `/workbench` | 看板里的工作台启用页 | 直接打开、刷新均保留看板文档及桌面访问策略，不能自动补斜杠。就绪后由入口页导航到工作台 |
| `/workbench/` 与静态资源 | 工作台界面构建产物 | 同源导航，校验回环与 Host。静态页面不带业务数据或凭据 |
| `/workbench/api/<rest>` | 代理到侧车 `/v1/<rest>` 的许可路径 | 校验回环、Host、来源及看板会话，覆盖侧车令牌，剥离返回的内部头与 Cookie |
| `/workbench/ws/<rest>` | WS 代理到侧车 `/ws/<rest>` | 升级前单独校验来源与短时会话授权，代理注入内部子协议令牌。受管运行只订阅，不通过帧批准、改模式或重新触发 |
| 侧车端口 | 只监听 `127.0.0.1`，不向浏览器暴露 | 无直接访问路径 |

未启用工作台时：`/workbench/` 可打开，返回 TGW 的「工作台未启用」说明页并链接回看板的工作台入口（`/workbench`，看板的路由）；`/workbench/api/*` 与 `/workbench/ws/*` 返回 503，不伪装成空结果。错误码按原因区分（FR-702）：未启用 `workbench_disabled`，启动中 `not_ready`（带 `Retry-After`），组件缺失、版本不符、摘要不符、启动失败、状态目录被占、进程已退出各用[侧车契约](sidecar.md)第 1 节对应的码。看板顶栏与导航始终可达。

**页面集成（2026-12-26 确认，2026-12-27 修订）**：`/workbench/` 是上游 GUI 的独立文档，与 TGW 看板同源、同窗口整页切换；两边共用同一条 TGW 顶栏与「网关管理」「任务工作台」模式切换器（看板侧栏不再列任务工作台，工作台账号菜单不再放「返回网关管理」）。从看板进入工作台时把来源页面（路径与查询串）记在 `sessionStorage` 的 `tgw.workbench.return`；工作台顶栏的「网关管理」回到该页面（没有记录或记录无效时为 `/`），「项目」仍去 `/projects`。看板在任务工作台就绪时直接整页打开 `/workbench/`，未启用、启动中或不可用时进入看板路由 `/workbench` 的启用与修复页。上游 hash 路由原样保留（`#/s/<sessionId>`、`#/settings/<page>?m=<id>`、`#/activity/<log|usage>`、`#/approve/<code>`），另加 `#/task/<taskId>`（补丁 `0009-gui-extensions`）读取 `GET /api/workbench/tasks/{taskId}` 展示 TGW 扩展面板。项目、规范、草稿、验收、记忆、知识库页面留在 TGW 看板；侧车维护任务号与会话号的对应关系 供深链互跳。项目页「任务与验收」从 `GET /api/workbench/tasks?projectId=<项目号>` 读该项目的任务汇总与列表（每 5 秒重读，可打开 `#/task/<taskId>`）；工作台侧栏的「TGW 任务」分区从 `GET /api/workbench/tasks?limit=12` 读最近任务。

**代理拒绝清单（封死绕过）**　`/workbench/api/*` 默认拒绝，分三层，被拦下的一律 403 `bypass_forbidden`：① 关闭的能力任何方法都不转发——计划与自动化（`/v1/automations` 的 8 条路由：创建、修改、删除、立即运行、finalize、已读等）、提供方与凭据（`/v1/providers*`，设置里的 `model-key`、`default-model`、`models`、`model-config`，`/v1/llamacpp*`）、云账户与 OAuth broker 与遥测（`/v1/cloud*`、`/v1/wallet`）、连接器、远程与机器、消息通道与订阅、MCP、浏览器自动化、联网搜索、团队看板、可观测性导出、侧车自己的 `/v1/chat/completions` 与 `_debug`、权限类设置（`auto-approve*`、`sandbox`、`worktrees`、`scratch-base`、`onboarded`、`experimental-connectors`）、收件箱路由；② 读取（GET、HEAD）只放行对话要用的路径族：会话、收件箱、记忆、偏好设置、角色、技能、最近目录、活动、审计、系统信息（含只读探活 `/v1/health`，界面启动时用来读取默认模型）；③ 写操作只放行普通对话需要的：会话的改名、置顶、归档与删除，思考与推理力度，问题已读，反馈，PDF 附件的本地检查，偏好记忆与界面偏好。放行的路由按上游路由表（`coworker/server/app.py` 与 `remote/acceptor.py`）逐条核对后固定在 `internal/workbench/testdata/allowed_routes.txt`，由 `TestProxyRouteTableCoversUpstream` 比对——上游新增一条读取默认是拒绝的，核对后才登记。计划与任务的创建、修改只能经 `/api/workbench/*`（由 TGW 校验后调用侧车）；上游提供方只指向网关，不可从界面修改。

**收件箱决定**　`POST /v1/inbox/{id}/resolve` 只放行拒绝与回答：`resolution` 是 `allow`、`once`、`always*`、`always_task`、`this_run`、`readonly_session` 时 403——普通对话没有项目访问权，写入与检查要先创建任务（规格 FR-703）；「以后都允许」一类的持久授权任何情况下都不开放（规格 FR-711）。没有正文或没有 `resolution` 时上游按拒绝处理，照常放行。

**会话授权**　导航先读同源 `GET /api/session`。业务请求带 `X-TGW-Session`。浏览器以受保护的 `POST /api/workbench/ws-ticket {target}` 取得票据（`201 {ticket, expiresInSeconds:30}`）：绑定一个连接地址，30 秒内用一次；经 WS 子协议（`openworker, <票据>`）交给 TGW，代理消费后换成 `openworker, <侧车令牌>`。重连重新取票。可代理的连接只有 `/workbench/ws/session/<会话号>` 与 `/workbench/ws/events`（上游的机器通道不开放），连接地址连同查询串不超过 4096 字节（工作目录编在查询串里）；升级前核对来源（Origin 与 Host 同源，或没有；`Sec-Fetch-Site` 不是 cross-site）。帧权限在代理上执行：浏览器发给侧车的每条消息先检查，普通对话只放行发消息、停止、回答提问、切换模型与拒绝（模型由网关的组授权，切换不会绕过网关）；批准、各类应答、目录授予、模式切换、「仍然允许」与重新触发一律不转发——丢弃并回一条 `input_rejected` 提示（上游界面显示为一条警告），连接保持。事件流只读。单条消息的上限沿用侧车的 16 MiB（超出以 1009 关闭），不符合协议的帧以 1002 关闭。受管任务只订阅，不通过帧批准、重试、改模式或切模型：升级前经侧车的受管判定（第 3 节「会话受管判定」，T721），受管会话的数据消息一律不转发。

**设置与外联开关**　`GET /api/workbench/settings` 返回侧车当前的开关快照 `{version, features:[{key, title, scope:{data, recipient, effect}, enabled, managed}]}`（T711 起是九项外联，按自动更新、遥测、云账户与 OAuth broker、托管连接器、远程机器、云端机器、模型与工具下载、联网搜索与网页读取、语音的顺序，默认全关；调度与预算偏好后续阶段并入同一对象）。`PATCH /api/workbench/settings` 请求 `{version, outbound:{<key>:{enabled, confirm?}}}`：带读取到的版本，版本不符 409 `version_conflict`；开启须 `confirm: true` 并先展示 `scope`，否则 400 `confirm_required`；自动更新由 TGW 管理，修改返回 422 `managed_by_tgw`；未知项 400 `unknown_feature`；开关不是布尔值 400 `outbound_error`；成功返回 200 与新快照（版本加一）。两个应答都不缓存，正文上限 64 KiB。原生直通路径始终关闭；授权后仅经 `POST /api/workbench/features/{feature}/{action}` 分发：能力必须是快照里的九项之一（否则 404 `not_found`），动作必须在固定表里（否则 501 `not_wired`），对应外联项必须已开启（否则 403 `feature_disabled`），正文只认该动作的白名单字段（多余字段、类型不符或越界 400 `invalid_request`），TGW 重新编码后只转发到侧车里的固定路径，禁止自由转发地址。固定动作表：`web_search/search`（`{query, maxResults?}`：`query` 去首尾空白后 1 到 400 字，`maxResults` 1 到 10，省略按 5）→ 当前搜索服务；`downloads/install_tool`（`{name}`：固定版本工具）→ 固定工具下载；`cloud_account/sign_in`（空正文或 `{}`）→ 登录授权页地址。其余动作未接通。关闭即阻止后续调用，侧车对直接调用也核对开关（403 `outbound_disabled`）。模型选择不能绕过网关。

**桌面与任务扩展复核（2026-12-27）**　验收的 version 取任务详情里的 acceptance.version，任务控制才使用顶层 version。拒绝后的 waiting_pending/rejected 显示返工，不能再次确认。needsAction=1 应答的 pendingDecisions 按 taskId 并入对应待办，保留每个子请求的编号与版本。projectId 兼容正整数和字符串。即时任务的 requiredFiles 与 acceptance.requiredFiles 指向同一组必交文件。

**交付检查（FR-717）**　acceptance.checkIds 为项目检查预设编号列表，兼容原 checks 字符串列表。侧车保存选择并使用内部 check 证据服务，按当前任务号、项目号和轮次核对。只接受工作台项目，预设不存在、证据不完整或不匹配均记为检查异常。执行成功后 auto 与 both 主动检查，确认前核对交付、定义及锁定摘要，时间戳与耗时不参与比较。退回不启动检查。命令行待办遇到受管运行会话时链接任务面板。

**规范生成重发（SC-704）**　POST /api/projects/{id}/specs 的 generate 模式接受可选 requestId。项目内同号、同标题和需求返回同一规范及当前工作台引用，不新建任务。更换标题或需求须使用新号，否则返回 409。没有请求号时维持每次新建。CLI 只发送用户指定的 requests、tools、checks 预算，其余维度沿用侧车默认值。

## 2. 管理接口（TGW `internal/admin`，JSON）

沿用看板错误体 `{error:{code,message}}`。写操作要求 `X-TGW-Session`。TGW 只管理组件启停和网关授权。任务类接口校验后调用侧车，在同一请求内返回其结果，不向 TGW 库写任务或设重发队列。所有工作台业务写请求携带 `requestId`，变更已有对象带当前版本。任务号形如 `ow-<id>`。

| 方法与路径 | 请求 | 响应 |
| --- | --- | --- |
| `GET /api/workbench` | — | `{state, code?, message?, components:{ok, version, missing[]}, enabled, key:{id, mask}, group:{id, name}}`。`state` 是 `stopped`、`starting`、`ready`、`error`；没有就绪时 `code` 与 `message` 说明原因（与代理的回答相同）。`enabled`、`key`、`group` 随启用接口（T712）补上 |
| `GET /api/workbench/models` | — | `{groups:[{id, name, models:[…]}]}`：工作台专属 Key 所在授权组及其对外模型名。侧车的模型选择器以它为准，显示「对外模型名 · 组名」，组或模型变化后下次读取即反映；未启用时 `groups` 为空（T712 实现） |
| `GET /api/workbench/settings` | — | 侧车的外联开关快照 `{version, features:[{key, title, scope:{data, recipient, effect}, enabled, managed}]}`（T711） |
| `PATCH /api/workbench/settings` | `{version, outbound:{<key>:{enabled, confirm?}}}` | 返回新快照；版本冲突 409 `version_conflict`，缺确认 400 `confirm_required`，由 TGW 管理 422 `managed_by_tgw`，未知项 400 `unknown_feature`，类型不符 400 `outbound_error`（T711） |
| `POST /api/workbench/features/{feature}/{action}` | 各动作的白名单字段（见第 1 节固定动作表） | 固定动作转发到侧车；未开启 403 `feature_disabled`，未知能力 404 `not_found`，动作未接通 501 `not_wired`，正文不符 400 `invalid_request`（T711） |
| `POST /api/workbench/enable` | `{groupId, confirm:true}` | `201 {enabled:true}`；已启用幂等 200；缺组件 409 `component_missing`；未确认 400；组不存在或空 404/422 |
| `POST /api/workbench/disable` | — | `202 {enabled:false}`：停止新受理、在途安全暂停、回收侧车 |
| `POST /api/workbench/retry` | — | 重新核对组件并拉起侧车；失败返回原因 |
| `POST /api/workbench/plans` | `{projectId?, kind, cron?/tz?/onceAt?, instruction, priority?, acceptance, budget?, confirm:true}`（TGW 按 `projectId` 注入可见项目的 `cwd` 作为任务工作目录） | 侧车创建计划，instant 在同一事务生成任务，201 返回 `{planId, taskId?}`。校验失败 422，未确认 400 |
| `PATCH /api/workbench/plans/{id}`、`DELETE /api/workbench/plans/{id}` | 变更内容或 enabled（正文带 `projectId` 时 TGW 注入该项目的 `cwd`，`projectId: null` 写 `cwd: null` 清掉目录绑定），删除只停未来调度 | 返回新版本或 204，冲突 409，不删运行历史；改计划只影响未来任务 |
| `POST /api/workbench/plans/{id}/run` | `{requestId,version}` | 返回新任务或未收尾的现有任务，手动运行不推进定时游标 |
| `GET /api/workbench/tasks?state=&projectId=&after=&needsAction=` | — | 侧车任务视图分页（含 `workdir`）。`needsAction=1` 汇总批准、回答、核对、验收、预算不足和依赖阻塞。Inbox、看板项目页任务汇总与工作台侧栏任务分区读取同一份结果 |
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

**调用方式**　两个路径都只接受本机回环地址发来的 `POST`（按连接的对端地址判断，不看转发头），`Content-Type: application/json`，正文不超过 1 MiB，并带本次启动的令牌。带 `Origin` 或 `Sec-Fetch-*` 的请求（浏览器才会带）一律拒绝。不挂看板守卫，也不经 `/workbench/api/` 代理；令牌只注入侧车进程的环境，工作台没有运行时没有有效令牌。错误体沿用 `{error:{code,message}}`：`unauthorized`（401：没有令牌或令牌不对，包括工作台没有运行）、`forbidden`（403：不是回环地址，或像浏览器发出的请求）、`invalid_request`（400：正文不是合法的 JSON、超过上限或字段不合法）、`not_found`（404：执行标识不是本工作台的）、`not_wired`（501：这类证据还没有接通）、`digest_mismatch`（409：检查目录摘要漂移，见下列 check）。服务只做计算与读取：不写库、不排队、不回调、不保存请求里的任务快照；日志只记操作名、类型与耗时。请求里的 `version` 原样带回，侧车拿到应答后自己核对版本，过期就丢弃。

**会话受管判定**　`GET /internal/tgw/sessions/{session_id}/managed` → `{managed: bool, taskId?, state?}`。TGW 在升级 `/workbench/ws/session/{session_id}` 并校验连接票据之后调用，用来决定该连接是否只订阅（第 1 节「会话授权」、T721）；与其它 `/internal/tgw/*` 一样只连本机回环、带本次启动的 `X-OpenWorker-Token`。`managed` 为真时该会话属于受管任务：TGW 丢弃浏览器发给侧车的全部数据消息并回 `input_rejected`（批准含拒绝、重试、改模式、切模型、发消息、停止、回答提问与各类应答都不经连接），保留 ping/pong/close 控制帧与侧车→浏览器事件；决定与控制走第 2 节的任务接口。查询失败（连不上、5xx、内部令牌不被接受或应答不是合法 JSON）按 fail-closed 拒绝整条升级（503 `upstream_unavailable`）；不带这个路由的旧侧车回答 404，TGW 暂时按非受管兼容。

**evaluate**　请求：

```json
{"version": 12, "now": 1735000000000,
 "limits": {"global": 3, "paused": false, "workdirExclusive": true, "lowMaxWaitMs": 3600000,
            "executors": {"openworker": 3}, "projects": {"<项目号>": 1}},
 "tasks": [{"id": "ow-…", "state": "queued", "priority": "high", "queuedAt": 1734999999000, "waitMs": 3600001, "since": 1734999999000,
            "executor": "openworker", "project": "<项目号>", "cwd": "<目录>", "quotaBlocked": false}]}
```

- `tasks` 是全部未收尾的任务，只有编号与调度字段（没有指令、正文或文件）。`state` 取 `queued`、`running`、`waiting_quota`、`yielded`、`paused`、`waiting_dep`、`waiting_pending`、`waiting_review`；`since` 是进入当前状态的时刻；`queuedAt` 是进入排队的时刻（同级先到先执行的依据）；`waitMs` 是连续排队的时长，不含让路（低档提升的依据）。
- `limits`：`global` 全局并发上限（缺省 3），`executors` 各执行器的上限（没列的只受全局上限约束），`projects` 各项目的上限（没列的不受限），`workdirExclusive` 同一目录是否互斥，`paused` 全局暂停，`lowMaxWaitMs` 低档连续排队多久后按中档计。

应答：

```json
{"version": 12,
 "start": ["ow-3", "ow-1"],
 "waiting": {"ow-5": "workdir_busy", "ow-7": "no_slot"},
 "yield": [{"id": "ow-2", "to": "ow-9", "action": "yield"}, {"id": "ow-4", "action": "release"}]}
```

- `start`：此刻可以启动的任务，按启动顺序——有效优先级降序，同级先到先执行。只有 `queued` 参与启动；待前置、待人工、等额度与让路中的任务不占执行位，也不被启动。只决定启动谁，从不终止谁（运行中的任务不因高优先级任务排队而被终止）。
- `waiting`：排队中此刻不能启动的任务与原因：`paused`、`no_slot`、`executor_limit`、`project_limit`、`workdir_busy`。
- `yield`：应当让路、保持让路或解除让路的任务。阻塞集合是 `quotaBlocked` 且状态为 `queued`、`running`、`waiting_quota` 的任务；优先级严格更高的阻塞任务存在时才让路（同优先级互不让路），`to` 是其中优先级最高、最早进入等额度的那个。
- 这是纯计算：结果只是建议，侧车复核版本后在本地事务里决定是否启动。TGW 不挑选、不启动、不暂停任何任务，也不记住两次请求之间的关系。

**evidence**　请求带 `kind` 与动作号 `action`（必填，只用于与侧车的动作记录对照，不参与判断）：

- `calls`：`{"kind":"calls","execution":"<执行标识>","action":"…"}`。返回网关调用记录里执行标识与之相同的那一组模型调用（执行标识由侧车放进请求头，见 FR-704 与 T714，形如 `ow-<任务号>/<轮次>`），每条只含时间、模型、入站协议、结果、错误码与提示、每次尝试的结果与状态码、Token 用量，不含请求与响应内容；并给出 `quota`：取开始时间最晚的一条模型调用，结果是 Key 阈值拒绝、暂无可用上游，或失败且每次尝试都是限流或配额用完时，`exhausted` 为真并带 `kind`（`key_threshold`、`no_upstream`、`upstream_quota`）。执行标识不是 `ow-` 开头时 404 `not_found`——旧任务的标识不查询。
- `project`（项目资料，T733/T736）：请求 `{"kind":"project","action":"…","projectId"?:1,"project"?:"<UUID 或编号>","execution"?:"ow-<任务号>/<轮次>","taskId"?:"ow-…","query"?:"…","limit"?:5}`。项目优先按 `projectId`；否则兼容旧字段 `project`（数字编号或 UUID）；否则由 `execution` 取任务号或 `taskId`，再经侧车任务详情 `projectId`（或 `project.id`）找到项目。同时给了任务与项目时核对归属，不属于该项目返回 403 `forbidden`；旧数字编号或非 `ow-` 任务号、找不到项目或任务返回 404 `not_found`；没有项目信息、`query` 超过 500 字或 `limit` 不在 1 到 20（省略按 5）返回 400 `invalid_request`。只读、不跨项目：项目记忆取 `MEMORY.md`（过滤掉未纳入任务的索引行）与最近的已归档任务（最多 5 条，只保留状态 `done` 且验收记录不存在或为 `passed` 的任务；失败、取消、待验收、退回或状态不明的归档与索引行不返回）；`query` 非空时检索本项目知识库（`ExcludeGlobal`，其他项目与全局库文档都不返回）。所有返回文本先脱敏（TGW 对外 Key、`sk-` 形态串与 `Bearer` 令牌均掩码），不含凭据明文。应答 `{"kind":"project","action","execution?","projectId","taskId?","query?","memory":{"index","summary","tasks":[{"taskId","name","state","content","source":"memory-archive","verified":true}]},"snippets":[{"source":"rag","docId","title","snippet","rank","verified":false}],"degraded":[…]}`：`degraded` 列出不可用或未接通的来源（`memory_unavailable`、`rag_unavailable`、`acceptance_status_unavailable`），知识库片段只是参考资料（`verified:false`），不作为已验证结论。没有装配相应依赖时整类回答 501 `not_wired`。本接口不写库、不改项目记忆，也不记录请求。
- `check`（冻结检查证据，T735）：请求 `{"kind":"check","action":"…","projectId"?:1,"taskId"?:"ow-…","execution"?:"ow-<任务号>/<轮次>","presetIds"?:[…],"cwd"?:"…","expectedDigest"?:"<64 位十六进制>","rerun"?:false}`。项目按 `projectId`、`cwd`（按目录找项目）或 `taskId`/`execution` 的归属确定（与 `project` 同样核对，不跨项目）；给了 `cwd` 必须等于项目记录的工作目录，否则 403 `forbidden`。预设取 `presetIds`（不得重复，必须存在、未停用且通过校验），省略时取项目验收默认方案，否则全部未停用预设；不存在 404 `not_found`，停用或重复 400 `invalid_request`。先算工作目录摘要：给了 `expectedDigest` 且与当前不符返回 409 `digest_mismatch`（格式不对 400 `invalid_request`）。对每个选定预设用 `internal/acceptance.LockCheck` 锁定程序绝对路径与摘要、固定文件摘要（锁定失败记为检查异常），再用 `acceptance.Run` 在与摘要一致的独立冻结副本上逐项运行（不启动模型、不写任务状态、不保存进程输出与报告正文）；执行后再核对锁定事实与目录摘要，变化记异常或 409 `digest_mismatch`。应答 `{"kind":"check","action","projectId","taskId?","expectedDigest","digest","rerun","passed","failed","errors","modelCalls":0,"checks":[{"presetId","name","definitionDigest","status":"passed"|"failed"|"error","exitCode"?,"durationMs","startedAt","summary","lock"?}]}`：`failed` 是检查运行后未通过，`error` 是检查异常（无法锁定/启动、超时、改写交付文件、锁定变化等），分列计数；`lock` 是锁定的程序与固定文件摘要（不含凭据）。`rerun` 只标记这次是仅重检，不改变行为。没有装配依赖时回答 501 `not_wired`。

## 4. 幂等与错误码

- 侧车按操作与 `requestId` 返回原结果，异内容 409。发生超时必须沿用同一请求号核对，不允许在 TGW 另行受理。旧任务路由与数字编号返回 404 `not_found`，CLI 退出 4，不触碰业务库。旧页面链接仅显示退役说明。
- 统一错误码：`workbench_disabled`、`component_missing`、`version_conflict`、`decision_superseded`、`digest_mismatch`、`budget_exhausted`、`dependency_blocked`、`bypass_forbidden`、`not_found`、`upstream_unavailable`、`not_ready`、`invalid_request`、`not_wired`、`feature_disabled`、`confirm_required`、`managed_by_tgw`、`unknown_feature`、`outbound_disabled`、`outbound_error`；内部服务另有 `unauthorized`、`forbidden`。
- 停用或组件不可用时任务查询与写操作均返回 503，不伪装成空列表。组件状态、启用、修复及网关功能仍可用。恢复后由侧车处理 v0.5 本地未决动作。

# 执行契约 v1 · TGW ↔ OpenWorker

[功能要求](../spec.md) · [职责和数据](../plan.md) · [Phase 1 实测](../research/2026-12-18-engine-probe.md)　T510 的受管执行为现有基线。第 13 节汇总剩余 [T511 资料能力](t511.md)和 [T512 发行验收](t512.md)对各节的增量。编号和事务见[数据模型](../data-model.md)。

## 1. 四种编号

| 维度 | 何时变化 |
| --- | --- |
| `taskId / round` | 任务编号保持不变。round 是执行轮次，用户确认返工才开启新轮，验收重新登记只改变验收轮次。 |
| `runId / generation` | 每次启动受管进程分配新执行编号和递增代次。旧进程的回调无权修改新执行。 |
| `sessionId / submissionId / turnId` | 会话可跨进程。TGW 在首次发送前持久化逻辑提交号，断线核对同一提交。已结束的失败回合需要继续时生成新的续作提交号，只传已核实进度和剩余目标。SDK 回报 turnId。 |
| `interactionId / callId` | 前者标识待办，另存 SDK 原交互号，后者标识工具调用。固定源码的引擎拒绝同一会话里重复的 callId：模型输出的调用号与保留上下文里任何一条调用相同时，在授权之前就按 `invalid_response` 结束回合（`model.rs:1430` 的 `validate_new_call_ids`，注释写明「不把重复的号解释为重试许可」；2026-12-21 实测）。关联键仍然带 turn：这是防御性的，不依赖引擎这一条校验，SDK 也把 callId 定义为 turn 内有效。两者不可直接等同。 |

## 2. 受管进程协议 v1

仅专用桥接进程有双向管道。UTF-8 NDJSON，逐帧冲刷，去掉行尾 LF 后每帧最多 1 MiB，读取时即限长，超限拒绝。长消息按完整 UTF-8 字符拆成有序 progress 片段，动作参数不得拆成多个可独立执行的请求。每方向独立从 1 连续编号。启动首帧由 TGW 发出，子进程核对后回 `ready`。两端严格核对版本、执行编号、代次、序号和类型。同方向重复同序同字节只返回已有结果，不重新发送模型请求、发放许可或执行工具，冲突、缺帧和未知控制类型停止执行并核对。stderr 仅允许受限诊断，文本片段永远不递归解析成控制帧。

| 方向 | type | 必要内容与效果 |
| --- | --- | --- |
| TGW → 引擎 | `start` | `taskId,round,submissionId,mode,sessionId,cursor,model,baseUrl,tools,budget`。模式为 `new / resume / continue`，新建时会话为空。明文 Key 不入帧。 |
| 引擎 → TGW | `ready / session` | 版本及能力、会话引用。新会话须等 TGW 持久化并 ack 后才允许发送首条输入。 |
| TGW → 引擎 | `input` | `submissionId,text`。仅新建或续作在会话确认后发送已过滤的指令，恢复原回合只投递已决事项。 |
| 引擎 → TGW | `progress` | 计划、工具开始或结束、最终消息片段及可用的来源游标。TGW 只保存脱敏投影。 |
| 引擎 ⇄ TGW | `model.reserve / model.permit` | 每次模型请求前向 TGW 预扣剩余步数，含压缩等辅助请求。需在引擎请求边界实现，拒绝时不发起推理。 |
| 引擎 ⇄ TGW | `interaction / decision` | 返回本轮中断类型、标识及结构化参数。自动许可、硬拒绝或挂起由 TGW 决定。挂起时先持久化并 ack，再关闭引擎。 |
| 引擎 ⇄ TGW | `tool.request / tool.result` | 工具请求带 session、turn、call、动作名、参数及对应的一次授权引用。TGW 再验策略、运行代次和目标版本后执行，只返回有限结果。 |
| TGW → 引擎 | `ack / cancel` | 已持久化的序号或终止原因。失联、缓冲溢出时停止发起新动作，不丢弃关键帧。 |
| 引擎 → TGW | `end` | 恰好一个终帧，带最终结论、关联提交与检查点。结论取自 RunResult，不能推断自自然语言。上游失败时附带 `provider_error`（分类、是否可重试、HTTP 状态码），分类只用于展示与诊断，不参与额度定性。 |

### 封装与重放

- 每帧必须有 `v:1,runId:string,generation:正整数,seq:正整数,type:string,body:object`。`model.reserve / interaction / tool.request` 在 body 内携带稳定 `requestId`，对应响应 body 附 `replyTo` 指向本次请求序号。`ack` 仅确认已持久化的连续序号，不对 ack 回 ack。拒绝未知动作、非法状态、重复 JSON 键和版本不符。接收方保存本运行已处理帧指纹与可重放结果，旧代次不得在新管道重放。
- `ready` 含 `protocol,engineVersion,capabilities`，须与发布清单一致。`session` 含 `sessionId,submissionId,cursor`。新建顺序为 `start → ready → session → ack → input`，续接先查状态。`progress` 带 `kind,summary,cursor`，文本仅作显示。新进程恢复原待办时重发可验证的 interaction 以关联原决定，TGW 先核对持久化快照再回应，不重建授权。`ack.body.through` 为已持久化的对端连续序号，`cancel.body.reason` 是已接受的停止原因。管道 seq、会话 cursor 和任务事件 seq 三者独立。
- `model.reserve` 携带 `operationId,submissionId,purpose`，purpose 取 `inference / compaction / summary`，其它用途如实上报引擎里的小写名称（9.2；T505b 起校验不再限定三个值）。`model.permit` 返回 `operationId,allowed,remaining,reason`。仅首次收到匹配的允许决定才发一次 HTTP 请求。无许可、超时或重复回包均不得发送。按[预扣事务](../data-model.md)计数，追加后须重新请求被拒的动作，不能使用过期许可。
- `interaction` 带 `sessionId,turnId,sdkInteractionId,kind`，审批还带 `tool,args`，问题带 `question,options`。`decision` 带原标识、`action` 和适用的 `answer` 或一次性 `authorizationId`。挂起返回持久化 ack，完整保存批次后输出 interrupted 终帧。`tool.request` 带 `sessionId,turnId,callId,sdkInteractionId,authorizationId,tool,args`，`tool.result` 返回相同调用键和[工具结果](../plan.md)。任何来自模型文本的伪造控制字段均无效。
- `end.status` 取 `completed / interrupted / failed / cancelled / limited`，必须包含 `submissionId,sessionId,cursor,pending`，有 turn 时带 `turnId`，`pending` 是 SDK 交互号数组，非挂起时为空。只有真实上游错误才附脱敏 `provider_error`。明确的预算拒绝转 budget，其他限制按原因核对。收不到可信退出记录不补成功。两个方向持续读写，首帧握手或关键控制应答超过 30 秒（不含等待模型或工具本身）结束进程并核对，先到的执行时限优先。

一次挂起的终帧示例，编号仅为示意。

```json
{"v":1,"runId":"run-41-a","generation":1,"seq":9,"type":"end","body":{"status":"interrupted","submissionId":"sub-41-1","sessionId":"s-41","pending":["i-7"],"cursor":38}}
```

引擎进程应先排空 SDK 事件并安全关闭会话存储，再报告终帧并退出。`completed` 和已持久化的 `interrupted` 可正常退出，其他异常非零退出。调度器等 EOF 和进程回收后裁决。控制通道须独立于限行输出缓冲，端点持续并发读取，磁盘或管道故障不得卡住事件循环。首版每个会话串行执行有副作用的工具。SDK 批量给出中断时完整持久化，逐项决定，全部解决后才续接。

## 3. 状态与优先级

按以下顺序裁决。凡有写入结果不明，先保存核对标志。取消终止后只保留核对记录，不重新排队。

| 事实 | 任务和运行记录 | 后续 |
| --- | --- | --- |
| 已接受取消、手动暂停、停用、让路、关闭或超时 | 按停止原因分别记 cancelled、paused、paused、yielded、restart、timeout | 终止进程树，等待在途工具结束。新执行前先核对未决写入。超时按安全失败或待核对处理。 |
| 结果不确定、保护机制不可用、下一动作预算不足 | `paused / paused`，细因 `reconcile / safety / budget` | 显示可操作原因，安全机制恢复前不可人工越过。普通 resume 同样返回 409，直到核对完成（续接前的地址核对见 8.5）。 |
| SDK Interrupted 且有可核实的请求 | `paused / paused`，细因 `approval / question` | 不走失败重试、不归档终态，释放资源。普通 resume 返回 409。 |
| Completed、退出 0、终帧唯一、无未决操作及未消解失败且交付核对通过 | `done / success` | 普通任务进入原验收路径，规范任务回调审阅。只执行一次。 |
| 非零退出且最后一条模型调用符合原额度规则 | `waiting_quota / quota` | 原间隔、累计上限和让路规则。SDK 报错文案及 HTTP 429 本身均不足以定性。 |
| 其余已确认安全失败，含无终帧或交付缺失 | `queued` 或 `failed`，按原失败原因记录 | 仅按 002 允许的一次自动重试。不得重复未知副作用，已结束的回合不得重复提交原指令。 |

调度器串行受理命令。取消先于其他已受理的停止原因，同一代次其他停止取首个已接受者。进程异常退出不等同服务重启，按实际证据进入核对或失败。先登记所有未决事实，按安全、核对、预算、审批、问题顺序给出主因。手动暂停或停用不丢待办。最后一项解决且无独立暂停时，待办解决与 `paused → queued` 在同一事务，使用专用命令，不能绕过原全局暂停与资源选择。若触发额度让路的任务在恢复后改等人工，解除该任务的额度阻塞并重算，让无关任务继续。普通暂停、额度等待和让路原因不得被迟到的待办覆盖。结束执行、累计 token、状态迁移和证据写入以 runId 判重，已结束执行直接返回，不重复累计或触发回调。

## 4. 崩溃窗口与写入一致性

1. **建会话**　调度器先记录绑定和稳定提交号。引擎用 `new_session_in` 或 `Harness::resume`。首次调用 `send_with_id`，恢复先读 `Session::state` 并对照已保存的 SessionRef、提交号、游标及运行记录。检查点仅在事件已处理后推进。不能把「没收到结果」当作「未发送」。续接用的回环地址必须与创建会话时相同。
2. **审批**　TGW 规范化参数，绑定策略版本、工作根身份、目标写前摘要和拟写内容摘要。按下文先核对 SDK 事件与实际回调，禁止靠到达顺序或同参猜测。决定先持久化，重新取得执行位后核对原中断仍存在，再 `respond`，只用 `ApprovalDecision::Once`、拒绝或回答。答复后用 `resume` 或检查点接续，禁止重发初始任务。投递后崩溃先查 SDK 状态，已消费的决定不得二次投递。
3. **执行写入**　TGW 在事务中登记唯一意图和预期新版本，消费对应一次授权。工作协程持有效执行许可，写入前再次验证根、权限、取消信号和文件身份。写后回读，记录回执再答复模型。重复同键同参返回已存结果，同键异参拒绝。不得用新 callId 重放已完成的同一批准。
4. **恢复**　先确保旧进程和检查子树已退出，再判定可恢复性。原版本仍在且可证明尚未提交时才可继续原意图。已持久化回执可复用。只有内容相同而无法确认写入归属时不得伪造回执。无法判断则待核对，给出当前差异、最后步骤和风险。用户可确认保留现场、重新规划剩余目标或取消，旧许可失效。确认现场不等于验收通过。
5. **通知**　SDK 日志与 TGW 主库无跨库事务。按业务键去重，进度可重建，关键证据不可丢。已收完成帧但没有可信退出记录时先核对，不以重放事件直接补成功。重启扫描补齐已提交未通知的归档、规范回调和待办，不重跑中断的验收检查。

### 应用回调放行条件

1. 在决定之前，按绑定、会话、turn、SDK 交互号保存规范化审批对象。参数按工具封闭结构校验，规范路径后由 Go 服务端以确定性字段顺序编码 UTF-8 JSON，使用 SHA-256 摘要。绑定目标身份、写前版本（新建用 `absent`）、拟写摘要与策略版本。显式批准和预授权均生成独立一次许可。
2. 独立事件消费者从可信 SDK 日志读取 `tool_started`，建立 `(sessionId,turnId,callId) → sdkInteractionId`。回调从 `ToolContext` 取得前者和工具名，验证事件、审批、实际参数和当前运行全部一致。回调先到时暂存并并行补读日志，不能阻塞事件消费者。限时 30 秒或更早的剩余时限。`tool_finished` 只作事后核对。
3. 未匹配、缺失字段、一对多、跨轮或参数冲突均不执行，记录证据转待核对。已明确拒绝的仅记录未执行。SDK 如不能在回调前提供映射，在固定源码副本用补丁传递同一标识，并重跑乱序、冲突和恢复测试。任何路径都不能按名称或相同参数挑选许可。「跨轮」在固定源码上无法用重复的 callId 构造（引擎在授权前就拒绝，见第 1 节），改用**不同 turn、不同 callId、相同工具与相同参数**验证：两个回合各对各的映射，第二次不会命中第一次的许可（2026-12-21 实测，两回合各放行一次、各执行一次）。
4. 关联门拒绝时不能用「声明的工具失败」答复 SDK。回调以 `ToolFailure` 结束时，引擎把它当作「工具跑了但没做成」：把原因回给模型、继续本轮，终态仍是 Completed（2026-12-21 实测，参数冲突注入 4 次，引擎记 4 条 `tool_finished{executed:true, isError:true}` 后报 Completed）。拒绝必须以未声明的失败结束回调，引擎随即结束本轮、不再发模型请求，由 TGW 按第 3 节转待核对。

### 五个强杀窗口的预期

| 中断点 | 重启后唯一允许的处理 |
| --- | --- |
| 待批准 | 复原原待办，未经决定工具执行 0 次。 |
| 决定已保存、尚未投递 | 原中断仍待答才投递一次；已消费只补状态，不能确认则待核对。 |
| 写前意图已存 | 可证明尚未提交且身份与权限未变才接管同一意图；仅文件内容未变不足以重做。 |
| 写后未持久化回执 | 缺归属证据时停在待核对，禁止再次写入或伪造成功。若回执已持久化但响应丢失，只补结果。 |
| 终帧已收、收尾未完成 | 开始收尾前须同时有可信正常退出和完整交付证据。缺一项先核对，已提交的只补幂等善后，重复验收 0 次。 |

**T508 断点演练**：待批准时直接结束隔离的 TGW。决定已持久化时用另一任务占住唯一执行位，核实决定尚未投递后结束 TGW。写前意图已存、文件已写但回执未存、收到终帧但尚未回收、回收与终帧已持久化但尚未裁决，使用仅在演练构建内存在的断点逐一验证。同端口、同数据目录重启，旧代次无可信交付结论时先停在核对，禁止因回收时间已知而重发任务。已回收且能核实的用量只累加一次，未回收时保留活动时长下界。重启建立核对待办时递增决定版本。没有终帧但已正常回收且没有不明动作的旧计时恢复规则不变。

## 5. 看板和 CLI 增量

T510 按[看板、命令行与会话管理实施契约](t510.md)接入。第 10.12 节记录 T506 当时的最小接口，第 12 节规定决定与判重。T510 补齐提交预览、跨页筛选、跨轮事件、会话清除和客户端交互。

T511 启用后，项目普通任务和项目草稿的预览、受理、详情及收紧权限增加[资料授权与回执](t511.md)。显式使用资料的只读任务同样必须回送预览摘要。无资料任务沿用 T510。

沿用现有 Host 校验、`X-TGW-Session`、错误结构及分页约定。旧 agent 可省略所有新增字段。写操作由调度器串行裁决。待办号、版本和 requestId 均由服务端校验。所有查询响应只返回脱敏数据。

### 配置、提交和权限

- `POST /api/agents/scan` 从发行清单固定路径发现引擎，忽略传入的扫描目录。`GET /api/agents/{id}` 对受管种类增加 `managed:{version,protocol,selfTest,reason,capabilities}`，自检取 `ok / missing / incompatible / failed`。启用沿用 `ackUnattended: true`、`mainGroupId`，自检不通过或指定命令模板、可执行路径、子组返回 422。停用和换组沿用 002。变更后继续原会话前必须复核组及端点，不能证明一致就停在待核对。

  **受管种类的登记与启用**（2026-12-21 补，实现细节）：

  - `POST /api/agents/scan` 的响应在 `found` 之外增加 `managed`：无论请求带不带 `paths`，都只从 `tgw.exe` 同目录的[发行清单](../plan.md)第 2 节发现，不看 PATH、不看扫描目录。包里没有引擎时 `managed` 是 `null`。受管种类不进入按名字扫描的登记表。
  - `POST /api/agents` 登记 `kind: "openworker"` 时，`exePath` 与 `version` 由 TGW 从包里取：这两个字段可以不带，带了也被忽略（002 的「`exePath` 必填」只对扫描出来的种类成立）。登记后的 `GET /api/agents/{id}` 恒带 `managed`（每次读取现算，不落库），`exePath` 是宿主路径。
  - `POST /api/agents/{id}/enable` 对受管种类在 002 的 `ackUnattended`、`mainGroupId` 之外，要求 `ackManagedRisk: true`：使用者已阅读并确认受管引擎的风险说明（可读的内容、模型发送范围、文件写入与费用风险）。缺这个确认返回 `422`，`code = managed_risk_ack_required`。自检不是 `ok` 时返回 `422`，`code = managed_self_test_failed`，`error.message` 是 `reason`。
  - 受管种类不支持子 agent 档：`PUT /api/agents/{id}/subagent` 返回 `422`，`code = subagent_unsupported`（与 002 相同的码）。`POST`/`PATCH /api/agents` 带 `cmdTemplate` 或 `exePath` 时返回 `422`，`code = managed_field_not_allowed`。
  - 重复登记：库里已有一个受管 agent 时再登记返回 `409`，`code = managed_already_registered`（一个 TGW 只带一份引擎）。
  - 登记或启用之后、继续原会话之前，复核组与端点不能证明一致时停在待核对（FR-512）。
- `POST /api/tasks/preview` 只读解析与提交相同的请求，返回 200 和 `agentId,source,execution,acceptance,budget,policyDigest,warnings`。无模型调用、写入、任务或授权副作用。新看板和 CLI 对受管任务先预览再提交，回送 `policyDigest`。服务端按最终策略、预设、风险范围及依赖版本重算，过期返回 409。旧客户端省略摘要时只可用逐次审批默认值，不接受预授权。草稿调度用 `policyDigests`（键为十进制草稿 ID，值为该项摘要）整批核对。草稿预览以 `projectId,draftId` 解析服务端草稿和同批依赖，可附批次统一验收方案。内部规范任务由服务端按固定策略预览和校验，不能从提示词授予权限。
- 受管规范拆队列使用核实过的文本，草稿带只读 `specGenTaskId`，提示词不得要求勾改已锁版的清单。预览与转正按该版本复核三文件、项目与确认状态，失效返回 409。草稿预览的 `source=draft`，采用保存的策略和前置关系，摘要绑定草稿内容、前置草稿、最终 agent、检查清单与验收方案。免批目录或调试检查缺少摘要时返回 422，提交了过期摘要返回 409，整批不转正。

- `POST /api/tasks` 和草稿新增可选 `execution`，含 `readRoots`、`writeRoots`、`createRoots`、`modifyRoots`、`requiredFiles`、`debugCheckIds`。目录项均为相对工作根的路径数组。读写边界缺省为工作根内的合规文件，显式空数组关闭对应能力。`createRoots` 和 `modifyRoots` 只表示写边界内免逐次批准的子目录，缺省均为空。边界之外硬拒绝。`requiredFiles` 为 `{path,change}` 数组，`change` 取 `create / modify / either`，CLI 默认 `either`。`debugCheckIds` 是提交时逐项勾选的可信检查预设，缺省为空数组，表示执行中不开放任何调试检查；列表里的预设是这项任务在执行期可被模型调用的完整白名单，执行中不为此暂停，未列入的预设一律不可用。规范任务由后端进一步收窄。引用越界、非法预设、未授权附件返回 422。项目默认值解析后回显实际策略，批量调度失败不得留下部分授权。
- 调试预设及其可变输入见 [004](../../004-task-acceptance/contracts/dashboard-api.md)。`writeRoots` 必须覆盖所有免批子目录，免批列表禁止根目录。必交路径唯一且可读可写。规范生成及修订后端固定写根和三份交付物，关闭调试。生成仅允许在服务端分配的 `specs/<目录>` 内写入，修订沿用已登记的目录，均不授予免批写入。生成的三份文件要求 `create`，修订按 `either` 核对，至少实质修改或补齐一份，未改的非空文件标 `source=carried`、`fromSource=spec`。同项目、同规范、同 agent 才续用上次成功的受管会话，修订使用独立任务和预算。普通任务对锁版规范的写入在审批和实际执行前均硬拒绝。P2 资料工具以 `attachmentIds` 逐项授权，知识库开关 `execution.allowKnowledge` 缺省 false。自由任务或能力未启用时明确请求这些资料返回 422。
- `POST /api/tasks/{id}/execution/restrict` 接收 `{round,version,requestId,execution}`。只能收紧当前策略，缺省字段保持，禁止修改必交物。已有访问按原策略、当前配置和收紧结果取交集。立即使不再匹配的许可失效，停止越权的在途动作，旧会话含已撤权内容时禁止再发送该上下文，转待核对。返工续用原会话时，收紧权限和核对能否保持会话均须回查同一作用域、会话的跨轮读取记录；写入归属与费用仍按本轮计算。`DELETE /api/tasks/{id}/execution/session` 接收 `{round,version,requestId,confirm:true}`，按[留存规则](../data-model.md)检查终态和共享引用。两者成功均返回 202 与最新快照，冲突 409，越权扩大或缺确认 422。

### 详情与待办

- `GET /api/tasks/{id}` 附加 `execution`，含 `round`、`version`、`waitReason`、`pending[]`、`artifacts[]`、`budget`、`lastSeq`。顶层 `blockedBy` 仍仅表示未通过的前置任务编号。列表增加 `needsAction=true` 跨页筛选。`GET /api/tasks/{id}/execution/events?after=0&limit=100` 返回按任务递增的脱敏事件、下一游标和是否截断，过期时引导重取快照。事件提交后沿用 `tasks.changed` 触发刷新，按 002 每秒合并，断线按游标补读。
- `round` 为执行轮次，`version` 为任务级决定版本，仅策略、待办或可用动作变化时递增，普通进度不使决定过期。`waitReason` 取第 3 节的细因或 null。`pending[]` 含 `interactionId,kind,actions,expectedDigest,summary` 以及适用的 `path,diff,options`。`artifacts[]` 含 `path,change,before,after,source,status`。`budget` 含 `limit,used,remaining`，各为 `{model,tool,debug}`，另给 `attempt,activeMs,maxRunMs` 和保留截止时间或保护原因。
- `after` 为任务级排他游标，默认 0，`limit` 默认 100，范围 1 至 500。200 返回 `{items:[{seq,round,runId,at,kind,summary}],nextAfter,hasMore}`。升序去重，空页返回传入游标。非法参数 422，早于 minAfter 或超过 lastSeq 返回 409 `cursor_expired`，重取同一快照及其 lastSeq 后继续。实时通知只触发刷新，不能单靠推送推进游标。
- `POST /api/tasks/{id}/execution/interactions/{interactionId}` 接收下例。`action` 按类型限定为 `approve_once / deny / answer / reconcile / extend_budget`，回答用 `answer`，只接受原问题选项。核对带 `expectedDigest` 和 `resolution:keep|replan`，分别表示确认当前事实后续接可证实的剩余步骤，或作废旧许可并按剩余目标另建续作。涉及未核实时长须回送 `acceptedActiveMs` 匹配已展示下界。安全机制未恢复、原端点不可用或无安全续接路径时不提供 keep。重规划也不能突破原授权、补造成功或重置预算。服务端从存储取参数，禁止客户端替换工具、文件、正文或命令。

```json
{"round":1,"version":4,"requestId":"review-41-7","action":"approve_once","expectedDigest":"sha256:示意值"}
```

| 当前待办 | 可用动作及服务端效果 |
| --- | --- |
| `approval` | `approve_once` 绑定展示的目标与拟写摘要，`deny` 只拒绝本次请求。目标已变时使原决定失效，返回 409，生成新预览并重新走授权。持久化的批准不等于工具已执行。 |
| `question` | `answer` 必须与给定选项逐字一致，越界或空答复返回 422。 |
| `budget` | `extend_budget` 只接受当前预算版本，按 FR-518 增加一份。额度、文件或策略核对不能用追加预算解除。 |
| `reconcile` | `reconcile` 绑定展示的现场摘要。`keep` 不覆盖现场，`replan` 改用核实过的剩余目标。原会话不可续接时，只有明确选择重规划且能隔离旧上下文，才可新建会话。无法证明属于本轮的文件不能补记为引擎交付。 |
| `safety` | 只可在恢复保护机制后用 `reconcile` 触发服务端重验，仍不安全返回 409。所有未终结类型均可走原取消路由。 |

所有动作都提交 `round,version,requestId,action`。一次审批、拒绝及核对须回送服务端给出的 `expectedDigest`。摘要统一为 `sha256:` 加 64 位小写十六进制，示例用占位值。首次接受返回 202 和最新待办快照。同 requestId 同请求返回原结果，异参、过期或冲突返回 409。目标不存在或不归本任务返回 404，动作不匹配返回 422，调度器不可用返回 503。幂等检查先于版本冲突判断。取消沿用原路由并使未消费许可失效。

- `tgw task submit --agent <名称>` 沿用原提交语法，新增可重复的 `--require-file <相对路径>`。无显式预授权时使用安全默认值。查看与跟随只显示等待类型和 `/tasks/<编号>` 链接，保持旧退出码，审批经看板完成。路径按工作根解析，重复路径或非法参数退出 2，服务端拒绝退出 5。挂起时跟随继续等待，原因变化时打印一次链接，`--json` 的提示只到 stderr。
- 任务页保留原八列，新增「待我处理」筛选和详情分区「步骤、待办、文件、验收」。批准弹窗显示完整可审阅差异，隐藏敏感值，差异不能安全展示时禁止盲批。验收仍走已有独立接口。

## 6. 引擎侧实测约束（2026-12-18）

以下由 [Phase 1 实测](../research/2026-12-18-engine-probe.md)确认，是实现受管进程时必须遵守的引擎行为，不是提案。

| 约束 | 引擎行为 | 对实现的含义 |
| --- | --- | --- |
| 工具回调与审批的关联 | `tool_started` / `tool_finished` 事件带 `interaction_id`，与 `interaction_required` 的编号相同 | 关联事件与回调须用 session、turn、call 联合键，再核对交互号，见第 4 节 |
| 工具失败时的终态 | 部分工具 `isError: true` 时引擎仍返回 Completed 和一句总结 | 终帧的 `status` 不能单独决定成功，必须结合工具回执与交付核对 |
| `tool_finished.executed` 的含义 | 这个字段只表示「调用获得过批准」（`response != "deny"`，`runtime.rs:4971`），不表示宿主真的执行了。宿主拒绝执行或执行前崩溃时它仍是 true | 工具是否执行只认宿主自己的回执（`tool.result`）。会话库里的 `tool_started` 数、`executed` 数都不能当作执行次数 |
| 失败终态的粒度 | `RunResult.status` 在 429、503、流中断下都是 `Failed("failed")`；分类在 `turn_completed` 事件的 `provider_error` 里（`category`、`retryable`、`http_status`、`code`） | 终帧要带上 `provider_error`；额度判定只看网关调用记录，引擎文案与分类都不参与定性 |
| 同一次生成的重试 | 上游主循环默认至多尝试 3 次；`tgw-single-attempt` 补丁后为 1 次 | 正式桥接工程必须开启这个特性构建 |
| 模型请求前的预算 | 引擎自带步数上限在请求前生效，超限工具记 `executed:false, code:turn_limit_exceeded` | TGW 侧的预扣仍要实现（`model.reserve / model.permit`），两者不是一回事 |
| 预算耗尽时的辅助请求 | 引擎会再发一次不带工具的收尾摘要请求 | 预扣要把这类辅助请求计入 |
| 会话与网关地址 | 会话保存 provider 的地址，续接时地址不同即拒绝 | 续接必须用创建会话时的同一回环地址；地址变了就停在待核对 |
| 跨进程恢复 | 恢复后 `resume()` 直接返回原待办，不重发模型请求；`turn_recovered` 记 `recoverable`、`automatic_replay=false` | 不需要为续接另发初始任务 |
| 取消 | 待办未答复即可取消，之后 `resume()` 返回 Cancelled，待办不再弹出，会话仍可用 | 取消优先于待办；取消后收到的迟到决定不得生效 |
| 拒绝 | 工具不执行，只记一条 `tool_finished{denied:true}`；回给模型的消息明确禁止重试或变相绕过 | 拒绝记录不产生执行痕迹；仍会有一次模型调用把结果回传 |
| 提问 | 答复必须命中引擎给出的选项之一，否则报 `Answer must match an offered option` | 首版只接受给定选项，无可用选项时进入待核对 |
| 发给模型的工具名 | 注册名 `app.read`，模型看到的是 `app__read` | 工具名单与白名单按模型侧的名字核对 |
| 控制通道 | 验证程序的 stdout 里没有密钥、Authorization 头和 messages/tools 正文 | 旧扫描器只做了有限检查。正式管道仅传必要的过滤后指令和工具数据，完整模型报文及凭据不得入帧 |
| 启动与续跑开销 | 引擎启动时整读宿主、每次续跑整读 runner，各算一次摘要 | 两个可执行文件都必须是 release 加 strip |

## 7. 宿主的自检入口（2026-12-21 补，T504 解析、T505a 实现）

受管宿主 `tgw-openworker.exe` 支持两个**不调用模型、不读状态目录、不写任何文件**的入口。TGW 在登记与每次展示受管 agent 时调用它们，结果决定 `managed.selfTest`。

| 调用 | 成功时 | 失败时 |
| --- | --- | --- |
| `tgw-openworker.exe --version` | 退出码 0，stdout 只有一行 JSON：`{"protocol":1,"engineVersion":"…","bridgeVersion":"…","capabilities":["…"]}` | 非 0 退出、输出不是合法 JSON 或缺字段，都算 `failed` |
| `tgw-openworker.exe --self-test` | 退出码 0，stdout 只有一行 JSON：`{"ok":true,"runner":"<runner 的 SHA-256>"}`。它自己找到同目录的 runner、整读一遍算摘要、启动 runner 做一次握手后关闭 | 非 0 退出或 `ok` 不为 true，算 `failed`；`message` 字段（可选）给出原因，TGW 原样展示但截到 500 个字符 |

两个入口都从**宿主所在目录**找 runner，不看 `OPENWORKER_EXECUTABLE`——受管进程不设这个环境变量。每次调用限时 60 秒（runner 约 30 MB，整读加启动在慢盘上可能要十几秒），超时算 `failed`。

TGW 的判定顺序（前者优先）：

| `selfTest` | 条件 |
| --- | --- |
| `missing` | 清单读不了或不合法、清单里的文件不存在、文件摘要与清单不符 |
| `incompatible` | 清单的 `protocol` 不等于 TGW 实现的版本；或 `--version` 的 `protocol`、`engineVersion`、`capabilities` 与清单不一致 |
| `failed` | `--version` 或 `--self-test` 失败、超时、输出不合法 |
| `ok` | 以上都通过，且 `--self-test` 报告的 runner 摘要与清单一致 |

`--version` 与清单不一致按 `incompatible`：说明包里的两个文件不是同一次构建的产物，换了其中一个。

## 8. 协议 v1 实施细则（2026-12-21 补，T505 定稿；两端的实现以此为准。2026-12-22 按 T505 真实演练的结果补充了 8.4 的实测与 8.5）

第 2 节给出帧的语义；这里把实现所需的字段、枚举、状态机与时限定死。冲突时以本节为准。除特别说明外，body 字段名是驼峰式，值里的标识符是 ASCII 的 `[a-z0-9_-]`，长度上限按 UTF-8 字节。允许下划线是因为引擎给出的标识符是 snake_case：`operationId` 取自引擎的 `crate::id(prefix)`，形状是 `<prefix>_<32 位十六进制>`（如 `attempt_…`），用途名如 `auto_approver`。TGW 自己生成的标识符（`requestId`、`runId`）不带下划线。

### 8.1 封装

- 帧是一行 UTF-8 JSON，`
` 结尾（发送端写 `
`，接收端容忍末尾 `
`）。空行跳过。整行（含封套）超过 1 MiB 拒绝：写入方不再发送后续帧，读取方按协议错误停止执行（与「冲突、缺帧、未知控制类型」同一处置）。
- 封套字段：`v`（数字 1）、`runId`（非空字符串，两端一致）、`generation`（正整数，两端一致）、`seq`（本方向内从 1 连续递增的正整数）、`type`、`body`（对象）。出现重复 JSON 键、未知顶层字段、`v` 非 1、`runId`/`generation` 与本运行不符、`seq` 跳号、回退或重复：立即按协议错误停止执行并进入核对（第 3 节的 reconcile）。对端已确认（ack）过的帧不重发。
- 同方向「重复同序同字节只返回已有结果」的语义：同一序号的重复帧被丢弃（读取方已把它计入已处理集合），不产生副作用，也不发错误帧；如果是请求（`model.reserve / interaction / tool.request`），丢弃前的响应（若已发过）不再重发。这是对**重发旧帧**的容错，不是对「跳号」的容错。
- `requestId` 在一次运行内唯一，形如 `<用途>-<序号>`（如 `reserve-1`、`ix-2`、`tool-3`），由发起方生成。响应帧的 `body.replyTo` 是被响应帧的**序号**（数字）。

### 8.2 状态机

两个方向各有一个小的状态机，收到状态之外的帧按协议错误处理。

TGW 侧（按收到的帧分类）：`await-ready → ready → await-session → session → running → end → [closed]`。`start` 由 TGW 发出后启动 30 秒握手计时；`ready`、`session`、首条关键应答（对 `ack`、`decision`、`tool.result`、`model.permit`、`cancel` 的回应帧——即对端下一个发给 TGW 的帧）各自重新计时 30 秒；等模型或工具本身执行的时间**不计时**：宿主在长操作前发 `progress{kind:"wait"}`，TGW 收到后暂停该计时器，收到下一个非 wait 的帧恢复。计时器到期按第 3 节 reconcile 处理（杀进程树，任务转 paused，细因 reconcile）。

宿主侧（按收到的帧分类）：`await-start → start → (新建) await-ack → ack → await-input → input → running → (重复) running`；resume/continue 模式跳过 `session`/`ack`（TGW 在 `start` 里已带会话引用，宿主核对后直接进入可收 `input` 的状态）。`cancel` 在任何状态都接受。宿主发出的每个帧都带自增 `seq`，不等待确认才发下一帧（TGW 用 `ack.body.through` 告知已持久化到哪一帧）；但 `input`（新会话）必须等 TGW 对 `session` 的 `ack` 之后才发。

### 8.3 各帧的 body 字段定稿

| type | body 字段（发起方 → 响应方） |
| --- | --- |
| `start` | `taskId:string, round:int, submissionId:string, mode:"new"/"resume"/"continue", sessionId:string(空串=新建), cursor:int(新建为 0), model:string, baseUrl:string, tools:[string](模型侧别名，如 `app__read`；T505 阶段恒为 `[]`，T506 起恒为五个 `project__*`，见第 10.1 节), budget:{model:int, tool:int, debug:int}(剩余额度；T505 阶段宿主不使用它，仅记录) |
| `ready` | `protocol:int, engineVersion:string, bridgeVersion:string, capabilities:[string]`。protocol/engineVersion/capabilities 必须与发行清单一致，不一致按 `incompatible` 进入待核对 |
| `session` | `sessionId:string, submissionId:string, cursor:int`。`submissionId` 回显 `start` 的值；`cursor` 是会话日志当前游标（`Session::snapshot` 的 `cursor`） |
| `input` | `submissionId:string, text:string`。`text` 是服务端过滤后的最终提示词，至多 1 MiB − 256 字节（封套开销留量）；超长由 TGW 拒绝提交而不是拆帧 |
| `progress` | `kind:"plan"/"tool"/"text"/"wait"/"usage", summary:string(≤4096 字节，已脱敏), cursor:int`。长文本由宿主按完整 UTF-8 字符拆成多条 `text`，按 `seq` 顺序重接；`wait` 表示宿主在等模型或工具（TGW 暂停 30 秒计时）；`usage` 不入账（模型用量只按网关调用记录累计，FR-504） |
| `model.reserve` | `requestId:string, operationId:string, submissionId:string, purpose:string`。受管执行里出现的是 `inference / compaction / summary`；其它用途如实上报引擎里的小写名称，非空的 `[a-z0-9_-]` 即可（9.2） |
| `model.permit` | `replyTo:int, requestId:string, operationId:string, allowed:bool, remaining:{model:int, tool:int, debug:int}, reason:string(拒绝原因；允许时为空串)` |
| `interaction` | `requestId:string, sessionId:string, turnId:string, sdkInteractionId:string, kind:"approval"/"question"/"safety"`；approval 另带 `tool:string, args:object`；question 另带 `question:string, options:[string]`；safety 另带 `code:string`。SDK 一次给出多条中断时，每条一个 `interaction` 帧（seq 递增），TGW 逐条决定 |
| `decision` | `replyTo:int, requestId:string, sdkInteractionId:string, action:"approve_once"/"deny"/"answer"/"suspend"/"cancel"`；answer 另带 `answer:string`（必须逐字命中 `options` 之一）；approve_once 另带 `authorizationId:string`（一次授权的引用，T506 起，第 10.2 节） |
| `tool.request` | `requestId:string, sessionId:string, turnId:string, callId:string, sdkInteractionId:string, authorizationId:string（T505 阶段为空串；T506 起是待办行记下的一次授权号，第 10.5 节逐项核对）, tool:string(模型侧别名), args:object` |
| `tool.result` | `replyTo:int, requestId:string, callId:string, turnId:string, result:{ok:bool, code:string, summary:string, version?:string, data?:object, nextOffset?:int}`。code 取 `invalid / denied / conflict / missing / unsupported / too_large / io / interrupted / check_failed`（plan 第 4 节）；T505 阶段 TGW 对一切 `tool.request` 回 `ok:false, code:"unsupported"`（工具路径未接通，一律关闭），宿主把它按「声明的工具失败」回给模型——这是第 4 节第 4 条的允许情形：拒绝发生在 TGW 侧且如实声明，不是关联门的暗拒。T506 起五个 `project__*` 工具按第 10 节真实执行，其余别名仍是 `unsupported` |
| `ack` | `through:int`（已持久化的对端连续序号；两个方向都可以发，不对 ack 回 ack） |
| `cancel` | `reason:"cancelled"/"paused"/"yielded"/"restart"/"timeout"`（对齐 002 的 end_reason 词表；宿主收到后取消当前回合、排空事件、发 `end`） |
| `end` | `status:"completed"/"interrupted"/"failed"/"cancelled"/"limited", submissionId:string, sessionId:string, cursor:int, pending:[string](SDK 交互号), turnId?:string, providerError?:{category:string, retryable:bool, http_status?:int, code?:string}, detail?:string(≤2048 字节的脱敏说明，如 limit_reached 的 reason)` |

`end.status` 的映射（宿主实现，来源只能是 `RunResult`）：`Completed → completed`；`Interrupted → interrupted`（TGW 已决定挂起，pending 是 SDK 交互号数组）；`Cancelled → cancelled`；`Failed(reason) → failed`，且 `RunResult.provider_error` 存在时附 `providerError`；引擎的 `limit_reached` 存在且与 `Failed` 并存时仍按 `failed`（预算定性属于 TGW，宿主如实附 `detail`）。TGW 发过 `cancel` 后宿主把 `Cancelled` 映射为与 `cancel.reason` 对应的状态词（reason=`timeout` 时 status 用 `failed`、`detail` 写明超时；其余用 `cancelled`）。`interrupted` 的退出码是 0；`failed` 的退出码是 3；`completed`、`cancelled` 是 0；进程被 TGW 杀掉时没有终帧，由退出报告裁决。

### 8.4 T505 阶段一律关闭的路径

Phase 2 注记「未完成的授权或检查路径一律关闭」。在 T505：

- 宿主不注册任何应用工具（`tools` 恒为空数组），所以不存在应用工具回调，`tool.request` 在 T505 不会由回调产生。TGW 侧已实现 `tool.request / tool.result` 的编解码、校验与应答（`tool.result{ok:false, code:"unsupported"}`），并有测试覆盖；宿主侧按设计不发送，也还没有这两种帧的编解码。接通在 T506。
  - **T506 起以第 10 节为准（2026-12-24）**：宿主注册五个应用工具并发送 `tool.request`，TGW 核对授权后执行、回 `tool.result`。**T506a 起注册第六个 `project.check`**（第 11 节）。本条其余内容是 T505 阶段的行为。
  - **实测（2026-12-22）**：假上游让模型输出一个不在工具列表里的调用名（`app__write`）时，引擎把它当作一次普通的内置工具调用——在下一次模型请求里带回一条 `role=tool` 的结果（`tool_call_id` 就是那个调用号），不产生 `tool.request`，回合照常结束。证据：[tests/drill/v4_managed_run_test.go](../../../tests/drill/v4_managed_run_test.go) 的 `TestV4DrillManagedUnknownToolName`。T505 没有应用工具，所以这条路径碰不到 TGW 的工具执行，也没有写入。
- `interaction` 仍然会发生（提问、计划的审批）。TGW 对 T505 阶段的每一条 `interaction` 都回 `decision{action:"suspend"}`：宿主收到后按第 4 节第 2 条挂起——先持久化（SDK 自己的会话存储已持久化待办），向 TGW 发 `ack{through:当前序号}`，然后发 `end{status:"interrupted", pending:[...], ...}` 并退出（退出码 0）。TGW 把任务转 `paused`（细因 `approval` 或 `question`），终帧核对通过后释放执行位。`decision` 的其余 action（`approve_once / deny / answer / cancel`）已实现并有测试，接通在 T507。
  - **等待连接存在与否看 `wait_reason`，不看代次**（2026-12-22 补）。待批准、待回答带 `waiting_generation`（要连到提出请求的那一代进程）；待核对（第 3 节的 reconcile，含 FR-512 的地址变化）不绑定代次。两种都是未解除的等待：`worker_tasks.pending` 置位、调度器不启动、普通的「继续」被拒。只看代次会把待核对漏掉。证据：[internal/store/migrate011_test.go](../../../internal/store/migrate011_test.go) 的 `TestWorkerWaitFollowsReason`。
  - **普通的「继续」不能跳过待办**（FR-510，2026-12-22 实现）：`POST /api/tasks/{id}/resume` 对有等待连接的受管任务返回 `409`、错误码 `pending_decision_required`，任务保持 `paused`，不启动宿主。在那之前它被放回排队，而调度器每轮都因为等待连接不启动它，任务无声地停在排队中。解除等待的命令在 T507 接通。证据：[tests/drill/v4_managed_run_test.go](../../../tests/drill/v4_managed_run_test.go) 的 `TestV4DrillManagedPlainResumeRejected`。
  - **实测（2026-12-22）**：模型调用 `ask_user` 提问后，真实宿主发 `end{status:"interrupted"}` 并以 0 退出，运行记录 `concluded`，任务转 `paused`、细因 `question`。这一阶段的决定不单独落 `decision` 事件，记在 `run_end` 的摘要里（「待办 1 项」）；T506 起应用工具的每条决定（`approve_once / deny / suspend`）都落 `worker_interactions` 与 `decision` 事件（第 10 节）；提问的回答与人工决定的接口留给 T507。证据：同上文件的 `TestV4DrillManagedSuspendOnQuestion`。
- `model.reserve` **在 T505 阶段**宿主侧不发送（引擎的请求边界在 runtime 内部）；TGW 侧实现了解析、查重与 `model.permit` 应答，收到就回 `allowed:false, reason:"budget gate not open"`。`requestId` 在一次运行内重复出现按协议错误处理（静默丢弃的只是「同序号同字节」的重复帧）。宿主侧当时没有这两种帧的编解码。
  - **T505b 起以第 9 节为准（2026-12-23 实现，发行包已重建）**：宿主经引擎里的发送前闸门对每一次模型请求发送 `model.reserve`，TGW 按轮次预算真实裁决（预扣、许可与预算耗尽的裁决在 9.5，真实进程的实测在 9.2 的实测边界表）。本条描述的「一律不许可」是 T505 阶段的行为；带 `tgw-request-gate` 特性的发行包重建之后不再出现。
  - **证据（2026-12-22 核对后订正）**：本条原写「两端都有测试」，核对后不成立——宿主侧没有实现，TGW 侧当时只有协议库的 body 校验（[internal/workerproto/proto_test.go](../../../internal/workerproto/proto_test.go) 的 `TestBodyValidators`），调度器的应答路径没有用例发过这两种帧。T505 当时补的是 `TestManagedClosedPathsStayClosed`（两种请求各得到如实拒绝）；T505b 接通预扣之后它改名并收窄为 [internal/scheduler/managed_test.go](../../../internal/scheduler/managed_test.go) 的 `TestManagedToolRequestStaysClosed`（只剩 `tool.request`：回 `ok:false, reason:"unsupported"`，应答的关联字段与 `replyTo` 正确，拒绝不中断执行、不产生待办；同一个用例断言 `model.reserve` 得到真实许可）。`TestManagedRepeatedRequestIsProtocolError` 不变。逐个改坏实现——把 `allowed` 改成 true、去掉拒绝原因、不回 `tool.result`、把 `ok` 改成 true 时 `TestManagedClosedPathsStayClosed` 失败；不查请求号时 `TestManagedRepeatedRequestIsProtocolError` 失败。
  - **T506 起（2026-12-24）**：工具路径按第 10 节接通，`TestManagedToolRequestStaysClosed` 换成 [internal/scheduler/managed_tools_settle_test.go](../../../internal/scheduler/managed_tools_settle_test.go) 的 `TestManagedToolRequestWithoutAuthorizationStopsRun`：没有经过审批的 `tool.request` 不再得到 `unsupported`，而是不回 `tool.result`、终止进程、转待核对；同一个用例仍断言 `model.reserve` 得到真实许可、余额扣减一份。
- **`progress` 只映射 `TextDelta`**（2026-12-22 实测修正）。引擎的事件流里 `Message` 是合并后的助手消息，与逐段的 `TextDelta` 内容重复；两种都映射会让同一段文本在事件里出现两次。宿主只映射 `TextDelta`；`PlanUpdated / ToolStarted / ToolFinished / ProviderError` 映射为 `plan / tool` 步骤；其余事件在转发之前先发一条 `wait`（第 8.2 节的计时暂停）。
- **运行编号不出网关**。`X-TGW-Task-Run` 由宿主带上，网关用它把调用记录归到这次执行（`calls.task_run_id`），不透传给上游——与 001 的既有设计一致（凭据与内部标识都在网关止步）。证据：`TestV4DrillManagedRunCompleted` 断言假上游没有看到这个请求头，而调用记录带 `task_run_id`。
- **单次尝试下的失败与重试**（2026-12-22 实测）。上游报 503 或流中断时，引擎对同一次请求不再重发，宿主发 `end{status:"failed"}` 并以 3 退出；之后按 002 的一次自动重试起第 2 代（`continue` 模式，发续作提示而不是原指令）。所以**每次执行尝试恰好打上游 1 次**，全程的次数等于执行的代数。上游报 429 时网关下架该上游，引擎拿到「暂无可用上游」，按原额度规则转 `waiting_quota`，不起第 2 代、不计自动重试。证据：`TestV4DrillManagedProviderFailure`（三个子用例）。

### 8.5 续接前核对网关地址（FR-512，2026-12-22 实现）

引擎把创建会话时的 `(api, base_url)` 存在会话里，换地址续接会被它拒绝。所以核对放在 TGW 这一层、启动宿主之前：

- 绑定行记下最近一次使用的网关地址（`worker_bindings.base_url`，即 `start.baseUrl`）。
- 启动一代之前比较当前地址：有会话且地址不同，**不启动宿主**，任务转 `paused`、细因 `reconcile`，任务事件与 worker 事件写明「网关接入地址已从 A 变为 B：续接必须使用创建会话时的同一地址，旧会话不可续接」。
- 已经在等待中的任务（待批准、待回答）遇到地址变化，等待细因改成 `reconcile`：旧的待办没法再投递给旧会话。地址没变则保持原细因、继续等（T507 接通决定）。
- 落在待核对之后，普通的「继续」同样返回 `409 pending_decision_required`（见 8.4）。核对后继续或取消的入口在 T507。

实测：真实 TGW 进程换端口重启后「继续」一个有会话的任务，任务停在待核对、原因里是新旧两个地址、没有启动新宿主、没有新的模型请求。证据：[tests/drill/v4_managed_run_test.go](../../../tests/drill/v4_managed_run_test.go) 的 `TestV4DrillManagedEndpointChanged`；调度器一侧的同名用例 `TestManagedEndpointChanged` 在 [internal/scheduler/managed_test.go](../../../internal/scheduler/managed_test.go)。

### 8.6 进程与环境

- 宿主以 `--run` 参数启动，`--version` 与 `--self-test` 接口不变。标准输入、标准输出是协议管道，标准错误只写脱敏诊断。按[方案第 4 节](../plan.md)构造环境，只保留运行所需的系统变量，排除外部 `OPENWORKER_*`、既有 `TGW_OPENWORKER_*`、无关凭据、代理与配置目录。由 TGW 注入 `TGW_OPENWORKER_STATE=<数据根>/agents/openworker/<agentId>/<scopeId>`（SDK 状态目录）、`TGW_OPENWORKER_WORKSPACE=<任务工作目录>`、`TGW_OPENWORKER_KEY=<对外 Key 明文>`（仅环境传递，不进帧、不落盘，`Credentials::secure(&key).memory_only()`）、`TGW_OPENWORKER_RUN_ID=<runId>`（进 `X-TGW-Task-Run` 头）。Key 读取后只留在内存。T512 按 SC-508 核对实际进程环境。
- stderr 诊断每行限 4096 字节，超长截断加 `…`；TGW 侧累计上限 256 KiB，超出后丢弃后续行并记一条「诊断溢出」。stderr 不解析为帧。
- 进程树沿用 taskexec 的 Job Object/进程组：挂起、取消、超时、重启都终止整棵树；`end` 已收但进程未退出时，TGW 至多等 10 秒再终止。
- 管道两端持续并发读写；TGW 的帧处理在独立 goroutine 里，只把「要改任务状态的事实」作为事件递交给调度器循环，处理帧的过程绝不阻塞事件循环。

## 9. 请求前预扣与预算（2026-12-23 补，T505b 实施细则；实现以此为准）

第 2 节定了要求：每次模型请求前向 TGW 预扣，含压缩等辅助请求；拒绝时不发起推理；仅首次收到匹配的允许决定才发一次 HTTP 请求；无许可、超时或重复回包均不得发送。第 8.4 节记着 T505 阶段宿主不发送 `model.reserve`。本节把预扣怎样落到引擎里写清楚。行号对应 `third_party/openworker/build/harness/runtime/src/`（打过补丁的合成副本）。

### 9.1 闸门落在引擎的哪里

**所有模型发送都经过一个窄口。** runtime crate 里真正发出模型请求的函数是 `Model::request`（`model.rs:293`）：流式的 `next`、`next_limited`，非流式的 `text_response*`、`summarize*`、`review*`、`judge_text`、`compaction_response`，以及连通性测试 `probe`，最终都调它；它往下经 `request_with_key` → `request_plain` → `request_endpoint`（发 HTTP），`request_endpoint` 只有 `model.rs` 内的两个调用者。安全检查（`runtime_safety.rs`）与自动审批（`runtime.rs:4173`）也各自经 `Model` 上的这些方法。2026-12-23 对着调用图核实。

**闸门是 `Model` 上的一个字段。** `Model` 是 `#[derive(Clone)]`，runtime 每次发送都用 `self.model.clone()` 出来的值（`session_model`，`runtime.rs:691`）。闸门做成随 `Clone` 复制的闭包，装在 `Runtime` 构造时的 `self.model` 上，之后无论哪个路径取模型都带着它。

**第二个上游补丁**：`third_party/openworker/patches/0002-tgw-request-gate.patch`，特性 `tgw-request-gate`，与 `0001-tgw-single-attempt` 同样只在这个特性下编译，原版行为不变。它做三件事：

1. `Model` 加闸门字段；`Model::request` 开头先 `await` 闸门，再取 key、发请求。
2. 闸门拿到的信息来自 `Model` 自己：`observation`（`CallContext`，`model.rs:98`）里有 `session`、`turn`、`action`（一次发送的稳定 ID，`runtime.rs:930` 用 `crate::id("attempt")` 生成）、`purpose`、`attempt`；`budget_summary` 标记这次是不是收尾摘要（`runtime.rs:960`）。
3. 闸门拒绝时，引擎把自己的回合预算置为耗尽（`turn.budget.stop_reason = "tgw_budget"`），然后返回一个独立的错误 `TgwBudgetDenied{reason}`。

**为什么拒绝时要动引擎自己的预算。** 引擎在三处用同一个判定 `budget_exhausted(sid)`（`runtime.rs:1375`：`stop_reason` 或 `reason()` 有值）决定这是预算耗尽、不是失败：

| 路径 | 判定 | 置了预算之后的结果 |
| --- | --- | --- |
| 主请求（主循环 `runtime.rs:5106`） | `Err(_) if budget_exhausted(sid) => continue` | 回到循环开头，`drain_tool_queue` 返回 `Summarize` → `finish_budget` |
| 压缩（`runtime.rs:1671`） | 摘要为空且 `budget_exhausted` | `CompactResult::Skipped`，不再请求、不弹待办 |
| 收尾摘要（`finish_budget` 内，`runtime.rs:838`） | `Err(_) => (Vec::new(), None)` | 摘要失败不算错，回合照常结束 |

不置的话：主请求的错误走到 `Err(e) => return Err(e)`，回合 `Failed`（TGW 会按 002 自动重试，重试起来又被拒）；压缩会弹「压缩失败怎么办」的待办或自动裁剪后反复被拒。置了之后三条路径都沿引擎自己的预算耗尽逻辑走，不需要给任何一条单独打补丁。

`finish_budget(reason)`（`runtime.rs:757`）做的正是预扣拒绝要的：本回合尚未执行的工具调用全部以 `turn_limit_exceeded` 拒绝（没有副作用）；发 `turn_budget_exceeded`，带 `limit_reached{reason, limits, model_calls, charged_output_tokens}`；本回合未决的待办以「因回合预算而拒」结掉；然后尝试一次收尾摘要。

**不能用别的错误表达拒绝。** `provider::Failure::SafetyBlocked` 会让引擎置 `provider_blocked` 与 `review_required`（`runtime.rs:1336–1346`、`:1646–1658`），那是输出被安全策略拦下、需要人审查的状态；任何 `provider::Error` 都会走 `provider_error` 事件与 `finish_attempt("failed")`（`:1320–1335`）。`TgwBudgetDenied` 是独立的 `anyhow` 错误类型，不进 provider 的账。

**闸门装得上、也拦得住的三条边界**（2026-12-23 对着引擎源码与测试核实，行号是打过两个补丁的合成副本）：

- **询问器的注册表是 runtime 模块级的一个 `static`**（`runtime.rs` 的 `TGW_REQUEST_GATE`，`Runtime::set_request_gate` 写它，闸门读它），进程级、只允许注册一次，第二次注册返回错误。不能写成「安装处」与「注册处」各一个函数内的 `static`：那是两个互不相干的槽，闸门永远读到空、恒放行。补丁带的测试正是从这一点失败开始的（撤回成函数内的 static，`gate_denial_ends_the_turn_as_budget_exhausted` 在 `stop_reason` 的断言上失败）。
- **闸门挂在基础模型上，所以每个 `Runtime` 实例都有自己的闸门闭包，读的是同一个注册表。** `Harness` 在宿主进程内构造 `Runtime`（`harness-sdk/src/host.rs:583`，重建 profile 时 `:861`），一个 profile 一个实例；回合任务由宿主进程的异步运行时执行，闸门里可以直接等宿主的协议循环。
- **没有账目上下文的请求带不了稳定编号。** `GateInfo` 的 `session`、`turn`、`action` 取自 `Model.observation`（`CallContext`），它只在 `Model::accounted` 里设置。受管执行的五个发送点都带上下文：主请求（`runtime.rs:933`）、压缩（`:1586`）、自动审批（`:4168`）、安全检查（`runtime_safety.rs:565`、`:715`）。唯一不带的是连通性测试 `Model::probe`，宿主对这类请求（`action` 为空）直接拒绝、不发 `model.reserve`：没有稳定编号的请求在重放时得不到同一答复，不能许可。
- **`Harness::test_model_provider`（`provider/test`）不经过闸门。** 它在 `host.rs:1213` 用 `Model::new` 新建一个模型再调 `probe`，不是 runtime 的模型克隆，`tgw_gate` 为空。整个 `harness/` 里它的调用者只有 SDK 自己的公开方法，受管宿主不调用。**受管宿主不得调用它**（也不得新增别的绕开 `Runtime` 的模型发送）：那会多出一次没有预扣的模型请求，违反 FR-504。

**终帧不变。** 回合以 `Completed + limit_reached{reason:"tgw_budget"}` 结束；宿主按 8.3 已有的映射发 `end{status:"limited", detail:"tgw_budget"}`，退出码 0；TGW 按第 3 节「明确的预算拒绝转 budget」把任务转 `paused`、细因 `budget`，释放执行位，等人追加一整份或取消（FR-518）。

### 9.2 `model.reserve` 的字段与用途

帧的形状沿用 8.3：`requestId, operationId, submissionId, purpose`。各字段取什么：

| 字段 | 取值 |
| --- | --- |
| `operationId` | 引擎这一次发送的稳定 ID：`CallContext.action`（`runtime.rs:930` 的 `crate::id("attempt")`），形状是 `attempt_<32 位十六进制>`。压缩请求的 `action` 在 `runtime.rs:1586`（前缀不同）。同一 `operationId` 重放（断线后宿主重发同一条请求）得到同一个答复，不重新发放许可。TGW 用它做预扣记录业务键的一部分，并连同 `purpose`、`submissionId` 算参数指纹：同一个 `operationId` 换了用途或提交号再来是冲突，不是重放 |
| `requestId` | 宿主生成，`reserve-<序号>`，一次运行内唯一（8.1） |
| `submissionId` | 当前提交号（`start` 带来的，续作时是新提交号） |
| `purpose` | 见下表 |

引擎内部一次发送有七种用途（`ModelPurpose`，`harness/telemetry/src/accounting.rs`）：`Main`、`AutoApprover`、`Compaction`、`Helper`、`Title`、`Probe`、`Guardrail`。8.3 定的 `purpose` 是三个值，映射如下：

| 引擎里的用途 | `purpose` | 预扣向量 |
| --- | --- | --- |
| `Main`，且不是收尾摘要（`Model.budget_summary == false`） | `inference` | 模型 `(1,0,0)` |
| `Main`，且是收尾摘要（`budget_summary == true`） | `summary` | 模型 `(1,0,0)` |
| `Compaction` | `compaction` | 模型 `(1,0,0)` |
| 其余四种（`AutoApprover`、`Guardrail`、`Helper`、`Title`） | 如实上报引擎里的小写名称（`auto_approver`、`guardrail`、`helper`、`title`） | 模型 `(1,0,0)` |

**受管执行里实际会出现哪几种。** 宿主以 `Agent::new("worker")`、`approvals(Always)`、`planning(true)`、`memory(false)`、`scheduling(false)` 启动引擎，读代码的结论是：

- 会发出：`inference`（每次主请求）、`summary`（回合因预算或步数结束时引擎保留的一次收尾摘要）、`compaction`（上下文超过阈值时）。
- 不会发出：`AutoApprover`（只在权限模式为自动审批时，`runtime.rs:4131–4177`；宿主用的是逐次询问）、`Guardrail`（要配置安全模型，`runtime_safety.rs` 的 `detect` 走独立的模型引用）。
- 整个 `harness/` 里没有发起点：`Helper`、`Title`、`Probe`。
- `Helper`、`Title`、`Probe`：整个 `harness/` 里没有发起点，只有 `accounting.rs` 里的枚举定义和一个示例程序（2026-12-23 全仓库检索 `ModelPurpose::` 的使用点）。

所以 8.3 的三个值对受管执行是够用的，原枚举不改。**TGW 一侧的校验要放宽**：`purpose` 是非空的 `[a-z0-9_-]` 即可（至多 64 字节），不限定三个值——出现没见过的用途时照常预扣、照常记录，不能因为校验失败把请求挡在闸门外面或里面。这是 FR-518（每次请求发送前持久预扣）与 FR-504（引擎无权另算费用）的要求：任何模型请求都要预扣，宁可多记一种用途，不能漏掉一次请求。

**实测边界（如实记录）**。宿主的 `baseUrl` 指向 TGW 网关，任何模型请求都会出现在网关的调用记录里。T505 的两条演练里假上游请求数、网关调用记录数与回合数相等（`TestV4DrillManagedRunCompleted` 为 1、1、1，`TestV4DrillManagedUnknownToolName` 为 2、2、2），即两回合以内没有额外用途的请求。

**发行包重建后的真实进程实测（2026-12-23）**。宿主带 `tgw-single-attempt,tgw-request-gate` 两个特性（`tgw-openworker.exe` SHA-256 `b7ae85b1…1f23`，runner `abf18432…9a76`）。`tests/drill/v4_managed_run_test.go`：

| 演练 | 假上游请求 | 预扣记录 | 网关调用记录 | 用途 | 对账 |
| --- | --- | --- | --- | --- | --- |
| `TestV4DrillManagedRunCompleted` | 1 | 1（`model`，向量 `(1,0,0)`，操作号 `attempt_…`） | 1 | `inference` | `ok`：预扣 1、调用 1；预算 32/64/3、模型已用 1；轮次用量 = 任务用量 = 网关记录之和 |
| `TestV4DrillManagedSuspendOnQuestion` | 1 | 1（`model`） | 1 | `inference` | `ok`：预扣 1、调用 1 |

每次模型请求恰好一条预扣记录、一条网关调用记录，没有漏经闸门的请求（否则对账会把任务停在待核对）。`TestV4DrillManaged*` 共 7 个用例全部通过（77 秒）。

| 用途 | 引擎里是否经过闸门 | 经 TGW 的端到端 |
| --- | --- | --- |
| `inference` | 实测：拒绝测试里闸门被问到的第一次（`summary == false`） | **实测（2026-12-23）**：上表两条演练各 1 次请求、1 条预扣记录、1 条网关调用 |
| `summary` | **实测（2026-12-23）**：主请求被拒、回合按预算耗尽收尾时，引擎保留的那次收尾摘要请求同样走到闸门（同一个测试里闸门被问到的第二次，`summary == true`），也被拦住、没有发出请求 | 没有触发过 |
| `compaction` | 没有触发过；依据是 `.accounted(` 的调用点与 `Model::request` 的调用链（读源码） | 没有触发过 |

上表的两个实测来自补丁自带的测试 `runtime_tgw_gate_tests.rs` 的 `gate_denial_ends_the_turn_as_budget_exhausted`（打开特性 `tgw-request-gate` 才编译）。闸门接到 TGW 之后，单回合（1 次请求）与带一次提问的真实演练已逐条对应：网关请求数 = 预扣记录数 = 网关调用记录数，用途都是 `inference`。**还没有用真实引擎做到的**：两次以上推理带工具回传的多回合任务要等应用工具（T506）；收尾摘要与压缩至今只在补丁的单元测试里触发过（摘要）或从未触发过（压缩），届时在 T506、T507 的演练里回填本节。

**T506 带工具往返的多回合实测（2026-12-24）**。发行包重建后的宿主（`tgw-openworker.exe` SHA-256 `9ff0aa04…d2636`，runner `5a104f38…6bb5`），发行清单的能力是 `application_callbacks` 与 `application_tools`。[tests/drill/v4_managed_run_test.go](../../../tests/drill/v4_managed_run_test.go) 的 `TestV4DrillManagedToolRoundtrip`（读两份输入 → 新建必交报告 → 回读 → 报告完成）：

| 假上游请求 | 预扣记录 | 网关调用记录 | 用途与向量 | 对账 |
| --- | --- | --- | --- | --- |
| 5 | 9：`model` 5 条、`tool` 4 条 | 5 | 模型请求的用途都是 `inference`，向量 `(1,0,0)`；工具调用的参数指纹以工具名开头，向量 `(0,1,0)` | `ok`：预扣 9、调用 5；预算 32/64/3、已用 5/4/0；轮次用量 = 任务用量 = 网关记录之和 |

即「两次以上推理、中间有工具回传」的多回合里，每次模型请求仍恰好一条预扣记录、一条网关调用记录，没有出现别的用途的请求（`summary`、`compaction` 仍未在真实进程上触发）。`TestV4DrillManagedWriteSuspendsWithoutPreAuth`（1 次请求、1 条预扣、1 条调用，随后挂起）与 `TestV4DrillManagedToolHardDenied`（硬拒绝之后模型再请求一次：2 次请求、2 条预扣、2 条调用，工具预算不扣）同样逐条对应。

### 9.3 许可的四种结果

宿主发出 `model.reserve` 后等 `model.permit`。四种结果，宿主与引擎各自的动作：

| 结果 | 何时 | 宿主 | 引擎 |
| --- | --- | --- | --- |
| **允许** | 余额够，预扣成功 | 把许可交给闸门 | 发出这一次 HTTP 请求 |
| **预算不足** | 任一项余额为 0；`allowed:false`，`reason` 说明哪一项 | 告诉闸门被拒及原因 | 置 `turn.budget.stop_reason = "tgw_budget"`，返回 `TgwBudgetDenied`，不发请求；回合沿 9.1 的路径以 `limited` 结束 |
| **不确定** | 等不到 `model.permit`（超过 8.2 的 30 秒控制应答时限），或应答帧不合法、`operationId` 对不上 | 告诉闸门被拒，原因记为「许可不确定」 | 同上置预算耗尽，但终帧的 `detail` 写明是「等不到许可」，不是余额用完；不发请求 |
| **被打断** | 等许可期间回合被取消 | 闸门的等待随回合任务一起被丢弃 | 不发请求；回合按取消结束（9.4） |

四种结果下**都只发零次或一次 HTTP 请求**（第 2 节：「仅首次收到匹配的允许决定才发一次 HTTP 请求。无许可、超时或重复回包均不得发送」）。同一 `operationId` 的第二个 `model.permit` 到达时请求已经发出或已经放弃，宿主丢弃它。

「预算不足」与「不确定」在引擎里走同一条路（置预算耗尽），区别只在终帧的 `detail`：TGW 据此把前者转 `paused`/`budget`（等人追加），把后者转 `paused`/`reconcile`（先核对）。

### 9.4 等许可时被取消

回合任务在引擎的 `spawn` 里是这样跑的（`runtime.rs:2734–2747`）：`drive`（整个回合，含所有模型请求）放在 `tokio::select!` 的一侧，另一侧是取消令牌。令牌触发时 `drive` 的 future 被直接丢弃，它正在等待的任何东西——HTTP 请求，或闸门对 `model.permit` 的等待——随之中止，然后走 `cancel_finish`。所以闸门不需要自己处理取消：宿主收到 TGW 的 `cancel` 后调 `session.cancel_by`（T505 已实现），闸门的等待自然被打断。被丢弃的 future 不走返回路径，`turn.budget.stop_reason` 只在闸门返回 `Err` 时才置，不会出现被取消却记成预算耗尽。

宿主侧另有一条独立约束：TGW 发 `cancel` 之后不再回应新的 `model.reserve`（9.5 的预扣事务以「运行写入前提」核对停止标志）。闸门在取消到达的瞬间正好发出 `model.reserve` 时，它等不到应答，按 9.3 的「不确定」处理；此时回合已经在被取消，结果仍是取消。

### 9.5 TGW 一侧的预扣事务

TGW 收到 `model.reserve` 后，在**一个事务**里做完下面的事，然后才回 `model.permit`（数据模型第 3 节第 3 条）。事务之外不做任何写入：

1. **查重**：按业务键 `(task_id, execution_round, kind, operation_id)` 查 `worker_reservations`。已有记录说明是重放：返回当时的结果，**不重新发放许可**，也不再写一行。
2. **核对运行写入前提**：`runId`、代次与这次执行一致，任务没有停止标志。不一致的不许可。
3. **核对余额**：轮次的预算总额减已用量。任一项不足则不许可，`reason` 写明哪一项用完。
4. **写入**：预扣记录（参数指纹、扣减向量、预算版本、批准结果）、轮次已用量加一、一条事件。

四个步骤里只有第 4 步写库，它与第 1 到 3 步的读在同一个事务里，所以两个并发的 `model.reserve` 抢最后一份时只有一个是允许的（迁移 012 的唯一键 + 事务；SC-511「并发抢最后一份」）。

**不扣的情形**（数据模型第 3 节第 3 条）：未批准、硬拒绝、仅登记问题、重复帧。落到预扣上：`model.reserve` 被拒（余额不足或前提不成立）时不写预扣记录、不扣——「预算不足的拒绝仅记录待办与事件，不占成功预扣唯一键」。重放的请求不扣。

**扣减向量**：模型请求 `(1,0,0)`。工具 `(0,1,0)`、调试 `(0,1,1)` 属于 T506，本任务只建表与列。

**崩溃窗口**：TGW 在事务提交之后、`model.permit` 送达之前崩溃——预扣已经落库，宿主没收到许可、没有发请求。重启后这一代以 `resume` 模式启动，宿主重新发同一条 `model.reserve`（同一个 `operationId`），TGW 按第 1 步查重得到「已允许」，把同样的许可再回一次；宿主这时才第一次发请求。所以**「不发第二次许可」指的是不重新扣、不新建记录，答复本身可以重发**。如果崩溃发生在宿主已经发出请求之后，预扣保留、请求的用量在网关调用记录里——「预扣后崩溃保守保留计数，不退款」。

**预算的持久化**（迁移 `012_worker_budget.sql`）：

| 表 | 新增 | 说明 |
| --- | --- | --- |
| `worker_reservations` | 新表 | 主键 `(task_id, execution_round, kind, operation_id)`；`run_id` 引用发起它的运行；参数指纹、扣减向量三项、预算版本、`allowed`、`reason`、时间 |
| `worker_bindings` | 加列 | 预算总额三项、已用量三项、预算版本、活动毫秒、尝试编号 |
| `worker_runs` | 加列 | `active_ms` |
| `worker_decisions` | 新表 | 主键 `(task_id, request_id)`，跨轮次唯一；动作、规范化请求摘要、版本、响应状态、脱敏结果。本任务只用 `extend_budget` 一种 |

预算的默认值沿用 T505 已写进 `start.budget` 的 32、64、3（数据模型第 2 节）。**已用量按轮次累计**：审批、回答、进程重启、重新规划、续作提交号、额度恢复、手动或自动重试都沿用同一份余额；只有确认返工开新轮才新分配一份、旧账封存。

**追加预算**：按第 5 节 `extend_budget` 的定义——只接受当前预算版本，三项总额各加 32、64、3，已用量不变；同 `requestId` 同请求返回原结果，异参或过期返回 409。本任务实现存储层的原子追加与判重（`worker_decisions`）以及预算不足时的裁决；HTTP 端点在 T507 随其它待办动作一起接通。所以 SC-511 的「重复追加只生效一次」与数据模型第 2 节的「已用量不变」在本任务由存储与调度器的测试覆盖，经看板与命令行的端到端断言留在 T507、T508。

### 9.6 计时

FR-519 与数据模型第 3 节第 5 条的要求，落到现有的代码上：

- **活动段按进程算**：一段从进程启动到回收。受管执行里，排队、等人、额度等待、让路、暂停、关机停机与独立验收这些时候没有受管进程在跑，所以按进程算天然不计入它们。在等模型、等工具、调试、退出回收都是进程活着的时间，都算活动时间。
- **时钟用单调时钟**（`model.Clock.Mono()`），不用墙钟。T505 的 `rt.deadline` 是墙钟的绝对时刻（`managed.go:426–430`，每次启动按完整的 `maxRunMs` 重算），本任务改为：每次启动时读出这次尝试已用的活动毫秒，`剩余 = maxRunMs − 已用`，非正则直接裁决超时、不启动进程。
- **跨进程累计，不重置**：暂停、重启、换提交号、追加预算都沿用同一份已用量；只有新轮次或按 002 真正发起的失败重试开始新的尝试（`attempt` 加一，已用量从零计）。
- **运行中每秒固化一次**：`serve` goroutine 每秒把累计值写进 `worker_runs.active_ms` 与轮次的累计。正常停止时补齐尾段（进程回收时刻减启动时刻）。
- **重启后无法核实时**：上一代的 `worker_runs` 有 `reaped_at` 说明进程被正常回收，计时可信；`reaped_at` 为空说明 TGW 在它还活着时被杀——保留最后一次固化过的 `active_ms` 作为下界，任务停在待核对，不把离线时长算进去。核对时使用者确认采用展示的下界或取消。

**实施细则（2026-12-23 实现时定稿）**

- **「已用」是当前尝试的累计**：`worker_bindings.active_ms` 记当前尝试的累计活动毫秒（与同行的 `attempt` 配对）；每一代进程自己的 `worker_runs.active_ms` 各自保留，要整轮总量时按代求和。同一尝试内跨进程累计（暂停、让路、关闭重启、额度等待、预算等待、待核对恢复、同轮续作都沿用）；只有新尝试开始时归零。
- **新尝试的判定**：启动时读上一代的 `task_runs.end_reason`。上一代是 `timeout` 或 `agent_failed` 结束的（002 的自动重试，或使用者对失败任务的手动重试随后把它重新排队），这一代是新尝试：`worker_runs.attempt` 与 `worker_bindings.attempt` 取上一代加一，`worker_bindings.active_ms` 归零。其他结束原因沿用同一个尝试。预算的已用量不受新尝试影响（数据模型第 2 节：失败重试的预算继承，只有时限从零计）。
- **启动时的剩余时限**：`剩余 = maxRunMs − worker_bindings.active_ms`。非正时不启动进程：启动事务照常记下这一代（代次、`worker_runs` 行），随即按超时裁决（`EndReason = timeout`、失败，不产生模型调用），运行记录收尾 `concluded`，说明是时限已用完。`prof.MaxRunMS` 为空或非正表示不限时。
- **超时看单调截止**：受管执行不再用墙钟的 `rt.deadline`；启动时记下 `rt.monoDeadline = Mono() + 剩余`。`checkTimeouts` 与 `armTimer` 对受管执行都按单调读数判断与定时（定时器仍用真实时长，到点时以单调读数为准）。
- **运行中固化**：`serve` 的帧循环与收尾等待（`finish`）各带一个每秒的 ticker（包级变量 `managedActiveTick`，测试可调短），到期把 `Mono() − 启动读数` 经 `SetWorkerActiveMsTx` 写进 `worker_runs.active_ms` 与当前尝试的累计。进程回收后在 `persistRun` 里先写 `reaped_at`，再补最后一段（截到回收时刻的单调读数）；两者都只增不减，迟到的旧值不回退。
- **重启恢复（`Recover`）**：对 `settle_state = 'pending'` 的 `worker_runs`：
  - `reaped_at` 为空（TGW 在宿主进程还活着时被杀）：不把离线时长算进去。这一代保留最后一次固化的 `active_ms` 作下界，`worker_runs` 收尾 `reconcile`，原在 `running` 的任务转 `paused`、记等待连接 `reconcile`，`task_runs` 结束原因记 `paused`，事件写明下界与「离线区间未计入」。使用者确认采用下界或取消是 T507 的待办动作。
  - `reaped_at` 非空（进程已被回收、还没裁决就被杀）：回收时刻可信，用 `reaped_at − started_at`（墙钟毫秒）补足这一代的活动时长（大于固化值时经 `SetWorkerActiveMsTx` 写入），按第 9.7 节补记一次用量。收到 `completed` 且交付核对未提交、有结果不明的写入或调试检查、用量对账异常，任一情形均转待核对，不附活动时长下界。其余按 002 的 restart 规则回排队，不消耗自动重试机会。

**范围**：只改受管路径。非受管 agent 的超时（002 的 FR-119，每次执行不超过 `max_run_ms`）是既有行为，本任务不动。

### 9.7 用量对账

三种计数分开（数据模型第 2、3 节）：

| 计数 | 计什么 | 来源 | 归属 |
| --- | --- | --- | --- |
| 预算 | 模型请求数、工具执行数、调试检查数 | 预扣记录 `worker_reservations` | 执行轮次 |
| 用量 | 输入、输出 token | 网关调用记录 `calls`（按 `task_run_id`） | 任务（`tasks.input_tokens / output_tokens`）；要能按轮次看 |
| 时限 | 活动毫秒 | 单调时钟 | 执行尝试 |

用量**只按网关的调用记录累计**，不能用预扣数代替（FR-504）。T505 已经做了一半：每次执行收尾时 `finishManaged` 按 `task_run_id` 汇总调用记录并累加到任务上（`RunTokens` → `AddTaskTokensTx`）。本任务补两件事：

1. **按轮次记录**：每轮的用量写进 `worker_bindings`，确认返工开新轮后旧账封存、新轮从零计。
2. **逐条对账**：每次执行收尾时核对这一代的预扣记录与这一代的网关调用记录。
   - 预扣了、网关没有记录：请求没有发出去（许可没送达就崩溃或被取消），或网关没有记下。**预扣保留、不退款**（数据模型：「预扣后崩溃保守保留计数」）。
   - 网关有记录、没有预扣：闸门漏了，或请求不是经闸门发出的。这是要暴露的缺陷——记一条事件并进核对，不能悄悄算成功。
   - 「额度不足的已发请求仍计数」；「计费关联尚未核实时先核对，禁止把未知记为零」。

对账的结果写进这一代的 `run_end` 事件与运行记录，供 T508 的强杀演练复核每次写入、计费和收尾。

**实施细则（2026-12-23 定稿）**

- **按轮次记录**（迁移 013）：`worker_bindings.input_tokens / output_tokens` 是当前轮从**已核实**的代累计的用量，`usage_unverified` 是这一轮里有几代的用量未核实。每代收尾在 `settleWorkerTx`（与任务迁移同一事务）里写：核实的代计入轮次累计；未核实的代**不写进轮次累计**（不把未知记为零），只把 `usage_unverified` 加一。确认返工开新轮时新绑定行从零计，旧行封存。
- **对账的事实**（`finishManaged` 在裁决之前算）：
  - `reserved`：`worker_reservations` 里 `run_id` 是这一代的允许记录数（模型请求一种）。
  - `calls`：`calls` 里 `task_run_id` 是这一代的记录数（含失败的调用：已发出的请求仍计数，如额度不足被拒的那次）。
  - `unsent = max(0, reserved − calls)`：预扣了、网关没有记录。许可送达之前崩溃或被取消；预扣保留、不退款。只记数，不算缺陷。
  - `unreserved = max(0, calls − reserved)`：网关有记录、没有预扣。闸门漏了，或请求不是经闸门发出的。缺陷。
  - `unassociated`：这个 agent 的 Key 在这一代从启动到回收的时间窗里（`worker_runs.started_at` 到 `reaped_at`，排除探活 `is_probe`）、`task_run_id` 为空或不属于任何执行的调用数。计费关联尚未核实（请求没带执行标识，或不是这次执行发的）。缺陷。
  - 结论：`unreserved = 0` 且 `unassociated = 0` → `ok`；否则 `defect`。
- **落库**：`worker_runs` 记 `reserved_count`、`call_count`、`usage_reconcile`（`ok` / `defect`）；`run_end` 事件的 Refs 带 `reserved / calls / unsent / unreserved / unassociated / usage`，摘要带一句对账结论。任务级的 `tasks.input_tokens / output_tokens` 照旧按 `task_run_id` 汇总累加（002 的口径），不受对账结论影响；轮次用量只计已核实的代。
- **裁决**（契约第 3 节的优先级不变）：没有调度器停止原因时，`defect` → `paused`，细因 `reconcile`（先核对，不能悄悄算成功；额度判定等其余分支也不越过它）。有停止原因（暂停、取消、超时、关闭、让路）时按停止原因迁移，`detail` 里带上对账异常。

## 10. 应用工具实施细则（2026-12-24 补，T506 部分；实现以此为准）

plan 第 4 节给出五个工具的语义与界限；这里把 T506 接通的 `project.list / search / read / create / patch` 在两端的顺序、判定、持久化与时限定死。`project.check`（T506a）在第 11 节，并已在宿主里注册为第六个工具（`start.tools` 是六个别名，agent 标识从 `worker-tools` 改为 `worker-check`）；`context.*`（T511）、人工决定与恢复投递（T507）不在本节。

### 10.1 注册的名字与描述符

- 宿主在 `create_agent` 之前用 `Harness::register_tools("project", …)` 注册恰好五个工具：逻辑名 `project.list / project.search / project.read / project.create / project.patch`，模型侧别名 `project__list / project__search / project__read / project__create / project__patch`（引擎把 `.` 换成 `__`，`tools-sdk/src/lib.rs:295-302`）。`start.tools` 恒为这五个别名（按此顺序）；宿主核对 `start.tools` 与自己注册的别名集合完全一致，不一致按协议错误停止。`ready.capabilities` 增加 `application_tools`。
- 每个工具的 description、inputSchema（封闭结构，`additionalProperties: false`）、version（`1`）写死在宿主源码里。引擎按状态目录记住描述符指纹，描述符变了再注册会被拒绝（`host_development_tools.rs:82-85`）。**T506 把 agent 标识从 `worker` 改为 `worker-tools`**：给已有的 `worker` 加 `.tools([...])` 与旧会话的 scope 冲突（`SessionExecutionMismatch`）。旧状态目录里的会话属于旧 agent，无法续接——按 FR-512 进待核对。v0.4 尚未发布，没有需要保留的旧会话；T505 的演练在临时数据目录里，不受影响。
- 引擎的 `Approvals::Always` 保持不变（`engine.rs:155`）：每次应用工具调用先在引擎里产生一次 `kind=approval` 的中断，TGW 的 `decision` 交给宿主后，引擎才发 `tool_started` 并调用回调（`runtime.rs:4781` 之后才 `:4889`）。被 `deny` 的调用不产生 `tool_started`，回调不执行，引擎只记 `tool_finished{executed:false}` 并把拒绝告诉模型。

### 10.2 一次调用的顺序

1. 宿主收到 `interaction{kind:"approval", tool:<模型侧别名>, args}`，照常发 `decision` 请求等 TGW 的决定（T505 的实现不变）。一次工具调用是一次引擎中断（一批待办），`requestId` 按**整次运行**累计（`ix-1`、`ix-2`……），不在每一批里从头数——第 8.1 节要求 `requestId` 在一次运行内唯一，重复的请求号会被 TGW 当成协议错误（2026-12-24 真实演练实测后补）。
2. TGW 核对本框架（10.3），算规范化参数摘要，按策略判定（10.4），把待办与决定**先落库**（`worker_interactions`，见 10.7），写一条 `decision` 事件，再发 `decision`：
   - `approve_once` 带新的 `authorizationId`（形如 `auth-<任务号>-<序号>`，一次运行内唯一），待办行记下动作、策略版本、工作根身份、规范化目标、写前版本与拟写摘要；
   - `deny` 表示硬拒绝，待办行记 `decision = deny` 并在 `worker_actions` 记一条 `denied`（未执行）；
   - `suspend` 表示等人决定（T507 接通解除；T506 里任务停在 `paused`，细因 `approval`，与 T505 相同）。
3. 宿主把决定交给引擎**之前**，在本进程里记下「已决定的交互号 →（工具别名、规范化参数摘要、authorizationId、requestId）」。引擎随即发 `tool_started`（带 `interaction_id, call_id, name, arguments`），再调用回调。
4. 回调里过**关联门**：由事件泵从 `tool_started` 建立 `(sessionId, turnId, callId) → (sdkInteractionId, 工具名, 参数摘要)`。回调先于映射到达时等待（每 50 ms 重查，至多 10 秒）。通过的条件全部成立：该 `(session, turn, call)` 恰好一条 `tool_started`；它的 `sdkInteractionId` 在已决定表里；已决定的工具名与 `tool_started` 的 `name`、回调的 `model_alias` 三者相同；三处参数摘要相同（规范化 JSON 的 SHA-256）；这个调用键没有被放行过。否则不发 `tool.request`，以一个**未声明的失败**结束回调（`anyhow::bail!`）——引擎结束本轮、不再发模型请求，终帧 `failed`，TGW 转待核对（第 4 节第 4 条）。
5. 门通过：宿主先发 `progress{kind:"wait"}`，再发 `tool.request{requestId:"tool-<序号>", sessionId, turnId, callId, sdkInteractionId, authorizationId, tool:<别名>, args}`，在 60 秒内等这个 `requestId` 的 `tool.result`（SDK 的回调超时是 70 秒，`application_tools.rs:287`；宿主自己的时限更短，才能先回一个声明失败）。
6. TGW 再核对一遍（10.5），预扣工具预算（10.6），执行（10.8），回 `tool.result{replyTo, requestId, callId, turnId, result}`。
7. 宿主按结果答复引擎：`result.ok = true` → 回调返回 `data`（`Value`）；`result.ok = false` → 以 `ToolFailure::new("<code>: <summary>")` 声明失败（模型看到错误，本轮继续）。等的期间收到取消（`ctx.cancellation()` 或帧循环的 `cancel`）→ 回调直接结束，不再回任何东西。
8. `tool.result` 迟到（回调已经超时或已结束）由宿主的读帧分派丢弃，不算协议错误。

### 10.3 参数与结果（两端同一份结构）

`path` 一律是工作根的相对路径、以 `/` 分段（Windows 的反斜杠在参数校验时拒绝，不做静默替换）。`list / search` 的 `path` 可以是 `.`（根）；`read / create / patch` 必须是文件路径。字段以外的键、类型不符、越界都回 `invalid`（在决定阶段就是硬拒绝）。

| 工具（别名） | 参数 | `data`（成功时） |
| --- | --- | --- |
| `list`（`project__list`） | `{path, offset?, limit?}`；`offset ≥ 0`，`limit` 取 1 至 100，缺省 50 | `{entries:[{path, kind:"file"/"dir", size:int}], nextOffset?}` |
| `search`（`project__search`） | `{path, query, offset?, limit?}`；`query` 去空白后非空、至多 256 字节，字面匹配（区分大小写） | `{matches:[{path, line:int, text:string}], nextOffset?}` |
| `read`（`project__read`） | `{path, offset?, length?, version?}`；`length` 取 1 至 65536，缺省 65536；`offset > 0` 必须带 `version` | `{content:string}`；结果顶层 `version` 是整文件 SHA-256（64 位小写十六进制），`nextOffset` 是下一次的字节位置 |
| `create`（`project__create`） | `{path, content}`；`content` 是合法 UTF-8 文本、至多 4 MiB | `{path, change:"create", digest}`；结果顶层 `version = digest` |
| `patch`（`project__patch`） | `{path, baseDigest, oldText, newText}`；`baseDigest` 是 64 位小写十六进制；`oldText` 非空且在 `baseDigest` 那一版里按字节逐字只匹配一次；`newText` 可以与 `oldText` 不同但结果必须非空且与原文不同 | `{path, change:"modify", before, after}`；结果顶层 `version = after` |

- 成功：`{ok:true, code:"ok", summary, version?, data?, nextOffset?}`。失败：`{ok:false, code, summary}`，`code` 取 plan 第 4 节那九个，`summary` 是一句可读的脱敏说明（至多 500 字节）。`data` 编码后至多 64 KiB，超了回 `too_large`（`list / search` 是分页的一方要自己收在 64 KiB 内，放不下就少放几条并给 `nextOffset`）。
- 参数整体编码（UTF-8 JSON）至多 256 KiB（`create / patch` 实际受此限制；超了回 `too_large`）。
- `read`：文件不是合法 UTF-8 文本（含 NUL 或解码失败）回 `unsupported`；`offset` 越过文件末尾回 `invalid`；`offset > 0` 时带的 `version` 与当前文件不符回 `conflict`（跨段版本变化）。每段按完整 UTF-8 字符截断，`nextOffset` 是截断处的字节位置；到文件末尾不给 `nextOffset`。文件大于 4 MiB 回 `too_large`（与 `create / patch` 同限）。
- `list`：递归列目录，深度至多 16（根算第 0 层），单次扫描至多 5 万项，按规范相对路径的字节序排序（目录与文件一起排）；被排除的路径（10.9）在分页前剔除。`nextOffset` 是下一页在完整结果里的条目序号。
- `search`：在 `list` 的扫描范围内逐文件、逐行找 `query`；只看文本文件（同 `read` 的判定；不是文本的跳过）、单文件至多 4 MiB；结果按相对路径与行号（从 1 起）排序，`text` 是该行去掉行尾、按完整字符截到至多 240 字节；匹配的行数受 `limit` 与 64 KiB 约束。`nextOffset` 同上。
- `create`：目标不存在（排他创建），父目录在授权内按需新建（每一级都过路径规则）；`content` 必须是合法 UTF-8 文本且不含 NUL，可以是空串。已存在回 `conflict`。
- `patch`：`oldText` 匹配 0 次回 `conflict`（"没有找到"），多于 1 次回 `conflict`（"不唯一"）；结果与原文相同或为空回 `invalid`；目标不存在回 `missing`；当前文件摘要不是 `baseDigest` 回 `conflict`。

### 10.4 决定（T506 的三种）

| 工具 | `approve_once`（授权内直接执行） | `suspend`（等人决定） | `deny`（硬拒绝） |
| --- | --- | --- | --- |
| `list / search / read` | 目标在 `readRoots` 内（按路径分段匹配） | — | 目标在 `readRoots` 外；参数或路径不合规 |
| `create` | 目标在 `writeRoots` 内且在 `createRoots` 内 | 目标在 `writeRoots` 内、不在 `createRoots` 内 | 目标在 `writeRoots` 外；参数或路径不合规 |
| `patch` | 目标在 `writeRoots` 内、可读（在 `readRoots` 内）且在 `modifyRoots` 内 | 目标在 `writeRoots` 内且可读、不在 `modifyRoots` 内 | 其余（含不可读：读权限为空时只能排他新建，不能修改） |

- 非这五个别名的中断（引擎自带的工具、计划审批、提问）照 T505：一律 `suspend`（提问的 `answer` 属 T507）。
- `deny` 的决定也写进 `worker_interactions`（`decision = deny`）和 `worker_actions`（`status = denied`，`result_code = denied`），写 `decision` 事件（"硬拒绝：…"}）。T506 的硬拒绝全由策略或路径规则确定，同一动作再提交会再次被同一条规则拒绝、执行 0 次；用户拒绝的等价判定（换调用号或路径别名不能重提）随 T507 的人工决定一起实现。
- 决定用的是**冻结在绑定上的策略**（10.7），不看当前配置或客户端。

### 10.5 TGW 对 `tool.request` 的二次核对

收到 `tool.request` 后按下表逐项核对；任何一项不成立都是关联失败：**不回 `tool.result`**，按协议错误终止进程（第 3 节：停止执行并核对），任务转 `paused / reconcile`，已记下的决定与动作保持原样。

| 核对 | 不成立时 |
| --- | --- |
| `sessionId` 是本次会话、`turnId` 非空、本框架的 `generation` 是当前代次 | 关联失败 |
| `(task, round, sdkInteractionId)` 有待办，`decision = approve_once`，决定帧已发送（`delivered = 1`），未消费（`consumed = 0`） | 关联失败（重复消费见下） |
| `authorizationId` 与待办行相同；`tool` 与待办行的别名相同；`args` 编码后的摘要与待办行的规范化参数摘要相同；`turnId` 与待办行相同 | 关联失败 |
| 动作键 `(scope_id, session_id, turn_id, call_id)` 在 `worker_actions` 里：不存在 → 新执行；已存在且同工具同摘要且状态 `confirmed` → 重放，直接回已存结果（不再预扣）；已存在且同工具同摘要且状态 `denied` → 回已存的拒绝；其余（异参、进行中、失败） | 前三种照做的分支；其余一律关联失败 |
| 待办行所属的 `run_id` 是当前代次 | 关联失败（代次失效：旧代的授权不能在新代用） |

关联失败是「来自模型的伪造控制字段」与「串号」的同一类事实（第 2 节）。

### 10.6 工具预算

- 新执行的 `tool.request` 在执行前预扣 `(0,1,0)`（`kind = tool`），操作号是动作键（`<scope>\x00<session>\x00<turn>\x00<call>` 的十六进制小写），指纹是 `tool + "\x00" + 参数摘要`。重放不重新预扣（10.5 的重放分支在读预算之前返回）。
- 余额不足：回 `tool.result{ok:false, code:"denied", summary:"工具预算不足，等待追加"}`，待办行的授权作废（`expire_reason = budget`，`consumed` 仍为 0），`worker_actions` 记 `denied`（`result_code = denied`），不占成功预扣的唯一键；`managedRun` 记下 `budgetStop`，**之后的一切 `model.reserve` 都以 `denyBudget` 拒绝**（引擎随即以 `tgw_budget` 收尾，裁决进 `paused / budget`）。追加后重新核权、用新的交互与授权重试（T507）。
- 预扣事务本身失败（写库错误）→ 关联失败同一处置（终止、核对）。

### 10.7 策略、基线、待办与动作的持久化（迁移 014）

**策略**。`worker_bindings` 加列：`policy`（规范 JSON 文本，`''` 表示 T506 之前提交的任务——按默认策略执行，不补造）、`policy_digest`、`policy_version`（整数，T506 恒为 1）、`work_root`（冻结时的工作根绝对路径）、`root_identity`（首次启动时的工作根身份）、`baseline`（JSON 文本，`''` 表示尚未冻结）、`baseline_at`（Unix 毫秒，0 未冻结）。

- 规范策略的形状：`{"v":1,"readRoots":[…],"writeRoots":[…],"createRoots":[…],"modifyRoots":[…],"requiredFiles":[{"path":…,"change":"create"/"modify"/"either"}],"debugCheckIds":[…]}`。目录数组是规范路径（`/` 分段、已排序、去重、小写比较用原样保存），`.` 表示工作根；缺省 `readRoots` 与 `writeRoots` 为 `["."]`，缺省 `createRoots`、`modifyRoots`、`requiredFiles`、`debugCheckIds` 为空数组；显式 `[]` 关闭对应能力。
- `policyDigest = "sha256:" + hex(sha256(规范 JSON 的 UTF-8 字节))`，规范 JSON 是上列键按固定顺序、无多余空白、数组已排序去重。
- 提交校验（422）：目录项必须过 10.9 的分段规则且不是排除项；`createRoots / modifyRoots` 的每一项必须是工作根的真子目录（不能是 `.`）且被 `writeRoots` 覆盖；`requiredFiles` 的 `path` 唯一、是可写路径（在 `writeRoots ∩ readRoots` 内）、不在 [004 排除项](../../../internal/acceptance/snapshot.go) 里，`change` 取三个值之一；`debugCheckIds` 在 T506 只接受空数组。非受管 agent 带 `execution` 返回 422 `execution_not_supported`。
- 提交事务（`CreateTask`）里写 `worker_bindings` 的第 1 轮行并冻结策略；批量草稿同一事务，失败不留授权。`POST /api/tasks` 带非空 `createRoots / modifyRoots` 时必须回送 `policyDigest`（省略或过期 → 422 `policy_digest_required` / 409 `policy_digest_mismatch`）；只读与默认写入不需要摘要。
- **基线**在首次取得执行位、启动任何进程之前冻结（`launchManaged`，第 1 代）：读工作根身份（卷序列号 + 文件索引，形如 `<vol>:<id>`，小写十六进制），对每个必交文件记 `{path, change, existed, digest}`（存在且是普通文本文件时记它的 SHA-256；存在但不是普通文件或不可读 → 冻结失败，不启动）。冻结失败的任务不启动进程，按失败记录「基线无法冻结：…」。`baseline_at` 写下后不再改写。返工确认前核对最近一次验收摘要，冲突返回 409。新绑定用已登记的交付清单冻结基线，保留最初的 `change` 要求，另记 `fromAcceptanceRound` 和 `fromSource`。原先新建的文件按已有文件核对，只有修改权限或逐次审批可以授权修改。新轮首次启动前复核必交文件，漂移转待核对。
- **工作根身份**：每次工具执行前重新打开工作根并比较身份；不同说明工作根被替换（或换成链接）→ 不回 `tool.result`，终止进程，转 `paused / reconcile`，事件写「工作根身份已变化」。身份读取失败同理。

**`worker_interactions`**（主键 `(task_id, execution_round, interaction_id)`，`interaction_id` 是 TGW 的待办号 `in-<任务号>-<序号>`，与 SDK 号分开）：

| 列 | 含义 |
| --- | --- |
| `sdk_interaction_id`、`session_id`、`turn_id`、`run_id` | 来源；`run_id` 是提出待办的那一代 |
| `kind` | `approval / question / safety` |
| `tool` | 模型侧别名（非应用工具为引擎给的名字或空） |
| `args_digest`、`policy_version`、`root_identity`、`target` | 规范化参数摘要、决定时的策略版本与工作根身份、规范目标路径（非应用工具为空） |
| `before_digest`、`after_digest`、`preview` | 写前版本（新建记 `absent`）、拟写后摘要（`create` 是内容摘要，`patch` 是替换后的整文件摘要）、脱敏预览（差异摘要与本轮写入的计数字段，不含原文） |
| `decision`、`authorization_id`、`decision_at`、`delivered` | `''` 待决 / `approve_once` / `deny` / `suspend` / `answer`；授权号；决定时刻；决定帧是否已发出（0/1） |
| `consumed`、`expire_reason` | 授权是否已被一次动作消费（0/1）；失效原因（`budget` 等） |

部分唯一索引 `(task_id, execution_round, sdk_interaction_id) WHERE sdk_interaction_id <> ''`（没有 SDK 号的待办存空串，不参与），另有索引 `(task_id, decision)`。

**`worker_actions`**（主键 `(task_id, execution_round, scope_id, session_id, turn_id, call_id)`；另有部分唯一索引 `(task_id, authorization_id) WHERE authorization_id <> ''` 让「一份授权至多一条意图」由库保证（硬拒绝与预算拒绝的动作没有授权号，不参与；非应用工具的动作不写这张表））：

| 列 | 含义 |
| --- | --- |
| `interaction_id`、`run_id`、`generation` | 对应的待办与执行它的那一代 |
| `tool`、`args_digest`、`policy_version`、`target`、`change` | 工具别名、规范化参数摘要、策略版本、规范目标、变更类型（`create / modify`，读工具为空） |
| `status` | `denied` / `running` / `confirmed` / `failed` / `unknown` |
| `before_identity`、`before_digest`、`expected_digest`、`after_digest` | 写前文件身份与摘要（新建记 `absent`）、预期写后摘要（`create` 是内容摘要，`patch` 是替换后的整文件摘要）、实际写后摘要（写后回读到的；没读到就是空串） |
| `result_code`、`result_summary`、`diff` | 回给宿主的结果码与说明、脱敏差异摘要 |
| `created_at`、`updated_at` | 毫秒 |

### 10.8 写入与回执

1. 二次核对通过、预算预扣成功后，在**同一个事务**里插入 `worker_actions`（`status = running`，写前身份与摘要、预期写后摘要）并把待办行的授权标记 `consumed = 1`。意图不单独发事件（`decision` 事件已经记了决定）；`tool` 事件在结果出来后写。读工具同样有这一行（回执是「实际执行了什么」的唯一依据）。
2. 文件操作不持有数据库事务（数据模型开头：「文件 IO、SDK 调用…不得持有数据库写事务」）。写工具在动手前再核对一次：停止原因（有则回 `interrupted`，不写）、工作根身份、目标身份与摘要、策略仍在（读不删改绑定的库内副本）。
3. `create`：排他创建（`O_CREAT|O_EXCL`）目标文件，写完、冲洗、回读算摘要；写的中途失败（如磁盘满）→ 只删掉本次创建的这个文件（按句柄身份核对仍是它），回 `io`（`ENOSPC` 等）或 `conflict`（已存在）。`patch`：校验 `baseDigest` 与 `oldText` 唯一匹配 → 在同目录写临时文件（`.tgw-<随机十六进制>.tmp`）并冲洗 → 重新核对目标身份与摘要仍是 `baseDigest`（变了回 `conflict`，删临时文件）→ `os.Rename` 把临时文件改名覆盖目标（同卷原子替换）→ 回读核对摘要等于预期，不等记 `unknown`。改名之后临时文件不复存在；改名之前失败时删掉它。
4. 回读通过后，在第二个事务里把动作行更新为 `confirmed`（`after_digest`、`diff`）、写 `tool` 事件，再回 `tool.result{ok:true}`。声明失败（`invalid / denied / conflict / missing / unsupported / too_large / io / interrupted`）写 `failed` 与 `result_code` 后再回。
5. 进程在 3 与 4 之间消失（崩溃或被杀）：动作行停在 `running`。收尾时（`finishManaged` 与 `Recover`）把 `running` 的写动作改成 `unknown`，这一代不记成功、任务转 `paused / reconcile`，**不自动重做**。读工具没有副作用：`running` 的读动作收尾时记 `unknown` 但不因此拦成功（读没有可撤销的写入）。
6. `diff` 是脱敏差异摘要：`{"kind":"create"/"modify","added":<行数>,"removed":<行数>,"beforeBytes":…,"afterBytes":…,"beforeDigest":…,"afterDigest":…}`；按保留行尾的文本行比较，仅统计变化块内的增删行，未变化的行不计入。文件从空到有或从有到空按非空侧行数计，末行没有换行也算一行。新预览与回执使用同一算法，不回写历史记录，不存原文与完整差异。

### 10.9 路径规则（决定前与执行前各做一次）

- 工作根用 `os.OpenRoot` 打开（Go 1.25 的根句柄相对操作；已用于 `acceptance/snapshot.go`）。所有路径以 `/` 分段；拒绝空段、`.`（根以外）、`..`、反斜杠、盘符与 `:`（含备用数据流）、UNC（`//` 开头）、绝对路径、段尾的点或空格、Windows 设备名（`CON / PRN / AUX / NUL / COM1-9 / LPT1-9`，带扩展名也算）。
- 排除项（列目录前剔除、读写一律拒绝）：`.git / .hg / .svn / .tgw / .tmp / node_modules`；敏感文件（`.env`、`.env.*`、`.npmrc`、`.netrc`、`credentials*`、`*.pem`、`*.key`、`id_rsa*`）。TGW 自己的运行数据目录落在工作根之内时按绝对路径排除（调度器把它传给工具引擎；默认布局下的 `.tgw` 已在名字排除项里）。必交文件另有 [004 排除项](../../../internal/acceptance/snapshot.go)的检查，在提交时做（10.7）。
- 范围内按段匹配（大小写不敏感，Windows 文件系统不区分大小写；`A/b` 在根 `a` 内）。根 `.` 匹配一切非排除路径。
- 逐段 `Lstat`（经根句柄）：任何一段是符号链接或 Windows 重解析点（`FILE_ATTRIBUTE_REPARSE_POINT`）→ 拒绝该类操作（`denied`）；父目录与目标不是普通文件/目录（设备、管道）→ 拒绝；目标文件链接数大于 1（硬链接）→ 拒绝（`create` 的目标本就不存在）。读类与写类都做。
- T506 不引入新的并发控制：首版每个会话串行执行有副作用的工具（第 2 节），同一任务里工具天然串行。两个任务共用同一个工作根时各有各的授权键，互不共享许可；`patch` 靠写前摘要与改名后的回读发现外部变更，`create` 靠排他创建。
- 列目录与搜索有扫描时限（15 秒）；到时回 `too_large`，不把半截结果当成全部。

### 10.10 事件与裁决

- `decision` 事件（`kind = decision`，refs 带 `interactionId, sdkInteractionId, tool, action`）：`已授权（策略内）：project.read docs/a.md`、`硬拒绝：project.create ../x 越界`、`挂起等人决定：project.create out/r.md` 这样的脱敏一句（路径是规范目标，不含正文）。
- `tool` 事件（`kind = tool`，refs 带 `interactionId, callId, tool, ok, code`）：`工具成功：project.create out/r.md（create，版本 <前 12 位>）`、`工具失败：project.patch docs/a.md（conflict：…）`。
- 收尾裁决在 T505b 的对账与停止分支之后增加两条：存在 `unknown` 或 `running` 的**写**动作 → 不记成功，`paused / reconcile`（说明「有写入结果不明」）；存在未消解的**写**失败（`failed` 且没有同目标后续成功回执）→ 不记成功，`paused / reconcile`（说明「有未消解的写入失败」）。完整消解规则（可纠正失败按目标与要求消解）在 T506a，那之后才允许把可纠正失败的完成记成功。
- 测试钩子：`workertools` 的写入临时文件与改名经包级变量（`renameFile`、`writeTempFile`）调用，测试可以注入「改名前的并发修改」与「写时磁盘满」；不改变生产路径。

### 10.11 时间与大小

| 项 | 值 |
| --- | --- |
| 宿主等 `tool_started` 映射 | 至多 10 秒（每 50 ms 重查）；超时按关联失败（未声明失败） |
| 宿主等 `tool.result` | 至多 60 秒；超时按未声明失败 |
| TGW 一侧 | 工具执行不暂停 30 秒计时之外的任何计时：宿主的 `progress{wait}` 照 8.2 暂停握手计时，工具执行与活动时长照计（FR-519） |
| `data` | ≤ 64 KiB（编码后） |
| 参数 | ≤ 256 KiB（编码后） |

### 10.12 提交接口（T506 的最小接通）

- `POST /api/tasks/preview`：只读解析与 `POST /api/tasks` 相同的请求体，返回 200 `{agentId, source, execution, budget, policyDigest, warnings}`。`execution` 是解析后的规范策略（非受管 agent 为 `null`），`budget` 是默认的 `{model:32, tool:64, debug:3}`，`policyDigest` 是它的摘要，`warnings` 是字符串数组（如「未预授权新建：每次写入都要等人批准」）。不写任何东西。
- `POST /api/tasks`：受管 agent 接受 `execution` 与 `policyDigest`（见 10.7），提交后回显在 `GET /api/tasks/{id}` 的 `execution:{round, policy, policyDigest, version, budget:{limit, used}, baseline}`。非受管 agent 与 T506 之前的客户端字段不变。
- 看板页面与 CLI 的交互属于 T510；T506 用接口与演练验证。

### 10.13 留给后续任务

T506a：`project.check`、调试双扣、失败消解与独立取证；T507：`suspend` 的解除（`approve_once / deny / answer`）、`restrict`、核对与预算追加的接口、恢复投递；T508：五个强杀窗口；T509：规范任务、必交物交付核对与验收；T511：资料工具。

**T506a 的细则见第 11 节**（2026-12-24 起草，`project.check`、调试双扣、完整失败消解规则与独立取证）；第 11.4 节替换 10.10 里 T506 的简化消解规则。

## 11. 预授权调试检查与失败消解实施细则（2026-12-24 补，T506a 部分；实现以此为准）

本节接通 `project.check`（规格 FR-508、[004 检查边界](../../004-task-acceptance/evidence.md) 的「OpenWorker 调试检查的信任边界」），并把 10.10 的简化消解规则换成规格「交付和失败裁决」表的完整规则。调试检查以 TGW 当前用户权限运行，没有操作系统级隔离；提交前必须展示每一项将运行什么。

### 11.1 预设的调试字段

`CheckPreset`（004 的模型）新增两个字段，只对 OpenWorker 的调试检查有意义，既有 agent 与正式验收的行为不变：

| 字段 | 含义 |
| --- | --- |
| `protectedPaths` | 固定文件：本地入口脚本、构建配置、导入的固定脚本、依赖清单和锁文件。调试期间必须与提交时逐字节一致 |
| `mutablePaths` | 审阅后允许随任务变化的输入文件或目录（项目代码、测试），可以为空 |

- 两者都是工作根内的规范相对路径数组（`/` 分段），按 10.9 的分段规则校验；禁止通配符、根 `.`、空段、父级、盘符；禁止相互重叠或一个包含另一个（`protectedPaths` 与 `mutablePaths` 之间也不许重叠）；每一段都不能是链接或重解析点，不能落在 [004 快照排除项](../../../internal/acceptance/snapshot.go) 里。
- 程序：`program` 是绝对路径时必须是存在的普通文件、不是链接；是 PATH 中的名字时，在与正式验收相同的基础 PATH（`acceptance.checkEnv` 的 PATH）下解析，解析不到或多于一个都不开放调试。
- 缺 `protectedPaths`（空数组）的预设不开放调试：无法固定程序、启动链或所需依赖时不开放。

### 11.2 提交：策略、冻结与展示

- 策略的 `debugCheckIds` 在 T506a 开放：每一项必须是当前设置里存在的、未停用的检查预设 id，并且通过 11.1 的调试资格；重复的 id 去重后比较。任一项不满足 → 422 `execution_invalid`。
- 受理事务（`CreateTask` / `DispatchBatch`，与策略同一个事务）把调试清单冻结进 `worker_bindings.debug_checks`（规范 JSON 文本，`''` 表示没有调试授权）：

  ```json
  {"v":1,"checks":[{"id":"…","name":"…","definitionDigest":"…","program":"<解析后的绝对路径>","programDigest":"…","args":["…"],"timeoutSec":0,"report":"","protected":[{"path":"…","digest":"…"}],"mutable":["…"]}],
   "snapshot":[["path","digest"], …]}
  ```

  `snapshot` 是提交时按 004 的快照范围（同一排除规则、同一上限）列出的全部普通文件与 SHA-256。快照超限（5 万个目录及文件、源码合计 512 MiB）→ 422 `execution_invalid`。冻结失败不留授权。
- 预览（10.12）的响应增加 `debugChecks`（每项的 id、名称、程序、参数、超时、固定文件与可变路径）和提示：「检查以 TGW 当前用户权限运行；可变路径里的项目代码即使由模型生成也会在检查时执行」。

### 11.3 `project.check`：判定、启动前核对、双扣与结果

- 注册第六个应用工具 `project__check`（模型侧别名；`start.tools` 是六个别名）。参数只有 `{"id": <预设 id>}`，封闭结构。
- **判定**（决定前）：`id` 不在冻结的 `debugCheckIds` 里 → 硬拒绝（`deny`，没有勾选的不可用，不因此暂停等人）。当前设置里找不到这个预设、预设已停用或定义摘要与冻结的不一致（撤权、替换）→ 同样是硬拒绝。决定的目标记为预设 id。
- **启动前核对**（执行前，任一不成立都不启动检查、不扣预算、回 `denied`、动作行 `failed`、事件写明原因）：
  1. 停止原因（非空 → `interrupted`）与工作根身份（10.7）。
  2. 程序身份：`program` 仍是普通文件、非链接，SHA-256 与冻结的 `programDigest` 一致（程序被替换 → 拒绝）。
  3. 固定文件：每个 `protected` 路径的 SHA-256 与冻结一致（缺失、变化 → 拒绝）。
  4. 变更范围：重新列出快照清单并与冻结的 `snapshot` 比较。发生变化的路径（新增、内容变化、删除）必须在某个 `mutablePaths` 之下，并且每一条都能归属到本轮一条已确认的回执（`worker_actions` 里 `status = confirmed`、目标就是该路径、写后摘要等于当前摘要）；删除不允许。其余增删改、外部替换、无法归属的变更一律拒绝启动。
- **双扣**：预扣向量 `(0,1,1)`，预扣记录 `kind = 'debug'`——同一次调用同时扣一份工具与一份调试，任一不足则两项都不扣，回 `denied`，说明写明是哪一项用完（「工具预算不足，等待追加」或「调试预算不足，等待追加」），授权作废不消费（`expire_reason = budget`），并置预算停表（10.6 的 `budgetStop`，之后的模型请求以预算拒绝，拒绝原因沿用用完的那一项）。启动前核对通过之后才预扣。
- **运行**：对工作根算 `acceptance.Fingerprint`，用 `acceptance.Run(ctx, cwd, fingerprint, [预设])` 在独立副本上执行（副本核对、执行、复核原目录都由它完成）。结果映射：

  | 检查的结论 | `tool.result` | 动作行 |
  | --- | --- | --- |
  | 通过（退出码 0） | `ok:true, code:"ok"`，`data` 带 `{id,status:"passed",exitCode,durationMs,presetDigest,debug:true}` | `confirmed`，`result_code = ok` |
  | 未通过（非零退出） | `ok:false, code:"check_failed"`，`data` 的 `status:"failed"` | `confirmed`（执行完成并得到结论），`result_code = check_failed` |
  | 异常（未启动、超时、中断、内容漂移使结果无效） | `ok:false, code:"io"`，`summary` 是固定格式的中文说明 | `failed` |

  执行之后再次核对程序身份与工作根；不一致时结果无效（按异常处理）。`diff` 列存脱敏证据 `{"kind":"check","preset":<摘要>,"status":…,"exitCode":…,"durationMs":…}`，不存进程输出与报告正文。
- 事件：`decision` 写「已授权（策略内）：project__check <id>」；`tool` 写「工具成功/未成功：project__check <id>（<code>：…）」，引用里带 `checkId`。

**T506a 调试检查在正式进程上的实测（2026-12-24）**。宿主重建后的发行包（`tgw-openworker.exe` 33,320,960 字节，SHA-256 `8f39c809…2f9`；runner 未变，仍是 `5a104f38…6bb5`）。[tests/drill/v4_managed_run_test.go](../../../tests/drill/v4_managed_run_test.go) 的 `TestV4DrillManagedDebugCheckRepairAndRetest`（新建 `inputs/value.txt`（value=bad）→ 检查未通过 → 修改 → 复测通过 → 报告完成）；检查程序是 `cmd.exe /c scripts\check.cmd`，`scripts/check.cmd` 是固定的入口脚本，`inputs` 是可变路径：

| 假上游请求 | 预扣记录 | 网关调用记录 | 用途与向量 | 对账 |
| --- | --- | --- | --- | --- |
| 5 | 9：`model` 5 条、`tool` 2 条、`debug` 2 条 | 5 | 模型请求的用途是 `inference`，向量 `(1,0,0)`；读写 `(0,1,0)`；调试检查的记录种类是 `debug`，参数指纹以 `project__check` 开头，向量 `(0,1,1)` | `ok`：预扣 9、调用 5；预算已用 5 / 4 / 2（两条调试检查各同时占一份工具与一份调试） |

- 预览回显这一项检查（程序、固定文件 `scripts/check.cmd`、可变路径 `inputs`）并带着以 TGW 当前用户权限运行的提示；第 1 次请求的工具列表是六个别名。
- 第一次检查以 `check_failed` 回到模型（非零退出，动作行 `confirmed`、`result_code = check_failed`），修复后的复测通过（`ok`）。两条动作里前一条的 `resolved_by` 指向后一条。
- 两次检查都在独立副本上执行：`scripts/check.cmd` 逐字节未变，`inputs/value.txt` 是模型修好的内容；两次检查的 `tool` 事件引用都带 `checkId`。
- 调度器用例补上正式进程没有覆盖的分支：没勾选的预设硬拒绝、提交后预设被停用/修改/删除、程序被替换、固定文件变化、范围之外与无法归属的变化、输入被删除、保护失效不消解、复测不在最终版本上不消解、结果不明的检查不记成功（收尾与重启恢复）、双扣的原子性与预算停表（`TestManagedCheckWithoutPreAuthIsHardDenied`、`TestManagedCheckPresetDriftIsHardDenied`、`TestManagedCheckProtectionFailuresBlockSuccess`、`TestManagedCheckProtectionFailureIsNeverResolved`、`TestManagedCheckRetestNotOnFinalVersionStaysUnresolved`、`TestManagedToolUnknownCheckLeadsToReconcile`、`TestManagedRecoverWithUnknownCheckParksAtReconcile`、`TestManagedCheckBudgetIsChargedAtomically`）。

### 11.4 失败消解（完整规则）

`worker_actions` 加列 `resolved_by`（后续成功回执的动作键；`''` 未消解）。收尾（`finishManaged` 与 `Recover`）在结算事务里按登记顺序逐条判定并写入，原失败保留：

| 失败 | 消解条件 |
| --- | --- |
| 读（`list / search / read`，`failed`） | 同一目标上后续 `confirmed` 的同工具回执：规范化参数相同（同一段、同一分页），或从 offset 0 起、覆盖了原请求的范围 |
| 写（`create / patch`，`failed`） | 同一目标上后续 `confirmed` 的写回执，且它的写后摘要等于原失败动作的预期写后摘要（达成原要求并回读）。预期写后摘要算不出来（修改的写前摘要不符）时，由同工具、同规范化参数的后续 `confirmed` 回执消解：同样的参数成功，等于达成了原要求 |
| 调试断言失败（`confirmed` 且 `result_code = check_failed`） | 同一冻结预设（同一 id 与 `presetDigest`）后续在**最终交付版本**上复测通过：之后没有别的已确认写回执 |
| 其余可重试错误（`failed`，`io / interrupted / too_large` 等） | 同工具、同规范化参数的后续 `confirmed` 回执 |
| 保护机制失效（检查因程序替换、固定文件变化、范围变化、撤权而未启动） | 不消解，任务不记成功，停在待核对（追加预算或批准都不能清除它） |
| 硬拒绝、用户拒绝、预算拒绝（`denied`） | 不消解，也不拦成功（未执行不是失败） |
| 结果不明（`unknown`） | 不消解 |

裁决（替换 10.10 的后两条）：存在 `unknown` 或 `running` 的写动作 → 不记成功，`paused / reconcile`（写入结果不明）；存在未消解的失败 → 不记成功，`paused / reconcile`（说明「有 N 个未消解的工具失败」）。读失败、写失败与检查失败都算。

### 11.5 独立取证

调试检查的结论只保存在 `worker_actions`（回执、`diff` 里的脱敏证据、`resolved_by`）与 `decision / tool` 事件里，只供模型修复与任务裁决使用。正式验收（004）不读它们：交付后按当前交付与当前设置里的预设定义重新取证，调试通过不代替验收通过，调试失败消解只影响执行能否记成功。

受管任务的正式验收按 [004 检查边界](../../004-task-acceptance/evidence.md)第 5 点锁定程序与固定文件（与调试授权是否勾选无关）：

- 提交时（`PrepareSubmit`）对验收计划里的每一项自动检查：程序固定成唯一的绝对路径并记摘要，声明的 `protectedPaths` 逐个记摘要，写进 `task_acceptance.locks`；冻结定义里的程序换成锁定的绝对路径。程序无法唯一确定或固定文件不可读 → 422，不受理。
- 验收前逐项核对：程序被替换、固定文件缺失或变化 → 不运行，记检查异常（`error`，说明哪一项）；预设停用或移除按 004 现有的规则同样记检查异常。核对通过才在独立副本上按冻结定义执行。
- 只对受管任务生效；既有 agent 的预设行为不变。
- 预览（10.12）在验收计划含带 `mutablePaths` 的预设时提示同样的风险（「验收检查的可变路径里的项目代码会在验收时以 TGW 当前用户权限执行」）。

### 11.6 留给后续任务

T507：`suspend` 的解除（`approve_once / deny / answer`）、`restrict`（收紧权限后撤销尚未执行的授权）、核对与预算追加的接口、恢复投递；T508：五个强杀窗口；T509：规范任务、必交物交付核对与验收；T511：资料工具。

## 12. 审批、回答、预算追加、收紧权限与核对实施细则（2026-12-24 补，T507 部分；实现以此为准）

T506 的三种决定里，`suspend` 之后任务停在已暂停、进程已退出、执行位已释放。本节定死人工决定怎么进来、怎么只生效一次、重新取得执行位后怎么交给引擎，以及预算追加、收紧权限与核对。事件游标接口、`needsAction` 筛选、会话清除、看板与命令行在 T510；五个强杀窗口的实测在 T508。

### 12.1 快照、决定版本与待办

`GET /api/tasks/{id}` 的 `execution` 在 10.12 的 `round / policy / policyDigest / baseline` 之外，T507 起按第 5 节带：`version`、`policyVersion`、`waitReason`、`pending[]`、`artifacts[]`、`budget{limit, used, remaining, attempt, activeMs, maxRunMs}`、`lastSeq`。

- `version` 是**任务级决定版本**（`worker_tasks.version`，受理时为 1）。只在策略、待办或可用动作变化时加 1：出现新的待办、待办被处理或作废、等待连接建立或解除、策略收紧、预算追加。普通进度、新的事件、新的工具回执都不加。
- 等待期间任务没有进程；只有任务处于已暂停且绑定有等待连接时 `pending[]` 非空，`waitReason` 是第 3 节的细因（`approval / question / budget / reconcile / safety`）。

| `kind` | `interactionId` | `actions` | `expectedDigest` | 其余字段 |
| --- | --- | --- | --- | --- |
| `approval` | `in-<任务号>-<序号>`（`worker_interactions.interaction_id`） | `approve_once`、`deny` | 待办审阅摘要（12.3） | `tool`、`path`、`diff`、`before`、`after`、`source{runId, turnId}`、`summary` |
| `question` | 同上 | `answer` | 空 | `question`、`options[]`、`source`、`summary` |
| `budget` | `budget` | `extend_budget` | 空 | `budget{limit, used, remaining}`、`summary` |
| `reconcile` | `reconcile` | `reconcile` | 现场摘要（12.7） | `resolutions[]`（`keep`、`replan` 中实际可用的）、`items[]`（待核对的动作：调用号、工具、目标、状态、写前与预期摘要、当前摘要）、`activeLowerBoundMs?`、`summary` |
| `safety` | `safety` | `reconcile` | 安全摘要（12.7） | `code`、`summary` |

- `summary` 是固定格式的脱敏说明。`diff` 是 10.8 的脱敏差异；差异不能安全展示时不带 `diff`，`actions` 里去掉 `approve_once`。
- 已决但还没投递的待办不在 `pending[]` 里（它们不再等人）：事件里有「已批准（人工）…，待投递」。
- `artifacts[]` 是必交物的清单：`{path, change, before, after, source, status}`——`before` 是基线（当时不存在记 `absent`），`after` 是此刻的摘要，`source` 取 `engine`（本轮有已确认的写回执）、`external`（与基线不同但没有本轮回执）或 `none`（与基线相同），首轮 `status` 取 `delivered`（满足首次交付的全部证据）、`missing`（始终不存在）、`unfulfilled`（可确定未满足要求，如空文件或没有实质修改）、`changed`（与基线或回执不符，或无法安全核实）。执行快照与成功收尾使用同一套判定，反映引擎写入证据；外部重交的独立清单和指纹见[004 验收快照](../../004-task-acceptance/contracts/dashboard-api.md)。返工时未改动的非空文件标 `source=carried`，`fromAcceptanceRound` 和 `fromSource` 指向紧邻的上一次已登记交付。至少一项实质修改后才能把沿用项视为交付。待核对的风险优先于其他路径的普通缺交，已接受的停止和协议裁决仍按第 3 节执行。
- `worker_tasks.pending = 1` 标记「待我处理」：任务已暂停且有等待连接。

### 12.2 决定接口与只生效一次

`POST /api/tasks/{id}/execution/interactions/{interactionId}`，请求体 `{round, version, requestId, action, expectedDigest?, answer?, resolution?, remainingGoal?, acceptedActiveMs?}`。

- 调度器在循环里串行处理，每条决定一个事务：
  1. 任务存在且是受管任务，否则 404。
  2. **先判重**：`worker_decisions` 里已有这个 `requestId`：请求摘要相同 → 返回 202 与最新快照（不再生效第二次）；摘要不同 → 409 `decision_conflict`。
  3. `round`、`version` 与当前一致，否则 409 `version_conflict`。
  4. `interactionId` 是此刻的待办（12.1 的表），否则 409 `pending_gone`（已处理、已作废、任务已取消都算）。
  5. `action` 适合这类待办、参数合法，否则 422 `decision_invalid`。
  6. 动作自己的核对（12.3 到 12.7），不符时 409 或 422。
  7. 落库：决定、失效标志、待办计数、等待连接、任务迁移、事件、决定记录（`worker_decisions`）在同一个事务里；`version` 加 1。返回 202 与最新快照。
- 请求摘要 = SHA-256（规范 JSON，键按字典序、无空白、UTF-8）的十六进制，输入是 `{action, answer, expectedDigest, interactionId, acceptedActiveMs, remainingGoal, resolution}`（不含 `round`、`version`、`requestId`）。`requestId` 为 1 至 128 个字符。
- `expectedDigest` 统一写成 `sha256:` 加 64 位小写十六进制。`approval` 的待办审阅摘要的输入是 `{afterDigest, argsDigest, beforeDigest, interactionId, kind:"approval", target, tool, v:1}`。
- 并发：同一待办的两条并发决定只有先到的一条生效；后到的一条因为 `version` 已变或待办已不是待办得到 409。重复点击（同一 `requestId`）只生效一次。旧页面带着旧 `version` 提交得到 409 `version_conflict`。
- 普通「继续」对带等待连接的任务仍返回 409（10.12、T505 起），不能绕过待办。

### 12.3 批准与拒绝

**批准**（`action = approve_once`）：

1. 核对摘要：`expectedDigest` 等于这条待办此刻的审阅摘要，否则 409 `digest_mismatch`。
2. 核对目标未变：新建的目标此刻仍不存在；修改的目标此刻的摘要仍等于展示的写前摘要。变了 → 这条待办作废（`decision` 回到 `suspend`、`expire_reason = target_changed`、授权号作废，事件「目标已变化，原决定作废，重新预览」），等待连接解除、任务放回排队；宿主续接后引擎重发同一条中断，TGW 重新核权并生成新预览，再次挂起等人。本次请求返回 409 `target_changed`，`version` 加 1。
3. 落库：`decision = approve_once`、`authorization_id = auth-<任务号>-<序号>`、`decision_at`、`delivered = 0`；事件「已批准（人工）：<工具> <目标>」。最后一项待办解决且没有别的等待原因时，等待连接解除并 `paused → queued`（同一事务，来源 `decision`）；还有别的待办时保持暂停，细因取剩余待办的主因。持久化的批准不等于工具已执行。
4. 投递：任务重新取得执行位后以 `resume`（回合没结束）或 `continue`（回合已结束）启动。引擎重发同一条中断（同一 SDK 交互号）时，TGW 核对工具、回合与参数摘要未变，回 `decision{approve_once, authorizationId}`，记 `delivered = 1` 并把这条待办绑到这一代进程。参数变了 → 原决定作废（`expire_reason = args_changed`），按新请求重新核权。宿主这一代没有重发这条中断就结束 → 批准作废（`expire_reason = gone`，授权号作废，事件记下），之后不产生任何写入。
5. 执行：与 T506 相同（`tool.request` 二次核对 → 预扣 → 登记意图并消费授权 → 执行 → 回执）。执行前照常核对路径、策略版本、工作根身份与停止信号；文件变了按 `conflict` 结束，不写。

**拒绝**（`action = deny`）：核对摘要与目标同上（第 1、2 步；目标变了同样作废并重新预览）。落库 `decision = deny`，写一条 `worker_actions`（`status = denied`、`result_code = user_denied`、`result_summary = 使用者拒绝`），事件「已拒绝（人工）：<工具> <目标>」，排队规则同批准。投递时回 `decision{deny}`，引擎据此选择别的合规方案。

- **等价请求一律硬拒绝**：同一执行轮次里，工具相同、规范目标相同（不区分大小写）、拟议效果相同（`expected_digest` 相同）的请求——不管调用号、回合或路径写法是否不同——在决定时直接硬拒绝，原因是「使用者已拒绝过等价的操作」。已拒绝的仅记未执行，不扣预算。
- 人工决定只对这一条待办、这一轮、这一会话有效。

**事务与重发约束**：目标变化的 409 是提交后的业务响应。作废、版本加一、清除等待和重排必须原子提交，存储失败才回滚。已作废的待办不再出现在快照或待办计数里，也不能再接受决定。一次决定即使同时解除等待也只加一次版本。引擎重发同一 SDK 交互号时要刷新归属代次和重新核权后的身份字段，不得沿用过期的许可。问题和选项变化时旧答复同样失效。

### 12.4 回答

- `action = answer`，`answer` 必须与待办的某个选项逐字一致，否则 422 `decision_invalid`。
- 落库 `decision = answer`，答复正文加密存进 `answer_enc`；事件只写「已回答（人工）：<问题摘要>」，不写正文。
- 投递：引擎重发同一条提问时回 `decision{answer}`，`delivered = 1` 后清除 `answer_enc`；这一代没有重发就结束 → 作废并清除。

### 12.5 预算追加

工具调用的成功回包和回执重放都不结束执行。只收到真实终帧或已受理停止请求时才开始收尾宽限计时。单次运行可跨越这个宽限时长继续消耗剩余预算。

- 只在等待细因是 `budget` 时可用，否则 422 `decision_invalid`。请求里的 `version` 是任务级决定版本；预算版本在同一事务里读出核对（`ExtendWorkerBudgetTx`）。
- 一份是 32 / 64 / 3（`DefaultBudgetShare`）：三项总额同时加、已用量不变、预算版本加 1。
- 落库：决定记录（`worker_decisions`，`action = extend_budget`）、等待连接解除、`paused → queued`、事件「已追加预算」；`version` 加 1。预算停表是每一代进程自己的状态，新一代重新判定余额。额度、文件或策略核对不能用追加预算解除。
- 同一 `requestId` 重放不重复追加。

### 12.6 收紧权限

`POST /api/tasks/{id}/execution/restrict`，请求体 `{round, version, requestId, execution}`；判重域与决定共用（12.2 的第 1 到 3 步），适用对象是非终态的受管任务。

- **只能收紧**：`execution` 里给出的每个数组（`readRoots`、`writeRoots`、`createRoots`、`modifyRoots`、`debugCheckIds`）去重后都必须是当前策略对应数组的子集；没给出的字段保持原值；`requiredFiles` 不许改（给出就必须与冻结的相同）。越界、扩大到工作根、给出不合规的路径 → 422 `execution_invalid`，什么都不改。
- 生效：规范化后的新策略写回绑定（`policy`、`policy_digest`，`policy_version` 加 1，策略只减不增）；`version` 加 1；事件「策略已收紧：…」。
- **许可失效**：还没消费的一次性授权（`decision = approve_once` 且 `consumed = 0`，含还没投递的）一律作废（`expire_reason = restricted`）。已消费的动作保持回执。
- 任务在运行时：请求停止这一代（按暂停处理，说明「策略已收紧」），在途工具按 T506 的停止规则结束，已发生的写入保留记录；任务停在已暂停，由使用者决定是否继续。队列中的任务带着新策略等待启动；已暂停的任务保持暂停。
- **旧会话的上下文**：这一轮里已经成功读过、此刻落在新可读范围之外的路径（`worker_actions` 里 `confirmed` 的 `list / search / read` 动作），说明旧会话含已撤权的内容，禁止再发送该上下文：任务停在待核对（细因 `reconcile`），只提供 `replan`（12.7）。没有这样的读取时旧会话可续接。

### 12.7 核对

结果不确定时任务停在待核对（第 3 节）。`pending[]` 给出一条 `kind = reconcile` 的待办，携带现场：

- 现场摘要的输入是 `{actions:[{after, before, callId, current, expected, resultCode, status, target, tool}], activeLowerBoundMs, generation, round, v:1}`；`current` 是生成快照时读到的文件摘要（缺失记 `absent`）。`actions` 是本轮里 `unknown` 的动作和按 11.4 未消解的失败，按登记顺序。`expectedDigest` 是它的 SHA-256。
- `safety` 待办的摘要输入是 `{code, kind:"safety", v:1}`。

**`reconcile` 请求**：`{action:"reconcile", expectedDigest, resolution:"keep"|"replan", acceptedActiveMs?, remainingGoal?}`；`safety` 不带 `resolution`。摘要不符 → 409 `digest_mismatch`；`expectedDigest` 不符时不改任何东西。

**`keep`**（确认当前事实，续接可证实的剩余步骤）只在下列条件都成立时提供，`resolutions` 里才有它；硬提交不满足条件的 `keep` → 422：

1. 上一代进程已回收，没有活着的进程；
2. 绑定有会话且网关地址没变（变了只能 `replan`）；
3. 工作根身份没变、冻结的策略与发行清单可用（保护机制可用）；
4. 活动时长有未核实的下界时（快照给出 `activeLowerBoundMs`），请求回送相等的 `acceptedActiveMs`。

效果：

- 本轮里 `unknown` 的动作和未消解的失败记 `reconciled = keep`（使用者已核对并确认现场），之后不再拦成功；下界被确认时记为这一尝试的活动时长（事件写明）；等待连接解除、任务放回排队。
- 续接方式：上一回合已结束（收到终帧）→ `continue`，TGW 把已核实的进度与剩余目标写进续作指令（12.8）；回合没结束 → `resume`。
- 续接后引擎为同一个调用键再发 `tool.request` 时，按下表处理（不重新要求人工批准：那条批准就是给这一次调用的）：

| 那条 `unknown` 的动作 | 文件此刻的摘要 | 处理 |
| --- | --- | --- |
| 写 | 等于预期写后摘要 | 回已存的结果，不重写；动作记 `confirmed`、`reconciled = keep` |
| 写 | 等于写前摘要（新建的目标仍不存在） | 证明没提交：按原意图重新执行（预扣、登记、执行、回执照常） |
| 写 | 都不是 | 以 `conflict` 结束（写前摘要不符），记一条失败，不写文件 |
| 调试检查 | — | 重新核权后再执行一次（检查在独立副本上运行，没有副作用） |

**`replan`**（作废旧许可，按剩余目标另建续作）：`remainingGoal` 必填，1 至 4000 个字符，脱敏后落库。

- 作废所有还没消费的授权与还没投递的决定（`expire_reason = replan`）；`unknown` 与未消解的动作记 `reconciled = replan`。
- 绑定上的会话引用清掉（旧上下文不再发送），剩余目标存进绑定的 `replan_goal`，等待连接解除、任务放回排队。下一次启动是 `new` 模式（新会话），同一执行轮次、同一预算与尝试——不能突破原授权、补造成功或重置预算。
- 原会话不可续接（地址变了、会话丢失）时只有 `replan`。无法证明属于本轮的文件不补记为引擎交付。

### 12.8 续作指令

`continue` 与 `replan` 之后发给引擎的文本由 TGW 组装（脱敏，不含原文）：

```
续作：上一回合已结束（或「重新规划」）。已核实的进度：<本轮已确认的写回执：路径、变更类型>。剩余目标：<必交物里还没有成功回执的路径；replan 时是使用者写的剩余目标>。
原任务说明：
<任务说明>
```

`resume` 不发指令。没有任何已确认的写回执时如实写「没有已核实的进度」。`continue` 已知上一代终帧状态时保留原有状态提示，例如「上一回合已结束（failed）」。核对现场与原动作按完整调用键关联，跨回合复用调用号不能互相补回执。

### 12.9 取消与作废的汇总

| 原因 | `worker_interactions` | 效果 |
| --- | --- | --- |
| 目标已变（12.3） | `decision = suspend`、`expire_reason = target_changed` | 重新预览、重新走授权 |
| 参数变了 | `expire_reason = args_changed` | 按新请求重新核权 |
| 引擎没有重发 | `expire_reason = gone` | 批准或回答不产生任何效果 |
| 策略收紧（12.6） | `expire_reason = restricted` | 未消费的授权失效 |
| 重新规划（12.7） | `expire_reason = replan` | 旧许可作废，另建续作 |
| 取消任务 | `expire_reason = cancelled` | 未消费的许可与未投递的决定失效 |

所有等待类型都可以走原取消路由。取消、暂停、让路、超时仍按 T505 终止进程树与在途工具。

### 12.10 本节没做的

- 事件游标接口、`needsAction` 筛选、会话清除、看板与命令行 —— T510。
- `safety` 类中断：宿主还没有接引擎的 `resume_safety`，现在的宿主也没有登记任何需要安全检查的处理器，产生不了这类中断。TGW 侧照第 3 节挂起（细因 `safety`），`reconcile` 重验 TGW 自己的保护（工作根身份、冻结策略、发行清单）后放回排队。
- 五个强杀窗口的实测与恢复后的补结果 —— T508。

## 13. T511 与 T512 的增量和兼容

| 对应章节 | 适用条件和优先规则 |
| --- | --- |
| 第 2、8、10.1、11.3 节 | 协议 1 保持原有帧。P1 和未授权任务沿用六工具。完整包的宿主增加 `context_tools` 能力，按 [T511 第 3 节](t511.md)从 `start.tools` 选择固定组合，绝不接受任意工具定义 |
| 第 5、10.7、10.12 节 | 受管项目任务顶层 `attachmentIds`、`execution.allowKnowledge`、草稿覆盖、`context` 预览和摘要冲突按 [T511 第 2 节](t511.md)。知识库开关必须进入资料授权摘要，不重算历史 v1 策略 |
| 第 9、10.2 至 10.8 节 | 每次资料工具走原中断关联和一次性授权。回执重放须复核来源和撤权。不得重新发起搜索冒充原结果，见[数据模型第 5 节](../data-model.md) |
| 第 12.1、12.6、12.7 节 | 详情增加 `execution.context` 与 `execution.contextReceipts`，收紧可带顶层 `attachmentIds`。已撤权内容或工具组合变化不能用旧会话续发。来源、清理冲突和可用性见 [T511 第 4 节](t511.md) |
| 发行验证 | [T512](t512.md)复核每个可执行文件的来源、版本和实际能力，覆盖旧宿主、缺件与不匹配。自检成功只证明登记条件，真实工具回传与独立交付检查仍须另验 |


# 看板接口增量 · 任务验收

复用原看板会话与写操作保护。所有 ID 延续旧接口，时间用毫秒。数组读取容忍 null。

- `AcceptancePlan = {mode:'manual'|'auto'|'both', checkIds?:string[], criteria?:string[]}`。标准每条一行，自动检查仅允许选择同一项目上下文配置的预设 ID。任务选择优先于项目默认。
- `CheckPreset = {id:string,name:string,program:string,args:string[],timeoutSec:number,report?:string,disabled?:boolean}`。ID 为项目内唯一稳定标识（如前端生成 UUID），程序为受信任可执行文件绝对路径或 PATH 中程序名，参数逐项填写，超时 1 到 3600 秒（省略或零为 300 秒）。报告可空或为相对路径。禁止配置任何凭据。预设仅用于可信项目。
- `GET /api/projects/{id}/acceptance` → `{presets:CheckPreset[], defaultPlan:AcceptancePlan|null, version:number}`，初始空数组和版本 0。PUT 同形请求，乐观锁，返回新配置。仅影响新任务，已有任务冻结预设，停用或移除则中止后续自动检查。
- `POST /api/tasks` 在原请求体加 `requireAcceptance:true`、可选 `acceptance:AcceptancePlan`。缺少显式方案且无项目默认时 422。旧版未设标志按兼容规则处理。新看板和新版 CLI 必须发送标志。
- 草稿创建、编辑、读对象增加 `acceptance?:AcceptancePlan|null`、`dependsOn?:number[]`（同项目草稿 ID，编辑传 null 清除方案、空数组清除依赖）。原批量调度请求加 `requireAcceptance:true`，按每项方案或项目默认解析；可选 `acceptance` 作为本批未单独配置项的统一选择，优先于项目默认。缺前置、循环、不完整方案整批拒绝。
- 任务对象增加 `blockedBy?:number[]`（未通过的前置任务 ID），`acceptance?:{plan:AcceptancePlan,status:'pending'|'checking'|'reviewing'|'passed'|'failed'|'error'|'rejected',round:number,version:number,digest:string,reason:string,results:CheckResult[],source:string}`。历史或兼容任务无此字段。详情另含 `acceptanceHistory?:{at:number,round:number,version:number,status:string,reason:string,results?:CheckResult[],digest?:string}[]`（时间升序）。`CheckResult={id:string,name:string,status:'passed'|'failed'|'error',summary:string,version:string,startedAt:number,durationMs:number,exitCode?:number|null}`。
- `GET /api/tasks?acceptance=reviewing|issues|blocked|passed|checking` 支持待确认、未通过与异常（含退回）、被阻塞、通过、检查中筛选，与原筛选叠加。默认保留待办。
- `POST /api/tasks/{id}/acceptance/{action}` 接收 `{version:number, requestId:string, reason?:string, checked?:number[]}`，checked 是勾选的从 0 开始的标准编号。approve 确认、reject 退回（说明必填）、rerun 仅重跑自动检查、review 退回后重新复核、redeliver 重新登记当前文件为新交付、rework 返工（附加说明可选）。返回新任务对象。过期版本或动作冲突 409，字段错误 422。相同任务同一请求编号只生效一次。
- `GET /api/calls?taskRunId=...` 精确筛选一次执行的调用记录，沿用原有时间和分页参数。

## v0.4 的 OpenWorker 验收增量

按 [006 第 11.1 节](../../006-openworker-execution/contracts/execution.md)与 [CheckPreset](../../../internal/model/acceptance.go)，预设直接增加两个可选字段 `protectedPaths:string[]`、`mutablePaths:string[]`，含义见[检查边界](../evidence.md)。不嵌套 `debugInputs`。`protectedPaths` 缺省或为空时不允许在执行中调用。预设配置与任务的调试勾选分开保存。

验收对象和历史项为受管任务增加 `executionRound:number` 与 `deliverySource:"engine"|"external"`，`round` 沿用验收轮次。受管交付附 `artifacts`（路径、要求、前后摘要、来源和状态），仅存摘要。外部版本不带 `runId`，保留原执行轮次。仅重跑前已有摘要发生变化返回 409，不改变版本。`rework` 仅接受已展示返工基线的决定，`redeliver` 重新读取外部版本，二者都按原版本和请求号判重。基线不符或必交文件缺失不得沿用旧验收。

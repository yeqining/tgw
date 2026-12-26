# 契约 · 上游补丁清单与挂点

**状态**　计划草案，2026-12-26　｜　[计划](../plan.md) · [调研](../research.md) · [侧车](sidecar.md)

上游快照 `388767af406ce95e714aff6b99e2c2ff0a481066`（归档 SHA-256 `891102b8113d73be35720ed520073a9ff5180cf5b01775fda9a801afe0dc2c4f`）导入 `third_party/openworker/app/upstream/`（原始快照不改）。全部改动写成 `patches/NNNN-*.patch`，`manifest.json` 记提交、每条补丁的 SHA-256、应用顺序与随包许可。统一规则沿用 AGENTS.md 与 006：`git apply --check` 通过、空行上下文保留、补丁内容由清单摘要固定。

## 补丁（按单一职责拆分，实施时逐条补上游测试证据）

| 补丁 | 职责 | 上游挂点（快照路径:行） | 验收 |
| --- | --- | --- | --- |
| `0001-durable-claim` | 到期领取、任务建立与下次时间推进同事务；持久化防重替代进程内 `_running_ids`；由侧车保存调度、依赖、尝试与占位，恢复仅处理 v0.5 的运行，结果不明转待核对。删除计划保留历史 | `coworker/automation/scheduler.py:38,63-128`、`automation/store.py:103-149`、`server/manager.py:9658-9731,9986-10001` | FR-708、SC-705、SC-709 |
| `0002-manual-run` | 手动「立即运行」经同一受理并由服务端执行；`finalize_manual_run` 不再无条件成功；浏览器只订阅会话 | `server/app.py:2945-2952`、`manager.py:9892-9917,10052-10072`、`surfaces/gui/src/App.tsx:1303-1352,2029-2035` | FR-706、FR-707、SC-704 |
| `0003-result-truth` | provider 异常（ERROR 事件）或取消后的运行不得记 `ok`；侧车依 TGW 的检查证据核实交付，保存验收各版本，收尾后释放计划占位 | `coworker/engine.py:1398-1427`、`manager.py:9698-9723` | FR-717、SC-711 |
| `0004-approval-policy` | 定时运行不再自动放行 `WRITE_TOOLS` 与名字白名单；关闭 auto-approve reviewer、attendance `auto` 与 `auto-answer`；审批和提问在侧车收件箱登记，TGW 核权后由侧车记录决定；子 agent 不绕过审批（explore 只读免审批；spawn_agent read_only 不写不执行 shell，inherit 走父审批流与 TGW 收件箱，不自动批准；异步子 agent 未收尾不算执行结束） | `manager.py:8745-8775`、`coworker/permissions.py:551-600`、`engine.py:296-308,2131-2148`、`coworker/tools/subagent.py:72`、`coworker/tools/agent_tasks.py:441-470` | FR-711、FR-712、SC-708 |
| `0005-tgw-model` | 默认提供方为指向网关的 OpenAI 兼容端点（env 读 base URL 与专属 Key，不落盘）；请求附加执行标识头 `X-TGW-Workbench-Task` / `X-TGW-Workbench-Round`；关闭 SDK 自动重试与修参重发；隐藏厂商 Key 与登录入口；子 agent 子引擎（explore、spawn_agent）的请求经同一端点并带父任务执行标识 | `coworker/providers/openai_provider.py:129-169,223-302`、`providers/router.py:47-112`、`coworker/config.py`、`coworker/tools/subagent.py:44-82,92-150`、`coworker/tools/agent_tasks.py:490-530`、GUI 设置页 | FR-704、FR-705、SC-702、SC-703 |
| `0006-budget-hooks` | 侧车按动作号在任务事务中预扣模型请求与工具（含调试检查双扣），本地保存回执和活动时间。网关独立计量；子 agent 的请求与工具调用计入父任务轮次 | `coworker/engine.py` 工具派发与审批处、`coworker/tools/*`、`server/manager.py` 运行入口 | FR-713、SC-709、SC-711 |
| `0007-gui-tgw-shell` | API 基址与令牌同源（`/workbench/api`、`/workbench/ws`，令牌由代理注入）；品牌与窗口文案改 TGW、默认中文；隐藏云/远程/连接器/语音/更新入口；加返回网关与项目/验收扩展入口；外联项设置开关（FR-723），对接同源会话票据和受管会话只订阅限制 | `surfaces/gui/src/api.ts:17-35,64-103`、`i18n.ts:14-31`、`locales/*.json`、`surfaces/gui/index.html`、`routes.ts`、`UpdateBanner.tsx` | FR-701、FR-723、SC-716、SC-717 |
| `0008-outbound-off`（服务端部分） | 自动更新、遥测、云账户、连接器、远程机器、联网搜索、语音默认关闭并可配置开关；默认不发起任何外部请求。补充内部启动握手与子进程环境过滤 | `coworker/config.py:117-138`、`cloud.py:329-377`、`web/providers.py:59`、`connectors/*`、`remote/*` | FR-723、SC-716 |
| `0009-gui-extensions` | 任务详情 TGW 扩展面板（任务号、优先级、依赖、预算、验收、项目链接），面板内直接完成仅重检、确认、退回、返工、追加预算、改优先级；计划表单 TGW 字段（优先级、预算、验收、项目）；收件箱加 TGW 待办分区（读 `needsAction=1`）且决定走 TGW 校验；设置区加「调度与预算设置」入口；`/workbench/#/task/<taskId>` 深链路由 | `surfaces/gui/src/routes.ts:1-16,52-64`、会话与计划视图（`App.tsx`、`Automations` 组件）、`Inbox` 视图、设置页 | FR-712、FR-713、FR-715、FR-716、FR-717；SC-708、SC-710、SC-711 |

## 规则

- 每个补丁只做一件事，能配置的不改源码（环境变量、配置文件优先），不能配置的才写补丁。
- 原始快照不变。任务状态扩展表和列只加在 `automation.db` 等侧车库，并由 `0001` 的迁移逻辑自带版本号。
- 升级（FR-722）：取新上游提交 → 新快照 → 依次重放补丁 → `git apply --check` 与清单摘要核对 → 跑上游测试与 TGW 工作台用例 → 通过才更换 `manifest.json`；冲突时停止并保留旧基线。
- 第二阶段按 [调研](../research.md) 第 4 节的行号核对每个挂点；文件在这些基线之间若有变化，先重定位再生成补丁。
- 许可：随包保留 `LICENSE`（MIT）与依赖许可清单（`licenses/`），由构建脚本从锁定依赖生成并核对。

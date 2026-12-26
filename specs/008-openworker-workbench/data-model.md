# v0.5 数据模型 · 迁移 020 与工作台状态

**状态**　计划草案，2026-12-26　｜　[规格](spec.md) · [计划](plan.md) · [契约](contracts/workbench-api.md)

迁移文件 `internal/store/migrations/020_workbench.sql`（现有最新为 019）。TGW `tgw.db` 是网关与扩展数据的唯一真源；侧车状态在 `<数据目录>/.tgw/workbench/`，由侧车管理、TGW 只经接口读写与清理。

## 1. 表（迁移 020）

| 表 | 主键 / 唯一 | 列与约束 |
| --- | --- | --- |
| `workbench_config` | `id = 1` | `enabled`、`group_id`（主组）、`key_id`（TGW 专属对外 Key，仅存引用）、`component_version`、`manifest_digest`、`enabled_at`、`disabled_at` |
| `wb_plans` | `wb_plan_id`（侧车计划 id） | `project_id`、`spec_id`、`kind`（instant/once/cron）、`priority`、`acceptance_mode`、`acceptance_json`、时间戳。cron、时区、`next_run`、启用状态以侧车 `automation.db` 为准，本表只读镜像扩展字段 |
| `wb_tasks` | `task_id`（自增，起点 = 旧 `tasks` 最大号 + 1，不复用旧号）、`wb_run_id` 唯一 | `wb_plan_id`、`wb_session_id`、`project_id`、`spec_id`、`draft_id`、`kind`（task/spec_gen/spec_revise/draft_item）、`title`、`instruction`、`priority`、`state`、`round`（默认 1）、`attempt`（默认 0）、`origin`（workbench/plan/cli/draft/spec）、`wait_reason`、`active_ms`、`active_ms_limit`、`blocked_by_json`、`created_at`、`updated_at`、`finished_at` |
| `wb_task_deps` | `(task_id, depends_on)` | 同项目同批次；提交时校验自依赖、循环与部分选链（整批拒绝） |
| `wb_round_budget` | `(task_id, round)` | `requests_limit/used`、`tools_limit/used`、`checks_limit/used`、`active_ms_limit/used`、`appended`（默认 0）。首轮基线沿用 006 评审值 32 / 64 / 3；`used ≤ limit` |
| `wb_decisions` | `wb_inbox_item_id` 唯一；`(task_id, round, version)` | `kind`（approval/question/confirm/reconcile）、`payload_digest`、`state`（pending/resolved/expired/superseded）、`decision`、`answer_enc`（回答密文，交付后清除）、`decided_at`、`delivered_at` |
| `wb_actions` | `id` | `task_id`、`round`、`tool_call_id`、`tool`、`target`、`before_digest`、`after_digest`、`result_code`、`reconciled`、`created_at`（工具回执与核对，脱敏，不含原文） |
| `wb_events` | `seq` 自增 | `task_id`、`wb_run_id`、`kind`、`payload_json`（脱敏投影）、`created_at`；按 `after=seq` 分页 |
| `wb_acceptance` | `(task_id, round)` | `mode`（auto/manual/both）、`criteria_json`（人工清单与冻结预设版本）、`verdict`（pending/passed/failed/rework/rerun）、`evidence_json`、`decided_at`、`reason`。旧 `task_acceptance*` 表不动、只读 |

**沿用不改的表**：`projects`、`project_specs`、草稿队列表、`rag_*` 与向量文件、记忆归档目录（`internal/workspace`）。**只读遗留**：旧 `tasks`、`task_runs`、`task_events`、`worker_*`（阶段四删除读写代码，保留按原号只读查询）。

## 2. 状态（TGW 可见）

`wb_tasks.state`：`queued` → `running` →（`waiting_pending` 待批准/回答/核对 | `waiting_review` 待验收 | `waiting_quota` | `yielded` | `waiting_dep` | `paused` | `reworking` | `done` | `failed` | `cancelled`）。

- **准入门**（`running` 的唯一入口）：优先级与低档提权（排队满 1 小时提中档）、全局并发 3、项目与执行器上限、目录互斥、全局暂停、前置依赖全部通过。返回 `admit` / `defer`（原因写入 `wait_reason`）/ `reject`。
- **额度与让路**：额度判定只读网关调用记录（沿用 002 FR-119）；两阶段让路状态写回 `waiting_quota` / `yielded`，解除后恢复原状态与等待时刻。
- **等人**：`waiting_pending` 不占执行位、不计时限；决定后回队列重新过准入。
- **交付与验收**：侧车报告完成 ≠ 成功。TGW 核对必交物与回执后进入 `waiting_review` 或 `done`；返工开 `round + 1`；终态宣布前先归档记忆与回填规范状态。
- **重启**：TGW 启动先把遗留 `running` 置为待核对（`waiting_pending`，原因「服务重启」），禁止静默续跑或重放。

## 3. 不变量

1. 同一计划同时最多一项未收尾任务（含等人、等额度、返工、验收）；到期重叠记跳过；手动运行共享该约束。侧车事务与 TGW 准入两侧都校验。
2. 预算扣减在一个事务内完成：`UPDATE wb_round_budget SET used = used + 1 WHERE ... AND used < limit`，0 行即不足，两项资源都不扣；跨重启累计。
3. 决定一次生效：`wb_decisions` 的唯一键 + 版本字段，先到先得，后到 409 或 no-op；目标、摘要或撤权变化即作废。
4. 依赖只在直接前置全部验收通过时解除；取消或返工前置不级联取消后续。
5. 编号连续且不复用；旧任务号只读。
6. 脱敏：`wb_*` 表、事件、日志与记忆中不出现对外 Key、上游凭据或未脱敏文件原文。

## 4. 与侧车存储的对应

| 侧车（`.tgw/workbench/`） | TGW 侧 |
| --- | --- |
| `coworker.db`：会话索引、记忆、审计 | `wb_tasks` 扩展字段、`wb_events`、`wb_actions` |
| `automation.db`：计划、运行记录 | `wb_plans` 扩展字段、`wb_tasks` |
| `inbox.json`：待办 | `wb_decisions` |
| 会话文件 `conversations/*.jsonl` | 清理时与 TGW 会话保留策略联动；不复制正文 |
| `secrets.json` | 只不应有凭据；专属 Key 经环境注入不落盘 |

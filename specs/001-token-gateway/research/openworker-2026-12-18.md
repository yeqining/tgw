# OpenWorker 源码核对 · 2026-12-18

服务于 [006 执行引擎](../../006-openworker-execution/spec.md)。按宪章把一手来源留在本目录。以下是静态阅读结论，未执行调研副本、安装依赖、调用真实上游或验证 Windows 构建。

- TGW 基线 `81a85e49911b57337cce0c79fef265317ac4aea1a5f5e792e3f76d9e8d728238`。
- OpenWorker 取自 [andrewyng/openworker](https://github.com/andrewyng/openworker/tree/5cc16c23c8dd9f196f26d341b825fac956fc9e7a)，浅克隆 HEAD 为 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`，提交日期 2026-12-16。链接固定到该提交。`.research-scratch/repos/openworker` 仅供本机查阅，不是构建输入。
- [工作区清单](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/Cargo.toml) 声明 `0.1.0-beta.7`、Rust `1.96` 和 MIT。[许可原文](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/LICENSE) 标示 Copyright (c) 2024 Andrew Ng。引入源码时随附全文，另核实际构建依赖，遵守 [TGW 分发约定](../../../THIRD_PARTY_NOTICES.md)。本次仅提交设计文档。

## 可复用的边界

| 核对项 | 源码事实 | 给 TGW 的约束 |
| --- | --- | --- |
| 引擎选择 | [Harness 说明](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/README.md) 区分桌面 Python 引擎和 Rust SDK。[Rust 示例](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/examples/quickstart/rust/src/main.rs) 有创建 agent、会话、发送、读事件、取最终结果和关闭的过程。 | 用 Rust SDK 建专用子进程。示例关闭沙箱且未注册工具，不能据此认定能安全读写项目。 |
| 包与能力 | [SDK 清单](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/Cargo.toml) 依赖同仓 runtime、tools、store 等，默认功能含 OTLP 与附件。[Harness](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/agents/harness.rs) 提供嵌入启动、持久会话、目录设置、工具注册和恢复。 | 保留完整依赖关系及 [Cargo.lock](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/Cargo.lock)。禁用遥测导出和不需要的功能，核对裁剪后的实际依赖与联网行为。 |
| 模型接入 | [ModelProvider](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/providers.rs) 有 `chat_completions`、`base_url`、`inference_options`、`Credentials::memory_only`。[请求头校验](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/inference_options.rs#L62-L98) 排除认证头和保留前缀，未排除 `X-TGW-Task-Run`。[HTTP 客户端](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/model.rs#L562-L589) 设置默认头。 | 使用专用凭据通道，运行编号放非秘密头。必须抓取假上游链路上的网关入站记录验证归属。 |
| 配置落盘 | [save_inference_options](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/connections.rs#L133-L159) 会把选项写入引擎库。[连接更新](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/connections.rs#L565-L593) 区分凭据保存与选项保存。 | 不把 Key 装入扩展头、URL 或正文。每个会话隔离 provider，恢复后重设运行头，测并发串号和端口变化。 |
| 重试冲突 | [模型循环](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L844-L845) 普通模型步骤上限 3 次，摘要为 1 次。[重试分支](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L1268-L1293) 结合 [失败分类](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/provider.rs#L162-L171) 和超时判断。 | 为 TGW 构建限定一次尝试的补丁。一次新的工具回传推理仍是新请求。禁止把网关内部切换等同于执行重试。 |
| 操作授权 | [Approvals](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/agents/mod.rs#L80-L135) 的 `Only` 会替未列入等待名单的工具作决定。[应用工具](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/application_tools.rs) 的 `ToolContext` 带 session、turn、call 和取消信号。 | 用 `Always` 和最小工具注册表，由 TGW 对每次动作核权。应用回调拥有宿主权限，不能把 SDK 权限模式当作 OS 隔离。 |
| 暂停与恢复 | [Interruption / RunResult](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/agents/session.rs#L17-L138) 区分审批、问题、安全中断及最终状态。[提交](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/agents/session.rs#L695-L735) 支持自定提交号与只读状态查询。[检查点](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/agents/session.rs#L442-L479) 含分会话游标。[恢复](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/agents/session.rs#L958-L993) 和 [答复](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/agents/session.rs#L1077-L1126) 是独立操作。 | 恢复事件流不证明文件写入只发生一次。调用号按 turn 限定。`Interrupted` 不等于失败。 |
| 上游覆盖范围 | [审批后继续用例](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/tests/agents.rs#L43-L96) 及 [重连后回答用例](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/tests/agents_regressions.rs#L169-L225) 提供可读参照。 | 这些是上游测试源码，本次未经运行。不能据此承诺 TGW 强杀恢复、流式透传或 Windows 打包已通过。 |

## TGW 落点与真实缺口

1. [登记表](../../../internal/agent/kinds.go) 与 [种类校验](../../../internal/model/task.go) 均需扩展。[004_tasks.sql](../../../internal/store/migrations/004_tasks.sql) 对 `agent_profiles.kind` 有枚举约束，新增登记项本身不足以入库。[005_workspace.sql](../../../internal/store/migrations/005_workspace.sql) 中项目默认 agent 和草稿引用该表，迁移须保留关联。
2. [启动路径](../../../internal/scheduler/pick.go) 先取组和 Key，创建执行后补运行编号。[taskexec.Start](../../../internal/taskexec/taskexec.go) 继承父环境并一次读完 stdin。[readOutput](../../../internal/scheduler/exec.go) 逐行读输出后入环形缓冲。新增双向通道和白名单环境仅应用于专用引擎，控制帧不能进原始输出。
3. [网关](../../../internal/gateway/gateway.go) 读取运行头。[执行分类](../../../internal/scheduler/classify.go) 依据退出码、适配器结论及最后一次模型调用。[收尾](../../../internal/scheduler/finish.go) 对无标识的续接失败会清掉原会话。[重启恢复](../../../internal/scheduler/exec.go) 会把未完运行放回队列。需先识别待办、已写文件及结果不确定的执行。
4. [任务受理](../../../internal/admin/tasks_actions.go) 先提交后绑定附件。[规范生成](../../../internal/admin/specs.go) 将目标目录写入提示词。新引擎必须在可调度前持久化附件授权和规范目标，不从提示词提取权限。
5. [验收快照](../../../internal/acceptance/snapshot.go) 排除敏感文件和部分构建目录，对文件数与字节数有限制。[预设检查](../../../internal/acceptance/check.go) 在副本上运行。自动验收的必交物不能落在快照排除范围，副本自身也不能隔离任意程序。

## 实测之后的更新（2026-12-18 晚）

上表与下面第 1 到 5 条是静态阅读结论，当天写的。同日稍后已在真实引擎上做了 Phase 1 的实测，结果在[引擎接入实测](../../006-openworker-execution/research/2026-12-18-engine-probe.md)。下面三条静态阅读时期的判断需要更正：

- [ToolContext](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/harness-sdk/src/application_tools.rs#L81-L94) 没有 `interaction_id`，且应用回调可能先于日志消费。[tool_started](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L4697) 和[已执行工具的完成事件](https://github.com/andrewyng/openworker/blob/5cc16c23c8dd9f196f26d341b825fac956fc9e7a/harness/runtime/src/runtime.rs#L4961) 同时携带 `interaction_id` 与 `call_id`。实测支持事后对账。执行前依赖日志与回调的双向核对，必须按 [006 第 4 节](../../006-openworker-execution/contracts/execution.md) 验证乱序和冲突，不能预先断定无需补丁。
- 「必须实测才能定案」里的 Windows 构建：已在开发所用的机器上用 `1.96.0-x86_64-pc-windows-gnu` 加 MinGW-w64 构建通过。上游只声明支持 MSVC，GNU 路线可用但有构建参数限制，见实测记录第 2 节。
- 「当前 shell 未找到 `cargo` 和 `rustc`」：Rust 工具链已安装，只是不在 PATH 上，加载本机环境（`.local/env.*`，模板在 `.local.example/`）后可用。

仍然只有静态阅读依据的：持久会话跨进程重接以外的恢复细节（强杀、写入中断）、变更运行头后的请求归属以外的网关行为、SDK 持久化前过滤敏感字段的可行性。

# 数据模型：Token 网关 TGW

**Date**: 2026-12-05 | **Spec**: [spec.md](spec.md) | **Plan**: [plan.md](plan.md)

本文定义 TGW 持久化的实体、字段、约束与状态迁移。存储选型见 plan.md 的 Technical Context；本文只用逻辑类型，具体 DDL 在实现阶段编写。

## 1. 约定

- **主键**：配置类实体用自增整数；调用记录用随机的 26 位字符串 `request_id`（会返回给调用方，用于在看板检索）。
- **时间**：一律存 UTC 的 Unix 毫秒整数。窗口边界与重置时刻用这种墙钟时间；「等待多久」的计时在进程内用单调时钟。
- **软删除不使用**：删除即物理删除，删除前由接口层检查引用并要求确认（Spec User Story 4 场景 8）。
- **敏感字段**：上游凭据只以密文存储（`credential_ct`、`credential_nonce`）；对外 Key 只存 SHA-256 指纹与掩码片段。明文不落库。
- **枚举**：用 `TEXT` 加 `CHECK` 约束。

## 2. 实体与字段

### 2.1 settings（全局设置）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| key | TEXT PK | 设置项名称 |
| value | TEXT | JSON 编码的值 |

按组存储，一组一行：`listen`（监听地址、端口）、`health`（失败判定次数、冷却起始与上限、抖动、退避默认时长、连续退避转下架次数、尝试上限、时间预算、各类超时、恢复期参数）、`probe`（巡检开关、间隔）、`timezone`、`log_retention_days`。缺少的键使用代码内的默认值（默认值见 Spec Assumptions）。`listen` 的修改需要重启进程才生效。

### 2.2 upstreams（上游）

| 字段 | 类型 | 约束 / 说明 |
| --- | --- | --- |
| id | INTEGER PK | |
| name | TEXT | 唯一，非空 |
| base_url | TEXT | 厂商的 API 根地址：必须是 http 或 https 的绝对地址，不带查询串；保存时去掉末尾的斜杠。网关在后面接上协议端点（地址以版本段结尾时只补 `/chat/completions` 或 `/messages`，规则与示例见 contracts/dashboard-api.md 第 5 节） |
| protocol | TEXT | `openai`（OpenAI Chat Completions）或 `anthropic`（Anthropic Messages） |
| credential_ct | BLOB | 凭据密文（AES-256-GCM），非空 |
| credential_nonce | BLOB | 对应的随机数，非空 |
| credential_hint | TEXT | 掩码片段，只保留末 4 位，用于看板辨认 |
| is_subscription | INTEGER | 0 或 1；为 1 时看板显示订阅制标识与条款提示 |
| connect_timeout_ms | INTEGER | 可空；为空用全局默认 |
| response_timeout_ms | INTEGER | 可空；为空用全局默认（流式指首字节与空闲超时，非流式指总时长超时） |
| note | TEXT | |
| created_at / updated_at | INTEGER | |

### 2.3 upstream_models（上游可提供的模型）

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| upstream_id | INTEGER | 外键 → upstreams，级联删除 |
| model | TEXT | 上游自己的模型名 |

主键为 `(upstream_id, model)`。

### 2.4 quota_rules（自定义配额耗尽规则）

| 字段 | 类型 | 约束 / 说明 |
| --- | --- | --- |
| id | INTEGER PK | |
| upstream_id | INTEGER | 外键 → upstreams，级联删除 |
| name | TEXT | |
| match_status | INTEGER | 可空；匹配的 HTTP 状态码 |
| match_body_keyword | TEXT | 可空；响应体包含该关键字即匹配；两者至少填一个 |
| cooldown_ms | INTEGER | 可空；上游未给出重置时间时使用的下架时长，为空则按故障下架的冷却规则 |
| enabled | INTEGER | 0 或 1 |

### 2.5 token_groups 与 group_members（token group）

token_groups：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| id | INTEGER PK | |
| model_name | TEXT | 全局唯一，非空；调用方用它作为 `model`；允许字母、数字、点、下划线、连字符、斜杠 |
| note | TEXT | |
| created_at / updated_at | INTEGER | |

group_members：

| 字段 | 类型 | 约束 |
| --- | --- | --- |
| token_group_id | INTEGER | 外键 → token_groups，级联删除 |
| upstream_id | INTEGER | 外键 → upstreams，级联删除 |
| upstream_model | TEXT | 非空；必须是该上游 `upstream_models` 中已有的模型 |
| weight | INTEGER | ≥ 1，默认 1 |

主键为 `(token_group_id, upstream_id, upstream_model)`：同一个上游可以在一个组里出现多次，每条成员用它的一个模型；上游与模型都相同的两条成员没有意义，由主键拒绝。

阈值用量按上游维护（2.7 节），健康判定按成员维护（2.10 节的 `member_runtime`，上游 + 模型）：同一上游的多条成员各自计数、各自上下架，只有人工下架、凭据失效与阈值下架作用于整个上游（2026-12-21 修订，此前健康状态也按上游共享）。选路以成员为单位（上游 + 模型）；一次调用里失败的成员不再被选中，同一次调用里也不会把同一个成员选两次（FR-003、FR-023 的「3 个不同成员」按成员计）。

### 2.6 issued_keys 与 key_groups（对外 Key）

issued_keys：

| 字段 | 类型 | 约束 / 说明 |
| --- | --- | --- |
| id | INTEGER PK | |
| name | TEXT | 唯一，非空 |
| key_hash | BLOB | 完整 Key 的 SHA-256，唯一，非空；鉴权时用它查找 |
| key_hint | TEXT | 掩码，例如 `sk-tgw-…7f3a` |
| status | TEXT | `active`、`disabled`、`revoked`；`revoked` 不可逆 |
| expires_at | INTEGER | 可空；为空表示不过期 |
| created_at / revoked_at / last_used_at | INTEGER | |

Key 的明文格式为 `sk-tgw-` 加 40 位十六进制随机串，只在创建响应里返回一次。

key_groups：`(key_id, token_group_id)` 联合主键，两列都是外键并级联删除。

### 2.7 thresholds（阈值）

| 字段 | 类型 | 约束 / 说明 |
| --- | --- | --- |
| id | INTEGER PK | |
| owner_type | TEXT | `upstream` 或 `issued_key` |
| owner_id | INTEGER | 对应实体的 id；实体删除时级联删除 |
| name | TEXT | 同一对象内唯一 |
| unit | TEXT | `requests`（按调用次数）或 `tokens`（按窗口内 token 总量，FR-061） |
| window_kind | TEXT | `fixed`（首次调用起算）、`sliding`（滑动）、`calendar`（日历对齐） |
| window_size_ms | INTEGER | > 0，且是整分钟；`calendar` 时还必须不超过 24 小时并能整除 24 小时 |
| timezone | TEXT | `calendar` 时必填，IANA 时区名；其他语义下为空 |
| limit_count | INTEGER | > 0；含义随 `unit`：次数上限或 token 上限 |
| mode | TEXT | `enforce`（拦截）或 `observe`（仅观察） |
| created_at / updated_at | INTEGER | |

### 2.8 threshold_windows（固定窗口与日历窗口的当前窗口）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| threshold_id | INTEGER PK | 外键 → thresholds，级联删除 |
| window_start | INTEGER | 窗口开始时刻 |
| window_end | INTEGER | 窗口结束时刻，即重置时刻 |
| count | INTEGER | 窗口内已放行的次数，≥ 0；tokens 阈值不使用（恒为 0） |
| tokens | INTEGER | 窗口内已记账的 token 总量，≥ 0；requests 阈值不使用（恒为 0） |
| enforced_since | INTEGER | 可空；从「未达上限」变为「达到上限」的时刻，用于只触发一次事件 |

只用于 `fixed` 与 `calendar`。`fixed` 的窗口在第一次放行（requests）或第一次记账（tokens）时创建，`window_end = window_start + window_size_ms`；`calendar` 的窗口按时区对齐，跨过边界即换新窗口。

### 2.9 call_threshold_charges（调用与阈值的计费关系）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| request_id | TEXT | 外键 → calls |
| threshold_id | INTEGER | 外键 → thresholds |
| charged_at | INTEGER | 计入时刻；滑动窗口按它判断是否仍在窗口内 |
| refunded_at | INTEGER | 可空；退还计数时填写；tokens 记账不退还，恒为空 |
| tokens | INTEGER | 本次记账计入的 token 量；requests 记账恒为 0 |

主键 `(request_id, threshold_id)`，索引 `(threshold_id, charged_at)`。一个调用对一条阈值最多一行，用来保证「只计一次」；requests 阈值滑动窗口的已用量等于窗口内未退还的行数，tokens 阈值滑动窗口的已用量等于窗口内未退还行的 `tokens` 之和。调用记录按保留期清理时一并删除。

### 2.10 upstream_runtime 与 member_runtime（运行状态快照）

健康状态主要在内存里维护，这两张表是落盘的快照，每次状态迁移时写入，进程重启时据此恢复。2026-12-21 起健康判定按成员（上游 + 模型）进行：`upstream_runtime` 只留上游级的状态，按模型的状态在 `member_runtime` 里（迁移 `009_member_runtime.sql`）。

upstream_runtime（上游级）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| upstream_id | INTEGER PK | 外键 → upstreams，级联删除 |
| pinned_off | INTEGER | 1 表示人工下架，与自动判定无关；作用于整个上游 |
| auto_state | TEXT | `serving` 或 `ejected`；`ejected` 只用于整个上游的下架（凭据失效、阈值达到上限） |
| eject_reason | TEXT | 可空；`threshold` 或 `credential_invalid` |
| ejected_at | INTEGER | 本次下架的开始时刻 |
| recover_at | INTEGER | 可空；阈值下架时是窗口重置时刻 |
| needs_manual | INTEGER | 1 表示不参与自动恢复（凭据失效） |
| last_request_at | INTEGER | 最近一次发往该上游（任一模型）并得到结果的请求的结束时刻（FR-062） |
| last_request_ok | INTEGER | 该次请求是否成功（2xx 且完整结束） |
| last_request_outcome | TEXT | 该次请求的结果类别，取值同 `call_attempts.outcome`；人工下架期间或探测被阈值挡下时不会有新值 |
| last_error_hint | TEXT | 最近一次上游错误的一句话摘要，已脱敏，用于看板 |

`consecutive_failures`、`consecutive_ejections`、`in_recovery`、`recovery_successes`、`backoff_until`、`backoff_streak` 这六列在迁移 009 之后不再读写：它们表达的状态搬到了 `member_runtime`。旧列留在表里只为回溯，与 `last_probe_*` 同样处理。

member_runtime（成员级，一行是一个「上游 + 模型」）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| upstream_id | INTEGER PK 的一部分 | 外键 → upstreams，级联删除 |
| model | TEXT PK 的一部分 | 上游模型名；必须是该上游 `upstream_models` 中已有的模型 |
| auto_state | TEXT | `serving` 或 `ejected` |
| eject_reason | TEXT | 可空；`failure`、`quota_exhausted`、`model_not_found` |
| ejected_at | INTEGER | 本次下架的开始时刻。已因配额耗尽下架时再次收到配额耗尽信号，这一列不变 |
| recover_at | INTEGER | 可空；预计恢复时刻（冷却结束或上游重置时间） |
| consecutive_failures | INTEGER | 该模型的连续失败信号数，该模型成功即清零 |
| consecutive_ejections | INTEGER | 该模型的连续下架次数，决定冷却时长 |
| in_recovery | INTEGER | 1 表示处于恢复期（份额降低） |
| recovery_successes | INTEGER | 恢期内连续成功次数 |
| backoff_until | INTEGER | 可空；限流退避截止时刻 |
| backoff_streak | INTEGER | 连续进入退避的次数 |
| needs_manual | INTEGER | 1 表示不参与自动恢复（模型不存在） |
| last_error_hint | TEXT | 该模型最近一次上游错误的一句话摘要，已脱敏，用于看板 |

成员的行在该模型第一次产生状态变化时才写入；没有行的成员是在架的默认状态。模型的下一次试探时刻只在内存里（配额耗尽下架时从下架时刻起算，试探失败后重新计时），进程重启后视为可以立即试探，所以不落盘。

对外可见的服务状态由两张表推导：`upstream_runtime.pinned_off = 1` 是「人工下架」；它的 `auto_state = ejected` 是「下架」（凭据失效或阈值达到上限）；否则看 `member_runtime`——该上游的模型全部可承接调用（在架且 `backoff_until` 为空或不晚于当前时刻）是「在架」，部分可承接是「部分可用」，没有任何模型可承接调用（全部下架，或其余都在限流退避中）是「下架」（2026-12-23 起；此前退避中的模型算在架）；`backoff_until` 晚于当前时刻的模型带「限流退避中」标记。

迁移 009 把升级前按上游记的状态分摊到成员：`eject_reason` 是 `failure`、`quota_exhausted`、`model_not_found` 的下架、限流退避、恢复期，都复制到该上游的每一个模型上，再把上游级的对应列清空。因此升级不会让原本下架的上游突然回到流量里：各模型按新规则（冷却结束后的试探、配额试探、检测成功）各自恢复。

### 2.11 calls 与 call_attempts（调用记录）

calls：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| request_id | TEXT PK | 返回给调用方的请求标识 |
| started_at / finished_at | INTEGER | |
| key_id | INTEGER | 可空；鉴权失败时可能没有 |
| key_name | TEXT | 快照 |
| token_group_id / model_name | TEXT | 快照；被鉴权或阈值拒绝的调用可能没有 token group |
| inbound_protocol | TEXT | `openai`、`anthropic`；v0.2 起还有 `responses`（`/v1/responses` 入站，见 `specs/002-task-scheduler/contracts/gateway-responses.md` 第 5 节） |
| converted | INTEGER | 是否经过协议转换 |
| switched | INTEGER | 是否发生过切换 |
| outcome | TEXT | 见 3.3 |
| http_status | INTEGER | 返回给调用方的状态码 |
| error_code | TEXT | 可空；TGW 错误码，见 contracts/gateway-api.md |
| attempt_count | INTEGER | |
| input_tokens / output_tokens | INTEGER | 上游返回的用量；取不到时为空 |
| is_probe | INTEGER | 1 表示这是探测请求 |

看板辅助编写 SPEC 的调用沿用普通组调用记录、上游阈值和统计。由看板会话授权，`key_id` 为空，`key_name` 标为「看板 · SPEC 辅助编写」，不借用 agent 或对外 Key 的额度，不记录需求与正文。

探测也是一条 `calls` 记录：`key_id` 为空，不对应任何对外 Key；`model_name` 写成 `(探测) <上游名称>`，
因为它不属于任何 token group，这样在统计与调用日志里不会和真正的模型混在一起；`call_attempts` 里是那一次探测请求。
上游的阈值已达到上限时探测不会发出，`call_attempts` 为空、`outcome` 是 `rejected_threshold`。

模型列表查询（`GET /v1/models`）同样记为一条 `calls` 记录：`token_group_id` 为空，`model_name` 写成 `(模型列表)`，以便在调用日志与总览统计里清晰辨认，不出现空白名称。

call_attempts：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| request_id | TEXT | 外键 → calls，级联删除 |
| seq | INTEGER | 第几次尝试，从 1 开始 |
| upstream_id / upstream_name | INTEGER / TEXT | |
| started_at / finished_at | INTEGER | |
| outcome | TEXT | `success`、`failure`、`caller_error`、`rate_limited`、`quota_exhausted`、`credential_invalid`、`model_not_found`、`cancelled`、`midstream_failure` |
| http_status | INTEGER | 上游返回的状态码，可空 |
| first_byte_ms | INTEGER | 首字节耗时，可空 |
| input_tokens / output_tokens | INTEGER | 可空 |
| upstream_model | TEXT | 这次尝试实际发往上游的模型名（token group 的成员模型），迁移 `010_call_attempts_detail.sql` 增加；升级前的记录为空串 |
| error_hint | TEXT | 这次尝试的错误摘要（一行，最多 200 字符，已脱敏），成功时为空串；迁移 `010_call_attempts_detail.sql` 增加 |

主键 `(request_id, seq)`。请求与响应的正文不记录（Spec FR-053）。

`calls.error_hint` 记录这次调用的错误摘要：有最终结果时取最后那次尝试的错误摘要，被拒绝的调用取拒绝原因。

### 2.12 events（事件）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| id | INTEGER PK | |
| at | INTEGER | |
| type | TEXT | `upstream_ejected`、`upstream_relisted`、`upstream_pinned_off`、`upstream_pinned_on`、`threshold_enforced`、`threshold_recovered`、`threshold_would_enforce`、`config_changed`、`probe_finished` |
| object_type / object_id | TEXT / INTEGER | 事件指向的对象 |
| object_name | TEXT | 快照 |
| reason | TEXT | 原因 |
| source | TEXT | `auto` 或 `user` |
| detail | TEXT | JSON，已脱敏 |

## 3. 状态迁移

### 3.1 上游的自动状态

`serving` 与 `ejected` 之间的迁移，分两层：成员级（`member_runtime`，每个模型一份）与上游级（`upstream_runtime`，只有整个上游的下架）。括号内是对应的规格条目。2026-12-21 之前只有上游级的一张表，按上游共享。

成员级：

| 当前 | 触发 | 之后 | 附带效果 |
| --- | --- | --- | --- |
| serving | 该模型连续失败达到阈值（FR-016） | ejected(`failure`) | `consecutive_ejections` 加 1；`recover_at = 现在 + 冷却时长 × 2^(次数-1)`，上限 10 分钟，再加 0–5 秒抖动（FR-017）。同一上游的其他模型不变 |
| serving | 404 模型不存在 | ejected(`model_not_found`) | `needs_manual = 1` |
| serving | 配额耗尽且带重置时间 | ejected(`quota_exhausted`) | `recover_at` = 上游给的重置时间；下一次试探时刻 = 现在 + 配额试探间隔（FR-020） |
| serving | 配额耗尽且无重置时间 | ejected(`quota_exhausted`) | `recover_at` = 自定义规则的时长，未配置则按故障冷却 |
| serving | 该模型 429 且非配额耗尽 | serving（退避） | `backoff_until` = retry-after 或默认 60 秒；`backoff_streak` 加 1；不计失败（FR-019） |
| serving（退避） | 退避期间该模型有成功调用 | serving | `backoff_streak` 清零 |
| serving（退避） | `backoff_streak` 达到 5 | ejected(`failure`) | 按故障冷却处理（FR-019） |
| ejected(`failure`) | 到达 `recover_at` 后的第一次试探成功 | serving（恢复期） | `in_recovery = 1`，份额降为 20%（FR-018） |
| ejected(`failure`) | 试探失败 | ejected(`failure`) | `consecutive_ejections` 加 1，冷却继续翻倍（FR-018） |
| ejected(`quota_exhausted`) | 到了下一次试探时刻，试探成功 | serving（恢复期） | 同故障的试探成功（FR-020） |
| ejected(`quota_exhausted`) | 到了下一次试探时刻，试探仍返回配额耗尽 | ejected(`quota_exhausted`) | `recover_at` 取新的重置时间，下一次试探时刻 = 现在 + 配额试探间隔；`ejected_at` 不变，不记新事件（FR-020） |
| ejected(`quota_exhausted`) | 试探返回其他失败 | ejected(`quota_exhausted`) | 下一次试探时刻 = 现在 + 配额试探间隔；不记事件 |
| ejected(`failure` / `quota_exhausted`) | 对该模型的检测成功 | serving（恢复期） | 立即上架，不必等到 `recover_at`（FR-025）；记一条上架事件，原因「检测成功」 |
| serving（恢复期） | 连续成功达到 5 次 | serving | `in_recovery = 0`，`consecutive_ejections` 清零（FR-018） |
| serving（恢复期） | 出现失败信号 | ejected(`failure`) | 不需要连续 3 次（FR-018） |
| ejected(`quota_exhausted`) | 到达 `recover_at` | serving | 不经试探，直接上架（FR-020） |

配额试探间隔取全局设置里的故障冷却上限 `health.cooldownMaxMs`（默认 10 分钟），在下架时确定。

上游级（作用于该上游的全部模型，优先于成员级）：

| 当前 | 触发 | 之后 | 附带效果 |
| --- | --- | --- | --- |
| serving | 任一模型返回 401 / 403 | ejected(`credential_invalid`) | `needs_manual = 1`，不自动恢复（FR-016） |
| serving | 上游的任一条阈值达到上限 | ejected(`threshold`) | `recover_at` = 窗口重置时刻（FR-033）；各模型的成员级状态原样保留 |
| ejected(`threshold`) | 到达 `recover_at` | serving | 不经试探，直接上架；成员级状态原样恢复生效（FR-033） |
| ejected(`credential_invalid`) | 使用者更新凭据或模型列表，或手动上架 | serving | `needs_manual = 0`，全部成员的失败计数清零 |
| 任意 | 使用者更新模型列表或手动上架 | serving | 上游级与全部成员的自动状态重置为 `serving`，各计数清零 |

冷却时长的例外：该成员所属的 token group 中已没有任何其他在架成员时，冷却固定为 30 秒，不翻倍（FR-017）。「在架」按成员判断：同一上游的另一个模型在架也算。

时间到了的迁移（退避结束、冷却结束、下架到期）由系统每秒主动推进，不依赖选路或检测来触发（FR-049）；推进产生的变化同样落盘、记事件并推送到看板。

### 3.2 人工下架

`pinned_off` 与自动状态正交，作用于整个上游：人工下架只把 `pinned_off` 置 1，不改动上游级与成员级的自动状态，该上游的全部模型都不再承接调用；人工上架把 `pinned_off` 置 0，并把上游级与全部成员的自动状态重置为 `serving`、清零各计数。`pinned_off = 1` 期间没有流量，自动判定与探测都不改变它（FR-022）；探测只更新 `last_request_*`。

### 3.3 一次调用的结果

`success`（调用方收到完整响应）、`failed`（尝试了成员并以失败告终）、`unavailable`（组内没有可承接的成员）、`rejected_auth`、`rejected_model`、`rejected_threshold`、`cancelled`（调用方主动断开）、`midstream_failure`（流式输出开始后中断）。

只有 `success`、`failed`、`unavailable`、`midstream_failure` 与 `cancelled` 会进入对外 Key 阈值的计数；其中 `unavailable` 退还计数（FR-031）。

### 3.4 对外 Key 的状态

`active` → `disabled` → `active` 可往返；任何状态 → `revoked` 单向。

## 4. 阈值的三种窗口如何落到数据上

| 窗口语义 | 使用的表 | 已用量的含义 | 可重试时间 |
| --- | --- | --- | --- |
| `fixed` 首次调用起算 | threshold_windows | 当前窗口的 `count`（requests）或 `tokens`（tokens） | `window_end`；没有进行中的窗口时为空 |
| `calendar` 日历对齐 | threshold_windows | 当前对齐窗口的 `count`（requests）或 `tokens`（tokens） | 当前对齐窗口的结束时刻 |
| `sliding` 滑动窗口 | call_threshold_charges | 最近 `window_size_ms` 内未退还记录的行数（requests）或 `tokens` 之和（tokens） | 最早一条在窗记录的时刻加窗口长度 |

检查与扣减在同一个写事务里完成（FR-030）：读取已用量，判断是否还有额度，有则写入扣减并继续；没有则不写并返回可重试时间。退还把对应行的 `refunded_at` 填上，并把固定窗口与日历窗口的 `count` 减 1。

tokens 阈值（FR-061）把「检查」与「记账」拆成两步：调用前在同一类写事务里只读已用量并判断是否放行，不写扣减行；记账在尝试或调用结束、拿到上游报告的用量之后，写入带 `tokens` 的扣减行（滑动）或把窗口行的 `tokens` 加上用量（固定与日历），并在跨过上限时记录「达到上限」事件。窗口行的创建规则与 requests 相同：`fixed` 从第一次记账起算，`calendar` 取包含记账时刻的对齐窗口。

## 5. 校验规则（来自规格）

- `token_groups.model_name` 全局唯一（FR-002）。
- `group_members` 里同一个上游可以有多条成员，但 `(token_group_id, upstream_id, upstream_model)` 唯一：上游与模型都相同的成员不能重复（FR-002）。
- `group_members.upstream_model` 必须属于该上游的 `upstream_models`（FR-001、FR-002）。
- `thresholds.unit` 只能是 `requests` 或 `tokens`（FR-026）。
- `thresholds.window_size_ms` 为 `calendar` 时必须不超过 24 小时且能整除 24 小时（FR-029）。
- `settings.log_retention_days` 对应的时长不得短于任何一条在用阈值的窗口长度（FR-060）。
- 删除上游或 token group 前，必须返回引用它的对外 Key 列表并要求确认（User Story 4 场景 8）。
- 把阈值上限改到低于当前已用量是允许的，保存后立即视为达到上限（FR-036）。
- 对外 Key 必须至少绑定一个 token group。

## 6. 保留与清理

- 调用记录（`calls`、`call_attempts`、`call_threshold_charges` 中超过保留期的部分）按 `log_retention_days` 定期删除。
- `call_threshold_charges` 的删除还要满足：对应阈值不存在，或记录已早于该阈值窗口的长度。清理任务在删除前做这两项判断。
- 事件的保留期与调用记录相同（规格没有单独规定，这里取相同值，见 `checklists/gateway.md` CHK034）。

## 7. 统计口径

看板的统计直接从 `calls` 与 `call_attempts` 聚合，口径如下（对应 `checklists/gateway.md` CHK031、CHK032）：

- **请求总数**：时间范围内所有 `calls` 记录，包含被拒绝的调用与探测。
- **成功数**：`outcome = success`。**失败数**：`failed`、`unavailable`、`midstream_failure`（适用于总览合计、按模型统计、按时间桶趋势与 token group 详情统计）。被拒绝与调用方取消的调用单独计数，不计入成功率。
- **切换次数**：`switched = 1` 的调用数（按调用计，不按尝试计）。
- **token 用量**：`calls` 上的 `input_tokens` 与 `output_tokens` 之和；取不到用量的记录不计入。
- **按模型（token group）统计**：按 `token_group_id` 与模型展示名聚合；历史已落库或坏请求中 `model_name` 为空的记录归一化为 `(模型列表)`（`outcome = success` 且未发起上游尝试）或 `(未指定模型)`，不显示空白。
- **按上游统计**：从所选时间范围内 `calls` 关联的 `call_attempts` 按 `upstream_id` 聚合（含探测尝试，不含未发往上游即被拒绝的调用）。**请求数**为发往该上游的尝试总数；**成功数**为 `outcome = success`；**失败数**为上游侧失败（`failure`、`rate_limited`、`quota_exhausted`、`credential_invalid`、`model_not_found`、`midstream_failure`）；调用方错误（`caller_error`）与调用方取消（`cancelled`）不计入上游失败与成功率分母；**平均耗时**为成功尝试的 `finished_at - started_at` 均值；**token 用量**为 `call_attempts` 上 `input_tokens` 与 `output_tokens` 之和。上游名称优先取当前配置快照（改名后合并为一行），已删除上游回退至历史快照名。

## 迁移 011 缓存与会话

token_groups.routing_strategy 保留旧组 legacy。calls 与 call_attempts 各增可空 cache_read_tokens、cache_write_tokens 与 routing_reason；calls 另存 session_source、session_hash、routing_strategy、switch_reason、affinity_hit、affinity_changed。旧数据为空或未知。OpenAI 输入已含读取，Anthropic 总输入是普通输入、读、写之和，流事件按累计值合并。会话只存随机进程密钥的 HMAC 摘要。前缀和项目索引仅存内存，受 Key、组、协议限制。

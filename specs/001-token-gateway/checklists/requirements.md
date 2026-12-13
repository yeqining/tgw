# Specification Quality Checklist: Token 网关 TGW——带看板的本机大模型 Token 网关

**Purpose**: Validate specification completeness and quality before proceeding to planning
**Created**: 2026-12-05
**Feature**: [spec.md](../spec.md)

## Content Quality

- [x] No implementation details (languages, frameworks, APIs)
- [x] Focused on user value and business needs
- [x] Written for non-technical stakeholders
- [x] All mandatory sections completed

## Requirement Completeness

- [x] No [NEEDS CLARIFICATION] markers remain
- [x] Requirements are testable and unambiguous
- [x] Success criteria are measurable
- [x] Success criteria are technology-agnostic (no implementation details)
- [x] All acceptance scenarios are defined
- [x] Edge cases are identified
- [x] Scope is clearly bounded
- [x] Dependencies and assumptions identified

## Feature Readiness

- [x] All functional requirements have clear acceptance criteria
- [x] User scenarios cover primary flows
- [x] Feature meets measurable outcomes defined in Success Criteria
- [x] No implementation details leak into specification

## Notes

- Items marked incomplete require spec updates before `/speckit-clarify` or `/speckit-plan`

### 校验记录（2026-12-05，共两轮）

第一轮发现的问题与处理：

- **部分功能需求没有对应的验收场景**（FR-016 冷却细节、FR-019 连续退避、FR-020 配额耗尽、FR-021 自定义规则、FR-031 退还计数、FR-034 多条阈值的可重试时间、FR-037 仅观察模式、FR-038 时钟回拨、FR-043 对外 Key 创建、FR-047 设置页、FR-053 正文不记录、FR-054 凭据掩码、FR-057 监听范围、FR-058 跨站请求防护、FR-059 订阅制标识、FR-060 保留期）。已补 16 个验收场景，现在 60 条功能需求都能在 User Scenarios 中找到对应场景。
- **两处表述不够精确**：FR-016 补上「期间没有成功调用」；FR-041 把「耗时分布」改为「平均耗时与 P95 耗时」。
- **一处自相矛盾**：FR-048 要求所有配置变更不重启即生效，但监听端口无法做到；已注明例外。

第二轮逐项复核后全部通过。

### 判定说明

- 「无实现细节」：规格没有出现编程语言、框架、存储或内部接口。协议名称（OpenAI Chat Completions、Anthropic Messages）与状态码（401、429 等）是产品必须兼容的外部约定，属于需求本身，已在 Assumptions 末条说明。
- 「面向非技术读者」：主题本身是技术产品，领域词汇集中定义在开头的「术语」中；用户故事用使用者的动作与结果表述。
- 「可测量的验收目标」：12 条成功标准都给出了数值或可判定的条件，但都是验收目标，需要在实现后的故障演练中测量，尚未测量。

### 仍待使用者确认的取舍

以下各项在规格中都写成了明确的决定并附有理由，审阅时请重点看是否认同：

- 组内全部成员下架时，TGW 不放行任何已下架成员（FR-024、FR-017）。
- 对外 Key 因无成员可用而失败时退还计数，上游阈值不退还（FR-031）。
- 周期巡检默认关闭（FR-025）。
- 首版只按调用次数计量阈值，不含 token 与金额（FR-026）。
- 首版入站协议不含 OpenAI Responses，Codex 无法直接接入（FR-005）。
- 调用记录不保存请求与响应正文（FR-053）。
- 会话粘滞列为 P3（User Story 9）。
- Assumptions 中的初始默认值表。

### 审阅结果

2026-12-05：用户审阅规格后确认可以进入下一步，以上取舍按规格现状保留。领域检查清单 `gateway.md` 的 40 个问题由评审者自行勾选，本次未逐条评价。

同日补充：用户确认需要让 WSL 或容器中的 agent 访问，规格新增「监听地址可在设置页显式指定并提示风险」（FR-057、FR-047、FR-048、User Story 4 场景 15）。对应 `gateway.md` 的 CHK021。

### 验证结果（2026-12-05 至 12-06，任务 T082）

实现之后按 quickstart.md 走了一遍。自动化部分全部通过。当时有两处需要真实环境的地方没有执行，所以 T082 没有勾选；
其中 S9 已在 2026-12-11 补做并通过（下表已更新）。S11 里 WSL 与容器的可达性仍未验证（任务 T079），T082 因此仍未勾选。
测量得到的数字记在 [spec.md](../spec.md) 的 Success Criteria 下方，演练的完整输出在 `research/drill-2026-12-05.txt`。

| 场景 | 结果 | 依据 |
| --- | --- | --- |
| S1 基本调用 | 通过 | 演练 `TestS1BasicRelay`；集成测试 `TestUS1BasicRelay`；冒烟测试在看板里从零配置后调用 |
| S2 无感切换 | 通过 | 演练 `TestS2SwitchAndFailover` |
| S3 冷却与恢复 | 通过（演练把冷却缩短为 2 秒） | 演练 `TestS3Recovery` |
| S4 人工下架优先 | 通过 | 演练 `TestS4ManualPin` |
| S5 瞬时限流与配额耗尽 | 通过 | 演练 `TestS5RateLimitAndQuota` |
| S6 流式中途失败 | 通过 | 演练 `TestS6MidstreamFailure` |
| S7 全部成员不可用 | 通过 | 演练 `TestS7AllDown` |
| S8 阈值 | 通过 | 演练 `TestS8Threshold`、`TestSC004ConcurrentLastQuota`（20 轮）、`TestSC005WindowReset`、`TestS8RestartPersistence` |
| S9 Claude Code 接入 | 通过（2026-12-11 补做） | 真实 Claude Code 2.1.325 + 真实上游，人工走了一遍，记录在 [gateway.md](gateway.md) 的「S9 实测记录」（任务 T052）。2026-12-05 那一轮没有执行 |
| S10 协议转换 | 通过 | 演练 `TestS10ProtocolConversion`；固定样本 `TestGoldenSamples`（16 份） |
| S11 看板 | 部分通过 | 冒烟测试覆盖「只通过看板完成配置」「调用日志 5 秒内自动更新」「跨站写请求被拒绝」；演练 `TestListenAddressScope` 验证了监听范围（回环地址经本机其他地址连不上，`0.0.0.0` 可以）。**WSL 与容器里的可达性没有验证**（任务 T079）。「在设置页把冷却改为 5 秒后重复 S2」是用接口改的设置，没有从页面操作 |
| S12 凭据不泄露 | 通过 | 集成测试 `TestNoCredentialLeak`（搜索数据目录里的全部文件）；冒烟测试检查页面与接口响应 |

全部自动化测试（2026-12-06，`scripts/check.ps1 -WithDrill`）：gofmt、go vet、Go 的单元与集成测试、端到端演练、看板的 lint、Prettier 与 44 个组件测试，全部通过；
看板的冒烟测试（`npm run test:e2e`，2 项）通过。

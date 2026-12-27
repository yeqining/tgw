# Implementation Plan: Token 网关 TGW——带看板的本机大模型 Token 网关

**Branch**: `001-token-gateway` | **Date**: 2026-12-05 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/001-token-gateway/spec.md`

**Note**: This template is filled in by the `/speckit-plan` command; its definition describes the execution workflow.

## Summary

TGW 是一个在本机运行的单进程程序：它用自己签发的 Key 替 coding agent 调用多家大模型上游，在上游失效时无感切换，
并用窗口阈值约束上游与调用方；全部配置与调用情况通过本机浏览器里的看板查看和操作。

技术上分四块。**转发**复用标准库 `net/http` 执行 HTTP 请求，TGW 在提交响应之前根据上游状态和事件决定是否切换，
流式转发时用增量解析器识别首个内容事件之前的错误（[D-6](research.md#d-6-转发引擎) 与[复用复核](research/2026-12-24-reuse.md)）。**健康**是一个按「上游 + 模型」维护的状态机
（2026-12-21 之前以上游为单位，见下方「实施后的修订」第 8 条），
把上游信号分成故障、瞬时限流、配额耗尽三类分别处理，冷却翻倍设上限，恢复时先试探后放量（D-5、data-model.md 第 3 节）。
**阈值**引擎把检查与扣减放进 SQLite 的同一个写事务，支持三种窗口语义（D-8）。**看板**是 React 单页应用，
静态文件嵌入 Go 可执行文件，通过同端口的 JSON 接口读写，变更经 SSE 推送（D-2、D-9）。

协议转换按用户的决定复用第三方库：直接依赖 CLIProxyAPI 的公开入口 `sdk/translator/builtin`（MIT，钉死 v8.1.15），
只在组内没有同协议成员时启用（D-4）。这项依赖把 Go 的最低版本抬到 1.26.10，并带入 gin、logrus 等传递依赖，
是本计划里最需要留意的外部约束。

每项选型的理由与否决的方案见 [research.md](research.md) 第 13 节；实体与状态迁移见 [data-model.md](data-model.md)；
接口见 [contracts/](contracts/)；验证步骤见 [quickstart.md](quickstart.md)。

## Technical Context

**Language/Version**: Go 1.26.10 或更高（协议转换库的最低要求；Go 不在 PATH 上时由 `TGW_GOROOT` 指定位置，见 `scripts/go-env.*`）；TypeScript 5.9 与 React 18（看板）

**Primary Dependencies**:

- 后端：标准库 `net/http`（不引入 Web 框架）；`modernc.org/sqlite`（纯 Go 的 SQLite 驱动）；
  `github.com/router-for-me/CLIProxyAPI/v8`，只使用其中的 `sdk/translator/builtin`，版本钉死在 v8.1.15。
  它是 MIT 许可，会带入 gin、logrus、MoeForge/moego 等传递依赖（已核实均为 MIT），TGW 不直接使用它们。
- 看板：React、React Router、Ant Design 5、Recharts、Vite。
- 测试：Go 标准库 `testing` 与 `httptest`；Vitest、React Testing Library、Playwright。

**Storage**: SQLite 单文件 `data/tgw.db`（WAL 模式）加主密钥文件 `data/master.key`；数据目录可用 `--data-dir` 或环境变量 `TGW_DATA_DIR` 指定

**Testing**: 单元与进程内集成测试（`httptest` 起假上游）；端到端故障演练 `tests/drill`（配 `tools/fakeupstream`）；协议转换的固定样本对照与官方 SDK 解析测试；看板的组件测试与冒烟测试

**Target Platform**: Windows、Linux、macOS 的 64 位桌面系统，交付为单个可执行文件

**Project Type**: web-service（本机常驻进程加单页看板）

**Performance Goals**: 相比直连上游，首字节时间 P95 增加不超过 100 毫秒；100 个并发请求争抢最后一个阈值额度时恰好放行 1 个；状态变化 5 秒内出现在看板

**Constraints**: 单进程；默认只监听本机回环地址，其他地址需在看板显式配置，或用环境变量 `TGW_LISTEN` 在启动时覆盖；上游凭据不明文落盘；不记录请求与响应正文；配置变更不重启即生效（监听地址与端口除外）

**Scale/Scope**: 个人或小团队使用；数十个上游；每天数千到数万次调用；调用记录默认保留 30 天

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| 宪章条目 | 结果 | 本计划中的落实 |
| --- | --- | --- |
| I. 密钥不出本机 | 通过 | 上游凭据用 AES-256-GCM 加密，对外 Key 只存指纹（D-10）；默认监听回环地址，对本机以外开放必须显式配置（D-13）；可用性类错误由 TGW 生成，调用方请求类错误保留上游文案但剔除凭据（contracts/gateway-api.md 第 4、5 节） |
| II. 故障切换对调用方透明 | 通过 | 只在首个内容事件之前切换（D-6）；流开始后以协议约定的错误事件结束；无可用成员时返回明确错误与可重试时间；每次尝试都记入调用记录 |
| III. 上架与下架只依据证据 | 通过 | 下架信号与状态迁移定义在 data-model.md 第 3 节；三类上游信号按 D-5 分开处理；冷却翻倍并设上限；恢复期先试探后放量；人工下架与健康状态正交 |
| IV. 阈值计数精确且持久 | 通过 | 检查与扣减在同一个写事务里（D-8）；SQLite 持久化，重启后已用量保留；三种窗口语义；一次调用对一条阈值只计一次 |
| V. 看板是唯一的查看与操作入口 | 通过 | 所有配置都经看板接口读写（contracts/dashboard-api.md）；写事务提交后替换内存快照（D-9）；SSE 推送加 1 秒合并，满足 5 秒内可见 |
| 开发与验证流程 | 通过 | 选型依据都能追溯到 `research/` 下的一手证据；故障演练（`tests/drill`）作为验收证据；规格先于计划更新（监听地址） |

Phase 1 设计完成后的复查：结果不变。设计引入了一个比预期更重的外部依赖（D-4），它不违反任何一条原则，
但带来了 Go 最低版本与传递依赖两项约束，已写入 Technical Context，并在 tasks.md 里安排了安装后的第一步验证。

## Project Structure

### Documentation (this feature)

```text
specs/001-token-gateway/
├── plan.md              # 本文件（/speckit-plan 的输出）
├── research.md          # 调研记录；第 13 节是技术决策（/speckit-plan 的 Phase 0 输出）
├── data-model.md        # Phase 1 输出（/speckit-plan 命令）
├── quickstart.md        # Phase 1 输出（/speckit-plan 命令）
├── contracts/           # Phase 1 输出（/speckit-plan 命令）
│   ├── gateway-api.md   #   对 agent 暴露的网关接口
│   └── dashboard-api.md #   看板后端接口
└── tasks.md             # Phase 2 输出（/speckit-tasks 命令，不由 /speckit-plan 创建）
```

规格本身、质量清单与证据笔记也在这个目录下：`spec.md`、`checklists/`、`research/`。

### Source Code (repository root)

下面是实施后的实际布局（与 tasks.md 里预估的文件名有出入的地方，见 tasks.md 末尾的「实施落地说明」）。

```text
cmd/tgw/              程序入口：参数、监听地址的启动参数覆盖、单实例锁、日志、启动与退出
internal/config/      数据目录的解析
internal/model/       领域结构体、校验、设置与默认值、时钟、只读快照
internal/crypto/      主密钥、AES-256-GCM、对外 Key 的指纹与掩码、脱敏
internal/store/       SQLite 连接、迁移、实体读写、阈值事务、调用记录、事件、运行状态、保留期清理
internal/signals/     上游信号分类（research.md D-5）与配额耗尽识别规则
internal/health/      健康状态机：上游级（人工下架、凭据失效、阈值下架、最近请求结果）与成员级（按「上游 + 模型」的失败计数、冷却、恢复期、限流退避、配额耗尽与试探）；到期的状态由它每秒主动推进
internal/routing/     选路：过滤、同协议优先、权重、恢复期份额、会话粘滞
internal/threshold/   阈值引擎：三种窗口语义、原子扣减、退还、可重试时间
internal/probe/       立即检测与周期巡检
internal/protocol/    入站端点、SSE 分帧、TGW 错误生成、请求头、用量提取
internal/convert/     协议转换的窄接口，封装第三方库
internal/gateway/     转发编排、上游地址拼接、发往上游的 HTTP 客户端
internal/admin/       看板后端接口、访问保护、SSE 推送、统计、设置
web/                  看板：Go 侧的 embed.go 与 static.go；React + Vite 工程
                      （src/api 接口层与事件流，src/pages 页面，src/components，src/hooks，src/lib；e2e 冒烟测试）
tools/fakeupstream/   演练用的假上游（可执行命令与同名的库）
tests/integration/    进程内的集成测试（httptest 起假上游，可推进的时钟）
tests/drill/          端到端故障演练（构建并启动真实的 TGW 与假上游，真实时钟）
scripts/              build / dev / check / go-env
```

**Structure Decision**: 一个 Go module（仓库根目录的 `go.mod`）加一个 npm 项目（`web/`）。后端按职责分包：
`protocol`、`signals`、`health`、`routing`、`threshold` 各自只依赖 `model`、`store` 的事务函数与标准库，可以单独测试；
`gateway` 把它们串起来，是唯一知道「一次请求的完整流程」的包；`admin` 只通过 `store` 与运行中的组件提供的几个回调读写状态，
不直接碰转发路径。看板的构建产物用 `go:embed` 嵌入 `web` 包，运行时不依赖 Node；页面只通过 `web/src/api` 访问后端。

## 实施后的修订（2026-12-05）

实施中发现规格与计划没有说清、或者需要补充的地方。它们都已回写到对应的文档，这里集中列出以便追溯。

1. **上游地址怎么拼**（contracts/dashboard-api.md 第 5 节）：规格只说「接口地址」。各家把兼容端点放在不同的路径下
   （智谱在 `/api/paas/v4`、阿里云百炼在 `/compatible-mode/v1`），统一追加 `/v1/…` 会接不上。
   实现的规则：地址以版本段结尾时只补 `/chat/completions` 或 `/messages`，否则补 `/v1/chat/completions` 或 `/v1/messages`。
2. **监听地址的启动参数覆盖**（contracts/dashboard-api.md 第 10 节）：新增环境变量 `TGW_LISTEN`，优先于设置页里的监听地址。
   起因是端到端演练与看板冒烟测试需要一个确定的端口，又不能占用使用者正在运行的实例的 8787；
   它同时适用于固定端口部署与同时运行多个实例。看板的设置页说明情况并禁止修改。
3. **实时推送的触发点**（contracts/dashboard-api.md 第 11 节）：计划里没有写清 `calls.changed` 何时发出。
   实施中发现一次成功的调用不会触发任何事件，统计因此不会自动刷新；现在每一条调用记录（含被拒绝的与探测的）
   写入之后都会发出，并由集成测试 `tests/integration/stream_test.go` 与冒烟测试守住。
4. **调用日志的列表项带每次尝试**（规格 FR-045）：为了在每条记录上直接看到成员、结果与耗时，列表接口一并返回 `attempts`，
   用一次批量查询读取，不逐条查询。
5. **探测记录的模型名**：探测不属于任何 token group，模型名一栏写成 `(探测) <上游名称>`，并记录那一次探测请求的尝试明细；
   否则它会以某个上游模型名出现在「按模型的调用情况」里。
6. **引导页放在总览里**：任务 T063 原计划是独立的 `Setup.tsx`；实施时并入了总览页（没有任何配置时显示），少一个页面与一次跳转。
7. **默认值与上限的下限**：各类超时不得小于 1000 毫秒、窗口长度必须是整分钟数（规格与数据模型已有，这里只是说明演练受其约束：
   SC-001 的超时类样本每个要等 1 秒，SC-005 用 1 分钟的窗口验证）。

### 2026-12-21 的修订：健康判定按模型进行

起因是一次实测：一个聚合多家厂商的中转地址上，某个模型报「套餐额度用完」，整个上游被下架到厂商给的重置时间（长达两天多），
同一地址上额度相互独立的其他模型一起停用，所在 token group 因此没有任何成员；小请求的「立即检测」成功了，上游却不上架。
规格、数据模型与契约都已回写（spec.md FR-013 到 FR-025、FR-033、FR-042、FR-049，data-model.md 2.10 与 3.1，contracts/dashboard-api.md 第 4、5、6、9、11 节）。

8. **健康状态分两层**（data-model.md 2.10 节、迁移 `009_member_runtime.sql`）：`upstream_runtime` 只留上游级状态（人工下架、凭据失效、阈值下架、最近请求结果），
   按模型的状态放进新表 `member_runtime`（主键是上游与模型）。这样上游级状态与成员级状态用同一套迁移规则、各自一份结构体，
   不需要为「部分可用」另造状态：它只是各模型状态的汇总。迁移把升级前按上游记的下架、退避与恢复期复制到该上游的每一个模型上，升级不会让原本下架的上游突然回到流量里。
9. **配额试探间隔复用 `cooldownMaxMs`**（规格 FR-020）：没有新增设置项。上游给出的重置时间不可靠时（实测有到点即再次 429 的循环），
   需要用真实调用去核实；间隔取故障冷却上限，默认 10 分钟。下一次试探时刻只在内存里：重启后允许立即试探，不必为此改表。
10. **到期的状态由服务端每秒推进**（规格 FR-049）：此前到期的迁移只在选路、检测或改配置时才被触发，没有流量时看板会一直停在旧状态。
    推进放在 `health.Manager` 里由 `cmd/tgw` 启动一个每秒一次的循环来调用，测试里直接调用同一个方法并推进假时钟。
11. **一次检测全部模型**（规格 FR-025）：探测本来就是按模型发的请求，改为对模型列表里的每个模型各发一次、每个模型各记一条调用记录与事件。
    模型多时一次检测的消耗按模型数成倍增加，所以巡检仍然默认关闭，并且只探测等待试探的成员。

### 2026-12-26 缓存分析与 Token 用量显示（FR-066）

- 复用 `GET /api/stats/cache` 的 `coveredInput`、`read`、`covered`、`written`、`writesReported`。按原值求差后再格式化。写入和读取各自判断有没有报告。调用详情按同一次尝试的输入和读取计算，不改协议、存储或接口。
- 复用 `web/src/lib/format.ts` 的 `fmtTokens` 和 `fmtNumber`，接入已锁定的 [Ant Design 5.29.3](https://github.com/ant-design/ant-design/releases/tag/5.29.3)（MIT）。核对了 [Statistic 的 formatter](https://github.com/ant-design/ant-design/blob/5.29.3/components/statistic/Number.tsx) 与本地发行文件，可直接渲染带 Tooltip 的数值，与现有表格共用。通过组件和浏览器用例验证显示与完整值。
- 对照 [d3-format 3.1.3](https://github.com/d3/d3-format/releases/tag/v3.1.3)（ISC，图表的传递依赖）及其 [SI 前缀规则](https://github.com/d3/d3-format/blob/v3.1.3/src/formatPrefixAuto.js)。本机 Node 实测，`format('.3s')` 把 1,234 和十亿显示为 1.23k 和 1.00G，`Intl.NumberFormat('zh-CN', { notation: 'compact' })` 则用万、亿。保留产品的 K/M 约定，复用标准库处理小数舍入。沿用既有浏览器与桌面运行环境，无新增依赖、许可分发项或外部请求。

## Complexity Tracking

无。宪章检查没有违规项。

有一项需要说明但不属于违规：协议转换依赖 CLIProxyAPI 的整个模块，带入的传递依赖比一个转换库应有的多。
这是用户「复用第三方库」的决定与「它可直接 import 且是 MIT」这个事实共同导致的；
如果实施时发现传递依赖或 Go 版本要求不可接受，按 research.md D-4 的降级条件改为移植代码，届时再更新本计划。

实施核实（2026-12-05，research/deep-08-protocol-conversion-go.md 第 6 节）：依赖可以拉取，v8.1.15 在 Go 1.26 下编译通过，
没有触发降级条件。可执行文件约 27 MB（其中转换库及其传递依赖占大部分），对单文件交付可以接受，继续沿用「复用第三方库」的决定。

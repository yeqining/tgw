# 006 无人值守开发与验证

[任务](tasks.md) · [产品规则](spec.md) · [方案](plan.md) · [协议](contracts/execution.md) · [数据与事务](data-model.md) · [发布矩阵](checklists/requirements.md)

## 1. 开工和恢复

在仓库根用 PowerShell 7 工作。先读 [AGENTS.md](../../AGENTS.md)、本机 `.local/NOTES.md`。新机器按 [.local.example](../../.local.example/) 初始化本机配置，已有配置不覆盖。每个 shell 加载环境。Spec Kit 的本机指针可能仍指向其他版本，只为当前进程指定 006。

```powershell
. .\.local\env.ps1
$env:SPECIFY_FEATURE_DIRECTORY = 'specs/006-openworker-execution'
$env:SPECIFY_FEATURE_NO_PERSIST = '1'
& .\.specify\scripts\powershell\check-prerequisites.ps1 -RequireSpec -RequireTasks -IncludeTasks -Json
if ($LASTEXITCODE -ne 0) { throw '006 规格前置检查未通过' }
git status --short --branch
Get-PSDrive -PSProvider FileSystem
python -B specs/006-openworker-execution/checklists/verify.py
if ($LASTEXITCODE -ne 0) { throw '任务依赖、覆盖或引用需核对' }
```

核对输出中的 FEATURE_DIR。按当前工作树继续，保留他人改动。若有上次记录，复核工作区、任务号、构建摘要与失败命令，先重验未完成的断言。只修复有明确依据的矛盾，变更先写入对应规则。禁止猜测用户已同意付费调用、放宽权限、替换依赖来源、推送、签发或发布。

| 正在做的工作 | 先核对 | 交付边界 |
| --- | --- | --- |
| T501 至 T503 | [复现说明](research/probe/README.md)、[源码取证](../001-token-gateway/research/openworker-2026-12-18.md) | 验证用程序与实际运行证据，禁止执行调研副本。 |
| T504a | [002 让路状态机](../002-task-scheduler/data-model.md)、[让路判断](../../internal/scheduler/yield.go)、[任务存储](../../internal/store/tasks.go) | 先加阻塞任务重试运行中保持让路的断言，再改标志、重启与释放，核对两份 002 清单。 |
| T504 至 T505b | [迁移、构建](plan.md)、[事务](data-model.md)、[协议第 1 至 3 节](contracts/execution.md) | store 和 scheduler 负责业务一致性，taskexec 只处理进程及管道。正式包核验两个引擎文件。 |
| T506 至 T507 | [工具表](plan.md)、[审批规则](contracts/execution.md)、[检查边界](../004-task-acceptance/evidence.md) | 授权失败时工具零执行，检查只在可信副本运行，默认无预授权。 |
| T508 至 T509 | [恢复与接口](contracts/execution.md)、[工作区](../003-project-workspace/spec.md)、[验收](../004-task-acceptance/spec.md) | 用真实 TGW、正式桥接、回环假上游和独立目录，核验跨重启与跨轮结果。 |
| T510 | [协作分工、请求与验收](contracts/t510.md)、[看板](../005-dashboard-usability/spec.md)、[CLI](../002-task-scheduler/contracts/cli.md) | 复核 T509 基线，按第 2 节构建独立发行目录，按 T510 第 7 节汇总真实浏览器、命令行与会话清理证据。 |
| T511、T512 | [验收矩阵](checklists/requirements.md)、[第三方声明](../../THIRD_PARTY_NOTICES.md) | 先确认发行范围，再记录所有必测原始结果、缺口与回退证据。 |

## 2. 验证顺序

按改动类型执行[仓库验证要求](../../AGENTS.md)。仅编辑规格时执行第 1 节、探针自测和 `git diff --check`。以下为相应实现交付后的命令。运行前检查测试实例的独立数据根与端口，避免占用 8787，确认未开启真实付费演练。用本次产物，不覆盖正在运行的可执行文件。

```powershell
python -B -m unittest discover -s specs/006-openworker-execution/research/probe -p 'test_*.py'
if ($LASTEXITCODE -ne 0) { throw '探针自测失败' }
git diff --check
if ($LASTEXITCODE -ne 0) { throw '变更格式错误' }
```

- Go 或看板改动执行 `& .\scripts\check.ps1`。涉及调度器、适配器或网关链路再执行 `& .\scripts\check.ps1 -WithDrill`。逐条检查退出码、跳过项及原始 SC 行。缺少看板依赖时检查脚本可能跳过前端，须按仓库构建方式补齐后复验。T504a 复验旧 SC-111，新增阻塞期间时间线单独归档。
- T505a 交付时新增锁定构建及测试入口，明确写出最终命令并在此回填。上游副本必须先核对清单、按序应用补丁再构建，宿主和 runner 分别使用 `cargo build --locked --release`，GNU 工具链追加 `-j 1`。执行 `cargo test --locked` 覆盖桥接协议、单次生成、辅助请求许可、乱序和清理。实测原版与补丁后行为，禁止把正式开关关闭的构建装入发布包。
  **回填（2026-12-21）**：锁定构建与测试入口是 `scripts/openworker-build.ps1`、`scripts/openworker-licenses.ps1` 与 `tests/drill/v4_managed_test.go`。最终命令（仓库根，PowerShell 7，先 `. .\.local\env.ps1`）：

  ```powershell
  pwsh -NoProfile -File scripts/openworker-build.ps1                 # 核对清单→合成 build/→runner 与宿主各一次 cargo build --locked --release -j 1→门禁→自检→dist/
  pwsh -NoProfile -File scripts/openworker-build.ps1 -VerifyOnly     # 只逐文件核对上游副本与清单
  pwsh -NoProfile -File scripts/openworker-licenses.ps1 -SkipBuild   # 按两棵依赖树生成 licenses/openworker/ 与声明片段
  cd tools/openworker-bridge
  $hostTarget = 'D:\tmp\tgw-ow-build\ow-release\host'   # 与 openworker-build.ps1 的 -Target 一致（默认 D:\tmp\tgw-ow-build\ow-release）
  cargo test --locked --release --features tgw-single-attempt --offline --target-dir $hostTarget   # 11 项单元测试
  cd ../..; go test ./tests/drill/ -run TestV4DrillManagedRealPackage -count=1 -v                 # 真实发行包登记与启用（需 dist/）
  ```

  `scripts/openworker-build.ps1` 在生成 `dist/` 前核对 `cargo metadata` 解析出的 `openworker-runtime` 特性集里确有 `tgw-single-attempt`（正式开关），没有就拒绝出包。T505a 的 `cargo test --locked` 覆盖的是宿主工程现有的 11 项单元测试（自检入口的纯函数、版本解析、协议与能力常量）；「单次生成、辅助请求许可、乱序」的桥接行为随 T505、T505b 的协议实现加入，单次生成本身在 T502 的补丁前后对照里已实测。
  **回填（2026-12-22，T505）**：宿主实现受管进程协议之后，上面 `cargo test` 那一条现在是 **41 项**（封套编解码 13、握手 4、主循环 10、引擎投影 3，加上原有的 11 项）。真实引擎演练增加六条，与登记启用那条在同一个包里：

  ```powershell
  cd tools/openworker-bridge
  cargo test --locked --release --features tgw-single-attempt --offline --target-dir $hostTarget   # 41 项（见上）
  cd ../..
  # TEMP、TMP 若是 8.3 短路径，SC-204 的演练会失败（与本任务无关）；设成完整路径，具体值见本机的 .local/NOTES.md
  go test ./tests/drill/ -run 'TestV4DrillManaged' -count=1 -v   # 真实 TGW 进程 + 发行包里的宿主（需 dist/；不在时跳过）
  ```

  「乱序」已在 T505 覆盖（同序号同字节重复丢弃、同序号不同内容与跳号都是协议错误）；「辅助请求许可」是 `model.reserve / model.permit`，两端已实现并有测试，宿主侧真正发送要等 T505b 接入请求边界。
- T505 至 T512 新增的真实引擎演练使用专用测试配置，正式验证入口必须检查引擎存在、版本、哈希及能力。缺项即失败。原有不装 Rust 的开发检查可单独运行，不能据此签发 006 通过。所有新增演练将独立断言的数值、任务号、round 和 runId 写入脱敏证据。
- 看板或路由变更必须先构建，再用真实浏览器验证。T510 起受管场景须把本次验证过的两个引擎文件和清单放入同一独立发行目录。下面只展示 TGW 构建和浏览器调用，执行受管场景前先完成上述配套打包。

```powershell
$out = Join-Path ([IO.Path]::GetTempPath()) ("tgw-e2e-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $out | Out-Null
$env:TGW_BIN = Join-Path $out 'tgw.exe'
& .\scripts\build.ps1 -Output $env:TGW_BIN
if ($LASTEXITCODE -ne 0 -or !(Test-Path -LiteralPath $env:TGW_BIN)) { throw '构建失败' }
# 受管测试在此配套放置同版本的宿主、runner 与发布清单。
npm --prefix web run test:e2e
if ($LASTEXITCODE -ne 0) { throw '看板端到端验证失败' }
```

清理时只处理本次创建且核验归属的临时目录与进程，先归档证据。预期跳过的付费用例单列，不作通过依据。

## 3. 最小验收场景

以下是 T512 要自动化的场景，补充 [SC 原文](spec.md)。先启动回环假上游与隔离的 TGW 测试实例，登记临时 Token 组，启用包内 OpenWorker，设置唯一执行位。操作者可在测试中模拟看板点击，不能替生产任务默认批准。

1. 在临时项目创建 UTF-8、LF 的 `inputs/a.txt`（两行 A、B）和 `inputs/b.txt`（一行 A），记录文件 SHA-256。提交任务，限定读取 inputs 和 reports，写入和免批新建只限 reports。必交 `reports/summary.md` 的 change 为 create。假上游须检查已收到两份真实、成功的工具结果才给出写请求，回读成功后才结束。由独立检查器解析报告，要求 A=2、B=1 且无额外类别，输入摘要不变。历史探针的 3/3 脚本不能用于这个断言。
2. 用已有报告另提交 modify 任务。挂起时并行调度不同工作根任务，关闭浏览器，再打开两个窗口作相反决定。分别验证拒绝、旧版本冲突、审批后外部替换、撤权、取消及选择题。核对待办、回调、文件和调用数量。
3. 在[五个窗口](contracts/execution.md)用确定性断点逐次强杀测试进程树，重启使用相同数据根与回环地址，另测改端口。记录启动前后许可、回执、费用、验收和进程树。未知结果只能进入核对。
4. 用三个相互独立的样例触及模型、工具和检查上限。构造多工具回合使工具先达限，另测压缩或收尾为第 33 次请求。第 4 次检查被拒时工具余额也不得减少。重放同一追加请求和冲突请求，核对上限仅变为 64、128、6 一次，已用量不变。按 SC-511 的假时钟断言在截止前 1 毫秒仍运行，到点只裁决一次。
5. 生成、修订并确认三份规范，拆出 A、B 并显式让 B 依赖 A。A 先调试失败再修复，正式验收单独失败，验证仅重跑不启动 agent。人工退回后修改首轮新建文件并通过，B 才可启动。另测外部重交后再返工，验收轮次 3、执行轮次 2。按任务事件游标跨两轮补读、清理过期前缀后重取快照，核对待办、步骤和历史均不重不漏。
6. 在旧库副本升级、故障恢复和停用后回归。干净 Windows amd64 只安装发行包，不依赖 Rust、Node、Python 或其他 agent。假上游与测试控制器可在测试设备独立运行，目标机器只使用随包程序和系统能力，TGW 对引擎仍仅提供本机回环地址。只验 P1 时验证资料工具明确不可用；验完整范围时再完成 SC-510。

T509 沿用 T508 的临时断点，在规范生成成功的收尾事务提交后、通知之前终止测试实例。用普通构建连续恢复两次，核对同一规范、会话、写回执、用量、终态记录及项目记忆，再从原会话修订并走完第 5 步。另核对兼容客户端省略验收方案时，普通任务完成后没有验收记录，列表与详情均标明未验收，内部规范任务不显示普通任务的验收标签。

T508 故障演练在临时目录用 Go overlay 插入断点。断点仅写出就绪标志并等待测试控制器结束进程，正常发行构建不包含触发入口。恢复时用同一提交的正常构建、同一发行包、同一数据目录及回环端口。核对中断前后的动作数、清单、版本、预算和进程退出记录，区分终帧已读但尚未回收与回收已登记两种情形。

## 4. 完成记录与中断

每项在任务清单或对应交付记录中保存下列字段，发布时把实际 SC 行原样写回规格成功标准下和验收矩阵。命令中含动态凭据的参数只记变量名，任何输出先做脱敏核对。

```text
任务 / 对应 FR、SC / 构建提交和工作树差异摘要
日期 / 系统、架构 / 工具链 / 上游 SHA、补丁及两个产物摘要
实际命令 / 退出码 / 精确测试名 / 跳过与失败项
输入及交付摘要 / 预期和实测 / 原始 SC 行 / 脱敏证据相对路径
剩余限制 / 最后可信检查点 / 下一条可恢复命令
```

缺少可核验源码、工具链、空间、权限或测试设备时，先尝试同一授权范围内的恢复方式。仍受阻则保留失败记录、跳过依赖项并继续独立项。不能通过关闭授权、放宽断言、直接操作运行库、伪造成功或省略正式引擎解决。开工条件都满足后继续第一项未完成工作。

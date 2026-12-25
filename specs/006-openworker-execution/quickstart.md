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
| T511 | [资料接口及断言](contracts/t511.md)、[持久化第 5 节](data-model.md)、[实施分工](plan.md) | T510 已完成，先核对旧版拒绝，再实现项目授权、资料工具与来源。每个模块定向验证。 |
| T512 | [发行验收](contracts/t512.md)、[取证表](checklists/release.md)、[验收矩阵](checklists/requirements.md)、[第三方声明](../../THIRD_PARTY_NOTICES.md) | 完整范围依赖 T511。按同一候选报告全部必测、缺口和恢复证据。 |

## 2. 验证顺序

按改动类型执行[仓库验证要求](../../AGENTS.md)。仅编辑规格时执行第 1 节、探针自测和 `git diff --check`。以下为相应实现交付后的命令。运行前检查测试实例的独立数据根与端口，避免占用 8787，确认未开启真实付费演练。用本次产物，不覆盖正在运行的可执行文件。

```powershell
python -B -m unittest discover -s specs/006-openworker-execution/research/probe -p 'test_*.py'
if ($LASTEXITCODE -ne 0) { throw '探针自测失败' }
git diff --check
if ($LASTEXITCODE -ne 0) { throw '变更格式错误' }
```

### 2.1 开发期先定向检查

按改动选择下面的命令。先核对已有回归，再为 [T511 第 5 节](contracts/t511.md)和 [T512](contracts/t512.md)逐条增加可失败的断言。下面的已有用例只能验证各自的原行为。每个模块完成就运行对应单测或组件测试，新演练首次运行用准确的单条名称。通过后提交独立检查点，更新本机记录。此时不跑全套演练和全量浏览器。

```powershell
go test ./internal/admin -run '^TestP1ManagedAttachmentsAndKnowledgeRejected$' -count=1
if ($LASTEXITCODE -ne 0) { throw 'P1 拒绝与旧附件兼容失败' }
go test ./internal/workspace -run '^TestCleanTmpSkipsActive$' -count=1
if ($LASTEXITCODE -ne 0) { throw '缓存清理回归失败' }
go test ./tests/integration -run '^(TestV3AttachmentTaskOwnership|TestV3DraftSpecOwnershipAndMissingAttachment|TestV3SC212ModelConfigSecurityAndUnconfiguredFallback)$' -count=1
if ($LASTEXITCODE -ne 0) { throw '003 归属或检索回归失败' }
```

`scripts/check.ps1 -Changed -Short` 只适合相对 HEAD 仍有改动时快速检查。真实宿主联调先确认发行物齐备，再按下面的已存在用例定向复测。将新场景的真实名称回填任务记录，禁止把匹配零项或缺包跳过算成通过。

```powershell
& .\scripts\check.ps1 -DrillOnly -Run '^TestV4DrillManagedRework$'
if ($LASTEXITCODE -ne 0) { throw '返工接线回归失败' }
```

预算、计时、决定和清理竞态优先用假宿主与假时钟。新演练尽量控制在 10 秒内。真实计时用例按[仓库约定](../../AGENTS.md)登记慢测与独占运行要求。完整证据不能使用 `-Short`。

### 2.2 Rust 发行物与独立目录

宿主改动集中后构建一次。保持既有缓存，按本机记录分别复用发行和测试 target。长构建可使用构建脚本支持的后台模式，核对完成日志和实际产物后再使用。不要在运行中的构建目录重复合成。旧 T505a、T505 的测试数量和命令只作[历史记录](tasks.md)，正式验证按下面的两个特性执行。

```powershell
if ($env:TGW_OPENWORKER_LOWMEM -eq '1') { throw '低内存变体不能用作发行包' }
pwsh -NoProfile -File scripts/openworker-build.ps1
if ($LASTEXITCODE -ne 0) { throw '上游、锁定构建或自检失败' }
pwsh -NoProfile -File scripts/openworker-licenses.ps1 -SkipBuild
if ($LASTEXITCODE -ne 0) { throw '许可核对失败' }
```

上面的构建入口会核对原始快照和补丁，检查正式特性并生成 `third_party/openworker/dist/`。仅核实来源可用 `-VerifyOnly`。已完成相同输入的正式构建时，保留完整日志并核实摘要，无需再次编译。已有宿主测试缓存时按本机记录将 `$hostTestTarget` 设为其绝对路径。首次构建可用下列默认测试目录。

```powershell
if (-not (Get-Variable -Name hostTestTarget -ValueOnly -ErrorAction SilentlyContinue)) {
    $hostTestTarget = Join-Path ([IO.Path]::GetTempPath()) 'tgw-ow-build/ow-check-gate-host'
}
cargo test --manifest-path tools/openworker-bridge/Cargo.toml --locked --release --offline --features 'tgw-single-attempt,tgw-request-gate' -j 1 --target-dir $hostTestTarget
if ($LASTEXITCODE -ne 0) { throw '宿主正式特性测试失败' }
```

构建包含新看板的 TGW，使用独立目录。以下只准备运行文件。T512 按[发行物清单](contracts/t512.md)放入许可、说明及软件物料清单，核对版本、协议、能力和两个文件摘要，生成归档并解压核实。实际打包入口是 `scripts/package.ps1`（要求干净工作树、拒绝 `TGW_OPENWORKER_LOWMEM=1`；核对上游快照与补丁、正式特性下的许可依赖树和引擎清单/版本/自检；从新暂存目录按白名单收集文件、生成软件物料清单与离线说明、生成排序固定时间戳的 ZIP 与包外 `.zip.sha256`，并解压到新目录复核）：

```powershell
pwsh -NoProfile -File scripts/package.ps1
# 默认输出 dist\tgw-0.4.0-windows-amd64.zip 与 dist\tgw-0.4.0-windows-amd64.zip.sha256
# 复用已构建的 tgw.exe 验证可重复性：
# pwsh -NoProfile -File scripts/package.ps1 -SkipBuild -TgwExe <解压目录>\tgw.exe -OutDir <临时目录>
```

只准备独立目录运行文件（排查用，不产生发行包）时：

```powershell
$out = Join-Path ([IO.Path]::GetTempPath()) ("tgw-v04-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $out -ErrorAction Stop | Out-Null
$env:TGW_BIN = Join-Path $out 'tgw.exe'
& .\scripts\build.ps1 -Output $env:TGW_BIN
if ($LASTEXITCODE -ne 0 -or !(Test-Path -LiteralPath $env:TGW_BIN)) { throw 'TGW 构建失败' }
$dist = 'third_party/openworker/dist'
foreach ($name in 'tgw-openworker.exe','openworker-harness.exe','openworker-manifest.json') {
    Copy-Item -LiteralPath (Join-Path $dist $name) -Destination $out -ErrorAction Stop
}
$manifest = Get-Content -Raw -Encoding UTF8 -LiteralPath (Join-Path $out 'openworker-manifest.json') | ConvertFrom-Json -ErrorAction Stop
foreach ($name in 'tgw-openworker.exe','openworker-harness.exe') {
    $hash = (Get-FileHash -LiteralPath (Join-Path $out $name) -Algorithm SHA256).Hash
    if ($hash -ne $manifest.files.$name) { throw "发行文件摘要不符 $name" }
}
& $env:TGW_BIN --version
if ($LASTEXITCODE -ne 0) { throw 'TGW 版本读取失败' }
& (Join-Path $out 'tgw-openworker.exe') --self-test
if ($LASTEXITCODE -ne 0) { throw '引擎自检失败' }
```

### 2.3 全部开发完成后集中验证一次

在同一候选上执行第 1 节、探针和格式检查，再执行下列两项。`-WithDrill` 已含普通检查，演练在其他检查通过后单独开始。核实未跳过看板、受管演练或实际断言。浏览器前将 `$env:TGW_BIN` 指向本次验证的解压目录中 `tgw.exe` 的绝对路径，确认三件配套引擎物料在同一目录。运行日志放在包外。

```powershell
python -B specs/006-openworker-execution/checklists/verify.py
python -B -m unittest discover -s specs/006-openworker-execution/research/probe -p 'test_*.py'
git diff --check
& .\scripts\check.ps1 -WithDrill
if ($LASTEXITCODE -ne 0) { throw '集中检查或演练失败，先核对已运行范围' }
# 从只读候选归档解压到新目录（可含空格与中文），再把 TGW_BIN 指向其中的 tgw.exe
if (-not $env:TGW_BIN -or !(Test-Path -LiteralPath $env:TGW_BIN)) { throw '未指定本次发行目录的 tgw.exe' }
npm --prefix web run test:e2e
if ($LASTEXITCODE -ne 0) { throw '看板端到端验证失败' }
```

集中失败时先对失败项单独串行复跑，已自动复跑的保留两次日志。定向修复后只重验受影响项，补齐未执行部分。旧 SC-111 仍须有完整演练记录。清理只处理本次创建且核验归属的临时目录与进程，先归档证据。付费用例按设计跳过并单列，不作通过依据。

## 3. 最小验收场景

以下是 T512 要自动化的场景，补充 [SC 原文](spec.md)。先启动回环假上游与隔离的 TGW 测试实例，登记临时 Token 组，启用包内 OpenWorker，设置唯一执行位。操作者可在测试中模拟看板点击，不能替生产任务默认批准。

1. 在临时项目创建 UTF-8、LF 的 `inputs/a.txt`（两行 A、B）和 `inputs/b.txt`（一行 A），记录文件 SHA-256。提交任务，限定读取 inputs 和 reports，写入和免批新建只限 reports。必交 `reports/summary.md` 的 change 为 create。假上游须检查已收到两份真实、成功的工具结果才给出写请求，回读成功后才结束。由独立检查器解析报告，要求 A=2、B=1 且无额外类别，输入摘要不变。历史探针的 3/3 脚本不能用于这个断言。
2. 用已有报告另提交 modify 任务。挂起时并行调度不同工作根任务，关闭浏览器，再打开两个窗口作相反决定。分别验证拒绝、旧版本冲突、审批后外部替换、撤权、取消及选择题。核对待办、回调、文件和调用数量。
3. 在[五个窗口](contracts/execution.md)用确定性断点逐次强杀测试进程树，重启使用相同数据根与回环地址，另测改端口。记录启动前后许可、回执、费用、验收和进程树。未知结果只能进入核对。
4. 用三个相互独立的样例触及模型、工具和检查上限。构造多工具回合使工具先达限，另测压缩或收尾为第 33 次请求。第 4 次检查被拒时工具余额也不得减少。重放同一追加请求和冲突请求，核对上限仅变为 64、128、6 一次，已用量不变。按 SC-511 的假时钟断言在截止前 1 毫秒仍运行，到点只裁决一次。
5. 生成、修订并确认三份规范，拆出 A、B 并显式让 B 依赖 A。A 先调试失败再修复，正式验收单独失败，验证仅重跑不启动 agent。人工退回后修改首轮新建文件并通过，B 才可启动。另测外部重交后再返工，验收轮次 3、执行轮次 2。按任务事件游标跨两轮补读、清理过期前缀后重取快照，核对待办、步骤和历史均不重不漏。
6. 在旧库副本升级、故障恢复和停用后回归。干净 Windows amd64 只安装发行包，不依赖 Rust、Node、Python 或其他 agent。假上游与测试控制器可在测试设备独立运行，目标机器只使用随包程序和系统能力，TGW 对引擎仍仅提供本机回环地址。只验 P1 时验证资料工具明确不可用；验完整范围时再完成 SC-510。
7. 完整范围按 [T511 第 5 节](contracts/t511.md)准备同名资料和受控检索服务。复核甲与全局各自的来源、未选附件和乙的标记零泄露、向量关闭和重排失败、撤权与重启、受保护时跳过清理和解除保护后的失效反馈。切回无资料任务验证六工具及旧 agent 不变。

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

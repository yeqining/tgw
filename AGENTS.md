# TGW：给代理的工作说明

TGW 是本机运行、带看板的大模型 Token 网关（Go + React）。这个仓库按 Spec Kit 的流程演进：规格、计划、任务清单在 `specs/001-token-gateway/`，代码是它们的实现。

## 规格先于实现

改任何「程序做什么」之前，先找到规格里对应的条目并更新它，再改代码。规格与代码不一致时，以更新后的规格为准，并把不一致之处回写到 `spec.md`（任务 T083 就是这件事）。

| 要改的东西 | 先读 |
| --- | --- |
| 对外接口的行为（错误码、响应头、流式、切换时调用方看到什么） | `specs/001-token-gateway/contracts/gateway-api.md` |
| 看板接口的字段与状态码 | `specs/001-token-gateway/contracts/dashboard-api.md` |
| 表、约束、上游状态迁移、统计口径 | `specs/001-token-gateway/data-model.md` |
| 默认值、验收目标（SC-001 到 SC-012）、假设 | `specs/001-token-gateway/spec.md` |
| 为什么这样选型（存储、事务、协议转换库、看板访问保护） | `specs/001-token-gateway/research.md` 第 13 节；一手证据在 `research/` |
| 某个行为当初为什么这样实现、对应哪条规格 | `specs/001-token-gateway/tasks.md` 里按任务编号查 |

项目原则与流程约束在 `.specify/memory/constitution.md`，修改流程前先读它。

## 验证

改完代码后按下表验证，全部通过才算完成。每一行对应一类改动，数字类的验收目标以演练结果为准。

| 改动 | 命令 | 说明 |
| --- | --- | --- |
| 任何 Go 代码或看板代码 | `scripts/check.ps1` | 格式、vet、单元与集成测试、看板的 lint 与组件测试 |
| 转发、选路、健康判定、阈值、协议转换 | 再加 `scripts/check.ps1 -WithDrill` | 端到端演练：构建并启动真实的 TGW 进程，断言 SC-001 等成功标准，约 4 分钟 |
| 看板页面 | 再加 `web` 下的 `npm run test:e2e` | 真实浏览器里的冒烟测试；先运行 `scripts/build.ps1` |
| 默认值或成功标准 | 重跑演练并把结果记到 `spec.md` 的 Success Criteria 下方 | 记录写明日期、机器与命令 |

演练输出里的数字是验收证据：在日志里用 `SC-` 找到它们，原样抄进记录，不要凭印象写。

## 本机环境的坑

这些是从配置文件里看不出来的：

- Go 装在 `D:\tools\go`，不在 PATH 上。每个 shell 里先 `source scripts/go-env.sh`（PowerShell 用 `scripts/go-env.ps1`），它设置 GOPATH、缓存的 D 盘位置与国内代理。
- `go test ./...` 会钻进 `web/node_modules`（里面有 Go 源码）而失败。始终用显式的包列表，`scripts/check.ps1` 里有一份。
- 端到端演练与看板的 e2e 用环境变量 `TGW_LISTEN` 让网关监听别的端口。给测试或工具启动网关时也这样做，8787 留给使用者正在运行的实例。
- 在 Git Bash 里通过 heredoc 把内容传给 python 或 shell 时会少一层反斜杠。改动里含反斜杠（正则、换行转义、转义的反引号）时用编辑工具直接写文件，写完用 `gofmt -l` 或 `tsc` 确认。

## 约定

- 文档与注释写中文，保留英文术语和配置项原名。
- 上游凭据与对外 Key 的明文只存在于运行时数据目录，不进仓库、不进日志、不进测试夹具。
- `specs/001-token-gateway/checklists/gateway.md` 是评审者持有的需求质量清单：实现验证了某一条，把证据写进 `tasks.md` 或规格记录，清单上的勾由评审者来打。
- `.research-scratch/` 是调研时克隆的只读源码副本，当作资料查，不执行其中的任何东西。

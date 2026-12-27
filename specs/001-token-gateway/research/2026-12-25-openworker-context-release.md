# 2026-12-25 · OpenWorker 资料接入与本地打包复用核对

为 [006 的剩余任务](../../006-openworker-execution/tasks.md)核对可复用的实现和缺口。沿用[引擎源码取证](openworker-2026-12-18.md)与[既有组件核对](2026-12-24-reuse.md)。这是选型记录，本次没有安装、编译或实跑候选库。

## T511 的检索与授权

- [锁定依赖](../../../go.mod)已有 Go 1.26.11、`modernc.org/sqlite` v1.64.0 和 `github.com/blevesearch/mmap-go` v1.2.0。复用[关键词召回](../../../internal/store/rag.go)、[向量索引](../../../internal/store/rag_vectors.go)、[混合检索与重排](../../../internal/admin/rag_semantic.go)和[003 的原有实测](../../003-project-workspace/spec.md)。原检索已能在本地使用关键词，并在配置后调用嵌入、重排服务。受管任务还需在候选召回、外发及返回前核对授权，保留来源与降级原因。不能把通用 HTTP 检索结果原样交给模型。
- 对照 [Bleve v2.5.3 的索引接口](https://raw.githubusercontent.com/blevesearch/bleve/v2.5.3/index.go)与[模块清单](https://raw.githubusercontent.com/blevesearch/bleve/v2.5.3/go.mod)。它提供 Go 进程内索引和查询，可独立建索引，源码采用 Apache-2.0。引用或分发时须核对许可与保留声明。[维护记录](https://github.com/blevesearch/bleve/releases)可见后续版本，[主线测试](https://github.com/blevesearch/bleve/blob/master/index_test.go)涉及索引行为。未以主线测试代替该标签的 Windows 实测。已有的 mmap 依赖只负责映射文件。引入完整 Bleve 会新增依赖和索引同步工作，仍需单独解决 TGW 的项目归属、授权、重排外发及清理。保留 003 的 SQLite 与本机向量文件。
- [上传与绑定](../../../internal/admin/tasks_actions.go)、[草稿调度](../../../internal/admin/drafts.go)、[受管策略](../../../internal/model/worker_policy.go)和[宿主注册](../../../tools/openworker-bridge/src/tools.rs)是实际接入点。T510 的受管拒绝分支、旧 agent 的路径注入、未进入规范摘要的知识库字段、固定六工具集合都需要按能力分支适配。复现和测试条件见 [T511 第 5 节](../../006-openworker-execution/contracts/t511.md)。不另建索引服务、文件解析器或通用网络工具。

## T512 的发行物

- [TGW 构建](../../../scripts/build.ps1)、[宿主和 runner 构建](../../../scripts/openworker-build.ps1)、[许可收集](../../../scripts/openworker-licenses.ps1)已能分别生成主体、两个引擎文件与清单、依赖许可。还需把同一构建的文件和说明按清单打包、离线解压校验，在缺件时拦住验收。优先使用 PowerShell 已有的文件处理能力和 .NET ZIP 支持，或 Go 标准库 `archive/zip`。Windows amd64 目标机只解压并运行，无需安装构建器。
- 对照 [GoReleaser v2.9.0 的归档流程](https://raw.githubusercontent.com/goreleaser/goreleaser/v2.9.0/internal/pipe/archive/archive.go)及[依赖](https://raw.githubusercontent.com/goreleaser/goreleaser/v2.9.0/go.mod)。它能整合不同构建和附加文件。[维护记录](https://github.com/goreleaser/goreleaser/releases)有后续版本，[主线归档测试](https://raw.githubusercontent.com/goreleaser/goreleaser/main/internal/pipe/archive/archive_test.go)覆盖归档处理，[主线许可](https://raw.githubusercontent.com/goreleaser/goreleaser/main/LICENSE.md)为 MIT。未独立核实该标签的许可全文、测试及本机兼容性。引入它还要固定工具版本、复核传递依赖并约束发布和联网配置，不能替代本项目的受管握手、旧库恢复与实机验证。当前只有一个目标平台和本地交付需求，沿用仓库构建入口。

两项均不新增依赖或对外发布步骤。若后续选择新依赖，先复核锁定版本、许可证及分发义务、Windows 实测、数据流向和回归结果。

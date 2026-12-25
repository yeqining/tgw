# v0.5 桌面接管与任务连续性 · 预研

2026-12-26，关联[功能规格 007](../../007-desktop-continuity/spec.md)。本记录用于评审方向，未引入新依赖或确认实现方案。

## 已有能力与缺口

- [工作区布局](../../../internal/workspace/layout.go)已有默认、兼容和自定义目录处理。预检需保持只读，不能直接调用带目录创建或旧数据迁移副作用的初始化路径。普通服务与[桌面入口](../../../cmd/tgw/desktop.go)使用不同数据根，共用端口无法替代数据迁移。
- [存储层](../../../internal/store/store.go)在打开数据库时运行向前迁移，[配置快照](../../../internal/store/snapshot.go)读取上游、组、Key 与阈值。应在副本复用现有迁移和读取校验。原数据、授权状态、关联文件及回退差异仍须由 TGW 核对。
- [任务状态机](../../002-task-scheduler/spec.md)、[交付验收](../../004-task-acceptance/spec.md)及[受管待办](../../006-openworker-execution/spec.md)是恢复与提醒的依据。桌面侧不另存第二套任务队列，不代替用户批准。

## 候选方案

| 来源 | 可复用能力 | 需要补验 |
| --- | --- | --- |
| [SQLite 官方备份说明](https://www.sqlite.org/backup.html)及 [GitHub 源码镜像](https://github.com/sqlite/sqlite/blob/master/src/backup.c) | 优先评估仓库现用 modernc.org/sqlite v1.64.0 可用的数据库备份能力，避免自行解析数据库和 WAL | 数据库快照不涵盖密钥、附件和外部文件，不能据此承诺多目录在线一致性。需验证锁定驱动接口、只读旧库、忙锁、磁盘满及取消 |
| [Electron Tray](https://github.com/electron/electron/blob/main/docs/api/tray.md) | 优先沿用已锁定的 Electron 45.8.2 和现有窗口生命周期 | 逐平台验证托盘可见性、恢复焦点、通知授权和进程退出。系统不支持时保留最小化 |
| [Tauri Tray](https://github.com/tauri-apps/tauri/blob/dev/crates/tauri/src/tray/mod.rs) | 优先评估现有 Tauri 2.13.1 的原生托盘接口 | 需核对特性开关、Linux 桌面环境和依赖增量。不得为托盘给网页新增本机命令权限 |

GitHub 链接指向候选上游，不能证明锁定版本的运行行为。进入技术计划前按实际版本核对源码、维护状态、许可证和分发义务、原生依赖、离线行为、数据流向及测试。验证全部使用合成工作区和假上游，禁止上传真实工作区。尚未完成 v0.5 实现或平台验证。

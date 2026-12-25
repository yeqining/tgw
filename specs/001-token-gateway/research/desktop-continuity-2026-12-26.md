# v0.5 首次接入与任务交付 · 预研

2026-12-26，关联[功能规格 007](../../007-desktop-continuity/spec.md)。本次按用户确认的全新安装场景修订。以下是实现候选，未增加依赖。

## 复用现有流程

- [总览](../../../web/src/pages/Overview.tsx)已有“开始使用”入口，[005 的 FR-402](../../005-dashboard-usability/spec.md)已规定按配置进度分流。保留原入口，将配置状态和真实成功记录分开，避免重复维护向导和业务表单。
- [对外 Key 页](../../../web/src/pages/Keys.tsx)已有接入方式。[客户端说明](../../../README.md#接入客户端)区分三种入站协议。需要核对调用日志能否按 Key、模型、协议、开始时间和最终结果可靠归因。若缺字段，先补契约，禁止用最近一次全局成功代替。
- [任务调度](../../002-task-scheduler/spec.md)、[交付验收](../../004-task-acceptance/spec.md)和[受管待办](../../006-openworker-execution/spec.md)负责状态裁决。复用已有规范编辑、任务详情和待办入口。新增本地练习内容与安全预览，不新增任务状态机。

## 候选方案

| 来源 | 可复用能力 | 需要补验 |
| --- | --- | --- |
| [Ant Design](https://github.com/ant-design/ant-design) 与 [React Router](https://github.com/remix-run/react-router) | 沿用[现有看板依赖](../../../web/package.json)的步骤展示、表单和页面跳转 | 核对锁定版本下键盘操作、窄屏、刷新恢复及敏感字段不进入路由。通用组件无法判定业务成功，必须依赖 TGW 调用记录与验收结论 |
| [Electron Tray](https://github.com/electron/electron/blob/main/docs/api/tray.md) | 优先沿用已锁定的 Electron 45.8.2 和现有窗口生命周期 | 逐平台验证托盘可见性、恢复焦点、通知授权和进程退出。系统不支持时保留最小化 |
| [Tauri Tray](https://github.com/tauri-apps/tauri/blob/dev/crates/tauri/src/tray/mod.rs) | 优先评估现有 Tauri 2.13.1 的原生托盘接口 | 需核对特性开关、Linux 桌面环境和依赖增量。不得为托盘给网页新增本机命令权限 |

GitHub 链接指向候选上游，不能证明锁定版本的运行行为。进入技术计划前按实际版本核对源码、维护状态、许可证和分发义务、原生依赖、离线行为、数据流向及测试。验证全部使用合成工作区和假上游，禁止上传真实工作区。尚未完成 v0.5 实现或平台验证。

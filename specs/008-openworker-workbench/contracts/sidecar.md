# 契约 · 工作台侧车的启动、令牌、状态与退出

**状态**　计划草案，2026-12-26　｜　[计划](../plan.md) · [接口契约](workbench-api.md) · [补丁](patches.md)

## 1. 进程与参数

- 可执行文件：`openworker-server.exe`（PyInstaller onedir，上游 `packaging/openworker-server.spec` 冻结）。位置：桌面便携版 `resources/gateway/workbench/`，独立目录 `tgw.exe` 旁的 `workbench/`；缺失或不符时工作台不可用并给出修复提示，不回退旧调度器。
- 启动：`openworker-server(.exe) --host 127.0.0.1 --port <port>`，由 `internal/workbench` 直接创建子进程（不经 shell 或 PATH）。端口取本机空闲回环端口；只监听回环。
- 环境变量（只注入子进程）：
  - `COWORKER_STATE_DIR=<数据目录>/.tgw/workbench`
  - `COWORKER_API_TOKEN=<每次启动随机 32 字节 hex，仅内存>`，不写端口令牌文件
  - `COWORKER_STATE_LOCK=strict`（第二个实例拒绝启动）
  - `TGW_WORKBENCH_INTERNAL_URL=http://127.0.0.1:<tgw端口>`、`TGW_WORKBENCH_INTERNAL_TOKEN=<每次启动随机>`
  - `TGW_GATEWAY_BASE_URL=http://127.0.0.1:<网关端口>/v1`、`TGW_WORKBENCH_KEY=<TGW 专属对外 Key 明文>`（只在环境里，补丁后的提供方从环境读取，不写入 `secrets.json`）
- 就绪：`GET /v1/health` 返回 200 且版本字段与组件清单一致；超时（默认 20 秒）记为启动失败，可重试。就绪前 `/workbench/` 显示启动中。
- 单实例：状态目录锁 + 进程核对；发现遗留侧车（上次异常退出）先回收再启动。

## 2. 状态目录

`<数据目录>/.tgw/workbench/`：`coworker.db`、`automation.db`、`inbox.json`、`secrets.json`（不应含上游凭据，只有空集或开关偏好）、`conversations/`、日志（写入 TGW 日志轮转，脱敏）。目录创建、权限与清理由 TGW 负责；停用保留数据，清除会话与缓存沿用 003 的保留策略。

## 3. 反向代理与令牌

- 浏览器只访问 TGW 同源：`/workbench/api/*` → `http://127.0.0.1:<port>/v1/*`；`/workbench/ws/*` → `ws://127.0.0.1:<port>/ws/*`（WebSocket 升级原样转发，超时与帧大小沿用侧车限制）。
- 代理层总是覆盖 `X-OpenWorker-Token: <COWORKER_API_TOKEN>`；WS 子协议把浏览器发来的 `openworker` 替换为 `openworker, <token>`。浏览器与页面脚本不接触令牌。
- 响应剥离 `Set-Cookie` 与侧车内部头；静态资源 `Cache-Control: no-store`（避免升级后旧壳）。
- 不代理：`/v1/health` 仅内部探活；侧车 OAuth/云/连接器相关路径在补丁中关闭。

## 4. 出站限制与开关

- 补丁后默认关闭：自动更新、遥测、云账户与 OAuth broker、托管连接器、远程机器、云端机器、模型与工具下载、联网搜索、语音。工作台设置逐项提供显式开关（FR-723）；开启前展示将外发的内容范围，只有开启项发起请求。
- 模型请求只到 `TGW_GATEWAY_BASE_URL`；`secrets.json` 中不存在厂商 Key；工作台设置不提供厂商 Key 或登录入口。

## 5. 停用、退出与恢复

- 停用（`POST /api/workbench/disable`）：停止受理新任务；在途运行按暂停处理（等待人工或等待核对）；结束进程树；保留状态目录；看板显示「工作台未启用」。
- 退出：TGW 退出或收到停止信号时先停受理，再终止侧车进程树（Windows job object），确认端口释放。
- 崩溃恢复：TGW 启动时若 `enabled`，重新拉起侧车并把遗留 `running` 的运行标为待核对（`waiting_pending`，原因「服务重启」），不自动续跑、不重放；会话续接走 006 的回执与核对规则。
- 组件核对：`manifest.json` 记录侧车与界面文件的版本与 SHA-256；启动前核对，缺失、替换或版本不符时停用并给出修复步骤。

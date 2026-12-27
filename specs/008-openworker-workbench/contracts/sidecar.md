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
  - 侧车里发往网关的 HTTP 客户端直连，不读环境变量与系统设置里的代理；侧车回调 TGW 内部服务的客户端同样直连
  - `TGW_WORKBENCH_MODELS=<逗号分隔的对外模型名>`、`TGW_WORKBENCH_MODEL=<默认模型>`（专属 Key 可用的模型，由 TGW 启动时按授权组算出；侧车的模型选择器与默认模型取自这里，界面上的选择器另由 TGW 的组即时生成）
- 就绪先核对清单摘要。上游 `GET /v1/health` 只有存活状态可供探测，不提供版本号。补丁 0008 增设仅内部可用的 `GET /internal/ready`，校验本次启动令牌后返回 `{version, protocol, pid}`：`version` 是侧车构建版本（`coworker.__version__`，构建时写进清单的 `sidecarVersion`），`protocol` 是 TGW 与侧车之间的内部协议版本（当前 1），`pid` 是侧车进程号。TGW 在 `/v1/capabilities` 之后带令牌调用它，与清单的 `sidecarVersion`、这个 TGW 认识的协议号（1）及拉起子进程的进程号逐项核对；不一致、401，或没有这个接口（不带补丁 0008 的旧侧车返回 404）时以 `not_ready` 结束进程；清单缺 `sidecarVersion` 按组件缺失处理。默认 60 秒超时（首次冷启动加载侧车较慢，不能把仍在启动的进程提前结束掉），失败可重试；启动中显示启动中，只有超时或确定失败后才报不可用并给出原因。下游工具和检查进程从最小环境启动，不传递侧车令牌、内部令牌或专属 Key（`TGW_*` 变量一并去掉：shell 命令经 `coworker/tools/shell.py`，runner-local 守护与 attach 经 `coworker/sandbox/providers/runner_local.py`）。
- 单实例：状态目录锁 + 进程核对；发现遗留侧车（上次异常退出）先回收再启动。

## 2. 状态目录

`<TGW 数据根>/workbench/` 保存 `coworker.db`、`automation.db`、`inbox.json`、`conversations/` 与工作台偏好。`secrets.json` 不含任何 Key。TGW 提供目录权限、组件管理与日志脱敏，任务持久化与保留由侧车管理。已有应用升级只沿用网关数据，不读取旧任务目录。停用保留 v0.5 工作台。

## 3. 反向代理与令牌

- 浏览器只访问 TGW 同源：`/workbench/api/*` → `http://127.0.0.1:<port>/v1/*`；`/workbench/ws/*` → `ws://127.0.0.1:<port>/ws/*`（WebSocket 升级按工作台接口校验同源与会话授权，超时与帧大小沿用侧车限制）。
- 代理层总是覆盖 `X-OpenWorker-Token: <COWORKER_API_TOKEN>`；WS 子协议把浏览器发来的 `openworker` 替换为 `openworker, <token>`。浏览器与页面脚本不接触令牌。
- 响应剥离 `Set-Cookie` 与侧车内部头；静态资源 `Cache-Control: no-store`（避免升级后旧壳）。
- 可代理的连接只有 `/ws/session/{session_id}` 与 `/ws/events`，其余（机器通道、云机器通道）不开放；不向侧车转交扩展协商。界面经 `/workbench/` 提供：`Cache-Control: no-store`，hash 路由下找不到的路径回退到入口页面。
- 浏览器带来的 `X-OpenWorker-*`、`X-OCW-*`、`X-Forwarded-*`、`Forwarded`、`Cookie`、看板会话凭证、`Origin` 与 `Referer` 不转给侧车；侧车进程没有应答时代理回答 503 `upstream_unavailable`。
- 不代理：`/v1/health` 仅内部探活；原生 OAuth、云与连接器直通路径关闭。启用的能力仅能走 TGW 授权入口，未通过授权仍拒绝。

## 4. 出站限制与开关

- 补丁后默认关闭：自动更新、遥测、云账户与 OAuth broker、托管连接器、远程机器、云端机器、模型与工具下载、联网搜索与网页读取、语音（九项，顺序同 FR-723）。只有 TGW 拉起的侧车（`coworker.tgw.enabled()`）生效；没有 TGW 环境变量时（上游测试与个人安装）上游行为不变。开关存 `<状态目录>/tgw_outbound.json`（`{"version": n, "enabled": {<项>: true}}`），缺失、损坏或类型不对按全部关闭处理（失败即关闭）；每次修改版本加一。
- 设置接口在侧车内：`GET /internal/tgw/settings` 返回 `{version, features:[{key, title, scope:{data, recipient, effect}, enabled, managed}]}`；`PATCH /internal/tgw/settings` 请求 `{version, outbound:{<key>:{enabled, confirm?}}}`，核对版本（409 `version_conflict`）、开启须带 `confirm: true`（400 `confirm_required`）、自动更新由 TGW 管理不能开启（422 `managed_by_tgw`）、未知项 400 `unknown_feature`、开关不是布尔值 400 `outbound_error`，成功返回新快照。工作台设置逐项提供显式开关（FR-723）；开启前展示将外发的内容范围，只有开启项发起请求。
- 固定外联动作只在这三个路径（都先核对对应外联项，关闭时 403 `outbound_disabled`）：`POST /internal/tgw/features/web_search/search`（`{query, maxResults?}`，当前搜索服务）、`POST /internal/tgw/features/downloads/install_tool`（`{name}`，固定版本工具）、`POST /internal/tgw/features/cloud_account/sign_in`（返回 `{authorizeUrl}`）。不接受任意地址或路径。关闭时任何被拦下的上游入口直接调用也得到 403 `outbound_disabled`；`web_search` 与 `web_fetch` 工具返回关闭说明。
- TGW 模式下普通对话的文件工具默认只读（没有写入工具；项目写入要创建任务，之后由任务相关补丁单独打开）。
- 模型请求只到 `TGW_GATEWAY_BASE_URL`；`secrets.json` 中不存在厂商 Key；工作台设置不提供厂商 Key 或登录入口。

## 5. 停用、退出与恢复

- 停用（`POST /api/workbench/disable`）：停止受理新任务；在途运行按暂停处理（等待人工或等待核对）；结束进程树；保留状态目录；看板显示「工作台未启用」。
- 退出：TGW 退出或收到停止信号时先停受理，再终止侧车进程树（Windows job object），确认端口释放。
- 崩溃恢复只适用于已有 v0.5 工作台。侧车按[数据模型](../data-model.md)核对动作回执和未收尾运行。TGW 不重放任务。已有存储损坏或缺失时报告修复提示，禁止自动初始化空库。
- 组件核对：`manifest.json` 记录侧车与界面文件的版本、`sidecarVersion` 与 SHA-256；启动前核对，缺失、替换或版本不符时停用并给出修复步骤。

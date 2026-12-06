# deep-06：上游健康探测、自动下架与恢复 —— 代理/熔断库一手证据笔记

- 调研日期：2026-12-05
- 本地源码副本（`d:/code/TGW/.research-scratch/repos/`，commit 见 `MANIFEST.txt`）：
  - pingora `4aa2e5ab612c3a488bbc5a5f6f9ff83aa08b94d0`（稀疏克隆 `pingora-load-balancing`）
  - failsafe-go `8a42d572b034766313396da754a151367f1fb611`
  - resilience4j `aa9aacb8cb5333f2dee2590ff07f05c2c942d602`（稀疏克隆：`README.adoc`、`resilience4j-circuitbreaker` 源码；**没有** `documentation/` 目录）
- 取证规则：源码引用给「相对路径：行号」+ 关键片段（路径相对 `.research-scratch/repos/<repo>/`）；文档引用给 URL + 原文。全部用 Read/Grep/Glob 与 `webReader` 只读获取，未执行仓库内任何脚本/构建。标 **unverified** 的是没拿到直接证据的点。
- 术语：下架 = eject / mark unhealthy / open circuit；上架 = uneject / mark healthy / close circuit；放量 = slow start / ramp。

---

## 一、逐问回答

### Q1. 被动摘除与恢复的语义（nginx / HAProxy / Envoy）

**结论**
- 三家都把「摘除多久」做成一个可配置的时间窗口，但恢复方式不同：nginx 是**固定窗口后直接恢复满量**（无 slow start，OSS 版没有）；HAProxy 是**固定窗口 + 主动探测 rise 次后 linear slowstart 放量**；Envoy 是**指数退避的摘除时长（base × 连续摘除次数，封顶 max）+ 到期自动回池 + 可选主动探测提前解除**。
- 「试探恢复」：nginx/Envoy 被动模式都是**到期后直接放回池子**（用真实流量试探，没有 half-open 限流）；HAProxy 靠主动 check 的 `rise` 计数；限流的 half-open 探测是熔断库（Q2）的概念。
- 「防止一次摘太多」：Envoy `max_ejection_percent`（默认 10%）+ panic mode；HAProxy/nginx 靠 `backup` 服务器兜底；nginx 对「组内只有一台」豁免摘除。
- 三家文档都明确：**被动健康检查应与主动健康检查配合使用**。

**证据**

nginx（https://nginx.org/en/docs/http/ngx_http_upstream_module.html）：
- `max_fails`="number"："sets the number of unsuccessful attempts to communicate with the server that should happen in the duration set by the `fail_timeout` parameter to consider the server unavailable for a duration also set by the `fail_timeout` parameter. By default, the number of unsuccessful attempts is set to 1. The zero value disables the accounting of attempts. What is considered an unsuccessful attempt is defined by the proxy_next_upstream, fastcgi_next_upstream, ... directives."
- `fail_timeout`="time"："sets - the time during which the specified number of unsuccessful attempts to communicate with the server should happen to consider the server unavailable; - and the period of time the server will be considered unavailable. By default, the parameter is set to 10 seconds."
- 失败转移："If an error occurs during communication with a server, the request will be passed to the next server, and so on until all of the functioning servers will be tried. If a successful response could not be obtained from any of the servers, the client will receive the result of the communication with the last server."
- `slow_start`（**仅商业订阅**）："sets the `time` during which the server will recover its weight from zero to a nominal value, when unhealthy server becomes healthy, or when the server becomes available after a period of time it was considered unavailable. Default value is zero, i.e. slow start is disabled."
- 单机豁免："If there is only a single server in a group, `max_fails`, `fail_timeout` and `slow_start` parameters are ignored, and such a server will never be considered unavailable."
- `backup`："marks the server as a backup server. It will be passed requests when the primary servers are unavailable."
- 示例：`server backend2.example.com:8080 fail_timeout=5s slow_start=30s;` / `server 127.0.0.1:8080 max_fails=3 fail_timeout=30s;`

HAProxy 3.0（https://docs.haproxy.org/3.0/configuration.html，版本 3.0.30-2）：
- `observe layer7`（被动观察）："This option enables health adjusting based on observing communication with the server. By default this functionality is disabled and enabling it also requires to enable health checks. ... In layer7, which is only allowed for http proxies, responses received from server are verified, like valid/wrong http code, unparsable headers, a timeout, etc. Valid status codes include 100 to 499, 501 and 505."
- `error-limit`："If health observing is enabled, the "error-limit" parameter specifies the number of consecutive errors that triggers event selected by the "on-error" option. By default it is set to 10 consecutive errors."
- `on-error`："Select what should happen when enough consecutive errors are detected. Currently, four modes are available: - fastinter: force fastinter - fail-check: simulate a failed check, also forces fastinter (default) - sudden-death: simulate a pre-fatal failed health check, one more failed check will mark a server down, forces fastinter - mark-down: mark the server immediately down and force fastinter"
- `fall`/`rise`："The "fall" parameter states that a server will be considered as dead after <count> consecutive unsuccessful health checks. This value defaults to 3 if unspecified." / "The "rise" parameter states that a server will be considered as operational after <count> consecutive successful health checks. This value defaults to 2 if unspecified."
- `inter`/`fastinter`/`downinter`："The "inter" parameter sets the interval between two consecutive health checks to <delay> milliseconds. If left unspecified, the delay defaults to 2000 ms." 状态表：UP 100%（非过渡态）用 `inter`；"Transitionally UP (going down "fall"), Transitionally DOWN (going up "rise"), or yet unchecked." 用 `"fastinter" if set, "inter" otherwise`；DOWN 100% 用 `"downinter" if set, "inter" otherwise`。另："The "inter" parameter also serves as a timeout for health checks sent to servers if "timeout check" is not set."
- `slowstart`："The "slowstart" parameter for a server accepts a value in milliseconds which indicates after how long a server which has just come back up will run at full speed. … The speed grows linearly from 0 to 100% during this time. The limitation applies to two parameters : - maxconn: ... - weight: when the backend uses a dynamic weighted algorithm, the weight grows linearly from 1 to 100%. ... it is important that the "inter" parameter is smaller than the "slowstart", in order to maximize the number of steps. The slowstart never applies when HAProxy starts, otherwise it would cause trouble to running servers. It only applies when a server has been previously seen as failed."
- `spread-checks` <0..50>（百分比）："…it becomes possible to add some randomness in the check interval between 0 and +/- 50%. A value between 2 and 5 seems to show good results. The default value remains at 0."
- `on-marked-down` `shutdown-sessions`："When this setting is enabled, all connections to the server are immediately terminated when the server goes down… Actions are disabled by default"
- `http-check disable-on-404`（优雅下架）："a server which returns an HTTP code 404 will be excluded from further load-balancing, but will still receive persistent connections. ... If the server responds 2xx or 3xx again, it will immediately be reinserted into the farm."
- `backup`："the server is only used in load balancing when all other non-backup servers are unavailable."

Envoy（https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/upstream/outlier，页面版本 1.40.0-dev）：
- 定位："Outlier detection is a form of _passive_ health checking. Envoy also supports active health checking. _Passive_ and _active_ health checking can be enabled together or independently, and form the basis for an overall upstream health checking solution."
- 摘除算法（原文 4 步）："1. A host is determined to be an outlier. 2. It checks to make sure the number of ejected hosts is below the allowed threshold (specified via the outlier_detection.max_ejection_percent setting). If the number of ejected hosts is above the threshold, the host is not ejected. 3. The host is ejected for some number of milliseconds. ... The number of milliseconds is equal to the outlier_detection.base_ejection_time value multiplied by the number of times the host has been ejected in a row. This causes hosts to get ejected for longer and longer periods if they continue to fail. When ejection time reaches outlier_detection.max_ejection_time it does not increase any more. When the host becomes healthy, the ejection time multiplier decreases with time. The host's health is checked at intervals equal to outlier_detection.interval. If the host is healthy during that check, the ejection time multiplier is decremented. Assuming that the host stays healthy it would take approximately outlier_detection.max_ejection_time / outlier_detection.base_ejection_time * outlier_detection.interval seconds to bring down the ejection time to the minimum value outlier_detection.base_ejection_time. 4. An ejected host will automatically be brought back into service after the ejection time has been satisfied. Generally, outlier detection is used alongside active health checking for a comprehensive health checking solution."
- 主动探测解除摘除："If active health checking is also configured, a successful active health check unejects the host and clears all outlier detection counters. If the host has not reached unhealthy_threshold failed health checks yet, a single successful health check will uneject the host. If the FAILED_ACTIVE_HC health flag is set for the host, healthy_threshold consecutive successful health checks will uneject the host (and clear the FAILED_ACTIVE_HC flag). If your active health check is not validating data plane traffic then in situations where active health checking passes but the traffic is failing, the endpoint will be unejected prematurely. To disable this option then set outlier_detection.successful_active_health_check_uneject_host configuration flag to `false`."
- 错误分类："Detected errors fall into two categories: externally and locally originated errors. Externally generated errors are transaction specific and occur on the upstream server in response to the received request. ... Locally originated errors are generated by Envoy in response to an event which interrupted or prevented communication with the upstream host. Examples of locally originated errors are timeout, TCP reset, inability to connect to a specified port, etc."
- 默认不区分本地/远端错误："locally originated errors are not distinguished from externally generated (transaction) errors, all end up in the same bucket… if connection to an upstream HTTP server fails twice because of timeout and then… the server returns error code 500 then the total error count will be 3."
- Success Rate / Failure Percentage 的最小样本门槛："will not be calculated for a host if its request volume over the aggregation interval is less than the outlier_detection.success_rate_request_volume value. Moreover, detection will not be performed for a cluster if the number of hosts with the minimum required request volume in an interval is less than the outlier_detection.success_rate_minimum_hosts value." / failure percentage："they are compared to a flat user-configured threshold. This threshold is configured via the outlier_detection.failure_percentage_threshold field."
- 降级而非摘除：`detect_degraded_hosts: true` 时，返回 `x-envoy-degraded` 的主机 "remain in the load balancing rotation but are deprioritized, only receiving traffic when there are insufficient healthy hosts available"。
- 数值默认值（https://www.envoyproxy.io/docs/envoy/latest/api-v3/config/cluster/v3/outlier_detection.proto.html，`config.cluster.v3.OutlierDetection`）：

| 字段 | 默认 | 原文 |
|---|---|---|
| `consecutive_5xx` | 5 | "The number of consecutive server-side error responses ... before a consecutive 5xx ejection occurs. Defaults to 5." |
| `interval` | 10s | "The time interval between ejection analysis sweeps. ... Defaults to 10000ms or 10s." |
| `base_ejection_time` | 30s | "The base time that a host is ejected for. The real time is equal to the base time multiplied by the number of times the host has been ejected and is capped by max_ejection_time. Defaults to 30000ms or 30s." |
| `max_ejection_time` | 300s | "If not specified, the default value (300000ms or 300s) or base_ejection_time value is applied, whatever is larger." |
| `max_ejection_time_jitter` | 0s | "The maximum amount of jitter to add to the ejection time, in order to prevent a 'thundering herd' effect where all proxies try to reconnect to host at the same time." |
| `max_ejection_percent` | 10% | "The maximum % of an upstream cluster that can be ejected due to outlier detection. Defaults to 10% . Will eject at least one host regardless of the value if always_eject_one_host is enabled." |
| `always_eject_one_host` | false | "If enabled, at least one host is ejected regardless of the value of max_ejection_percent." |
| `enforcing_consecutive_5xx` | 100 | "The % chance that a host will be actually ejected when an outlier status is detected through consecutive 5xx. This setting can be used to disable ejection or to ramp it up slowly." |
| `enforcing_success_rate` | 100 | 同上句式 |
| `success_rate_minimum_hosts` | 5 | "The number of hosts in a cluster that must have enough request volume to detect success rate outliers." |
| `success_rate_request_volume` | 100 | "The minimum number of total requests that must be collected in one interval ... to include this host in success rate based outlier detection." |
| `success_rate_stdev_factor` | 1900（即 1.9） | "The ejection threshold is the difference between the mean success rate, and the product of this factor and the standard deviation of the mean success rate: mean - (stdev * success_rate_stdev_factor)." |
| `consecutive_gateway_failure` | 5 | "The number of consecutive gateway failures (502, 503, 504 status codes)" |
| `enforcing_consecutive_gateway_failure` | 0 | — |
| `split_external_local_origin_errors` | false | — |
| `consecutive_local_origin_failure` | 5 | "Parameter takes effect only when split_external_local_origin_errors is set to true." |
| `enforcing_consecutive_local_origin_failure` | 100 | — |
| `enforcing_local_origin_success_rate` | 100 | — |
| `failure_percentage_threshold` | 85 | "If the failure percentage of a given host is greater than or equal to this value, it will be ejected." |
| `enforcing_failure_percentage` / `_local_origin` | 0 / 0 | — |
| `failure_percentage_minimum_hosts` / `_request_volume` | 5 / 50 | — |
| `successful_active_health_check_uneject_host` | true | "a successful active health check unejects the host by default and considers it as healthy. Unejection also clears all the outlier detection counters." |

- 注意：任务里提到的 `consecutive_success` 在 `OutlierDetection` proto 里**没有**这个字段；Envoy 的「连续成功 N 次才恢复」是主动健康检查的 `healthy_threshold`（见 Q3），不是 outlier detection 的参数。
- 注意：`consecutive_gateway_failure` 默认 5 但 `enforcing_consecutive_gateway_failure` 默认 0 → 该检测**默认关闭**；`failure_percentage` 同理默认关闭。默认真正生效的只有 consecutive_5xx 与 success_rate。

### Q2. 熔断器状态机与默认值对比（pingora / failsafe-go / Resilience4j）

**结论**
- pingora-load-balancing **没有熔断器**：只有「连续 N 次主动探测翻转健康位」的二态模型，初始 healthy，没有 open 延迟、没有 half-open 限流、没有冷却加倍、没有摘除比例上限、也没有被动（流量）健康观测。
- failsafe-go 默认是**最激进的 count-based**：1 次失败即 open，open 60s，half-open 放行 1 个试探，1 次成功即 close。
- Resilience4j 默认是**最保守的 rate-based**：100 次窗口、至少 100 次调用、失败率 ≥50% 才 open，open 60s，half-open 放行 10 个。两者差了两个数量级，说明「默认值」在不同库里完全不具可比性，TGW 必须自己定。

**对比表（每行附来源）**

| 项目 | pingora-load-balancing | failsafe-go | Resilience4j |
|---|---|---|---|
| 状态模型 | 二态 healthy/unhealthy（无 OPEN/HALF_OPEN） | CLOSED / OPEN / HALF_OPEN | CLOSED / OPEN / HALF_OPEN（`OPEN`→`HALF_OPEN` 可自动或由调用触发） |
| 失败判定阈值 | 连续 `consecutive_failure` 次探测失败翻转，默认 1（`pingora-load-balancing/src/health_check.rs:96-97`、`:213-214`） | 默认 count-based：`failureThreshold: 1`，`failureThresholdingCapacity: 1`（`circuitbreaker/circuitbreakerbuilder.go:154-155`）；可选 `WithFailureThresholdRatio`、`WithFailureThresholdPeriod`、`WithFailureRateThreshold(rate, failureExecutionThreshold, period)`（`:45-68`） | 失败率阈值 `DEFAULT_FAILURE_RATE_THRESHOLD = 50`%（`.../CircuitBreakerConfig.java:43`） |
| 慢调用阈值 | 无 | 无（库本身没有 slow call 概念） | `DEFAULT_SLOW_CALL_RATE_THRESHOLD = 100`%，`DEFAULT_SLOW_CALL_DURATION_THRESHOLD = 60`s（`:44`、`:49`） |
| 滑动窗口类型/大小 | 无窗口（只有 consecutive counter，`health_check.rs:349-357`） | time-based 时窗口分 10 片（`circuitbreaker/circuitbreaker.go:60-62` "The window is divided into 10 time slices"）；count-based 无窗口 | `DEFAULT_SLIDING_WINDOW_TYPE = COUNT_BASED`，`DEFAULT_SLIDING_WINDOW_SIZE = 100`（`:52`、`:48`）；"If {@code slidingWindowSize} is 10 and {@code slidingWindowType} is TIME_BASED, the calls of the last 10 seconds are recorded"（`:616-618`） |
| OPEN 停留时长 | 无「时长」概念；unhealthy 直到下一次探测成功且达到 `consecutive_success`（`health_check.rs:62-66`） | `Delay: time.Minute`（`circuitbreakerbuilder.go:151`）；可 `WithDelayFunc` 按尝试次数计算、`WithRandomDelay`、`WithJitter`（`:70-91`） | `DEFAULT_WAIT_DURATION_IN_OPEN_STATE = 60`s（`CircuitBreakerConfig.java:45`）；"A custom interval function is useful if you need an exponential backoff algorithm."（`:492`）；`OpenState` 用 `getWaitIntervalFunctionInOpenState().apply(attempts)`（`internal/CircuitBreakerStateMachine.java:697-700`），每次 open `attempts + 1`（`:361-364`） |
| HALF-OPEN 放行数 | 无 | `permittedExecutions = capacity`，capacity 依次取 `successThresholdingCapacity` → `failureExecutionThreshold` → `failureThresholdingCapacity`（`circuitbreaker/circuitstates.go:114-127`）→ 默认 1 | `DEFAULT_PERMITTED_CALLS_IN_HALF_OPEN_STATE = 10`（`:46`）；`HalfOpenState` 用 `AtomicInteger(permittedNumberOfCallsInHalfOpenState)` 限流（`CircuitBreakerStateMachine.java:1088-1093`） |
| 最少调用数 | 不适用 | time-based：`ExecutionCount() >= failureExecutionThreshold` 才判定（`circuitstates.go:63`）；count-based 不设门槛 | `DEFAULT_MINIMUM_NUMBER_OF_CALLS = 100`（`:47`）；"If only 9 calls have been recorded, the CircuitBreaker will not transition to open, even if all 9 calls have failed."（`:611-613`） |
| 恢复条件 | 连续 `consecutive_success` 次探测成功，默认 1（`health_check.rs:96`、`:213`） | half-open 中 `SuccessCount >= successThreshold` 则 close，`FailureCount > successThresholdingCapacity - successThreshold` 则重新 open（`circuitstates.go:152-183`）；默认 "closes after a single success"（`circuitbreakerbuilder.go:137-138`） | half-open 中 `Result.hasExceededThresholds` → OPEN，`BELOW_THRESHOLDS` → CLOSED（`CircuitBreakerStateMachine.java:1188-1195`） |
| 异常分类 | 探测返回非 200 即失败（`health_check.rs:185-186` "If not set, any response with a `200 OK` is considered a successful check."） | "By default, any error is considered a failure"（`circuitbreakerbuilder.go:14`）；`policy/policy.go:67-77` `IsFailure`：无条件时 `err != nil`；"Fail by default if an error exists and was not checked by a condition" | `ignoreException` 不计失败也不计成功、`recordExceptions`（`CircuitBreakerConfig.java:848-878`，"Ignoring an exception has priority over recording an exception"） |
| 初始状态 | `healthy: true, // TODO: allow to start with unhealthy`（`health_check.rs:369`） | CLOSED（`circuitbreaker.go:47` "When a circuit breaker is in the ClosedState (default)"） | CLOSED；`DEFAULT_TRANSITION_TO_STATE_AFTER_WAIT_DURATION = State.OPEN`（`CircuitBreakerConfig.java:51`） |

**关键源码片段**

pingora `pingora-load-balancing/src/health_check.rs:62-66`：
```rust
/// This function defines how many *consecutive* checks should flip the health of a backend.
///
/// For example: with `success``: `true`: this function should return the
/// number of check need to flip from unhealthy to healthy.
fn health_threshold(&self, success: bool) -> usize;
```
`health_check.rs:381-403`（翻转逻辑：反向观测计数达到阈值才翻转，同向观测归零）：
```rust
pub fn observe_health(&self, health: bool, flip_threshold: usize) -> bool {
    let h = self.0.load();
    let mut flipped = false;
    if h.healthy != health {
        // opposite health observed, ready to increase the counter
        let mut new_health = (**h).clone();
        new_health.consecutive_counter += 1;
        if new_health.consecutive_counter >= flip_threshold {
            new_health.healthy = health;
            new_health.consecutive_counter = 0;
            flipped = true;
        }
        self.0.store(Arc::new(new_health));
    } else if h.consecutive_counter > 0 {
        // observing the same health as the current state.
        // reset the counter, if it is non-zero, because it is no longer consecutive
        ...
```
pingora 唯一的「指数退避」只用于 selector 重建，不是健康探测：`pingora-load-balancing/src/lib.rs:1485` `INITIAL_SELECTOR_REBUILD_BACKOFF = 10ms`、`:1487` `MAX_SELECTOR_REBUILD_BACKOFF = 1s`、`:1628` `backoff = (backoff * 2).min(MAX_SELECTOR_REBUILD_BACKOFF)`。

failsafe-go `circuitbreaker/circuitbreaker.go:45-53`："Circuit breakers have three states: closed, open, and half-open. When a circuit breaker is in the ClosedState (default), executions are allowed. If a configurable number of failures occur, optionally over some time period, the circuit breaker transitions to OpenState. In the OpenState a circuit breaker will fail executions with ErrOpen. After a configurable delay, the circuit breaker will transition to HalfOpenState. The delay can be fixed, computed via a DelayFunc, or randomized, and can be jittered to desynchronize the half-open probes of breakers that opened together. In the HalfOpenState a configurable number of trial executions will be allowed, after which the circuit breaker will transition to either ClosedState or OpenState depending on how many were successful."

failsafe-go `circuitbreaker/circuitstates.go:97-103`（OPEN 到期才放行）：
```go
func (s *openState[R]) tryAcquirePermit() bool {
	if s.breaker.clock.Now().Sub(s.startTime) >= s.delay {
		s.breaker.halfOpen()
		return s.breaker.tryAcquirePermit()
	}
	return false
}
```

Resilience4j `CircuitBreakerConfig.java:462-465`："Configures an interval function with a fixed wait duration which controls how long the CircuitBreaker should stay open, before it switches to half open. Default value is 60 seconds."；`:487-492`："The default interval function returns a fixed wait duration of 60 seconds. ... A custom interval function is useful if you need an exponential backoff algorithm."

### Q3. 主动健康检查的设计（pingora 框架 + Kong/Envoy 主动被动合并规则）

**结论**
- pingora 提供「主动探测 + 连续阈值翻转 + 并发探测 + 与选路解耦」的最小框架：探测结果只更新一个原子健康位，选路时通过 `accept` 回调把内部健康与调用方自己的「刚失败过」判断合并。
- Kong 的合并规则最直接可用：**被动负责下架，主动只在不健康时探测以便自动上架**；被动无法自动恢复。Envoy 的规则：主动成功一次即解除被动摘除并清零计数（可关）。
- 恢复探测频率应高于健康时频率（HAProxy fastinter/downinter、Envoy unhealthy_interval/edge interval、Kong healthy/unhealthy 两套 interval）。

**证据**

pingora（本地源码）：
- 探测接口与取消语义：`health_check.rs:45-52` "A health-check pass drops this future to cancel the check on shutdown, so an implementation must not rely on running to completion once polled."
- 默认参数：TCP `health_check.rs:91-103`（connect timeout 1s，`consecutive_success: 1`，`consecutive_failure: 1`）；HTTP `health_check.rs:196-225`（"connect timeout: 1 second / read timeout: 1 second / req: a GET to the `/` / consecutive_success: 1 / consecutive_failure: 1 / reuse_connection: false / validator: `None`, any 200 response is considered successful"）。
- 连接复用的取舍 `health_check.rs:173-179`："`false` will make sure that every health check goes through TCP (and TLS) handshakes. Established connections sometimes hide the issue of firewalls and L4 LB."
- 探测调度：`background.rs:93-127` `TaskSchedule { frequency, next }`，`finished_at` 令 `next = base + frequency`（固定频率）；`lib.rs:880-902` `HealthCheckService { health_check_frequency: Option<Duration> /* None = run once */, parallel_health_check: false }`。
- 并发探测：`lib.rs:452-454` "Run one active health-check pass over the union of all registered views. When `parallel` is true, all targets are checked concurrently."；`lib.rs:510-518` JoinSet 逐个 join："One backend's check panicking should not abort the checks for every other backend."；串行路径 `lib.rs:519-525`。**没有**退避、限速或并发上限（并发 = 全部目标）。
- 探测结果如何进入选路：`lib.rs:464-481` `check_and_report`：`let healthy = errored.is_none(); let flipped = health.observe_health(healthy, check.health_threshold(healthy)); if flipped { check.health_status_change(...); warn!("... becomes unhealthy, {error}") }`。
- 就绪 = 手动启用 && 健康：`lib.rs:537-547` `fn ready(&self) -> bool { self.enabled.load(Relaxed) && self.health.ready() }`；手动开关 `lib.rs:802` `set_enable`。
- 主动 + 被动合并点：`lib.rs:1055-1074` `select_with(key, max_iterations, accept)`，"The `accept` function takes two inputs, the backend being selected and the internal health of that backend. The function can do things like ignoring the internal health checks or skipping this backend because it failed before."；`selection/mod.rs:44-46` "The first item in the iter is the first choice backend. The user should continue to iterate over it if the first backend cannot be used due to its health or other reasons."（即：失败转移 = 继续迭代下一个候选）。

Kong（https://docs.konghq.com/gateway/latest/how-kong-works/health-checks/）：
- 两种检查："Kong supports two kinds of health checks, which can be used separately or in conjunction: active checks, where a specific HTTP or HTTPS endpoint in the target is periodically requested ...; passive checks (also known as circuit breakers), where Kong analyzes the ongoing traffic being proxied and determines the health of targets based on their behavior responding to requests."
- 计数器规则："If the returned status code is one configured as "healthy", it will increment the "Successes" counter for the target and clear all its other counters; If it fails to connect, it will increment the "TCP failures" counter for the target and clear the "Successes" counter; If it times out, it will increment the "timeouts" counter ...; If the returned status code is one configured as "unhealthy", it will increment the "HTTP failures" counter ... If any of the "TCP failures", "HTTP failures" or "timeouts" counters reaches their configured threshold, the target will be marked as unhealthy. If the "Successes" counter reaches its configured threshold, the target will be marked as healthy."
- 默认全关："All counter thresholds and intervals in `healthchecks` are zero by default, meaning that health checks are completely disabled by default in newly created upstreams."
- 状态码集合（示例 JSON）：active unhealthy `http_statuses: [429, 404, 500, 501, 502, 503, 504, 505]`；passive unhealthy `http_statuses: [429, 500, 503]`；passive healthy 为 2xx/3xx 全集；active `timeout: 1`（秒）、`http_path: "/"`、`concurrency: 10`。
- 主动探测两套间隔："The periodicity of active health checks can be configured separately for when a target is healthy or unhealthy. If the `interval` value for either is set to zero, the checking is disabled at the corresponding scenario."
- 被动不能自动恢复："Passive health checks have the advantage of not producing extra traffic, but they are unable to automatically mark a target as healthy again: the "circuit is broken", and the target needs to be re-enabled again by the system administrator."
- **合并规则**："It is possible to combine the two modes. For example, one can enable passive health checks to monitor the target health based solely on its traffic, and only use active health checks while the target is unhealthy, in order to re-enable it automatically."
- 上游级保护："If an upstream is unhealthy (the available capacity % is less than the configured threshold), Kong will respond to requests to the upstream with `503 Service Unavailable`."（`healthchecks.threshold`）。

Envoy 主动健康检查（https://www.envoyproxy.io/docs/envoy/latest/api-v3/config/core/v3/health_check.proto.html，页面版本 1.29.0-dev）：
- `timeout`/`interval`/`unhealthy_threshold`/`healthy_threshold` 均为 REQUIRED（无默认值）。
- `unhealthy_threshold`："The number of unhealthy health checks required before a host is marked unhealthy. Note that for `http` health checking if a host responds with a code not in expected_statuses or retriable_statuses, this threshold is ignored and the host is considered immediately unhealthy."
- `healthy_threshold`："The number of healthy health checks required before a host is marked healthy. Note that during startup, only a single successful health check is required to mark a host healthy."
- `no_traffic_interval`："The default value for "no traffic interval" is 60 seconds."；`unhealthy_interval`："The default value for "unhealthy interval" is the same as "interval"."；`unhealthy_edge_interval`（刚被标记不健康后的第一次检查）/"healthy_edge_interval"（刚恢复后的第一次检查）同理默认等于对应 interval。
- `initial_jitter`/`interval_jitter`/`interval_jitter_percent`（探测间隔抖动）；`reuse_connection` "Default is true."；`expected_statuses` "If provided, replaces default 200-only policy"；`retriable_statuses` "will count towards the configured unhealthy_threshold, but will not result in the host being considered immediately unhealthy."
- 无主动检查时全部视为健康（https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/upstream/load_balancing/load_balancers）："if no active health checking policy is configured for a cluster, all upstream cluster members are considered healthy"。

### Q4. 错误分类：哪些触发摘除/转移，哪些不触发

**结论**
- 共识：**连接失败 / 握手失败 / 超时 / 响应不可解析** 永远算上游失败；**5xx** 算上游失败（nginx 需显式列出）；**调用方导致的 4xx**（400/404/422 等）不算上游失败、不应重试同一上游；**429** 是「配额/限流」类，各家处理不一致（nginx 默认不算、Kong 被动算、HAProxy 可配但警告）；**客户端取消**不是上游失败。
- 对 LLM 网关的特殊点（厂商语义，各家代理文档没覆盖）：**401/403（Key 失效/无权限）** 应视为该 Key 的硬失败（下架 + 不重试同 Key，但可转移同组其他 Key）；**内容安全拦截**是调用方请求导致，不计入上游健康。

**证据**

nginx（https://nginx.org/en/docs/http/ngx_http_proxy_module.html）：
- 语法 `proxy_next_upstream error | timeout | denied | invalid_header | http_500 | http_502 | http_503 | http_504 | http_403 | http_404 | http_429 | non_idempotent | off ...;` 默认 `proxy_next_upstream error timeout;`
- "The directive also defines what is considered an unsuccessful attempt of communication with a server. The cases of `error`, `timeout`, `denied` and `invalid_header` are always considered unsuccessful attempts, even if they are not specified in the directive. The cases of `http_500`, `http_502`, `http_503`, `http_504`, and `http_429` are considered unsuccessful attempts only if they are specified in the directive. The cases of `http_403` and `http_404` are never considered unsuccessful attempts."
- `error`："an error occurred while establishing a connection with the server, passing a request to it, or reading the response header;"；`timeout`："a timeout has occurred while establishing a connection with the server, passing a request to it, or reading the response header;"；`invalid_header`："a server returned an empty or invalid response;"

HAProxy 3.0：
- `observe layer7`："Valid status codes include 100 to 499, 501 and 505."（即 500/502/503/504 等算观察失败）
- `http-fail-codes`："The default range for failures is 500 to 599 except 501 and 505 which can be triggered by clients, and normally indicate a failure from the server to process the request."；`http-err-codes`："The default range for errors is 400 to 499"。
- `http-check expect`："By default, "option httpchk" considers that response statuses 2xx and 3xx are valid, and that others are invalid."
- `retry-on` 可配状态：401, 403, 404, 408, 425, 429, 500, 501, 502, 503, 504，以及 `all-retryable-errors` = conn-failure, empty-response, junk-response, response-timeout, 0rtt-rejected, 500, 502, 503, 504；默认仅 `conn-failure`。

Envoy：
- "By default outlier detection understands only HTTP status codes. Responses' status codes 5xx are threated as errors and any other codes are treated as success."（outlier 页 Error Mapping 一节）
- `consecutive_gateway_failure` 只看 "502, 503 or 504 status code and local origin failures, such as timeout, TCP reset etc."
- 主动探测：非 `expected_statuses` 的响应 → 立即不健康（health_check.proto）。

AWS Builder's Library（https://aws.amazon.com/builders-library/timeouts-retries-and-backoff-with-jitter/）：
- "HTTP provides a clear distinction between _client_ and _server_ errors. It indicates that client errors should not be retried with the same request because they aren't going to succeed later, while server errors may succeed on subsequent tries."

Google SRE《Addressing Cascading Failures》（https://sre.google/sre-book/addressing-cascading-failures/）：
- "Use clear response codes and consider how different failure modes should be handled. For example, separate retriable and nonretriable error conditions. Don't retry permanent errors or malformed requests in a client, because neither will ever succeed. Return a specific status when overloaded so that clients and other layers back off and do not retry."

熔断库侧：
- failsafe-go `circuitbreaker/circuitbreakerbuilder.go:14`："By default, any error is considered a failure"；`policy/policy.go:67-77` 默认 `err != nil` 即失败 → **库不会替你分类，TGW 必须自己写 HandleIf/AbortIf**。
- Resilience4j `CircuitBreakerConfig.java:848-878`：`ignoreException` "neither count as a failure nor success"；`recordExceptions` "Ignoring an exception has priority over recording an exception"。

### Q5. 重试设计（budget / 指数退避 + jitter / 幂等 / 放大）

**结论**
- 重试只对「瞬时、可重试」错误做，且**在字节已经发给客户端之前**才允许转移（nginx/HAProxy 都有这条硬约束）；幂等性：POST 默认不重试（nginx `non_idempotent`，HAProxy 默认只重试 conn-failure）；放大控制：单层重试 + 每请求 ≤3 次 + 全局 retry budget（Google 10%、failsafe-go 20%/min 3、Envoy 推荐 retry budget）+ 指数退避 + jitter。

**证据**

重试预算与放大：
- Google SRE《Handling Overload》（https://sre.google/sre-book/handling-overload/）："First, we implement a _per-request retry budget_ of up to three attempts. If a request has already failed three times, we let the failure bubble up to the caller." / "Secondly, we implement a _per-client retry budget_. Each client keeps track of the ratio of requests that correspond to retries. A request will only be retried as long as this ratio is below 10%." / "layering on the per-client retry budget (a 10% retry ratio) reduces the growth to just 1.1x in the general case"；"requests should only be retried at the layer immediately above the layer that is rejecting them"。
- 《Addressing Cascading Failures》："if the backend, frontend, and JavaScript layers all issue 3 retries (4 attempts), then a single user action may create 64 attempts (4^3) on the database."；"Consider having a server-wide retry budget. For example, only allow 60 retries per minute in a process, and if the retry budget is exceeded, don't retry; just fail the request."；"Always use randomized exponential backoff when scheduling retries."；"Limit retries per request. Don't retry a given request indefinitely."
- AWS："Consider a system where the customer's call causes a five-deep stack of service calls. ... three retries at each layer ... the load on the database will increase 243x" / "our best practice is to retry at a single point in the stack." / "We have found that we can mitigate this risk by limiting retries locally using a token bucket." / "We avoid this amplification by retrying only when we observe that the dependency is healthy."
- Envoy circuit breaking（https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/upstream/circuit_breaking）："Cluster maximum active retries: ... In general we recommend using retry budgets; however, if static circuit breaking is preferred it should aggressively circuit break retries. This is so that retries for sporadic failures are allowed, but the overall retry volume cannot explode and cause large scale cascading failure."
- failsafe-go `budget/budget.go:70-82`："New returns a new budget with a default maxRate of .2 and minConcurrency of 3."；`:120-129` `TryAcquirePermit` 在 `budgeted >= minConcurrency && Rate() > maxRate` 时拒绝；`retrypolicy/retry.go:146-147` "When the retryBudget is exceeded, retries will stop with budget.ErrExceeded"；`retrypolicy/retryexecutor.go:84-88` 每次重试前 `TryAcquirePermit`。

指数退避 + jitter：
- AWS："The most common pattern is an _exponential backoff,_ where the wait time is increased exponentially after every attempt. ... implementations typically cap their backoff to a maximum value. This is called, predictably, _capped exponential backoff._" / "If all the failed calls back off to the same time, they cause contention or overload again when they are retried. Our solution is jitter. Jitter adds some amount of randomness to the backoff to spread the retries around in time." / "When building systems, we consider adding some jitter to all timers, periodic jobs, and other delayed work."
- Google SRE："If retries aren't randomly distributed over the retry window, a small perturbation (e.g., a network blip) can cause retry ripples to schedule at the same time, which can then amplify themselves"
- failsafe-go `retrypolicy/retry.go:117-119` `WithBackoff(delay, maxDelay)` "exponentially backing off to the maxDelay and multiplying consecutive delays by a factor of 2"；`:129-144` jitter/jitterFactor（"If no delays are configured, this setting is ignored."）；实现 `retrypolicy/retryexecutor.go:144-159`（`lastDelay * delayFactor` 封顶 `maxDelay`）、`:138` `util.ApplyJitter`；`internal/util/util.go:155-172`（± jitter / × (1 ± jitterFactor)）。
- Resilience4j（https://resilience4j.readme.io/docs/retry，页面版本 2.2.0）：`maxAttempts` 默认 3（"including the initial call as the first attempt"）、`waitDuration` 500ms 固定、`intervalFunction` 可换 `ofExponentialBackoff()` / `ofRandomized()`、`retryExceptionPredicate` 默认 `throwable -> true`、`retryOnResultPredicate` 默认 `result -> false`、`ignoreExceptions` 不重试。本地 `README.adoc:45-47`："3 retry attempts and a fixed time interval between retries of 500ms"。
- Envoy（https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/http/http_routing）："The intervals between retries are decided either by an exponential backoff algorithm (the default)" / "All retries are contained within the overall request timeout." / FAQ 推荐（https://www.envoyproxy.io/docs/envoy/latest/faq/load_balancing/transient_failures）：`"num_retries": 1`、`retry_host_predicate: previous_hosts`（"choose a different host than the host where previous request has failed, because typically failures on that same host are likely to continue for some time"）、`max_retries: 10`。

幂等与「流已开始」：
- nginx："One should bear in mind that passing a request to the next server is only possible if nothing has been sent to a client yet. That is, if an error or timeout occurs in the middle of the transferring of a response, fixing this is impossible."；`non_idempotent`："normally, requests with a non-idempotent method (`POST`, `LOCK`, `PATCH`) are not passed to the next server if a request has been sent to an upstream server (1.9.13); enabling this option explicitly allows retrying such requests"；`proxy_request_buffering off`："the request cannot be passed to the next server if nginx already started sending the request body."；`proxy_next_upstream_tries`/`_timeout` 默认 0（不限）。
- HAProxy `retry-on`："conn-failure: retry when the connection or the SSL handshake failed and the request could not be sent. This is the default."；"you have to make sure the application has a replay protection mechanism built in ... or it is very dangerous to use any retry-on value beside "conn-failure" and "none""；"most causes of failures are the requests themselves and that retrying a request causing a server to misbehave will often make the situation even worse"；`retries`："In order to avoid immediate reconnections to a server which is restarting, a turn-around timer of min("timeout connect", one second) is applied before a retry occurs on the same server."；action `disable-l7-retry`："This can be useful for example to make sure POST requests aren't retried on failure."
- AWS："our view is that APIs with side effects aren't safe to retry unless they provide idempotency. ... Read-only APIs are typically idempotent, while resource creation APIs may not be."

### Q6. 防抖与惊群（half-open 限流 / slow start / 连续 N 次成功 / 冷却上限与指数增长）

**结论**
- 防抖 = 「连续 N 次」阈值（而非单次）+ 恢复阈值与摘除阈值不对称（HAProxy fall 3 / rise 2）+ 探测间隔抖动（HAProxy spread-checks、Envoy interval_jitter）。
- 惊群 = half-open 只放少量试探（resilience4j 10、failsafe-go capacity、Envoy `always_eject_one_host` 反向保护）+ 冷却时长加 jitter（failsafe-go lockstep 原话、Envoy `max_ejection_time_jitter`）+ slow start 线性放量（HAProxy slowstart、Envoy SlowStartConfig）。
- 指数冷却 + 上限：Envoy `base_ejection_time × 连续摘除次数` 封顶 `max_ejection_time`，并在健康期间按 interval 递减倍数；Resilience4j 用 `attempts` 驱动的 `IntervalFunction`。

**证据**
- half-open 限流：Resilience4j `CircuitBreakerStateMachine.java:1081` `private final AtomicInteger permittedNumberOfCalls;`；failsafe-go `circuitstates.go:111` `permittedExecutions uint`，`:182` `s.permittedExecutions++`（每次释放许可）。
- 冷却 jitter 的动机：failsafe-go `circuitbreakerbuilder.go:82-83` "Jittering the delay prevents multiple circuit breakers that open at the same time from transitioning to HalfOpenState in lockstep and re-probing an unhealthy dependency together."；`circuitbreaker.go:50-51` "can be jittered to desynchronize the half-open probes of breakers that opened together"；Envoy `max_ejection_time_jitter` "in order to prevent a 'thundering herd' effect"。
- 指数冷却：Envoy 摘除算法第 3 步（Q1 引文）；Resilience4j `transitionToOpenState` `attempts + 1`（`CircuitBreakerStateMachine.java:361-364`）+ `OpenState(attempts)` 用 `getWaitIntervalFunctionInOpenState().apply(attempts)`（`:697-700`）。
- 连续 N 次成功才恢复：pingora `health_threshold(success: true)`（`health_check.rs:62-66`）；HAProxy `rise` 默认 2、`fall` 默认 3；Envoy `healthy_threshold`（REQUIRED，启动时只需 1 次）。
- slow start：HAProxy `slowstart`（Q1 引文，linear 0→100%）；nginx `slow_start`（商业版）；Envoy load balancers 页 "Slow start via SlowStartConfig, allowing new or recovered endpoints to ramp up traffic gradually."；Google SRE《Addressing Cascading Failures》"When adding load to a cluster, slowly increase the load. The initially small request rate warms up the cache; once the cache is warm, more traffic can be added." 与 "Reducing load enough so that the crashing stops. Consider being aggressive here—if the entire service is crash-looping, only allow, say, 1% of the traffic through. ... Gradually ramping up the load."
- 探测间隔抖动：HAProxy `spread-checks` "A value between 2 and 5 seems to show good results."；Envoy `initial_jitter` "Envoy will start health checking after for a random time in ms between 0 and initial_jitter."
- 恢复后立即被打回的防护：Envoy 主动探测 "If your active health check is not validating data plane traffic then in situations where active health checking passes but the traffic is failing, the endpoint will be uneject prematurely."（即探测必须验证真实业务路径）。
- 过渡态更快探测：HAProxy fastinter/downinter 状态表（Q1 引文）；Envoy `unhealthy_edge_interval`/`healthy_edge_interval`。

### Q7. 默认值参考表（项目 | 参数 | 默认值 | 来源）

| 项目 | 参数 | 默认值 | 来源 |
|---|---|---|---|
| nginx | `max_fails` | 1（0 = 不计数） | https://nginx.org/en/docs/http/ngx_http_upstream_module.html |
| nginx | `fail_timeout` | 10s（既是统计窗口也是摘除时长） | 同上 |
| nginx | `slow_start` | 0（禁用；仅商业订阅） | 同上 |
| nginx | `max_conns` | 0（不限） | 同上 |
| nginx | `proxy_next_upstream` | `error timeout` | https://nginx.org/en/docs/http/ngx_http_proxy_module.html |
| nginx | `proxy_next_upstream_tries` / `proxy_next_upstream_timeout` | 0 / 0（不限） | 同上 |
| nginx | `proxy_connect_timeout` / `proxy_read_timeout` | 60s / 60s | 同上 |
| HAProxy | `fall` / `rise` | 3 / 2 | https://docs.haproxy.org/3.0/configuration.html |
| HAProxy | `inter` | 2000ms（兼作 check 超时） | 同上 |
| HAProxy | `observe layer7` + `error-limit` | 10 次连续错误 | 同上 |
| HAProxy | `on-error` | `fail-check` | 同上 |
| HAProxy | `retry-on` | `conn-failure` | 同上 |
| HAProxy | `retries` | **unverified**（文档抓取文本未含数值） | 同上 |
| HAProxy | `spread-checks` | 0（建议 2–5） | 同上 |
| HAProxy | `http-check expect` 有效状态 | 2xx/3xx | 同上 |
| HAProxy | `http-fail-codes` | 500–599（除 501/505） | 同上 |
| Envoy | `consecutive_5xx` | 5 | https://www.envoyproxy.io/docs/envoy/latest/api-v3/config/cluster/v3/outlier_detection.proto.html |
| Envoy | `interval` | 10s | 同上 |
| Envoy | `base_ejection_time` / `max_ejection_time` / `max_ejection_time_jitter` | 30s / 300s / 0s | 同上 |
| Envoy | `max_ejection_percent` / `always_eject_one_host` | 10% / false | 同上 |
| Envoy | `enforcing_consecutive_5xx` / `enforcing_success_rate` | 100 / 100 | 同上 |
| Envoy | `success_rate_minimum_hosts` / `_request_volume` / `_stdev_factor` | 5 / 100 / 1900 | 同上 |
| Envoy | `consecutive_gateway_failure` / `enforcing_…` | 5 / 0（默认关闭） | 同上 |
| Envoy | `split_external_local_origin_errors` | false | 同上 |
| Envoy | `consecutive_local_origin_failure` / `enforcing_…` | 5 / 100 | 同上 |
| Envoy | `failure_percentage_threshold` / `_minimum_hosts` / `_request_volume` / `enforcing_…` | 85 / 5 / 50 / 0（默认关闭） | 同上 |
| Envoy | `successful_active_health_check_uneject_host` | true | 同上 |
| Envoy | HealthCheck `timeout` / `interval` / `unhealthy_threshold` / `healthy_threshold` | REQUIRED（无默认） | https://www.envoyproxy.io/docs/envoy/latest/api-v3/config/core/v3/health_check.proto.html |
| Envoy | `no_traffic_interval` | 60s | 同上 |
| Envoy | `unhealthy_interval` / `unhealthy_edge_interval` / `healthy_edge_interval` | = `interval` | 同上 |
| Envoy | `reuse_connection` | true | 同上 |
| Envoy | `expected_statuses` | 仅 200 | 同上 |
| Envoy | Circuit breaker `max_connections` | 1024（"modest default values, e.g. 1024 connections per cluster"） | https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/upstream/circuit_breaking |
| Envoy | RetryPolicy 字段默认（`num_retries`、`retry_on`、backoff 25ms/250ms、retry_budget 20%/3） | **unverified**（route_components.proto 页抓取失败） | — |
| Kong | 所有 `healthchecks.*` 阈值与 interval | 0（全禁用） | https://docs.konghq.com/gateway/latest/how-kong-works/health-checks/ |
| Kong | active `timeout` / `http_path` / `concurrency` | 1s / `/` / 10 | 同上 |
| Kong | active unhealthy `http_statuses` | 429, 404, 500, 501, 502, 503, 504, 505 | 同上 |
| Kong | passive unhealthy `http_statuses` | 429, 500, 503 | 同上 |
| pingora | TCP/HTTP 探测超时 | connect 1s / read 1s | `pingora-load-balancing/src/health_check.rs:94`、`:210-211` |
| pingora | `consecutive_success` / `consecutive_failure` | 1 / 1 | `health_check.rs:96-97`、`:213-214` |
| pingora | `reuse_connection` | false | `health_check.rs:217` |
| pingora | 成功判定 | 任意 200 | `health_check.rs:185-186` |
| pingora | 初始健康 | true | `health_check.rs:369` |
| pingora | `health_check_frequency` | None（只跑一次） | `pingora-load-balancing/src/lib.rs:885`、`:898` |
| pingora | `parallel_health_check` | false | `lib.rs:887`、`:899` |
| failsafe-go | 熔断 `Delay`（OPEN 时长） | 1 minute | `circuitbreaker/circuitbreakerbuilder.go:151` |
| failsafe-go | `failureThreshold` / `failureThresholdingCapacity` | 1 / 1 | `circuitbreakerbuilder.go:154-155` |
| failsafe-go | successThreshold | 0 → 即 1 次成功 close | `circuitbreakerbuilder.go:137-138` |
| failsafe-go | time-based 窗口分片 | 10 | `circuitbreaker/circuitbreaker.go:60-62` |
| failsafe-go | 重试 `maxRetries` | 2（共 3 次尝试），无延迟 | `retrypolicy/retry.go:14`、`:67-69`、`:196-199` |
| failsafe-go | 退避倍数 | 2 | `retrypolicy/retry.go:287-289` |
| failsafe-go | Budget `maxRate` / `minConcurrency` | 0.2 / 3 | `budget/budget.go:70-82` |
| Resilience4j | `failureRateThreshold` | 50% | `resilience4j-circuitbreaker/src/main/java/io/github/resilience4j/circuitbreaker/CircuitBreakerConfig.java:43` |
| Resilience4j | `slowCallRateThreshold` / `slowCallDurationThreshold` | 100% / 60s | `CircuitBreakerConfig.java:44`、`:49` |
| Resilience4j | `waitDurationInOpenState` | 60s | `CircuitBreakerConfig.java:45` |
| Resilience4j | `permittedNumberOfCallsInHalfOpenState` | 10 | `CircuitBreakerConfig.java:46` |
| Resilience4j | `minimumNumberOfCalls` / `slidingWindowSize` / `slidingWindowType` | 100 / 100 / COUNT_BASED | `CircuitBreakerConfig.java:47-48`、`:52` |
| Resilience4j | `maxWaitDurationInHalfOpenState` | 0 | `CircuitBreakerConfig.java:50` |
| Resilience4j | Retry `maxAttempts` / `waitDuration` | 3 / 500ms | https://resilience4j.readme.io/docs/retry ；`README.adoc:45-47` |
| Google SRE | 每请求重试 / 每客户端重试比 | 3 次 / 10% | https://sre.google/sre-book/handling-overload/ |
| Google SRE | 退避 | randomized exponential backoff | https://sre.google/sre-book/addressing-cascading-failures/ |

### Q8. 对 TGW 的结论（技术中立，面向「LLM 上游 + 流式响应 + 单机本地程序」）

每条附来源；标注「TGW 自定」的是文档没有直接覆盖、需要 spec 决策的点。

1. **错误分类先于一切**（Q4）：TGW 必须自己维护分类表，熔断/重试库默认「任何 error 都算失败」（failsafe-go `circuitbreakerbuilder.go:14`、Resilience4j `retryExceptionPredicate -> true`）。
   - 计入上游健康 + 允许同组转移：连接失败、TLS/DNS 失败、首字节前超时、5xx（500/502/503/504）、响应不可解析。来源：nginx `error`/`timeout` 恒算失败；HAProxy `http-fail-codes`；Envoy 5xx。
   - 不计入上游健康、不重试、直接回给调用方：调用方导致的 4xx（400 参数错误、404 模型不存在、413/422/context 超长）、内容安全拦截、客户端主动取消。来源：AWS "client errors should not be retried"；SRE "Don't retry permanent errors or malformed requests"；nginx "http_403 and http_404 are never considered unsuccessful"。
   - 429（配额/限流）：**计入「暂时不可用」并转移到同组其他 Key，但不是「不健康」**——按厂商返回的 reset 时间做「窗口期下架」，到期自动上架。来源：Kong passive unhealthy 含 429；nginx `http_429` 需显式配置才算不成功（说明业界把它当可选项）；HAProxy `retry-on 429` 可配但有放大警告。TGW 自定：窗口下架与故障下架分开计数。
   - 401/403（Key 失效/无权限）：**TGW 自定**为该 Key 的硬失败（下架、不重试同 Key、可转移同组），并把厂商错误文案透传到看板。旁证：HAProxy `retry-on` 允许 401/403 作为状态码；Kong passive healthy 只认 2xx/3xx。
2. **被动为主、主动为辅，主动只在不健康时探测**（Q3）：Kong 原文 "only use active health checks while the target is unhealthy, in order to re-enable it automatically"。TGW 单机、上游是厂商 API，常态主动探测会白耗配额，所以：健康时靠真实流量观测；下架后启动低频探测（频率高于健康态，HAProxy fastinter/downinter、Envoy unhealthy_interval）。
3. **连续阈值 + 不对称恢复**（Q6）：摘除需连续 N 次失败（pingora `health_threshold`、HAProxy fall 3、Envoy consecutive_5xx 5）；恢复需连续 M 次成功且 M ≥ 摘除阈值的谨慎度（HAProxy rise 2；pingora 同一接口可对 success/failure 给不同阈值）。默认 1/1（pingora、failsafe-go）对流式 LLM 这种长请求太敏感。
4. **首次失败后短冷却，连续失败则冷却翻倍并设上限**（Q1/Q2）：Envoy `base_ejection_time × 连续摘除次数` 封顶 `max_ejection_time`（30s→300s）；Resilience4j `attempts` 驱动的 `IntervalFunction`（"useful if you need an exponential backoff algorithm"）；failsafe-go `WithDelayFunc`。pingora 没有这个机制，TGW 要自己做。
5. **冷却时间加 jitter，恢复初期只放少量请求**（Q6）：failsafe-go "prevents multiple circuit breakers that open at the same time from transitioning to HalfOpenState in lockstep"；Envoy `max_ejection_time_jitter`；half-open 限流（Resilience4j 10、failsafe-go capacity）；HAProxy slowstart linear 0→100%（且 "only applies when a server has been previously seen as failed"）。TGW 可用「恢复后前 K 个请求作为试探，失败则回到冷却并继续翻倍」。
6. **已经开始输出的流不重试**（Q5）：nginx "passing a request to the next server is only possible if nothing has been sent to a client yet ... if an error or timeout occurs in the middle of the transferring of a response, fixing this is impossible."；TGW 规则：**首字节（第一个 SSE chunk）已转发给调用方 → 只能中止并报错，不转移**；首字节前失败 → 可转移同组。
7. **重试 = 转移到不同上游，不是原地重试**（Q5）：Envoy FAQ `retry_host_predicate: previous_hosts`（"failures on that same host are likely to continue for some time"）；HAProxy 同服务器重试前 "a turn-around timer of min("timeout connect", one second)"；AWS "retrying only when we observe that the dependency is healthy"。LLM 的 chat/completions 是 POST，HTTP 语义上非幂等（nginx `non_idempotent`、HAProxy `disable-l7-retry`），所以 TGW 只在「请求体尚未完整发出或上游未返回任何字节」时转移，并把「请求已发出但上游断开」视为不可转移（HAProxy conn-failure 定义 "the request could not be sent"）。
8. **重试预算与放大**（Q5）：每请求 ≤3 次尝试（Google、Resilience4j、failsafe-go 都是这个量级）；全局 retry budget 10–20%（Google 10%、failsafe-go 20%/min 3）；只在一层重试（AWS "retry at a single point in the stack"）——TGW 作为网关就是那一层，调用方（coding agent）自身的重试要靠返回明确的不可重试错误码来抑制（SRE "Return a specific status when overloaded"）。
9. **摘除比例保护 + 全摘兜底**（Q1）：Envoy `max_ejection_percent` 10% + `always_eject_one_host`；Kong 上游容量低于阈值直接 503；nginx 单机豁免；HAProxy/nginx `backup`。TGW 组内通常只有 2–5 个 Key，10% 比例没意义 → **TGW 自定**：按「至少保留 1 个可用」而不是百分比，当组内全部下架时按 Kong 做法（返回 503 并保留探测）或按 nginx 做法（全部下架时忽略健康位、放行最后一个）二选一，spec 需明确。
10. **超时值取下游延迟分位数**（Q5，AWS）："we choose an acceptable rate of false timeouts (such as 0.1%). Then, we look at the corresponding latency percentile on the downstream service (p99.9 in this example)"；流式响应的超时应是「首字节超时」+「相邻 chunk 间空闲超时」（nginx `proxy_read_timeout` "set only between two successive read operations, not for the transmission of the whole response"）。
11. **探测间隔加 jitter、不要齐步走**（Q6）：HAProxy `spread-checks` 2–5%；Envoy `initial_jitter`；AWS "adding some jitter to all timers, periodic jobs"。
12. **优雅下架入口**（Q1）：HAProxy `disable-on-404` / agent `drain`；pingora `set_enable` 手动开关与健康位分离（`lib.rs:537-547` ready = enabled && healthy）→ TGW 看板的手动「禁用」应与健康状态正交，恢复时不清除用户的手动禁用。

---

## 二、未核实项

- HAProxy `retries` 指令的数值默认：3.0 手册抓取文本只含描述段，未拿到默认数字。
- Envoy `RetryPolicy` 字段默认（`num_retries`、`retry_on` 默认集合、`per_try_timeout`、backoff `base_interval`/`max_interval`、`retry_budget` 百分比与 `min_retries_concurrency`）：`route_components.proto` 页面抓取失败（-500），只拿到 FAQ 的推荐值与 http_routing 的定性描述。
- Envoy panic threshold 默认值：只在 outlier 页看到 "unless the load balancer is in a panic scenario"，未抓到数值。
- Envoy `SlowStartConfig` 的 `window`/`aggression` 默认值：只在 load balancers 页看到一句提及。
- Kong Admin API 中各 `healthchecks.*` 字段的取值范围/上限：只拿到 how-kong-works 页的示例（全 0 = 禁用）。
- AWS《Exponential Backoff and Jitter》架构博客（jitter 具体算法 full jitter / equal jitter / decorrelated jitter）：未抓取，本文只引 Builder's Library 正文。
- 任务提到的 Envoy `consecutive_success`：在 `OutlierDetection` proto 中不存在；对应能力是主动检查的 `healthy_threshold`，已按此记录。
- nginx `slow_start` 商业版独占：依据 upstream 模块文档的 "commercial subscription only" 标注；未另找第三方证据。
- pingora 被动健康：本地稀疏克隆中未发现任何基于流量的健康观测代码，结论「无被动健康」基于对 `health_check.rs`/`lib.rs`/`selection/`/`background.rs` 的阅读；未克隆的 crate（如 `pingora-proxy`）是否提供不在此范围。
- resilience4j `CircuitBreakerConfig.java:584-602`（permitted calls "Default size is 10"）、`:848-878`（ignore/record Exceptions）、`:915-939`（automatic transition 开关）、`CircuitBreakerStateMachine.java:739-755`（到期转 half-open）：行号来自本次调研首轮阅读，上下文压缩后未逐行复读；常量默认值已在 `:43-64` 复读确认。

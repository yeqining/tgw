# deep-05 限流算法、窗口语义、预扣与后计、429 惯例、时钟与重启、实现盘点

- 调研日期：2026-12-05
- 角度：TGW 需求 R4「窗口阈值与限流」（上游阈值到量即下架、窗口重置自动上架；对外 Key 到量即拒绝；每个阈值可单独选择三种窗口语义之一：首次调用起固定窗口 / 滑动窗口 / 日历对齐）与 R6「上游限额信号」的算法层依据。本文回答七个必答问题：算法对照、三种窗口语义的实现与坑、预扣 vs 后计、超限惯例（429 / Retry-After）、重启/时钟回拨/跨时区/多实例、成熟实现盘点、TGW 的计数方案结论。
- 证据规则：本地源码只读（`d:/code/TGW/.research-scratch/repos/`，commit 见 `MANIFEST.txt`），引用给出「相对路径：行号」与关键片段；文档类来源给出 URL 与原文引用。未打开原文的标 unverified。OpenAI / Anthropic / LiteLLM / MiniMax 的事实转引自同目录已核实笔记 `sweep-09-vendor-quota.md`、`sweep-04-litellm.md`（这两份笔记当时实际打开过页面），本次未重新打开。
- 工具备注：WebFetch 因安全分类器不可用而失败，统一用 webReader；`pkg.go.dev/time` 需 `return_format: markdown` 才能读取；redis.io 的 `index.html.md` 变体时好时坏，`commands/incr/`、`commands/time/` 普通页可读；Cloudflare 博客的正确 URL 是 `https://blog.cloudflare.com/counting-things-a-lot-of-different-things`（旧 slug `counting-things-a-million-times-per-second` 在 reader 里反复 500，web.archive.org 也不可达）；第三方 LICENSE / README 通过 `raw.githubusercontent.com` 读取（非 GitHub REST API）。
- 本地源码 commit：apisix `eb836dbf`；failsafe-go `8a42d572`；higress `e41d82d2`；ratelimit(lyft) `0060f4cc`；redis-rate `8eadf45e`；resilience4j `aa9aacb8`。

需求分组：R4 窗口阈值与限流；R6 上游限额信号；R7 可观测与管理面。

---

## 一、算法对照表

来源代号（下表每个单元格后的方括号）：
- [CF] Cloudflare《How we built rate limiting capable of scaling to millions of domains》 https://blog.cloudflare.com/counting-things-a-lot-of-different-things （2017-06-07）
- [FIG] Figma《An alternative approach to rate limiting》 https://www.figma.com/blog/an-alternative-approach-to-rate-limiting （2017-04-12）
- [NGX] nginx `ngx_http_limit_req_module` https://nginx.org/en/docs/http/ngx_http_limit_req_module.html
- [ENV-G] Envoy《Global rate limiting》 https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/other_features/global_rate_limiting
- [ENV-L] Envoy《Local rate limit》 https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/local_rate_limit_filter
- [RR] go-redis/redis_rate（GCRA）`redis-rate/README.md:8-12`、`redis-rate/lua.go:17-62`
- [R4J] Resilience4j `AtomicRateLimiter.java`
- [LIM] python `limits` README https://raw.githubusercontent.com/alisaifee/limits/master/README.rst
- [B4J] Bucket4j README https://raw.githubusercontent.com/bucket4j/bucket4j/master/README.md
- [GOV] governor docs.rs https://docs.rs/crate/governor/latest
- [APISIX-SW] `apisix/apisix/plugins/limit-count/sliding-window/sliding-window.lua`

| 算法 | 原理 | 边界问题 | 精度 | 存储开销 | 分布式友好度 | 来源 |
| :- | :- | :- | :- | :- | :- | :- |
| Fixed window（固定窗口） | 每个窗口一个计数器，到点清零：「simply increment a counter that we reset at the start of each sampling period」[CF]；Redis 实现 = `INCR` + `EXPIRE` [REDIS-INCR] | 有边界突发：「allowing regular traffic spikes to go through the rate limiter」[CF]；上限 2 倍：「it can sometimes let through twice the number of allowed requests per minute ... 5 requests at 11:00:59, they could make 5 more requests at 11:01:00 ... we've now allowed 10 requests in less than one minute!」[FIG]；「Burst traffic that bypasses the rate limit may occur at window boundaries」[LIM] | 窗口内精确，跨窗口不精确 [CF][FIG] | 最小：一个整数 + TTL；nginx 共享内存每状态「64 bytes on 32-bit platforms and 128 bytes on 64-bit platforms」[NGX]（nginx 用它存 leaky bucket 状态，可作量级参照） | 最好：单条 `INCR`/`INCRBY` 原子；「Incrementing a counter can be done by sending a single INCR command」[CF]；Redis 官方 rate limiter 模式即 `INCR`+`EXPIRE` [REDIS-INCR] | [CF][FIG][LIM][NGX][REDIS-INCR] |
| Sliding window log（滑动窗口日志） | 记录每个请求的时间戳，统计最近一个窗口内的条数：「store the timestamp of every request and count how many were received during the last sampling period」[CF]；Redis 用 sorted set，「insert a new member into the sorted set with a sort value of the Unix microsecond timestamp」[FIG]；limits 的 Moving Window：「adds each request's timestamp to a log if the nth oldest entry ... is older than the duration of the window」[LIM] | 无边界突发，真实滑动语义 [FIG] | 精确：「optimizes for accuracy」[FIG] | 大：「huge processing and memory requirements」[CF]；Figma 算例 500 req/day × 10,000 用户 = 5,000,000 个值 ≈ 20 MB，而 counter 方案 ≈ 2.4 MB [FIG]；且「the rate limiter continues to count requests even after the user exceeds the rate limit」[FIG] | 中：需要 `ZADD`/`ZREMRANGEBYSCORE`/`ZCARD` 多命令，要放进 Lua 或事务保证原子 [FIG][EVAL] | [CF][FIG][LIM] |
| Sliding window counter（滑动窗口计数，近似） | 用多个小子窗口（Cloudflare：当前 + 上一个采样期；Figma：1/60 粒度）加权：「rate = 42 * ((60-15)/60) + 18 = 49.5」[CF]；「We count requests from each sender using multiple fixed time windows 1/60th the size of our rate limit's time window」[FIG]；limits：「weighted_count = current_count + floor(previous_count * weight)」[LIM] | 平滑了固定窗口的尖峰：「It smoothes the traffic spike issue that the fixed window method has」[CF] | 近似：假设上一窗口内速率恒定 [CF]；Cloudflare 实测「0.003% of requests have been wrongly allowed or rate limited」「An average difference of 6% between real rate and the approximate rate」「None of the mitigated sources was below the threshold (false positives)」[CF]；Figma：「up to 59 seconds」的宽松 [FIG] | 小：「only two numbers per counter」[CF]；Figma 用 Redis hash 存 60 个子计数 [FIG] | 好：增量是单条 `INCR`，读取一次 `GET`；APISIX 的 Redis 实现把 check+incr 放在单 key Lua 里以兼容 Redis Cluster [APISIX-SW] | [CF][FIG][LIM][APISIX-SW] |
| Token bucket（令牌桶） | 桶里有令牌则放行，按速率补充；容量即 burst：「conceptually ... last request's Unix timestamp and available token count」[FIG]；Envoy local filter「applies a token bucket rate limit」，配置 `max_tokens / tokens_per_fill / fill_interval` [ENV-L] | 允许到容量大小的突发；参数「average rate and burst」不易调 [CF] | 取决于补充粒度；Bucket4j 自称「Absolutely non-compromise precision - Bucket4j does not operate with floats or doubles, all calculation are performed in the integer arithmetic」[B4J] | 小：一个时间戳 + 一个计数 [FIG] | 差（若不用脚本）：「its Redis operations aren't atomic. In a distributed environment, the "read-and-then-write" behavior creates a race condition」；「If only a single token remains and two servers' Redis operations interleave, both requests would be let through.」[FIG]；Bucket4j 通过 JCache/Redis 等后端做集群 [B4J]；Envoy local 默认「per Envoy process」[ENV-L] | [FIG][ENV-L][B4J] |
| Leaky bucket（漏桶） | 请求入桶、按固定速率流出，超出 burst 拒绝或延迟：nginx「The limitation is done using the "leaky bucket" method」「Excessive requests are delayed until their number exceeds the maximum burst size in which case the request is terminated with an error」[NGX]；Cloudflare 的描述「incrementing a counter when each request comes in. That same counter is also decremented over time based on the allowed rate」[CF] | 有 burst 参数；nginx `burst` 默认 0，「By default, the maximum burst size is equal to zero」[NGX] | 高：「allows a great level of accuracy while being nicer on resources」[CF] | 小：nginx 每状态 64/128 字节，LRU 淘汰「If the zone storage is exhausted, the least recently used state is removed」[NGX] | 中：需要「multiple distinct operations」且在 memcached 上「cannot do atomically」[CF]；APISIX 把读-衰减-写合并为单条 Lua：「With separate GET/GET/SET/SET commands, concurrent requests can each read the same stale excess value, all conclude they are within limits, and all get admitted」（`apisix/apisix/plugins/limit-req/util.lua:29-45`） | [NGX][CF][APISIX] |
| GCRA（aka leaky bucket） | 只存一个理论到达时间 TAT；每次请求 `tat += emission_interval * cost`，`tat - burst_offset > now` 即拒绝：`redis-rate/lua.go:17-19`「local emission_interval = period / rate; local increment = emission_interval * cost; local burst_offset = emission_interval * burst」[RR]；governor：「The GCRA is functionally equivalent to a leaky bucket」「keeps its state in a single AtomicU64 integer」[GOV] | 等价于 burst = rate 的漏桶；无独立 burst 参数（redis_rate `PerSecond(n)` 等构造器令 `Burst = Rate`，`redis-rate/rate.go:51-73`）[RR] | 纳秒级连续：「updates its state, whenever a request comes in, continuously on a nanosecond scale」[GOV]；redis_rate 用 Redis `TIME` 微秒精度，`lua.go:28-30` 以 2017-01-01 为纪元的浮点数，「good until 2048-09-09」（README） [RR] | 最小：一个数（TAT）+ TTL [RR]；「only 64 bits!」[GOV] | 好：单 key、单脚本（`rate:{key}`，`rate.go:95-127`）[RR]；可无缝用于 Redis Cluster（单 key 落单 slot） | [RR][GOV] |

补充（表格放不下的要点）：

1. Cloudflare 最终选择 sliding window counter 的原因：只能用 `GET/SET/INCR`（memcached 协议）、「Tiny memory usage: only two numbers per counter」、并且把增量异步化、「once a mitigation has started, we know exactly when it will end. This means that we can cache that information in the server memory itself」。[CF]
2. Figma 选 fixed window 而非 token bucket 的原因：token bucket 的 read-then-write 竞态；加锁会「slow down concurrent requests from the same user」；用 Lua 则要引入另一种语言。[FIG]
3. Envoy 的两级设计：「a local token bucket rate limit can absorb very large bursts in load that might otherwise overwhelm a global rate limit service. Thus, the rate limit is applied in two stages」；全局服务是 gRPC，参考实现「written in Go which uses a Redis backend」（即 lyft/ratelimit）。[ENV-G]
4. Resilience4j 的 `AtomicRateLimiter` 属于「周期性补充配额」型（固定周期 + 原子补充），不是上面任何一种的纯种实现：「splits all nanoseconds from the start of epoch into cycles ... All AtomicRateLimiter updates are atomic and state is encapsulated in AtomicReference」（`AtomicRateLimiter.java:39-48`）；默认 `timeoutDuration = 5s`、`limitRefreshPeriod = 500ns`、`limitForPeriod = 50`（`RateLimiterConfig.java:152-156`）。[R4J]

---

## 二、逐问回答（结论 + 证据）

### Q2-前缀：Redis 原子模式与并发安全（Q2 会反复引用）

**结论**：计数类限流的「检查 + 自增」必须在服务端一次完成（Lua `EVAL`，或至少 `MULTI/EXEC` 流水线 + 只依赖 `INCR` 的返回值）；客户端先 `GET` 再 `INCR` 一定有竞态。Redis 单机 Lua 脚本执行期间「all server activities are blocked during its entire runtime」。

证据：
- Redis INCR 文档「Pattern: rate limiter 2」给出 `GET` 再 `INCR`、`value == 1` 时 `EXPIRE` 的写法，并明确： 「In the above code there is a race condition. If for some reason the client performs the INCR command but does not perform the EXPIRE the key will be leaked ... This can be easily fixed by turning the INCR with optional EXPIRE into a Lua script that is then sent using the EVAL command」 — https://redis.io/docs/latest/commands/incr/ 。「Pattern: rate limiter 1」用 `MULTI INCR EXPIRE EXEC`，「Note the used of MULTI and EXEC in order to make sure that we'll both increment and set the expire at every API call.」同页还给出「It is possible to use INCR and EXPIRE together at every page view to have a counter counting only the latest N page views separated by less than the specified amount of seconds」。
- Redis EVAL 原子性：「Redis guarantees the script's atomic execution. While executing the script, all server activities are blocked during its entire runtime. These semantics mean that all of the script's effects either have yet to happen or had already happened.」 — https://redis.io/docs/latest/develop/programmability/eval-intro/ 。Cluster 约束：「to ensure the correct execution of scripts, both in standalone and clustered deployments, all names of keys that a script accesses must be explicitly provided as input key arguments. The script should only access keys whose names are given as input arguments.」脚本缓存不持久：「The Redis script cache is always volatile. It isn't considered as a part of the database and is not persisted. The cache may be cleared when the server restarts ... Applications that use scripts should always call EVALSHA ... The server returns an error if the script's SHA1 digest is not in the cache.」
- Figma token bucket 竞态：「Despite the token bucket algorithm's elegance and tiny memory footprint, its Redis operations aren't atomic. In a distributed environment, the "read-and-then-write" behavior creates a race condition, which means the rate limiter can at times be too lenient.」[FIG]
- APISIX leaky bucket Lua 注释（`apisix/apisix/plugins/limit-req/util.lua:29-45`）：「Redis Lua script that reads, decays and persists the leaky-bucket state in a single atomic step. With separate GET/GET/SET/SET commands, concurrent requests can each read the same stale excess value, all conclude they are within limits, and all get admitted, exceeding the configured rate.」
- APISIX sliding window Lua 注释（`apisix/apisix/plugins/limit-count/sliding-window/sliding-window.lua:128-129`）：「One atomic step decides accept/reject and increments only on accept, so concurrent requests can't all pass the check before any increment lands.」Redis Cluster 下只能单 key EVAL，上一窗口计数通过 `ARGV` 传入（`.../sliding-window/store/redis.lua:36-74`：「redis-cluster only allows single-key EVAL」）。
- lyft/ratelimit 用流水线而非脚本做固定窗口增量（`ratelimit/src/redis/fixed_cache_impl.go:36-39`）：`INCRBY key hitsAddend` + `EXPIRE key expirationSeconds`，判定只看 `INCRBY` 的返回值（`base_limiter.go:108-111`「return limitInfo.limitAfterIncrease > limitInfo.overLimitThreshold」），所以没有先读后写的竞态；但退款（decrement）必须用脚本并显式传路由 key（`fixed_cache_impl.go:41-47`：「in Redis Cluster mode the command would be routed using the script text, causing MOVED/CROSSSLOT errors」）。
- Higress `cluster-key-rate-limit` 的请求计数脚本是「检查即自增」的原子写法（`higress/plugins/wasm-go/extensions/cluster-key-rate-limit/main.go:55-81`）：`if current > threshold` 则不 incr 直接拒；否则 `incr`；`if current == 1 then expire`。

### Q1. 六种算法的原理、边界、精度、存储、分布式友好度

**结论**：见第一节表。对 TGW 最相关三点：(1) fixed window 边界可放行 2 倍，且「窗口何时开始」取决于锚点（见 Q2）；(2) 精确滑动只能靠日志（存储随请求数线性增长），counter 近似在真实流量上误差很小（Cloudflare 实测 0.003% 误判、平均 6% 偏差）；(3) token/leaky bucket 与 GCRA 是「速率 + 突发」模型，不是「每 N 时间最多 M 次」的配额模型——它们回答的是「现在这一刻允不允许」，而 TGW 的阈值语义是「本窗口累计不超 M」，所以 TGW 的主算法应当是窗口计数（fixed / sliding），桶类算法只适合做「每秒/每分钟平滑」的辅助限速。

证据：第一节各单元格。另 nginx `limit_req` 只支持 r/s 或 r/m 粒度：「The rate is specified in requests per second (r/s). If a rate of less than one request per second is desired, it is specified in request per minute (r/m).」；它有 dry-run：「requests processing rate is not limited, however, in the shared memory zone, the number of excessive requests is accounted as usual.」（`limit_req_dry_run`，1.17.1）。[NGX]

### Q2. 三种窗口语义的实现与坑

#### (a) 固定窗口、从窗口内第一次调用开始计时

**结论**：实现 = 「键不存在时创建并设 TTL = 窗口长度，之后只自增；重置时刻 = 键的剩余 TTL」。要点：
1. 创建 + 设 TTL 必须与自增同一原子步，否则出现「键存在但没有 TTL」的泄漏键（Redis 文档称之为 race condition）。
2. 判定只能用 `INCR` 的返回值，不要先 `GET`。
3. 被拒绝的请求是否计数要明确：固定窗口通常「拒绝也计数」（APISIX 注释），这会让窗口在超限后持续「满」直到重置，对 TGW 的「到量下架、重置后自动上架」语义是合适的。
4. 重置时刻由存储端给出（TTL），进程重启不影响窗口（只要键持久化）。

证据：
- APISIX `commit_script`（`apisix/apisix/plugins/limit-count/util.lua:27-36`）：
  ```lua
  assert(tonumber(ARGV[3]) >= 0, "cost must be at least 0")
  local ttl = redis.call('pttl', KEYS[1])
  if ttl < 0 then
      redis.call('set', KEYS[1], ARGV[3], 'EX', ARGV[2])
      return {ARGV[3], ARGV[2] * 1000}
  end
  return {redis.call('incrby', KEYS[1], ARGV[3]), ttl}
  ```
  即「`pttl < 0`（键不存在）→ `SET ... EX` 开窗」，否则 `INCRBY` 并返回剩余 TTL。
- Higress `ai-token-ratelimit` 的响应阶段脚本（`higress/plugins/wasm-go/extensions/ai-token-ratelimit/main.go:90-107`）：`current = redis.call('incrby', KEYS[i], added)`；`if current == added then redis.call('expire', KEYS[i], window) else local ttl = redis.call('ttl', KEYS[i]); if ttl < 0 then redis.call('expire', KEYS[i], window) end`——用「自增后正好等于本次增量」判断首次，并兜底修复无 TTL 的键。
- lyft 用流水线 `INCRBY`+`EXPIRE` 每次都重设 TTL（`fixed_cache_impl.go:36-39`），TTL 加抖动（`:191-194`）；它把重置时刻算成固定单位的下一个整点：`CalculateReset` = `sec - nowUnix % sec`（`ratelimit/src/utils/utilities.go:61-74`），即 lyft 的窗口是「按 epoch 对齐」而不是「首次调用起」。
- redis_rate（GCRA）在首次请求时 `SET key new_tat EX ceil(reset_after)`（`lua.go:59-62`），TAT 不存在时取 `now`（`lua.go:32-38`）——同样是「首触开窗」。
- 厂商惯例：MiniMax M Plan「窗口到期即刷新，不受期间使用情况影响。例如，10:00 首次使用，这个 5 小时窗口将在 15:00 结束；即使额度在 12:00 就已用完，也会在 15:00 恢复。」「两个窗口都从首次使用时开始计时，5 小时窗口持续 5 小时，周窗口持续 7 天。窗口结束后，额度恢复到所在档位的上限，下一次使用时开启新窗口。」（sweep-09 §2.1 第 2 条，https://platform.minimax.cn/docs/m-plan/usage-rules.md ）——这正是 TGW 的 (a) 语义，且「窗口结束后下一次使用才开新窗口」意味着窗口之间可以有空档。
- python limits 的 Fixed Window 也采用此语义：「When the first request arrives, a window is started for a fixed duration (e.g., for a rate limit of 10 requests per minute the window expires in 60 seconds from the first request)」[LIM]。

#### (b) 滑动窗口（精确 = sliding log；近似 = sliding counter）

**结论**：
- 精确实现 = 每个请求记一条时间戳，统计 `[now - W, now]` 内条数。Redis 用 sorted set（score = 微秒时间戳，member 需唯一）。每次请求：`ZREMRANGEBYSCORE key -inf now-W` → `ZCARD` → 若 `< M` 则 `ZADD` → `EXPIRE key W`，全部放进一条 Lua 脚本（单 key，Cluster 安全）。坑：(1) 内存随请求数增长，高配额 + 高用户数不可接受（Figma 的 20 MB 算例）；(2) 若拒绝也写日志，超限后写入量不减（Figma），TGW 应「只记放行的请求」或把日志截断到 `M+1` 条即可判定；(3) 重置时刻 = 最早一条在窗记录的时间 + W，需要 `ZRANGE key 0 0` 取最早时间戳。
- 近似实现 = 当前子窗口计数 + 上一子窗口计数 × 权重，`weight = (子窗口长度 - 已过时间) / 子窗口长度`（Cloudflare 用 2 个窗口；Figma 用 1/60 粒度；limits 同 Cloudflare；APISIX `sliding-window.lua:144-159` 用「上一整窗口 × 剩余时间比例」）。坑：假设上一窗口内均匀到达，可能偏松也可能偏紧；Figma 为了「宁紧勿松」在非整分时多算一分钟。
- 两者都不能直接回答「精确的剩余 N 次」给用户（近似法只能给估算值），TGW 若要展示「还剩几次 / 几点重置」，精确法更合适；若阈值 M 很大（数千以上），用近似法。

证据：
- Cloudflare 公式与误差数据（第一节）；Figma：「This slight degree of variable leniency — up to 59 seconds — may be acceptable depending on your use case. In our situation, however, we preferred for our rate limiter to sometimes be a tad harsher instead of slightly lenient, so I calculated the sum of all counters in the last hour and one minute whenever the current timestamp wasn't divisible by 60.」[FIG]
- APISIX sliding window（`apisix/apisix/plugins/limit-count/sliding-window/sliding-window.lua`）：`get_window_id = floor(time / window_size)`（`:35-49`）；`remaining_time = window_size - now % window_size`（`:114-160`）；`last_rate = last_count / window_size`，`estimated_last_window_count = last_rate * remaining_time`，`remaining = limit - count - estimated_last_window_count`（`:144-159`）；键过期 `window_size * 2`（`:144` 附近）；「only count what they allow」（`limit-count/init.lua:532-539`：「a fixed window counts the cost even when it rejects the request, the sliding window and the delayed sync only count what they allow」）。
- Redis Cluster 下 APISIX 的做法：上一窗口计数由客户端先读出、再作为 `ARGV` 传入单 key 脚本（`.../sliding-window/store/redis.lua:36-74`），这是「跨 key 读取」在 Cluster 下的折中，读取与本窗口判定之间存在时间差。
- limits Moving Window 与 Sliding Window Counter 的定义（第一节）。

#### (c) 日历对齐（时区、夏令时）

**结论**：日历窗口 = 「在配置的时区里，下一个 local 边界时刻」。要点：
1. 时区必须是显式配置（IANA 名称，如 `Asia/Shanghai`），不能用进程的 `time.Local`——否则多实例/多机器各自按本地时区对齐，窗口不一致。
2. 夏令时：一天可能是 23 或 25 小时；`00:00` 这种本地时刻在 DST 跳变时可能不存在或出现两次。Go 的 `time.Date` 文档明确：「A daylight savings time transition skips or repeats times. For example, in the United States, March 13, 2011 2:15am never occurred, while November 6, 2011 1:15am occurred twice. In such cases, the choice of time zone, and therefore the time, is not well-defined. Date returns a time that is correct in one of the two zones involved in the transition, but it does not guarantee which.」`AddDate` 文档：「AddDate(0, 0, 1) applied to 12:00 on March 27 always returns 12:00 on March 28. At some locations and in some years this is a 24 hour shift. In others it's a 23 hour shift due to daylight savings time transitions.」（https://pkg.go.dev/time ）。对没有 DST 的时区（如中国）此问题不存在，但 TGW 若允许用户选时区就必须处理。
3. 「每月」只能是日历月（28–31 天），不能用固定秒数：lyft 默认 MONTH 是「a fixed 30-day window counted from the Unix epoch」（`ratelimit/README.md:1581-1592`），`UnitToDivider` 中 MONTH = `60*60*24*30`、YEAR = `60*60*24*365`（`ratelimit/src/utils/utilities.go:21-40`），开启 `USE_CALENDAR_MONTH_RATE_LIMIT` / `USE_CALENDAR_YEAR_RATE_LIMIT` 后才按日历计算，且「Always operate in UTC to avoid timezone/DST drift」（`ratelimit/src/utils/time.go:29-43`），「Leap years are 366 days long」（`:82-102`）；周起点默认周四以兼容旧的 epoch 对齐（`README.md:1594-1609`，`WeekStartUnix` 在 `time.go:60-80`）。
4. 「每周一 0 点」这类周窗口在 lyft 中通过 `WEEK_RATE_LIMIT_RESET_DAY` 配置（默认 Thursday，因为 1970-01-01 是周四）。
5. Go 没有 `time.Day` 常量正是为了避免 DST 歧义：「There is no definition for units of Day or larger to avoid confusion across daylight savings time zone transitions.」（pkg.go.dev/time）。

证据：以上引用；另 RFC 9110 §5.6.7：「An HTTP-date value represents time as an instance of Coordinated Universal Time (UTC).」——对外输出的 reset 时间要么用 UTC HTTP-date，要么用带偏移的 RFC 3339（Anthropic 用 RFC 3339）。

### Q3. 「先预扣再结算」 vs 「事后计数」

**结论**：
- **请求次数**阈值：可以精确预扣——调用前原子 `check+incr`，拒绝时不放行。这是 Higress cluster-key-rate-limit、lyft、APISIX limit-count 的做法。调用前就知道「这次算 1 次」。
- **Token**阈值：调用前不知道实际用量，但调用后是确定的（响应里有 `usage`）。业界做法是**两阶段**：请求前用「当前已用量」做准入检查（软限制），请求后按实际 `usage` 累加。必须预扣的场景：对硬上限（例如 Key 的剩余额度不能透支、或上游额度由多方共享、透支会导致真实费用）——此时按保守估计（如 `max_tokens`）预扣，完成后再按实际用量退回差额。
- 透支幅度 = 并发数 × 单次最大用量。TGW 本地单机、并发有限，两阶段 + 保守预扣的组合足够。

证据：
- Higress `ai-token-ratelimit`：请求阶段只读脚本 `MultiKeyRequestPhaseScript`（`main.go:64-85`，只 `get`/`ttl`），判定 `if current > threshold` 则拒绝（`:210-222`）；响应阶段 `MultiKeyResponsePhaseScript` 按 `added`（`inputToken + outputToken`，`:258-358`）`INCRBY`（`:90-107`）。即「先查后加」，不是原子预扣；Redis 出错时 `return types.ActionContinue`（`:229-232`，fail-open）。README：「三种模式」、默认 `rejected_code` 429、`X-TokenRateLimit-Reset` 头（`.../ai-token-ratelimit/README.md:19-24, 37-38, 114`），默认值在 `config/config.go:42-47`（`DefaultRejectedCode uint32 = 429`，`DefaultRejectedMsg = "Too many requests"`）。依赖 `ai-statistics` 提取 usage（README `:353`）。
- APISIX `ai-rate-limiting`：`access` 阶段 `limit_count.rate_limit(limit_conf, ctx, plugin_name, 1, true)`（`apisix/plugins/ai-rate-limiting.lua:311`，第 5 个参数 `dry_run=true`，`cost=1` 只做检查不落账）；`log` 阶段 `limit_count.rate_limit(limit_conf, ctx, plugin_name, used_tokens)`（`:464`）提交真实 token；`limit-count/init.lua:616`「`local commit_cost = dry_run and 0 or cost`」，`:648-651` dry-run 下 `remaining - cost < 0` 则标记 rejected。策略维度 `total_tokens / prompt_tokens / completion_tokens / expression`（`:69-83`），头 `X-AI-RateLimit-Limit/Remaining/Reset`（`:237-239`）。
- LiteLLM `enforce_model_rate_limits`：「RPM/RPD 精确；TPM/TPD 尽力而为（请求前检查是否已超，请求后累加实际 token）」（sweep-04 §2.6.1，https://docs.litellm.ai/docs/proxy/load_balancing ）。
- Anthropic 的 OTPM 在请求前按 `max_tokens` 估算：「OTPM 以 max_tokens 估算」（sweep-09 §2.3 第 1 条，https://docs.claude.com/en/api/rate-limits ）——这是「保守预扣」的厂商实例。
- lyft：「Once a command has been handed to Redis it is always executed, and counted towards the rate limit, even if its caller gives up」（`ratelimit/README.md:1412-1414`）；同时提供退款脚本 `DecrementScript`（`ratelimit/src/limiter/base_limiter.go:18-28`，原子减、下限 0、键不存在返回 0、并重设 `EXPIRE`）。
- Resilience4j：`drainPermissionsOnResult`（`RateLimiterConfig.java:193-207`）与 `AtomicRateLimiter` 的「permits can go negative」（`AtomicRateLimiter.java:301-310`）——允许先占用后结算的库级支持；`RateLimiter.java:44-48`「Once acquired, permits need not be released.」
- APISIX 注释（`limit-count/init.lua:532-539`）指出固定窗口「拒绝也计 cost」而滑动窗口只计放行的——TGW 选语义时要同时决定「被拒请求是否计入」。

### Q4. 超限惯例：429、Retry-After、响应体与响应头

**结论**：
- 状态码：对外 Key 超限用 **429**（TGW 是 API 服务，不是被攻击的 origin）；上游阈值到量导致下架时，对客户端也应返回 429（「本 Key/本模型暂时不可用」），而不是 5xx——除非全部上游都不可用可考虑 503 + Retry-After。
- `Retry-After`：用「秒数」形式（非负整数，向上取整），不要用 HTTP-date（HTTP-date 是 UTC、秒级，且客户端时钟若有偏差会误判）。RFC 9110 的 Retry-After 只在 503/3xx 语义中定义，429 的用法来自 RFC 6585（MAY）。
- 响应体：RFC 6585 要求 SHOULD 附带说明。业界：OpenAI 风格 `{"error":{"message":..., "type":"rate_limit_error", "code":...}}`；LiteLLM 在 type 用 `rate_limit_error`、code 用数字 429。
- 响应头：两种命名并存——`X-RateLimit-*`（nginx 生态、APISIX 默认、OpenAI `x-ratelimit-*`）与 `RateLimit-*`（lyft、IETF 草稿风格）。RFC 9110 §16.3.2.1：「Field names ought not be prefixed with "X-"; see [BCP178]」。reset 的值有两种格式：OpenAI 用时长（`x-ratelimit-reset-requests: 1s`），Anthropic 用 RFC 3339 时刻。TGW 建议 `RateLimit-Limit / RateLimit-Remaining / RateLimit-Reset`（秒级 epoch 或 RFC 3339 二选一并写进文档）并同时给出 `Retry-After`。
- 网关类默认码：nginx `limit_req_status 503`、APISIX `limit-count`/`limit-req` 默认 503（历史原因），Higress 默认 429，lyft `/json` 返回 429。

证据：
- RFC 6585 §4：「The 429 status code indicates that the user has sent too many requests in a given amount of time ("rate limiting"). The response representations SHOULD include details explaining the condition, and MAY include a Retry-After header indicating how long to wait before making a new request.」示例：`HTTP/1.1 429 Too Many Requests` / `Content-Type: text/html` / `Retry-After: 3600`。「Note that this specification does not define how the origin server identifies the user, nor how it counts requests.」「Responses with the 429 status code MUST NOT be stored by a cache.」§7.2：「When a server is under attack or just receiving a very large number of requests from a single party, responding to each with a 429 status code will consume resources. Therefore, servers are not required to use the 429 status code」（https://www.rfc-editor.org/rfc/rfc6585.txt ）。
- RFC 9110 §10.2.3：「Servers send the "Retry-After" header field to indicate how long the user agent ought to wait before making a follow-up request. When sent with a 503 (Service Unavailable) response ... When sent with any 3xx (Redirection) response ... The Retry-After field value can be either an HTTP-date or a number of seconds to delay after receiving the response.」ABNF `Retry-After = HTTP-date / delay-seconds`；「A delay-seconds value is a non-negative decimal integer, representing time in seconds.」示例 `Retry-After: Fri, 31 Dec 1999 23:59:59 GMT`、`Retry-After: 120`。§15.5.14（413）：「If the condition is temporary, the server SHOULD generate a Retry-After header field」；§15.6.4（503）：「The server MAY send a Retry-After header field (Section 10.2.3)」。§5.6.7 HTTP-date 为 UTC、必须 IMF-fixdate；§16.3.2.1 BCP 178。（https://www.rfc-editor.org/rfc/rfc9110.txt ）
- OpenAI：响应头 `x-ratelimit-limit-requests: 60`、`x-ratelimit-limit-tokens: 150000`、`x-ratelimit-remaining-requests: 59`、`x-ratelimit-remaining-tokens: 149984`、`x-ratelimit-reset-requests: 1s`、`x-ratelimit-reset-tokens: 6m0s`；「unsuccessful requests contribute to your per-minute limit」；建议指数退避 + jitter（sweep-09 §2.2 第 6 条，https://platform.openai.com/docs/guides/rate-limits ）。429 文案「Rate limit reached for requests」「You exceeded your current quota, please check your plan and billing details」（https://platform.openai.com/docs/guides/error-codes ）。
- Anthropic：429 `rate_limit_error`、529 `overloaded_error`；`retry-after`「The number of seconds to wait until you can retry the request. Earlier retries will fail.」；响应头 `anthropic-ratelimit-{requests,tokens,input-tokens,output-tokens}-{limit,remaining,reset}`，reset 为 RFC 3339（sweep-09 §2.3 第 2-3 条，https://docs.claude.com/en/api/rate-limits 、/en/api/errors ）。Anthropic API 的限流是 token bucket：「capacity is continuously replenished up to your maximum limit, rather than being reset at fixed intervals」（sweep-09 §2.3 第 1 条）。
- LiteLLM：`{"error":{"message":"Model rate limit exceeded. RPM limit=60, current usage=60","type":"rate_limit_error","code":429}}`，响应头 `retry-after: 60`；rpd/tpd 超限时 `retry-after` 为到下次重置的秒数（sweep-04 §2.6.2）。
- Envoy local rate limit：「If the local rate limit token bucket is checked, and there are no tokens available, a 429 response is returned (the response is configurable). The local rate limit filter then sets the x-envoy-ratelimited response header.」[ENV-L]
- nginx：`limit_req_status`「Default: limit_req_status 503;」[NGX]；APISIX `limit-count` `rejected_code` 默认 503（`limit-count/init.lua:175-177`）、`limit-req` 默认 503（`limit-req.lua:42-68`）、`ai-rate-limiting` 默认 503（`ai-rate-limiting.lua:89-91`）；头默认 `X-RateLimit-Limit/Remaining/Reset`（`limit-count/init.lua:99-121`）。
- lyft：`/json`「429 if one or more ratelimits were exceeded」（`ratelimit/README.md:1307`）；头 `RateLimit-Limit`、`RateLimit-Remaining`、`RateLimit-Reset`（`README.md:1656-1672`）。
- Figma 的 shadow ban：「Our rate limiter initially did so as well. But in the case of Figma's spam attack, our attackers saw the response code change from 200 to 429 and simply created new accounts to circumvent the rate limiting on their blocked accounts. In response, we implemented a shadow ban」[FIG]；lyft 有 `shadow_mode`（`base_limiter.go:166-172`）。

### Q5. 进程重启、时钟回拨、跨时区、多实例

**结论**：
1. **重启**：纯内存计数器在重启后清零 = 突然放宽（fail-open）。要跨重启保留窗口，必须把「窗口起点 + 已用量」持久化（嵌入式 KV / SQLite，或 Redis RDB/AOF）。TGW 单机版的建议是把计数写进本地持久化存储，并以绝对时间戳（而非相对 TTL）记录窗口结束。
2. **时钟**：窗口边界、日历对齐、`Retry-After` 的计算用**墙钟（UTC）**；「经过了多久」的测量（如令牌补充、退避计时）用**单调钟**。Go 的 `time.Now()` 同时带两种读数：`time.Since`/`Sub` 用单调读数，「robust against wall clock resets」；`t.Unix()`/`AddDate`/`Truncate`/`In` 会剥离单调读数。时钟回拨的影响：固定窗口/日历窗口以存储的绝对边界为准，回拨只会让「剩余时间」变长（更严）；GCRA 用 `tat = max(tat, now)` 防止 TAT 倒退；滑动日志若时间戳来自客户端且发生回拨，会出现「未来」的记录。
3. **跨时区**：日历对齐必须绑定显式时区，统一用 UTC 存储、显示时转换（lyft 的做法是干脆只用 UTC）。
4. **多实例**：共享计数只能靠外部存储（Redis）；脚本的键要落在同一 slot（hash tag）；本地可加一层「已超限缓存」（lyft 把超限状态缓存整个窗口时长；Cloudflare 把 mitigation 结束时刻缓存在本机）；单机版可先做进程内 + 持久化，但接口按「存储后端可替换」设计。
5. **reset 时刻计算**：(a) 固定窗口 = 窗口起点 + W，起点 = 键创建时刻（`PTTL` 即剩余）；(b) 滑动日志 = 最早在窗记录 + W（无记录则立即可用）；(c) 近似滑动 = 上一窗口完全滑出所需时间（APISIX 用 `window_size - now % window_size`）；(d) 日历 = 下一个本地边界；上游阈值优先用上游返回的 reset（Anthropic RFC 3339 / OpenAI 时长 / LiteLLM 秒数）。

证据：
- Go time 包：「Operating systems provide both a "wall clock," which is subject to changes for clock synchronization, and a "monotonic clock," which is not. The general rule is that the wall clock is for telling time and the monotonic clock is for measuring time. ... Other idioms, such as time.Since(start), time.Until(deadline), and time.Now().Before(deadline), are similarly robust against wall clock resets.」「Because t.AddDate(y, m, d), t.Round(d), and t.Truncate(d) are wall time computations, they always strip any monotonic clock reading from their results.」「On some systems the monotonic clock will stop if the computer goes to sleep.」「Because the monotonic clock reading has no meaning outside the current process, the serialized forms generated by t.GobEncode, t.MarshalBinary, t.MarshalJSON, and t.MarshalText omit the monotonic clock reading」（https://pkg.go.dev/time ）。
- failsafe-go 的 `Stopwatch` 就是 `time.Since(startTime)`（`failsafe-go/internal/util/util.go:213-231`），`NewSmooth`/`NewBursty` 的周期都基于它（`ratelimiter/ratelimiterstats.go:31-55, 79-120`），所以它是纯进程内、重启即清零、对墙钟回拨免疫，但窗口起点是「进程内相对时间」而非日历时间。
- lyft 用墙钟：`timeSourceImpl.UnixNow()` = `time.Now().Unix()`（`ratelimit/src/utils/time.go:19-27`），bucket 起点 `(now / divider) * divider`（`src/limiter/cache_key.go:95-111`）；超限后写本地缓存，TTL 为整个窗口（`base_limiter.go:136-155`）；memcache 异步增量「technically possible for a client to exceed quota briefly」（`README.md:1647-1648`）。
- redis_rate 用 Redis 服务端时钟：`local now = redis.call("TIME")`（`lua.go:28-30`），客户端时钟无关；`tat = math.max(tat, now)`（`lua.go:40`）；Redis `TIME`「returns the current server time as a two items lists: a Unix timestamp and the amount of microseconds already elapsed in the current second」（https://redis.io/docs/latest/commands/time/ ）；Redis 文档把 `TIME` 列为非确定性命令，脚本里使用需 effects replication（5.0 起默认），redis_rate 的脚本以 `redis.replicate_commands()` 开头并要求 Redis ≥ 3.2（README `:8-12`）。
- Resilience4j 用 `System::nanoTime`（`AtomicRateLimiter.java:60`），状态在 `AtomicReference` 中、进程内。
- Redis 脚本缓存不持久、重启后 `EVALSHA` 得 `NOSCRIPT` 需客户端回退到 `EVAL`/`SCRIPT LOAD`（eval-intro）；键本身是否跨重启存在取决于 RDB/AOF 配置（本次未打开 Redis persistence 文档，见第四节）。
- Envoy 两级限流与 Cloudflare 的 per-PoP 计数 + 本机 mitigation 缓存（第一节补充 2、3）。
- Go `time.Date` 的 DST 歧义与 `AddDate` 的 23h/24h（Q2(c) 已引）。

### Q6. 成熟实现盘点

| 实现 | 语言/许可 | 算法 | 分布式 | 窗口粒度 | 任意时长窗口（如 5 小时） | 来源 |
| :- | :- | :- | :- | :- | :- | :- |
| go-redis/redis_rate v10 | Go / BSD-2-Clause（`redis-rate/LICENSE`） | GCRA（aka leaky bucket），TAT + emission interval | 是（Redis 单 key Lua） | `Period` 为任意 `time.Duration`，构造器只有 `PerSecond/PerMinute/PerHour` | 可（自定义 `Limit{Rate, Burst, Period}`），但语义是「速率 + 突发」，不是「窗口内最多 N 次」 | `redis-rate/rate.go:25-29, 51-73, 95-127`；`lua.go:17-62` |
| lyft/ratelimit | Go / Apache-2.0 | 固定窗口（epoch 对齐；可选日历月/年） | 是（Redis/memcache 流水线） | SECOND/MINUTE/HOUR/DAY/WEEK/MONTH/YEAR；README「supports per second, minute, hour, and day limits」 | 否（只能用预设单位；MONTH 默认 30 天） | `ratelimit/README.md:317-327, 1581-1629`；`src/utils/utilities.go:21-40` |
| ulule/limiter v3 | Go / MIT（README 徽章 `license-MIT`） | 固定窗口（首触开窗 + TTL）：「If the key does not exist in the store we set a default value with an expiration period」「Redis: rely on TTL and incrementing the rate limit on each request」 | 是（Redis store；内存 store 单机） | `limiter.Rate{Period: time.Duration, Limit: int}`；格式串 `S/M/H/D` | 可（任意 `time.Duration`） | https://raw.githubusercontent.com/ulule/limiter/master/README.md |
| failsafe-go ratelimiter | Go / MIT | Smooth（固定间隔放行）与 Bursty（每周期 N 个许可，可透支为负） | 否（进程内 mutex） | 任意 `period` | 可，但周期起点是进程内 stopwatch，无日历语义 | `failsafe-go/ratelimiter/ratelimiter.go:16-51, 157-230`；`ratelimiterstats.go:20-128` |
| Bucket4j 8.x | Java / Apache-2.0（`LICENSE.txt`，Copyright 2015-2020 Vladimir Bukhtoyarov） | Token bucket，整数运算 | 是（JCache/JSR-107、Hazelcast、Ignite、Infinispan、Coherence、Couchbase、Redis/Valkey、MongoDB、JDBC） | `refillGreedy(tokens, Duration)` 任意时长 | 可（速率语义） | https://raw.githubusercontent.com/bucket4j/bucket4j/master/README.md |
| Resilience4j RateLimiter | Java / Apache-2.0 | 周期补充配额（AtomicRateLimiter，CAS 循环）；旧版 SemaphoreBased | 否 | `limitRefreshPeriod` 任意（默认 500ns） | 可（周期语义） | `AtomicRateLimiter.java:39-48, 227-251`；`RateLimiterConfig.java:152-156` |
| Redisson RRateLimiter | Java / Apache-2.0（`LICENSE.txt`，Copyright 2014-2018 Nikita Koksharov） | unverified（本次源码抓取失败；通常描述为基于 Redis Lua 的令牌桶） | 是（Redis） | unverified | unverified | https://raw.githubusercontent.com/redisson/redisson/master/LICENSE.txt |
| Alibaba Sentinel | Java / Apache-2.0 | QPS/并发维度；默认拒绝、WarmUp、Rate limiter（「This strategy is an implementation of leaky bucket」）；滑动窗口 LeapArray 细节 unverified | 集群流控（本次未打开相关页） | 秒级/分钟级统计 unverified | 否 | https://raw.githubusercontent.com/wiki/alibaba/Sentinel/Flow-Control.md ；`LICENSE` |
| governor | Rust / MIT（Copyright 2023 Andreas Fuchs） | GCRA，单 `AtomicU64` | 否（进程内；有 keyed 状态） | 纳秒级连续 | 可（速率语义） | https://docs.rs/crate/governor/latest ；`LICENSE` |
| tower `limit::rate::RateLimit` | Rust / MIT（`LICENSE`，Copyright 2019 Tower Contributors） | 文档只写「Enforces a rate limit on the number of requests the underlying service can handle over a period of time」；底层算法 unverified | 否 | `Rate`（每 period N 次） | 可 | https://docs.rs/tower/latest/tower/limit/rate/struct.RateLimit.html |
| python limits | Python / 许可 unverified（README 徽章指向 PyPI） | Fixed Window（首触开窗）、Moving Window（日志）、Sliding Window Counter | 是（Redis/Memcached/MongoDB/内存） | `RateLimitItemPerSecond(n, multiples)`；`parse("1/minute")` | 可（秒/分/时/天的整数倍） | https://raw.githubusercontent.com/alisaifee/limits/master/README.rst |
| Envoy + lyft/ratelimit | 通用服务 | 全局 gRPC 服务 + 本地 token bucket 两级 | 是 | 取决于服务实现 | — | [ENV-G][ENV-L] |

### Q7. 结论：TGW 三种窗口语义 + 单机 + 可能多实例的计数方案

见第三节「对 TGW 的建议」——技术中性地描述为「一个阈值 = (作用域 key, 窗口语义, 上限 M, 计量单位)」，计数原语三种：**带 TTL 的计数器**（a）、**时间戳日志**（b-精确）、**双子窗口加权计数**（b-近似）、**本地日历桶 key**（c）；所有原语的 check+incr 都是单作用域 key 上的一次原子操作，单机用进程内互斥 + 持久化，多实例换 Redis Lua，键格式带 hash tag。

---

## 三、对 TGW 的建议

1. **把阈值建模为统一对象**：`{scope_key, window: {kind: fixed_from_first_use | sliding | calendar, size | calendar_unit + tz}, limit M, unit: requests | tokens, on_reject: count | ignore}`。三种窗口语义各用一种原语实现，但对外接口（`Allow(cost) -> Decision{allowed, remaining, reset_at}`）完全一致，`reset_at` 一律是绝对 UTC 时刻。
2. **(a) 首次调用起固定窗口**：首触时原子地「创建计数 + 记录 `window_end = now + W`」，之后只自增；判定用自增返回值；被拒请求也计数（到量后持续「满」到 `window_end`，与 MiniMax「到点恢复、下次使用开新窗」一致）。`reset_at = window_end`。单机：`sync.Mutex` + 持久化 `(count, window_end)`；Redis：一条 Lua（`pttl<0 → SET EX` 否则 `INCRBY`，APISIX 写法），键里带窗口起点不必，TTL 即窗口。
3. **(b) 滑动窗口**：阈值 M 较小（数百以内）用精确日志（进程内环形缓冲 / Redis ZSET，只记放行请求，长度封顶 M+1）；M 很大时用近似 counter（子窗口数取 10–60），并在管理面标注「近似」。`reset_at` = 最早在窗记录 + W。被拒请求不计入（滑动语义下计入会让用户「永远差一点」）。
4. **(c) 日历对齐**：按显式时区计算下一个本地边界（Go `time.LoadLocation` + `time.Date`），存储用 UTC；桶 key 带时区名防止实例时区不一致；处理 DST（23/25 小时、不存在的午夜）；「每月」按日历月。`reset_at` = 下一个边界。
5. **上游阈值**：优先采信上游返回的 reset（Anthropic `anthropic-ratelimit-*-reset` RFC 3339、OpenAI `x-ratelimit-reset-*` 时长、LiteLLM/Anthropic `retry-after` 秒数）；拿不到时才按本地计数估算；下架截止时刻 = `reset_at`，到期自动上架。
6. **预扣 vs 后计**：请求次数阈值原子预扣；Token 阈值两阶段（请求前按当前累计判准入、响应后按 `usage` 结算），对硬上限 Key 增加「按 `max_tokens` 保守预扣 + 结算退回」选项；并发上限本身限制了透支幅度。Redis/存储故障时默认 fail-open 并打日志（Higress 做法），但提供 fail-closed 开关给「成本敏感」的 Key。
7. **超限响应**：429 + `Retry-After: <ceil 秒>` + `RateLimit-Limit/Remaining/Reset`（兼容可同时给 `X-RateLimit-*`），响应体沿用 OpenAI 风格 `{"error":{"message","type":"rate_limit_error","code":429}}`，`message` 里写明「哪个阈值、几点重置」；上游全下架时返回 503 + `Retry-After`。管理面提供 dry-run / shadow 模式（nginx、lyft、APISIX 都有）。
8. **时钟与持久化**：窗口边界与 reset 用 UTC 墙钟；所有「等待多久」的计时用单调钟；持久化 `(scope_key, count, window_end)` 等绝对时间戳，重启后继续按原窗口计数而不是清零；时钟回拨时用 `max(上次 now, now)` 修正；多实例时全部脚本单 key + hash tag，并允许每实例本地缓存「已超限 → reset_at」以减少远端读（lyft、Cloudflare 做法）。
9. **重试侧**：对上游 429 用指数退避 + 抖动（OpenAI 建议；failsafe-go `WithBackoff` 默认倍率 2、`WithJitter`、`WithBudget`，`failsafe-go/retrypolicy/retry.go:117-147`；默认最多 2 次重试无延迟，`:14, :196-211`），并尊重上游 `Retry-After`。

---

## 四、未核实项

1. Redis 持久化（RDB/AOF）对带 TTL 键与脚本缓存的影响：本次只读了 INCR/EVAL/TIME 页面，未打开 persistence 页面；「键的绝对过期时间可跨重启恢复」属一般认知，unverified。
2. Redis sorted sets 官方文档的 rate limiter 示例页（`redis.io/.../sorted-sets/`）抓取失败，滑动日志的 Redis 写法仅由 Figma 博文与 limits README 佐证。
3. Redisson `RRateLimiter` 的算法与配置粒度：源码抓取失败，仅核实了许可证。
4. Sentinel 滑动窗口（LeapArray）的统计粒度与集群流控：未打开相关页面。
5. tower `RateLimit` 底层算法（是否为 governor 的 GCRA）：未读源码。
6. Bucket4j 使用的时钟源（`System.nanoTime` 与否）：README 未写。
7. Cloudflare 博文作者署名：抓取内容中未出现。
8. OpenAI / Anthropic / LiteLLM / MiniMax 的事实为转引（sweep-09、sweep-04 当时已核实），本次未重新打开原文。
9. nginx `limit_req` 的 `excess` 公式取自 APISIX `limit-req/util.lua` 的 Lua 实现（`excess = max(excess - rate * elapsed/1000 + 1000, 0)`，`if excess > burst` 拒绝，TTL `ceil(burst / rate) + 1`），未读 OpenResty `lua-resty-limit-req` 原始源码。
10. Higress `ai-token-ratelimit` 的「先查后加」在并发下的超放幅度：源码可推断存在竞态（请求阶段脚本只读、响应阶段才 `INCRBY`），官方文档是否说明未核实。

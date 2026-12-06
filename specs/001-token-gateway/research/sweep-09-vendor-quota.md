# sweep-09 厂商订阅额度与限流信号（「每 5 小时」类窗口的真实语义）

- 调研日期：2026-11-28
- 角度：厂商订阅套餐（Token Plan / Coding Plan / 会员）与按量 API 的配额窗口语义、限流信号（响应头、错误码、查询接口），以及这些信号对 TGW 本地阈值建模（R4/R6）的含义。
- 证据规则：所有事实均来自本次实际打开的页面；仅一手来源（官方文档 / 官方帮助中心）记为 verified；搜索摘要但未打开原文的内容记 unverified 或不写。每条事实后附来源 URL 与置信度。
- 工具备注：本次 WebFetch / Bash(curl) 多次因安全分类器不可用而失败，统一改用 webReader 读取；Mintlify 站点用 `.md` 后缀可去掉页面噪音。

需求分组：R1 对外签发 Key 与鉴权；R2 上游健康探测与故障切换；R3 分组资源池与路由；R4 窗口阈值与限流；R5 协议兼容与转换；R6 上游限额信号；R7 可观测与管理面；R8 密钥安全。

---

## 一、项目总览表

| 名称 | 仓库/文档 | 语言 | 许可证 | star | 最近更新 | 相关度 | 覆盖的需求分组 |
| :- | :- | :- | :- | :- | :- | :- | :- |
| MiniMax M Plan / Token Plan（官方文档） | https://platform.minimax.cn/docs/m-plan/faq 、 /m-plan/usage-rules.md 、 /api-reference/errorcode.md | N/A（文档） | proprietary | unknown | token-plan-notice 页 lastModified 2026-11-13 | high | R4 R6 R7 R5 |
| OpenAI Codex + OpenAI API（官方文档 + 帮助中心） | https://developers.openai.com/codex/pricing ； https://help.openai.com/en/articles/20001498 ； https://platform.openai.com/docs/guides/rate-limits | N/A（文档） | proprietary | unknown | 未标注（2026-08-31 仍有模型替换公告） | high | R4 R6 R7 |
| Anthropic Claude API + 订阅（官方文档） | https://docs.claude.com/en/api/rate-limits ； /en/api/errors ； https://code.claude.com/docs/en/errors.md ； /en/costs | N/A（文档） | proprietary | unknown | code.claude.com/docs/en/costs lastModified 2026-11-25 | high | R4 R6 R2 R5 |
| 智谱 GLM Coding Plan（官方文档） | https://docs.bigmodel.cn/cn/coding-plan/overview ； /cn/faq/api-code.md | N/A（文档） | proprietary | unknown | overview 页 lastModified 2026-11-24 | high | R4 R6 R8 R5 |
| 阿里云百炼 Coding Plan（官方帮助中心） | https://help.aliyun.com/zh/model-studio/coding-plan-faq ； https://www.alibabacloud.com/help/en/model-studio/coding-plan-overview | N/A（文档） | proprietary | unknown | 国际站 overview 页 Updated at 2026-11-27 | high | R4 R6 R8 R5 R7 |
| Kimi / Moonshot Kimi Code 会员（官方帮助中心） | https://www.kimi.com/code/docs/kimi-code/membership.html ； https://www.kimi.com/help/membership/membership-update-rules | N/A（文档） | proprietary | unknown | 未标注 | medium | R4 R6 R7 |
| Google Gemini API（官方文档） | https://aistudio.google.com/docs/rate-limits | N/A（文档） | proprietary | unknown | 未标注 | medium | R4 R6 |
| DeepSeek API（官方文档） | https://api-docs.deepseek.com/quick_start/error_codes | N/A（文档） | proprietary | unknown | 未标注 | low | R6 R5 |

相关开源客户端（仅元数据，来自 `research/_meta/github-meta-2026-11-28.json`，本次未读源码）：

| 名称 | 仓库 | 语言 | 许可证 | star | 最近推送 | 相关度 | 覆盖 |
| :- | :- | :- | :- | :- | :- | :- | :- |
| OpenAI Codex CLI | openai/codex | unknown（元数据未读语言） | Apache-2.0 | 136656 | 2026-11-28 | medium（`/status` 用量解析逻辑） | R6 R7 |
| Claude Code | anthropics/claude-code | unknown | null（元数据） | 157341 | 元数据中 pushed 字段未在摘要中保留 | medium（`anthropic-ratelimit-unified-*` 头处理的 issues） | R6 |
| Gemini CLI | google-gemini/gemini-cli | unknown | Apache-2.0 | 109256 | unknown | low | R6 |
| Qwen Code | QwenLM/qwen-code | unknown | Apache-2.0 | 30992 | unknown | low | R6 |

---

## 二、各项目逐项事实

### 2.1 MiniMax M Plan / Token Plan

1. **M Plan 已取代 Token Plan，档位 Go / Explore / Build，额度以倍数区分。**（verified）
   - 机制：「M Plan 上线后，Token Plan 停止售卖」；旧档位 Plus/Max/Ultra 对应新档位 Go/Explore/Build；历史权益「∞ 限额、150% 周额度」；视频模型 H3 在 Explore/Build 中「不受 5 小时额度限制」。FAQ 给出倍数：Go 1x / Explore 3x / Build 12x。
   - 来源：https://platform.minimax.cn/docs/m-plan/token-plan-notice ； https://platform.minimax.cn/docs/m-plan/faq

2. **双窗口均从首次使用开始计时，窗口到期即恢复到上限；两窗口独立刷新。**（verified）
   - 原文（usage-rules）：「窗口到期即刷新，不受期间使用情况影响。例如，10:00 首次使用，这个 5 小时窗口将在 15:00 结束；即使额度在 12:00 就已用完，也会在 15:00 恢复。」
   - 原文（FAQ）：「两个窗口都从首次使用时开始计时，5 小时窗口持续 5 小时，周窗口持续 7 天。窗口结束后，额度恢复到所在档位的上限，下一次使用时开启新窗口。两个窗口各自独立刷新，5 小时窗口刷新不会恢复本周已用的额度。」
   - 表格：5 小时窗口（非视频模型）/ 周窗口（全部模型），开始计时「第一次使用时」，持续时间 5 小时 / 7 天。
   - 语义归类：固定窗口（fixed-from-first-use），非滑动。
   - 来源：https://platform.minimax.cn/docs/m-plan/usage-rules.md ； https://platform.minimax.cn/docs/m-plan/faq

3. **所有模型共用一份周额度；非视频模型需两个窗口都有剩余才能使用。**（verified）
   - 原文：「M Plan 包含的所有模型共用同一份周额度」；「图片和视频模型仅受周窗口限制，不受 5 小时窗口限制；文本、声音等模型还受 5 小时窗口限制」；「非视频模型需要两个窗口都有剩余额度才能使用」。
   - 来源：https://platform.minimax.cn/docs/m-plan/faq ； https://platform.minimax.cn/docs/m-plan/usage-rules.md

4. **用量查询：套餐用量页面、CLI `mmx quota`、以及公开 API `GET /v1/token_plan/remains`。**（verified）
   - 原文 curl：`curl --location 'https://www.minimax.cn/v1/token_plan/remains' --header 'Authorization: Bearer <API Key>' --header 'Content-Type: application/json'`；控制台 https://platform.minimax.cn/console/usage 。
   - 响应 schema 未在已打开页面中给出（见第四节）。
   - 来源：https://platform.minimax.cn/docs/m-plan/faq

5. **额度耗尽后不会扣账户余额；只能买积分包 / 升级 / 等待 / 换按量 Key。**（verified）
   - 原文：「订阅 Key 只使用 M Plan 额度和积分包…账户余额只有在使用按量计费 API Key 时才会扣除」；扣费顺序「M Plan 额度优先、积分包其次」；降级不支持。
   - 来源：https://platform.minimax.cn/docs/m-plan/faq

6. **订阅 Key 的速率限制（RPM/TPM）与额度是两套独立计量；限流通常约 1 分钟恢复。**（verified）
   - 原文：「速率限制（RPM / TPM）：超出后会限流，通常约 1 分钟恢复，高峰期可能动态收紧」；usage-rules：「额度限制与请求速率限制分别计算」。
   - 按量 API 的速率限制表：MiniMax-M3.1-Flash / M3 免费用户 20 RPM / 1,000,000 TPM，充值用户 200 RPM / 10,000,000 TPM；「主账号和子账号共同享有以下所有速率限制」。
   - 来源：https://platform.minimax.cn/docs/m-plan/faq ； https://platform.minimax.cn/docs/guides/rate-limits.md

7. **M Plan 相关错误码：2056 / 2057 / 2061 / 2062 / 2067 / 2068。**（verified）
   - 2056「超出M Plan资源限制 — 请等待下一个时间段资源释放后，再次尝试」；2057「非 M Plan 订阅 Key」；2061「当前套餐不支持该模型」；2062「超出 M Plan 速率限制；查询用量时也可能表示未订阅 M Plan」；2067「套餐额度已用完，且未开启积分自动消耗」；2068「当前套餐等级不支持该模型」；通用 1002「请求频率超限」、2045/2046/2047「请求频率/Token 用量/连接数增长超限」。排障需提供 Header 中的 `trace_id`。
   - 来源：https://platform.minimax.cn/docs/api-reference/errorcode.md

8. **订阅 Key 与普通 API Key 不能混用；支持 OpenAI 兼容与 Anthropic 兼容协议；地区不一致返回 401。**（verified）
   - 修地区：`mmx config set --key region --value cn|global`。
   - 来源：https://platform.minimax.cn/docs/m-plan/faq ； https://platform.minimax.cn/docs/m-plan/intro.md

### 2.2 OpenAI Codex（订阅）与 OpenAI API（按量）

1. **Codex 用量限制按「每 5 小时本地消息数」计量，并与云端任务共用同一个 5 小时窗口；可能叠加每周限制。**（verified）
   - 原文：「The usage limits for local messages and cloud tasks share a five-hour window. Additional weekly limits may apply.」Plus 每 5 小时本地消息：GPT-5.5 15–80、GPT-5.4 20–100、GPT-5.4 mini 60–350（Pro 为 5x / 20x）。
   - 来源：https://developers.openai.com/codex/pricing

2. **同一份用量同时计入 5 小时与周额度，但两个周期的结束时间可以不同。**（verified）
   - 原文：「On plans with both limits, the same usage counts against the 5-hour and weekly allowances, but those periods can end at different times. For example, your weekly period could end at noon while your current 5-hour period continues until 3 p.m.」
   - 各计划适用：「Go: The monthly allowance. Plus and Business Standard: The 5-hour and weekly allowances. Pro 100, Pro 200, and Pro 500: The weekly allowance.」
   - 来源：https://help.openai.com/en/articles/20001498-how-resets-work-in-codex

3. **开新对话不重置用量；Banked reset 会重启周期并改变下次刷新时间；客服不会代为重置。**（verified）
   - 原文：「Starting a new chat does not reset your usage limits」；banked reset「refreshes your 5-hour and weekly Codex usage windows and changes your weekly reset date」；「OpenAI Support does not reset ChatGPT or Codex usage limits」；banked reset 在剩余 <80% 时可用；助手自动使用需 ≤10%；resets 不叠加。
   - 来源：https://help.openai.com/en/articles/11369540-using-codex-with-your-chatgpt-plan ； https://help.openai.com/en/articles/20001498-how-resets-work-in-codex

4. **在活跃 turn 中触顶时 agent 仍可继续完成该 turn（受 fair use 限制）。**（verified）
   - 原文：「If you reach your usage limits during an active turn, the agent will be able to continue working on that turn, subject to fair use limits.」Enterprise/Edu 弹性定价「no fixed rate limits - usage scales with credits」。
   - 来源：https://developers.openai.com/codex/pricing

5. **查询方式：CLI `/status`（CLI 内）与 `/usage`；Codex 用量与其他 agentic 功能共享。**（verified）
   - 原文：「Codex usage limits are shared with other agentic features」。
   - 来源：https://developers.openai.com/codex/pricing ； https://help.openai.com/en/articles/11369540-using-codex-with-your-chatgpt-plan

6. **OpenAI API 限流维度 RPM / RPD / TPM / TPD / IPM，定义在组织级与项目级；响应头 `x-ratelimit-*`。**（verified）
   - 原文：「Rate limits are measured in five ways: RPM, RPD, TPM, TPD, and IPM」；「defined at the organization level and at the project level, not user level」；示例头：`x-ratelimit-limit-requests: 60`、`x-ratelimit-limit-tokens: 150000`、`x-ratelimit-remaining-requests: 59`、`x-ratelimit-remaining-tokens: 149984`、`x-ratelimit-reset-requests: 1s`、`x-ratelimit-reset-tokens: 6m0s`；「unsuccessful requests contribute to your per-minute limit」；建议指数退避 + jitter；微调限额查询 `https://api.openai.com/v1/fine_tuning/model_limits`。
   - 来源：https://platform.openai.com/docs/guides/rate-limits

7. **429 / 503 错误文案。**（verified）
   - 429「Rate limit reached for requests」；429「You exceeded your current quota, please check your plan and billing details」；503「The engine is currently overloaded」；503「Slow Down」（保持一致速率 ≥15 分钟）；「Wait until your rate limit resets (one minute)」。
   - 来源：https://platform.openai.com/docs/guides/error-codes

### 2.3 Anthropic Claude API（按量）与 Claude 订阅（Pro/Max/Team）

1. **API 限流用令牌桶算法连续补充，而非固定间隔重置。**（verified）
   - 原文：「We use the token bucket algorithm… capacity is continuously replenished up to your maximum limit, rather than being reset at fixed intervals」；「a rate of 60 requests per minute (RPM) may be enforced as 1 request per second」；按模型分别限制；维度 RPM / ITPM / OTPM；`cache_read_input_tokens` 对多数模型不计入 ITPM；OTPM 以 `max_tokens` 估算。
   - 来源：https://docs.claude.com/en/api/rate-limits

2. **429 带 `retry-after`；响应头 `anthropic-ratelimit-{requests,tokens,input-tokens,output-tokens}-{limit,remaining,reset}`，reset 为 RFC 3339。**（verified）
   - `retry-after`「The number of seconds to wait until you can retry the request. Earlier retries will fail.」；remaining「rounded to the nearest thousand」；`anthropic-ratelimit-tokens-*` 显示当前最严格的限制；`anthropic-priority-input-tokens-*` / `anthropic-priority-output-tokens-*` 仅 Priority Tier。
   - 来源：https://docs.claude.com/en/api/rate-limits

3. **错误结构：429 `rate_limit_error`、529 `overloaded_error`；SSE 流可能在 200 之后才出错；每个响应带 `request-id` 头。**（verified）
   - 原文：「When receiving a streaming response via SSE, it's possible that an error can occur after returning a 200 response」；body 形如 `{"type":"error","error":{"type":"not_found_error","message":"..."},"request_id":"req_..."}`。
   - 来源：https://docs.claude.com/en/api/errors

4. **订阅侧：Claude Code 官方文档称之为「rolling five-hour window」与「weekly window」，用量同时计入两者，跨全部模型共享。**（verified）
   - 原文（costs）：「each member's Claude Code usage draws from a per-seat allowance that resets on a rolling five-hour window and a weekly window」；原文（errors）：「Subscription plans include a rolling usage allowance」；「The session and weekly limits are shared across all models, so switching models doesn't restore access」；「Usage counts against the session and weekly allowances at the same time. A single burst of heavy activity… can exhaust the weekly allowance before the session window resets.」
   - 窗口起点（首条消息 vs 固定时刻）未在已打开页面中说明；support.claude.com 不可达（见第四节）。
   - 来源：https://code.claude.com/docs/en/costs ； https://code.claude.com/docs/en/errors.md

5. **Claude Code 通过「是否带 unified quota headers」区分计划配额 429 与临时限流 429；存在 `anthropic-ratelimit-unified-overage-status` / `anthropic-ratelimit-unified-representative-claim` 头。**（verified）
   - 原文：「Claude Code tells these apart from your plan limit by the absence of the unified quota headers a real limit response carries」；「When you're signed in with a claude.ai subscription, this includes 429 throttles that don't carry your plan's quota headers」；「an out-of-credits 429 with no anthropic-ratelimit-unified-overage-status or anthropic-ratelimit-unified-representative-claim header」。
   - 错误文案示例：「You've hit your session limit · resets 3:45pm」「You've hit your weekly limit · resets Mon 12:00am」「Server is temporarily limiting requests (not your usage limit)」。
   - 来源：https://code.claude.com/docs/en/errors.md

6. **客户端重试策略：最多 10 次指数退避；`x-should-retry: false` 时不重试；529 不计入配额；`/usage` 查询端点本身也会被限流。**（verified）
   - 原文：「Claude Code retries transient failures up to 10 times with exponential backoff」；`CLAUDE_CODE_MAX_RETRIES` 默认 10（上限 15）；「Temporary 429 throttles, but not a gateway's spend-limit 429, which isn't a throttle」；「A 529 is not your usage limit and doesn't count against your quota」；costs 页：「rate limited until 3:14am … means Claude Code can't fetch your plan limits again until then」。
   - 来源：https://code.claude.com/docs/en/errors.md ； https://code.claude.com/docs/en/costs

### 2.4 智谱 GLM Coding Plan

1. **套餐同时设每 5 小时与每周额度，以「积分」计量。**（verified）
   - Lite 2,000 / 5h、10,000 / 周；Pro 12,000 / 60,000；Max 28,000 / 140,000。
   - 来源：https://docs.bigmodel.cn/cn/coding-plan/overview

2. **5 小时积分「动态刷新」；周积分自下单起以 7 天为周期；升级立即刷新，续费不重置。**（verified）
   - 原文：「5 小时积分：采用动态刷新机制，积分额度在请求消耗 5 小时后刷新重置。」「周积分：自套餐下单时起，以 7 天为一个周期刷新。」「已订阅用户升级套餐后，积分额度将按新套餐档位立即刷新；续费不会触发积分额度重置」。
   - 「动态刷新」究竟是滑动窗口还是以某次请求为锚的固定窗口，文档表述有歧义；错误码 1316 的 `{next_flush_time}` 暗示存在单一刷新时刻（见第四节）。
   - 来源：https://docs.bigmodel.cn/cn/coding-plan/overview

3. **积分计算公式与高峰折扣。**（verified）
   - 「模型消耗积分数=（输入 Token × Input 抵扣系数 + 缓存命中 Token × Cached Input 抵扣系数 + 输出 Token × Output 抵扣系数）/ 10000」；「MCP 消耗积分数=调用次数 × Output 抵扣系数」；GLM-5.4 系数 4.6/1.1/16，GLM-5.3 6.9/1.7/24，GLM-5.3-Flash 1.15/0.28/4，MCP 1.2；「非高峰时段内，模型调用按基础积分消耗的 50% 抵扣」，高峰「每周一至周五的 14:00～18:00（UTC+8）」。
   - 来源：https://docs.bigmodel.cn/cn/coding-plan/overview

4. **额度耗尽不消耗其他资源包/余额；必须等下一个 5 小时周期。**（verified）
   - 原文：「当套餐额度耗尽后，需要等待下一个 5 小时周期恢复额度，系统不会继续消耗您的其他资源包/账户余额」；用量页 https://www.bigmodel.cn/coding-plan/personal/usage 。
   - 来源：https://docs.bigmodel.cn/cn/coding-plan/overview

5. **业务错误码放在 HTTP 429 body 中，部分带 `${next_flush_time}`。**（verified）
   - 1113 欠费；1302 用户速率限制；1305 访问量过大/平台过载；1308「已达到 ${number} ${unit} 的使用上限。您的限额将在 ${next_flush_time} 重置」；1309 套餐到期；1310「已达到每周/每月使用上限…${next_flush_time}」；1311 模型不在套餐；1313 公平使用策略；1316「已达到 5 小时使用上限…限额将在 {next_flush_time} 重置」；1317「已达到 7 天使用上限…」；body 形如 `{"error":{"code":"1001","message":"..."}}`；SSE 中途错误通过 `finish_reason` 返回。
   - 来源：https://docs.bigmodel.cn/cn/faq/api-code.md

6. **速率限制按并发数（非 RPM）计，Coding Plan 并发按档位动态分配，不可申请调整；额度重置卡可重开窗口。**（verified）
   - 原文：「速率限制 = 并发请求数限制」per model / tier；Coding Plan 并发「Lite 1 project, Pro 1-2, Max 2+」「暂不支持申请调整」；额度重置卡分「5 小时限额重置 / 周限额重置」，「从使用时刻起重新计算下一个重置时间点」。
   - 来源：https://docs.bigmodel.cn/cn/api/rate-limit.md ； https://docs.bigmodel.cn/cn/coding-plan/faq

7. **仅限指定工具、禁止共享/中转，违规可封号。**（verified）
   - 原文：「禁止账号共享或多人共用」「仅限指定工具使用」「3 次以上违规可能会被封禁账号」；「倒卖、中转、套利」永久封禁；「不可以…共享一个订阅套餐」；不用 Coding Plan API Key 时报「1113 余额不足」。
   - 来源：https://docs.bigmodel.cn/cn/coding-plan/usage-notes.md ； https://docs.bigmodel.cn/cn/coding-plan/faq

### 2.5 阿里云百炼 Coding Plan（现标记 legacy，由 Token Plan 接替）

1. **5 小时额度是真正的滑动窗口：每分钟自动释放 5 小时前消耗的额度；周额度每周一 00:00（UTC+8）重置；月额度按订阅日 00:00 重置。**（verified）
   - 原文（国际站）：「5-hour quota: rolling recovery — quota consumed 5 hours earlier is automatically released every minute. Example: 100 calls used at 10:00 → 100 calls restored at 15:00; 50 calls used at 10:30 → 50 calls restored at 15:30.」「Weekly quota: resets every Monday at 00:00:00 (UTC+08:00).」「Monthly quota: resets at 00:00:00 (UTC+08:00) on the subscription day of the next month.」
   - 国内站 overview 页未包含这段滚动说明，仅 FAQ 提到「等待 5 小时后额度自动恢复」。
   - 来源：https://www.alibabacloud.com/help/en/model-studio/coding-plan-overview ； https://help.aliyun.com/zh/model-studio/coding-plan-faq

2. **额度按「模型调用次数」而非 Token 计量；Pro 6,000 / 5h、45,000 / 周、90,000 / 月。**（verified）
   - 原文：「Coding Plan 的额度消耗与 Token 消耗无关，只与模型调用次数有关」；「A simple task consumes about 5-10 calls, and a complex task about 10-30+ calls」；国内站 Pro ¥39.9 首月 / ¥100 / ¥200，Lite 1,200 / 9,000 / 18,000（Lite 自 2026-04-13 停止续费）。
   - 来源：https://help.aliyun.com/zh/model-studio/coding-plan-faq ； https://help.aliyun.com/zh/model-studio/coding-plan-overview ； https://www.alibabacloud.com/help/en/model-studio/coding-plan-overview

3. **额度耗尽报错且不自动转按量付费；错误以字符串区分窗口。**（verified）
   - `hour allocated quota exceeded`（每 5 小时请求额度已用完）；`week allocated quota exceeded`（周一 00:00 重置）；`month allocated quota exceeded`（订阅月对应日 00:00）；`concurrency allocated quota exceeded`（动态并发上限）；`429 usage allocated quota exceeded`（密集请求，「通常等待一小时后即可恢复」）。
   - 来源：https://help.aliyun.com/zh/model-studio/coding-plan-faq

4. **独立 Key 与 Base URL；不支持 OpenAI Responses API；仅限 Coding Agents；禁止共享与脚本调用。**（verified）
   - Key 前缀 `sk-sp-xxx`；Base URL 国内站 `https://coding.dashscope.aliyuncs.com/v1`（OpenAI）/ `https://coding.dashscope.aliyuncs.com/apps/anthropic`（Anthropic），国际站 `https://coding-intl.dashscope.aliyuncs.com/...`；仅支持 Chat Completions + Anthropic Messages；「Coding Plan is currently only available for Coding Agents」；「Using the plan API Key for calls beyond the permitted scope will be considered a violation or abuse, and may result in suspension of the subscription or blocking of the API Key」；「sharing is prohibited」。用错 Base URL 返回 403 `invalid api-key`。
   - 来源：https://help.aliyun.com/zh/model-studio/coding-plan-faq ； https://www.alibabacloud.com/help/en/model-studio/coding-plan-overview

5. **用量查看仅展示套餐总额度，无按模型拆分；每个账号一把 Key。**（verified）
   - 来源：https://help.aliyun.com/zh/model-studio/coding-plan-faq

6. **国际站文档导航已出现「Token Plan」及其「Subscription and Usage」API 与「Usage and quota」页。**（verified，仅导航条目；内容未打开）
   - 来源：https://www.alibabacloud.com/help/en/model-studio/coding-plan-overview（页面左侧导航）

### 2.6 Kimi / Moonshot Kimi Code 会员

1. **新会员套餐（Plus 及以上）Kimi Code 为滚动 5 小时限额、无周限额；旧套餐保留滚动 5 小时 + 周限额。**（verified）
   - 原文：「新会员套餐（Plus 及以上）的 Kimi Code 有滚动 5 小时用量限额，无周限额；旧套餐保留滚动 5 小时限额和周限额」；「新会员取消每周额度限制，仅保留每 5 小时的滚动频率窗口」；按 token 计量的共享配额池。
   - 来源：https://www.kimi.com/help/membership/membership-update-rules ； https://www.kimi.com/code/docs/kimi-code/membership.html

2. **旧套餐周限额按订阅起始时间每 7 天重置；月额度按订阅周期刷新。**（verified）
   - 原文：旧套餐周限额「按订阅起始时间每 7 天重置」；月额度例：12 月 1 日 15:00 开通 → 1 月 1 日 15:00 刷新。
   - 来源：https://www.kimi.com/help/membership/membership-update-rules

3. **所有登录设备与 API Key 共享同一套配额；加油包最后扣；保证最后一次模型调用完成。**（verified）
   - 原文：「所有登录设备和 API Key 共享同一套配额」；加油包（Extra Usage）「先扣订阅等限时额度，加油包最后扣」；「会保证「最后一次模型调用」即使计费超限也完成，但不保证整个任务一定跑完」；「当前正在进行的任务可以正常完成」。
   - 来源：https://www.kimi.com/code/docs/kimi-code/membership.html ； https://www.kimi.com/help/membership/membership-update-rules

4. **查询方式：CLI `/usage` 与 Kimi Code 控制台；错误参考页存在但未打开。**（verified / 未打开部分见第四节）
   - 来源：https://www.kimi.com/code/docs/kimi-code/membership.html

### 2.7 Google Gemini API

1. **限流维度 RPM / TPM / RPD，按项目而非按 API Key；RPD 在太平洋时间午夜重置。**（verified）
   - 原文：「Rate limits are applied per project, not per API key. Requests per day (RPD) quotas reset at midnight Pacific time.」；「exceeding any of them will trigger a rate limit error」。
   - 来源：https://aistudio.google.com/docs/rate-limits

2. **按消费金额的限流在滚动 10 分钟窗口内评估，超出返回 `429 RESOURCE_EXHAUSTED`。**（verified）
   - 原文：「These limits are evaluated on a rolling 10-minute window」；Tier 1 $10 / 10 分钟，Tier 2、3 $200 / 10 分钟，Free 不适用；「If you hit a spend-based rate limit, the API returns a 429 RESOURCE_EXHAUSTED error」。
   - 来源：https://aistudio.google.com/docs/rate-limits

3. **用量层级 Free / Tier 1 / Tier 2 / Tier 3 与具体限额示例。**（verified）
   - Tier 2 条件「Paid $100 + 3 days from first successful payment」，Tier 3「Paid $1,000 + 30 days」；Gemini Decision 1：Free 200 RPM / 50,000 TPM / 10,000 RPD，Tier 1 1,500 / 1,000,000 / 50,000，Tier 2 5,000 / 4,000,000 / Unlimited；Grounding with Google Search 默认 1,500 RPD / project；Priority inference 默认为标准限额的 0.3x；限额查看 https://aistudio.google.com/rate-limit 。
   - 来源：https://aistudio.google.com/docs/rate-limits

4. **Gemini 订阅（Google AI Pro / CLI）窗口规则本次未查。**（unverified，见第四节）

### 2.8 DeepSeek API

1. **错误码表含 429 Rate Limit Reached 与 503 Server Overloaded；官方建议 429 时切换到其他 LLM 服务商。**（verified）
   - 原文：429「Rate Limit Reached — You are sending requests too quickly」→「temporarily switch to the APIs of alternative LLM service providers」；402 Insufficient Balance；422；500；503「Server Overloaded」。
   - 来源：https://api-docs.deepseek.com/quick_start/error_codes

2. **同时提供 OpenAI 兼容与 Anthropic 兼容 Base URL。**（verified）
   - `base_url` `https://api.deepseek.com`（OpenAI）、`https://api.deepseek.com/anthropic`（Anthropic）；模型 `deepseek-v4-flash`、`deepseek-v4-pro`。
   - 来源：https://api-docs.deepseek.com/quick_start/rate_limit（该 URL 实际重定向到「Your First API Call」内容）

3. **具体 RPM/TPM 限流数值未获取。**（unverified，见第四节）

---

## 三、跨项目的共识与分歧

### 3.1 「每 5 小时」窗口的语义分类（基于已打开的一手来源）

| 语义 | 厂商 | 关键原文 | 对网关的含义 |
| :- | :- | :- | :- |
| 固定窗口、首次使用起算、到期恢复满额 | MiniMax | 「10:00 首次使用…15:00 结束；即使额度在 12:00 就已用完，也会在 15:00 恢复」 | 有确定的恢复时刻；下架到该时刻即可回池 |
| 滑动窗口、按分钟释放 5 小时前的用量 | 阿里云 Coding Plan | 「quota consumed 5 hours earlier is automatically released every minute」 | 无单一恢复时刻，只能随时间逐步回池 |
| 「滚动」窗口（官方用词 rolling，起点未说明） | Anthropic（Claude Code 文档）、Kimi、OpenAI Codex（周期结束时间可与周窗口不同） | 「rolling five-hour window」「滚动 5 小时用量限额」「those periods can end at different times」 | 客户端展示 `resets <time>`，网关应读取上游给出的 reset 时间而非自行推算 |
| 「请求消耗 5 小时后刷新」（表述有歧义） | 智谱 | 「积分额度在请求消耗 5 小时后刷新重置」+ 错误码 `{next_flush_time}` | 以错误码里的 `next_flush_time` 为准 |
| 令牌桶连续补充（非窗口） | Anthropic API、OpenAI API（reset 头为 `1s`/`6m0s` 时长） | 「capacity is continuously replenished…rather than being reset at fixed intervals」 | 用 `retry-after` / `x-ratelimit-reset-*` 做短退避，不应下架 |
| 滚动 10 分钟消费额窗口 | Gemini API | 「evaluated on a rolling 10-minute window」 | `429 RESOURCE_EXHAUSTED` 短退避 |

周/月窗口的锚点也不一致：MiniMax 首次使用起 7 天；智谱下单起 7 天周期（升级刷新、续费不刷新）；Kimi 旧套餐订阅起每 7 天，月额度按订阅周期；阿里云周一 00:00（UTC+8）日历对齐，月额度按订阅日；OpenAI 周期结束时间可变（banked reset 会改变 reset date）；Gemini RPD 太平洋时间午夜。

### 3.2 厂商如何告知配额状态

| 信号类型 | 有 | 无 / 未文档化 |
| :- | :- | :- |
| 响应头 | Anthropic API：`retry-after`、`anthropic-ratelimit-*`；订阅侧 `anthropic-ratelimit-unified-*`（Claude Code 文档提及）；OpenAI API：`x-ratelimit-*` | MiniMax、智谱、阿里云、Kimi、Gemini、DeepSeek 的已打开页面均未给出配额头 |
| 错误码 / 文案 | 智谱 1316/1317/1310/1308 带 `{next_flush_time}`；MiniMax 2056/2062/2067；阿里云 `hour/week/month allocated quota exceeded`；Gemini `429 RESOURCE_EXHAUSTED`；Anthropic `rate_limit_error`(429)/`overloaded_error`(529)；OpenAI 429 文案 | Kimi 错误参考页未打开 |
| 主动查询 | MiniMax `GET /v1/token_plan/remains`、`mmx quota`；OpenAI `/status`、`/usage`；Kimi `/usage`；Anthropic `/usage`（端点自身可被限流）；阿里云 Token Plan 有「Subscription and Usage」API（未打开） | 智谱仅控制台页面；阿里云 Coding Plan 仅控制台且只有总额度 |

### 3.3 共识

- 5 小时短窗 + 周/月长窗的双层结构已成为订阅型编码产品的行业默认（MiniMax、智谱、阿里云、Kimi 旧套餐、OpenAI、Anthropic 均如此）。
- 短窗刷新不恢复长窗额度（MiniMax 明示；Anthropic「same time」；OpenAI「same usage counts against…」）。
- 订阅 Key 与按量 Key 严格分离；订阅额度耗尽不自动回退余额（MiniMax、智谱、阿里云）。
- 超额付费路径普遍存在：MiniMax 积分包、Kimi 加油包、OpenAI credits、Anthropic usage credits、智谱额度重置卡。
- 订阅产品普遍同时提供 OpenAI 兼容与 Anthropic 兼容入口（MiniMax、阿里云、DeepSeek），但阿里云不支持 Responses API。
- 额度耗尽与速率限制（RPM/TPM/并发）是两套独立计量（MiniMax、智谱、阿里云均明示）。

### 3.4 分歧与特例

- 周额度是否保留：Kimi 新套餐取消；OpenAI Pro 仅周额度；Go 仅月额度。
- 计量单位：请求次数（阿里云）、积分系数（智谱）、相对用量（MiniMax）、token（Kimi）、本地消息数（OpenAI）——网关无法跨厂商统一「用量」。
- 工具限制与封号条款：阿里云、智谱明确禁止共享/中转/非工具调用并写出封号后果；MiniMax、Kimi 已打开页面未见同等措辞（未查完）。
- 429 是否携带恢复时间：智谱有 `next_flush_time`，Anthropic 有 `retry-after`，阿里云只有字符串，MiniMax 仅文案「等待下一个时间段」。

### 3.5 对 TGW 本地阈值建模（R4 / R6 / R2）的含义

1. **三类上游信号必须分开处理**：配额窗口耗尽（分钟到天的恢复）、瞬时限流（秒到分钟）、过载（529/503/1305/2064，与配额无关）。只有第一类应触发「下架到上游给出的 reset 时刻」；第二类用 `retry-after` 或短退避；第三类走健康探测与快速故障切换。
2. **不要试图本地精确复算上游剩余额度**：窗口起算方式有四种，单位各异，且 Anthropic/OpenAI 都可能出现「5h 窗口与周窗口结束时间不同」。本地只能以「上游返回的 reset 时间」为主、「近期用量估算」为辅。
3. **同一上游 Key 需维护多条独立限流状态**（短窗 / 长窗 / RPM / 并发），任一耗尽即视为不可用，分别恢复。
4. **订阅 Key 耗尽 = 硬失败**（不回退余额），网关应立即切到另一个上游（另一个订阅 Key 或按量 Key）。
5. **流式中途错误要透传**：Anthropic SSE 可能在 200 后出错；智谱通过 `finish_reason` 返回；Kimi/OpenAI 保证最后一次调用或当前 turn 完成——网关不应在流已经开始后重试同一请求。
6. **网关自身的 Key 窗口阈值（N/天、M/5h）是本地策略**，可独立于上游语义选择固定或滑动；但若想与上游对齐，MiniMax 式「首次使用起算 + 到期恢复满额」最容易在本地实现，阿里云式滑动窗口需要按分钟衰减。
7. **R8/ToS 风险**：订阅 Key 格式（`sk-sp-`、订阅 Key）与专用 Base URL（`coding.dashscope`）可被厂商识别；经网关多用户复用一个订阅 Key 在阿里云/智谱条款下属违规，设计上应把「订阅上游」标记为高风险、限制为其预期用途，并在管理面明示。
8. **R7 可观测**：只有 MiniMax 提供公开用量 API；其余只能被动采样错误码/响应头，辅以低频探测；Anthropic `/usage` 端点自身也会被限流，需要缓存最近值。

---

## 四、未解决 / 需要深读源码才能确认的问题

1. **Anthropic 订阅窗口的官方帮助文章未打开**：support.claude.com（Intercom）两次返回 `MCP error -500 Network error`；WebSearch 仅返回 HN 讨论。Pro/Max 的 5 小时窗口起点、周额度重置规则只有 Claude Code 文档的「rolling five-hour window」一句，记 unverified。
2. **`anthropic-ratelimit-unified-*` 头的完整字段集**：Claude Code 文档只提到 `unified-overage-status` 与 `unified-representative-claim` 两个名字，官方 API 文档 rate-limits 页没有这组头；需读 anthropics/claude-code issues 或抓包样本。
3. **MiniMax `GET /v1/token_plan/remains` 的响应 schema**：FAQ 只给 curl，llms.txt 中没有对应 API 参考页；是否有 `reset_at` 类字段未知。
4. **智谱 5 小时「动态刷新」的精确语义**：滑动窗口还是以某次请求为锚的固定窗口；`{next_flush_time}` 是否在每次 1316 响应中都存在。
5. **DeepSeek 限流数值**：`https://api-docs.deepseek.com/quick_start/rate_limit` 重定向到「Your First API Call」，RPM/TPM 与 429 细节未获取。
6. **Gemini 订阅（Google AI Pro / Gemini CLI）窗口规则**：本次只查了 API 侧；CLI 的 5 小时窗口未查。
7. **Kimi Code 错误参考页**（membership 页链接的「错误参考」）未打开，429 文案与 reset 字段未知。
8. **阿里云 Token Plan「Subscription and Usage」API 与「Usage and quota」页**：国际站导航中出现，内容未打开；可能是国内厂商中第二个公开用量 API。
9. **OpenAI Codex 5 小时窗口的起点**：帮助中心只说「periods can end at different times」「Starting a new chat does not reset」，未明说首条消息起算还是固定时刻；需读 openai/codex 源码或 `/status` 输出格式。
10. **阿里云国内站与国际站文档不一致**：滚动恢复说明只在英文版 overview 出现，中文版没有；国内站是否同样按分钟释放需核实。
11. **工具故障记录**：WebFetch、Bash(curl)、WebSearch 在本次多次因「auto mode cannot determine the safety」分类器不可用失败，改用 webReader 后完成；未执行任何下载代码，未克隆仓库。

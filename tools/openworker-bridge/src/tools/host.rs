//! 应用工具通道与关联门（契约第 10.2、10.5 节）。
//!
//! `ToolHost` 在协议循环、事件泵与回调任务之间共享：
//!
//! - 协议循环把决定交给引擎**之前**登记「已决定的交互号」；收到 `tool.result` 时 `resolve`。
//! - 事件泵读到 `tool_started` 时登记 `(session, turn, call) → 交互号`。
//! - 回调里 `call`：等映射、过门、发 `tool.request`、等结果。

use std::collections::{BTreeMap, BTreeSet};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use openworker_sdk::{ToolContext, ToolFailure};
use serde_json::{json, Value};
use tokio::sync::oneshot;

use crate::proto::{PROGRESS, TOOL_REQUEST};
use crate::run::Sink;

use super::digest_for;

/// 回调先于 `tool_started` 到达时等映射的上限；等 `tool.result` 的上限（短于 SDK 的 70 秒）。
pub const START_WAIT: Duration = Duration::from_secs(10);
pub const RESULT_WAIT: Duration = Duration::from_secs(60);
const POLL: Duration = Duration::from_millis(50);

/// 一次回调的调用键（来自 `ToolContext`）与模型侧工具名。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CallKey {
    pub session: String,
    pub turn: String,
    pub call: String,
    pub tool: String,
}

impl CallKey {
    fn id(&self) -> String {
        format!("{}\u{0}{}\u{0}{}", self.session, self.turn, self.call)
    }
}

/// 已交给引擎的决定（按 SDK 交互号）。
#[derive(Debug, Clone, PartialEq, Eq)]
struct Decided {
    tool: String,
    digest: Option<String>,
    authorization_id: String,
}

/// 事件泵读到的 `tool_started`。
#[derive(Debug, Clone, PartialEq, Eq)]
struct Started {
    session: String,
    turn: Option<String>,
    call: String,
    interaction: Option<String>,
    tool: String,
    digest: Option<String>,
}

/// 已发出、还在等 `tool.result` 的请求。
#[derive(Debug)]
struct Pending {
    seq: u32,
    call: String,
    turn: String,
    reply: oneshot::Sender<Result<Value, Gate>>,
}

/// 回调的结局：声明的失败（模型看到原因，本轮继续）与未声明的失败（引擎结束本轮）。
#[derive(Debug, Clone, PartialEq, Eq)]
enum Gate {
    Declared(String),
    Undeclared(String),
}

#[derive(Debug, Default)]
struct State {
    decided: BTreeMap<String, Decided>,
    started: Vec<Started>,
    passed: BTreeSet<String>,
    pending: BTreeMap<String, Pending>,
    asked: u32,
}

pub struct ToolHost {
    sink: Arc<Mutex<Box<dyn Sink>>>,
    state: Mutex<State>,
    /// 等映射与等结果的上限（生产是 `START_WAIT` / `RESULT_WAIT`；测试调短）。
    start_wait: Duration,
    result_wait: Duration,
}

impl ToolHost {
    pub fn new(sink: Arc<Mutex<Box<dyn Sink>>>) -> Arc<Self> {
        Self::with_waits(sink, START_WAIT, RESULT_WAIT)
    }

    pub fn with_waits(sink: Arc<Mutex<Box<dyn Sink>>>, start_wait: Duration, result_wait: Duration) -> Arc<Self> {
        Arc::new(Self { sink, state: Mutex::new(State::default()), start_wait, result_wait })
    }

    /// 协议循环把决定交给引擎之前登记（契约第 10.2 节第 3 步）。
    pub fn record_decided(&self, sdk_id: &str, tool: &str, args: &Value, authorization_id: &str) {
        let decided = Decided {
            tool: tool.to_owned(),
            digest: digest_for(tool, args),
            authorization_id: authorization_id.to_owned(),
        };
        self.state.lock().unwrap().decided.insert(sdk_id.to_owned(), decided);
    }

    /// 事件泵读到 `tool_started` 时登记。同一条事件被重放时幂等；内容不同才是第二条（一对多）。
    pub fn record_started(
        &self,
        session: &str,
        turn: Option<&str>,
        call: &str,
        interaction: Option<&str>,
        tool: &str,
        args: Option<&Value>,
    ) {
        let item = Started {
            session: session.to_owned(),
            turn: turn.map(str::to_owned),
            call: call.to_owned(),
            interaction: interaction.map(str::to_owned),
            tool: tool.to_owned(),
            digest: args.and_then(|a| digest_for(tool, a)),
        };
        let mut st = self.state.lock().unwrap();
        if !st.started.contains(&item) {
            st.started.push(item);
        }
    }

    /// 收到 `tool.result`：按 `requestId` 找到等待中的请求，核对 `replyTo`、调用号与回合号后交结果。
    /// 返回假表示这帧不属于任何等待中的请求（重复、迟到），丢弃——不是协议错误（契约第 10.2 节第 8 步）。
    pub fn resolve(&self, body: &Value) -> bool {
        let (Some(request_id), Some(reply_to)) = (body["requestId"].as_str(), body["replyTo"].as_u64()) else {
            return false;
        };
        let mut st = self.state.lock().unwrap();
        let Some(p) = st.pending.get(request_id) else {
            return false;
        };
        if u64::from(p.seq) != reply_to
            || body["callId"].as_str() != Some(p.call.as_str())
            || body["turnId"].as_str() != Some(p.turn.as_str())
        {
            return false;
        }
        let Some(p) = st.pending.remove(request_id) else {
            return false;
        };
        drop(st);
        let result = &body["result"];
        let answer = match result.as_object() {
            None => Err(Gate::Undeclared("tool.result 的 result 不是对象".into())),
            Some(r) if r.get("ok") == Some(&Value::Bool(true)) => Ok(result.clone()),
            Some(r) => Err(Gate::Declared(format!(
                "{}：{}",
                r.get("code").and_then(Value::as_str).unwrap_or("invalid"),
                r.get("summary").and_then(Value::as_str).unwrap_or("工具没有执行")
            ))),
        };
        // 发送失败说明回调已不在等（超时或被取消）：结果丢弃，没有副作用。
        let _ = p.reply.send(answer);
        true
    }

    /// 这次执行不再需要工具结果（取消、终帧、退出）：还在等的回调得到「执行已结束」。
    pub fn abandon(&self) {
        self.state.lock().unwrap().pending.clear();
    }

    /// 应用工具回调的统一入口（五个工具都走这里）。
    pub async fn call(&self, args: Value, ctx: ToolContext) -> anyhow::Result<Value> {
        let tool = ctx.model_alias.clone().unwrap_or_else(|| ctx.qualified_name.replace('.', "__"));
        let key = CallKey { session: ctx.session_id.clone(), turn: ctx.turn_id.clone(), call: ctx.call_id.clone(), tool };
        self.invoke(args, key).await
    }

    /// 关联门 → `tool.request` → 等 `tool.result`。声明的失败是 `ToolFailure`（模型看到原因，
    /// 本轮继续）；其余错误是未声明的失败（引擎结束本轮，TGW 转待核对）。
    pub async fn invoke(&self, args: Value, key: CallKey) -> anyhow::Result<Value> {
        match self.roundtrip(args, &key).await {
            Ok(value) => Ok(value),
            Err(Gate::Declared(message)) => Err(ToolFailure::new(message).into()),
            Err(Gate::Undeclared(why)) => anyhow::bail!("关联门拒绝执行工具：{why}"),
        }
    }

    /// 关联门 → `tool.request` → 等 `tool.result`。
    async fn roundtrip(&self, args: Value, key: &CallKey) -> Result<Value, Gate> {
        let args_digest = digest_for(&key.tool, &args).ok_or_else(|| Gate::Undeclared("回调参数不是对象".into()))?;
        let started = self.await_started(&key).await?;
        let interaction = started.interaction.clone().ok_or_else(|| Gate::Undeclared("tool_started 没有交互号".into()))?;
        let decided = self.state.lock().unwrap().decided.get(&interaction).cloned();
        let decided = decided.ok_or_else(|| Gate::Undeclared(format!("交互 {interaction} 没有对应的决定")))?;
        if started.tool != key.tool || decided.tool != key.tool {
            return Err(Gate::Undeclared("工具名与决定或事件不一致".into()));
        }
        if started.digest.as_ref() != Some(&args_digest) || decided.digest.as_ref() != Some(&args_digest) {
            return Err(Gate::Undeclared("参数与决定或 tool_started 事件不一致".into()));
        }
        if !self.state.lock().unwrap().passed.insert(key.id()) {
            return Err(Gate::Undeclared("这个调用已经放行过".into()));
        }
        self.request(args, &key, interaction, &decided.authorization_id).await
    }

    /// 等 `(session, turn, call)` 的 `tool_started` 映射；回调先于事件到达时轮询到超时。
    async fn await_started(&self, key: &CallKey) -> Result<Started, Gate> {
        let deadline = tokio::time::Instant::now() + self.start_wait;
        loop {
            let found: Vec<Started> = {
                let st = self.state.lock().unwrap();
                st.started
                    .iter()
                    .filter(|s| {
                        s.session == key.session
                            && s.call == key.call
                            && (s.turn.is_none() || s.turn.as_deref() == Some(key.turn.as_str()))
                    })
                    .cloned()
                    .collect()
            };
            if found.len() > 1 {
                return Err(Gate::Undeclared("同一个调用有多条不一致的 tool_started".into()));
            }
            if let Some(s) = found.first() {
                return Ok(s.clone());
            }
            if tokio::time::Instant::now() >= deadline {
                return Err(Gate::Undeclared("等 tool_started 映射超时".into()));
            }
            tokio::time::sleep(POLL).await;
        }
    }

    /// 发 `progress{wait}` 与 `tool.request`，在 `RESULT_WAIT` 内等结果。
    async fn request(&self, args: Value, key: &CallKey, interaction: String, authorization_id: &str) -> Result<Value, Gate> {
        let (tx, rx) = oneshot::channel();
        let request_id = {
            let mut st = self.state.lock().unwrap();
            st.asked += 1;
            let request_id = format!("tool-{}", st.asked);
            let body = json!({
                "requestId": request_id,
                "sessionId": key.session,
                "turnId": key.turn,
                "callId": key.call,
                "sdkInteractionId": interaction,
                "authorizationId": authorization_id,
                "tool": key.tool,
                "args": args,
            });
            let mut sink = self.sink.lock().unwrap();
            // 先发 progress{wait}，再取 tool.request 实际会用的序号（replyTo 按它核对），登记之后才发请求。
            let wait = json!({"kind": "wait", "summary": "", "cursor": 0});
            if let Err(e) = sink.send(PROGRESS, wait) {
                return Err(Gate::Undeclared(format!("写 progress 失败：{e}")));
            }
            let seq = sink.next_seq();
            st.pending.insert(request_id.clone(), Pending { seq, call: key.call.clone(), turn: key.turn.clone(), reply: tx });
            if let Err(e) = sink.send(TOOL_REQUEST, body) {
                st.pending.remove(&request_id);
                return Err(Gate::Undeclared(format!("写 tool.request 失败：{e}")));
            }
            request_id
        };
        match tokio::time::timeout(self.result_wait, rx).await {
            Ok(Ok(Ok(value))) => Ok(value),
            Ok(Ok(Err(gate))) => Err(gate),
            Ok(Err(_)) => Err(Gate::Undeclared("等待 tool.result 时这次执行已结束".into())),
            Err(_) => {
                self.state.lock().unwrap().pending.remove(&request_id);
                Err(Gate::Undeclared("等 tool.result 超时".into()))
            }
        }
    }
}

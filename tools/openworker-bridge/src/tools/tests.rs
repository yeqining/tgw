//! 应用工具的单元测试：描述符与名字、规范化摘要、关联门的每一条判定、`tool.result` 的转交与丢弃。
//! 契约第 10.2、10.5 节。

use std::sync::{Arc, Mutex};
use std::time::Duration;

use openworker_sdk::ToolFailure;
use serde_json::{json, Value};

use super::host::CallKey;
use super::{alias, aliases, canonical, context_alias, digest, digest_for, registry, tools_match, validate_tools, ToolHost, ToolSet};
use crate::proto::{Sender, PROGRESS, TOOL_REQUEST};
use crate::run::Sink;

// ---- 测试用的写端 ----

#[derive(Clone, Default)]
struct Recorder {
    frames: Arc<Mutex<Vec<(String, Value, u32)>>>,
}

impl Recorder {
    fn last(&self) -> (String, Value, u32) {
        self.frames.lock().unwrap().last().cloned().expect("应有帧")
    }
    fn kinds(&self) -> Vec<String> {
        self.frames.lock().unwrap().iter().map(|(k, _, _)| k.clone()).collect()
    }
}

struct MemSink {
    sender: Sender,
    rec: Recorder,
}

impl Sink for MemSink {
    fn send(&mut self, kind: &str, body: Value) -> std::io::Result<u32> {
        let seq = self.sender.send(&mut std::io::sink(), kind, body.clone())?;
        self.rec.frames.lock().unwrap().push((kind.to_owned(), body, seq));
        Ok(seq)
    }
    fn next_seq(&self) -> u32 {
        self.sender.sent() + 1
    }
}

/// 等映射与等结果都调短到 300 ms：超时的用例不必等几十秒。
fn new_host() -> (Arc<ToolHost>, Recorder) {
    let rec = Recorder::default();
    let sink = MemSink { sender: Sender::new("run-1", 1), rec: rec.clone() };
    (ToolHost::with_waits(Arc::new(Mutex::new(Box::new(sink))), Duration::from_millis(300), Duration::from_millis(300)), rec)
}

fn args() -> Value {
    json!({"path": "docs/a.txt", "offset": 0})
}

/// 登记「已批准 i-1」与它的 `tool_started`，返回这次回调的调用键。三处参数一致。
fn agreed(host: &ToolHost, call: &str) -> CallKey {
    host.record_decided("i-1", "project__read", &args(), "auth-7-1");
    host.record_started("sess-1", Some("turn-1"), call, Some("i-1"), "project__read", Some(&args()));
    key(call)
}

fn key(call: &str) -> CallKey {
    CallKey { session: "sess-1".into(), turn: "turn-1".into(), call: call.into(), tool: "project__read".into() }
}

/// TGW 对 `tool.request` 的成功应答。
fn ok_body(request: &Value, seq: u32) -> Value {
    json!({
        "replyTo": seq, "requestId": request["requestId"], "callId": request["callId"], "turnId": request["turnId"],
        "result": {"ok": true, "code": "ok", "summary": "已读取", "version": "a".repeat(64), "data": {"content": "你好"}}
    })
}

fn block<F: std::future::Future>(f: F) -> F::Output {
    tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap().block_on(f)
}

/// 把回调放进独立的任务：它发出 `tool.request` 之后测试才去应答。
/// 单线程运行时里两个 future 要交错推进，调用方不轮询它就一步也走不动。
fn spawn_call(host: &Arc<ToolHost>, args: Value, key: CallKey) -> tokio::task::JoinHandle<anyhow::Result<Value>> {
    let host = host.clone();
    tokio::spawn(async move { host.invoke(args, key).await })
}

/// 声明的失败是 `ToolFailure`（模型看到原因、本轮继续）；其余是未声明的失败。
fn declared(err: &anyhow::Error) -> bool {
    err.downcast_ref::<ToolFailure>().is_some()
}

// ---- 描述符与名字 ----

#[test]
fn names_follow_the_contract_and_match_compares_the_alias_set() {
    assert_eq!(alias("read"), "project__read");
    assert_eq!(super::qualified("read"), "project.read");
    assert_eq!(aliases(), ["project__list", "project__search", "project__read", "project__create", "project__patch", "project__check"]);
    assert!(tools_match(&aliases()));
    assert!(tools_match(&["project__check".to_owned(), "project__read".to_owned(), "project__list".to_owned(), "project__patch".to_owned(), "project__search".to_owned(), "project__create".to_owned()]), "顺序无关");
    assert!(!tools_match(&[]), "空列表不是这六个工具");
    assert!(!tools_match(&["project__list".to_owned(), "project__search".to_owned(), "project__read".to_owned(), "project__create".to_owned(), "project__patch".to_owned()]), "少一个（T506 的五个）也不行");
    assert!(!tools_match(&["app__read".to_owned()]), "别的名字不行");
    let more = aliases().iter().cloned().chain(["project__read".to_owned()]).collect::<Vec<_>>();
    assert!(!tools_match(&more), "重复多出来的也不行");

    // T511：四种固定组合（集合比较），缺项、多项、重复、未知别名都拒绝。
    assert_eq!(validate_tools(&aliases()), Some(ToolSet::Base));
    let attach = ToolSet::Attachment.expected_aliases();
    assert_eq!(validate_tools(&attach), Some(ToolSet::Attachment));
    let search = ToolSet::Search.expected_aliases();
    assert_eq!(validate_tools(&search), Some(ToolSet::Search));
    let both = ToolSet::Both.expected_aliases();
    assert_eq!(validate_tools(&both), Some(ToolSet::Both));
    assert!(attach.contains(&context_alias("attachment")) && !both.iter().all(|a| attach.contains(a)));
    let mut dup = both.clone();
    dup.push(context_alias("search"));
    assert_eq!(validate_tools(&dup), None, "重复别名拒绝");
    let mut unknown = aliases();
    unknown.push("context__other".to_owned());
    assert_eq!(validate_tools(&unknown), None, "未知别名拒绝");
    assert_ne!(ToolSet::Base.agent_id(), ToolSet::Both.agent_id(), "工具组合的 agent 标识彼此隔离");
    assert_eq!(ToolSet::Both.agent_id(), "worker-context-both");
    assert!(ToolSet::Both.qualified_tools().contains(&"context.search".to_owned()));
    assert!(!ToolSet::Attachment.qualified_tools().contains(&"context.search".to_owned()));
}

#[test]
fn digest_for_normalizes_context_tool_defaults() {
    let a = json!({"id": 41});
    let b = json!({"offset": 0, "id": 41, "length": 65536});
    assert_eq!(digest_for("context__attachment", &a), digest_for("context__attachment", &b));
    assert_ne!(digest_for("context__attachment", &a), digest_for("context__attachment", &json!({"id": 42})));
    let q1 = json!({"query": "  交付要求  "});
    let q2 = json!({"limit": 5, "query": "交付要求"});
    assert_eq!(digest_for("context__search", &q1), digest_for("context__search", &q2));
    // 非资料工具原样摘要。
    assert_eq!(digest_for("project__read", &json!({"path": "a.txt"})), digest(&json!({"path": "a.txt"})));
}

#[test]
fn registry_builds_exactly_six_handlers() {
    let (host, _) = new_host();
    assert_eq!(registry(host).len(), 6);
}

#[test]
fn canonical_digest_ignores_key_order_and_nothing_else() {
    let a = json!({"path": "a.txt", "offset": 0, "nested": {"y": [1, 2], "x": "s"}});
    let b = json!({"offset": 0, "nested": {"x": "s", "y": [1, 2]}, "path": "a.txt"});
    assert_eq!(digest(&a), digest(&b), "键序不同不算差异");
    assert_ne!(digest(&a), digest(&json!({"offset": 0, "path": "a.txt", "nested": {"x": "s", "y": [2, 1]}})), "数组顺序是差异");
    assert_ne!(digest(&a), digest(&json!({"path": "a.txt", "offset": 1, "nested": {"x": "s", "y": [1, 2]}})), "值不同是差异");
    assert_eq!(canonical(&b), a, "规范化按顶层与嵌套的键排序");
    assert_eq!(digest(&Value::Null), None, "参数不是对象时没有摘要");
}

// ---- 关联门 ----

#[test]
fn the_gate_passes_when_decision_event_and_callback_agree() {
    let (host, rec) = new_host();
    let key = agreed(&host, "call-1");
    let (value, request) = block(async {
        let call = spawn_call(&host, json!({"offset": 0, "path": "docs/a.txt"}), key.clone());
        let request = rec_request(&rec).await;
        assert!(host.resolve(&ok_body(&request.1, request.2)));
        let value = call.await.expect("回调任务不应 panic");
        (value, request)
    });
    // 回调里的参数键序与决定、事件不同：规范化之后摘要相同，照常放行。
    value.expect("三处一致应放行");
    let (kind, body, _) = &request;
    assert_eq!(kind, TOOL_REQUEST);
    assert_eq!(body["requestId"], "tool-1");
    assert_eq!(body["sessionId"], "sess-1");
    assert_eq!(body["turnId"], "turn-1");
    assert_eq!(body["callId"], "call-1");
    assert_eq!(body["sdkInteractionId"], "i-1");
    assert_eq!(body["authorizationId"], "auth-7-1");
    assert_eq!(body["tool"], "project__read");
    assert_eq!(body["args"]["path"], "docs/a.txt");
    let kinds = rec.kinds();
    assert_eq!(kinds, [PROGRESS, TOOL_REQUEST], "请求之前先发 progress{{wait}}");
    assert_eq!(rec.frames.lock().unwrap()[0].1["kind"], "wait");
}

#[test]
fn a_declared_failure_is_a_tool_failure_carrying_code_and_summary() {
    let (host, rec) = new_host();
    let key = agreed(&host, "call-1");
    let err = block(async {
        let call = spawn_call(&host, args(), key.clone());
        let f = rec_request(&rec).await;
        assert!(host.resolve(&json!({
            "replyTo": f.2, "requestId": f.1["requestId"], "callId": f.1["callId"], "turnId": f.1["turnId"],
            "result": {"ok": false, "code": "conflict", "summary": "目标已变化"}
        })));
        call.await.expect("回调任务不应 panic").expect_err("ok:false 是失败")
    });
    assert!(declared(&err), "TGW 明确回的失败是声明的失败：{err:#}");
    assert_eq!(err.to_string(), "conflict：目标已变化");
}

/// 等回调发出 `tool.request`（它可能先于映射到达，轮询到出现为止），返回那一帧。
async fn rec_request(rec: &Recorder) -> (String, Value, u32) {
    tokio::time::timeout(Duration::from_secs(5), async {
        loop {
            if let Some(f) = rec.frames.lock().unwrap().iter().find(|(k, _, _)| k == TOOL_REQUEST) {
                break f.clone();
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await
    .expect("应发出 tool.request")
}

#[test]
fn a_callback_without_a_tool_started_mapping_is_undeclared() {
    let (host, rec) = new_host();
    // 决定已登记，但引擎没有给出这条调用的 tool_started
    host.record_decided("i-1", "project__read", &args(), "auth-7-1");
    let err = block(host.invoke(args(), key("call-1"))).expect_err("没有映射不能执行");
    assert!(!declared(&err), "{err:#}");
    assert!(err.to_string().contains("超时"), "{err}");
    assert!(rec.kinds().is_empty(), "关联门拒绝时一帧都不发：{:?}", rec.kinds());
}

#[test]
fn tool_or_parameter_mismatch_is_undeclared() {
    // 决定与事件一致，但回调带的参数不同（参数冲突注入）
    let (host, rec) = new_host();
    let k = agreed(&host, "call-1");
    let err = block(host.invoke(json!({"path": "docs/b.txt", "offset": 0}), k)).expect_err("参数不一致");
    assert!(!declared(&err));
    assert!(err.to_string().contains("参数"), "{err}");
    // 工具名不同：决定与事件是 project__read，回调自称 project__create
    let (host, rec2) = new_host();
    host.record_decided("i-2", "project__read", &args(), "auth-7-2");
    host.record_started("sess-1", Some("turn-1"), "call-2", Some("i-2"), "project__read", Some(&args()));
    let other = CallKey { tool: "project__create".into(), ..key("call-2") };
    let err = block(host.invoke(args(), other)).expect_err("工具名不一致");
    assert!(!declared(&err));
    assert!(err.to_string().contains("工具名"), "{err}");
    // tool_started 指向的交互号没有对应的决定
    let (host, rec3) = new_host();
    host.record_started("sess-1", Some("turn-1"), "call-3", Some("i-9"), "project__read", Some(&args()));
    let err = block(host.invoke(args(), key("call-3"))).expect_err("没有对应的决定");
    assert!(!declared(&err));
    assert!(err.to_string().contains("没有对应的决定"), "{err}");
    for r in [&rec, &rec2, &rec3] {
        assert!(r.kinds().is_empty(), "拒绝时不发帧：{:?}", r.kinds());
    }
}

#[test]
fn a_callback_in_another_turn_does_not_hit_this_turns_decision() {
    // 契约第 4 节第 3 条的「跨轮」：映射带 turn。另一个回合里相同工具、相同参数的调用没有自己的
    // tool_started，不会命中这一回合的决定；回调自称别的回合时也不认这一回合的事件。
    let (host, rec) = new_host();
    host.record_decided("i-1", "project__read", &args(), "auth-7-1");
    host.record_started("sess-1", Some("turn-1"), "call-1", Some("i-1"), "project__read", Some(&args()));
    let other_turn_new_call = CallKey { turn: "turn-2".into(), call: "call-9".into(), ..key("call-9") };
    let err = block(host.invoke(args(), other_turn_new_call)).expect_err("另一回合的调用没有自己的映射");
    assert!(!declared(&err));
    let same_call_other_turn = CallKey { turn: "turn-2".into(), ..key("call-1") };
    let err = block(host.invoke(args(), same_call_other_turn)).expect_err("事件写明是 turn-1");
    assert!(!declared(&err));
    assert!(rec.kinds().is_empty(), "拒绝时不发帧：{:?}", rec.kinds());
}

#[test]
fn one_call_is_passed_once() {
    let (host, rec) = new_host();
    let k = agreed(&host, "call-1");
    block(async {
        let first = spawn_call(&host, args(), k.clone());
        let f = rec_request(&rec).await;
        assert!(host.resolve(&ok_body(&f.1, f.2)));
        first.await.expect("回调任务不应 panic").expect("第一次放行");
    });
    // 同一个调用键再次回调（引擎重放、或别的任务冒用）：不放行、不发第二帧
    let err = block(host.invoke(args(), k)).expect_err("同一个调用键只放行一次");
    assert!(!declared(&err));
    assert!(err.to_string().contains("已经放行过"), "{err}");
    assert_eq!(rec.kinds().iter().filter(|k| *k == TOOL_REQUEST).count(), 1, "只发过一次 tool.request");
}

#[test]
fn a_tool_result_for_another_request_or_another_call_is_dropped() {
    let (host, rec) = new_host();
    let k = agreed(&host, "call-1");
    block(async {
        let call = spawn_call(&host, args(), k.clone());
        let f = rec_request(&rec).await;
        let mut wrong = ok_body(&f.1, f.2);
        wrong["requestId"] = json!("tool-99");
        assert!(!host.resolve(&wrong), "别的请求号");
        let mut wrong = ok_body(&f.1, f.2);
        wrong["callId"] = json!("call-9");
        assert!(!host.resolve(&wrong), "别的调用号");
        let mut wrong = ok_body(&f.1, f.2);
        wrong["turnId"] = json!("turn-9");
        assert!(!host.resolve(&wrong), "别的回合");
        let mut wrong = ok_body(&f.1, f.2);
        wrong["replyTo"] = json!(f.2 + 1);
        assert!(!host.resolve(&wrong), "replyTo 不是这条请求的序号");
        assert!(!host.resolve(&json!({"result": {"ok": true}})), "没有 requestId / replyTo");
        assert!(host.resolve(&ok_body(&f.1, f.2)), "正确的应答放行");
        call.await.expect("回调任务不应 panic").expect("回调拿到结果");
        assert!(!host.resolve(&ok_body(&f.1, f.2)), "重复的应答丢弃");
    });
}

#[test]
fn waiting_past_the_deadline_is_undeclared_and_the_late_result_is_dropped() {
    let (host, rec) = new_host();
    let k = agreed(&host, "call-1");
    let (err, f) = block(async {
        let err = host.invoke(args(), k).await.expect_err("等不到 tool.result");
        let f = rec.last();
        (err, f)
    });
    assert!(!declared(&err));
    assert!(err.to_string().contains("超时"), "{err}");
    assert!(!host.resolve(&ok_body(&f.1, f.2)), "迟到的结果丢弃，不是协议错误");
}

#[test]
fn abandon_ends_callbacks_that_are_still_waiting() {
    let (host, rec) = new_host();
    let k = agreed(&host, "call-1");
    let err = block(async {
        let call = spawn_call(&host, args(), k);
        let f = rec_request(&rec).await;
        assert!(f.0 == TOOL_REQUEST);
        host.abandon();
        call.await.expect("回调任务不应 panic").expect_err("执行已结束，不再等结果")
    });
    assert!(!declared(&err));
    assert!(err.to_string().contains("已结束"), "{err}");
}

#[test]
fn a_replayed_event_is_idempotent_but_a_second_different_one_is_one_to_many() {
    let (host, rec) = new_host();
    let k = agreed(&host, "call-1");
    // 同一条 tool_started 被重放（恢复时日志重读）：幂等，不算一对多
    host.record_started("sess-1", Some("turn-1"), "call-1", Some("i-1"), "project__read", Some(&args()));
    block(async {
        let call = spawn_call(&host, args(), k);
        let f = rec_request(&rec).await;
        assert!(host.resolve(&ok_body(&f.1, f.2)));
        call.await.expect("回调任务不应 panic").expect("重放的同一事件不拦");
    });
    // 同一个调用键又来了内容不同的第二条（交互号不同）：一对多，拒绝
    let (host, rec2) = new_host();
    let k = agreed(&host, "call-2");
    host.record_started("sess-1", Some("turn-1"), "call-2", Some("i-2"), "project__read", Some(&args()));
    let err = block(host.invoke(args(), k)).expect_err("两条不一致的 tool_started");
    assert!(!declared(&err));
    assert!(err.to_string().contains("多条"), "{err}");
    assert!(rec2.kinds().is_empty(), "拒绝时不发帧：{:?}", rec2.kinds());
    // tool_started 没有交互号（没有补丁 0003 的旧日志）：拒绝
    let (host, rec3) = new_host();
    host.record_started("sess-1", Some("turn-1"), "call-3", None, "project__read", Some(&args()));
    let err = block(host.invoke(args(), key("call-3"))).expect_err("没有交互号");
    assert!(!declared(&err));
    assert!(err.to_string().contains("交互号"), "{err}");
    assert!(rec3.kinds().is_empty());
}

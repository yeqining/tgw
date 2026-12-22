//! 协议循环的单元测试：假引擎、内存输出、脚本化的 TGW 帧。
//!
//! 覆盖 T505 的桥接要求：新建顺序（start → ready → session → ack → input）、续接不发 input、
//! 事件映射为 progress、中断与 suspend、cancel 在任何状态都被接受、结论到终帧的映射。

use std::collections::VecDeque;
use std::sync::{Arc, Mutex};

use serde_json::{json, Value};

use super::*;
use crate::proto::{Sender, START};
use crate::run::{Checkpoint, Event, FromEngine, Interrupt, Outcome, SessionRef, Start};

// ---- 测试用的写端：把发出的帧记在内存里 ----

#[derive(Clone, Default)]
struct Recorder {
    frames: Arc<Mutex<Vec<(String, Value)>>>,
}

impl Recorder {
    fn kinds(&self) -> Vec<String> {
        self.frames.lock().unwrap().iter().map(|(k, _)| k.clone()).collect()
    }
    fn body(&self, kind: &str) -> Value {
        self.frames
            .lock()
            .unwrap()
            .iter()
            .find(|(k, _)| k == kind)
            .map(|(_, b)| b.clone())
            .unwrap_or(Value::Null)
    }
    fn bodies(&self, kind: &str) -> Vec<Value> {
        self.frames.lock().unwrap().iter().filter(|(k, _)| k == kind).map(|(_, b)| b.clone()).collect()
    }
}

struct MemSink {
    sender: Sender,
    rec: Recorder,
}

impl crate::run::Sink for MemSink {
    fn send(&mut self, kind: &str, body: Value) -> std::io::Result<u32> {
        let seq = self.sender.send(&mut std::io::sink(), kind, body.clone())?;
        self.rec.frames.lock().unwrap().push((kind.to_owned(), body));
        Ok(seq)
    }
}

// ---- 假的 TGW：读宿主发出的帧，按脚本回帧 ----

/// 组一行 TGW 发给宿主的帧（runId / generation / seq 自动递增）。
fn tgw_frame(sender: &mut Sender, kind: &str, body: Value) -> Vec<u8> {
    let mut line = sender.encode(kind, body).expect("编码 TGW 帧");
    line.push(b'\n');
    line
}

fn start_body(mode: &str, session_id: &str, cursor: i64) -> Value {
    json!({
        "taskId": "7", "round": 1, "submissionId": "sub-1", "mode": mode, "sessionId": session_id,
        "cursor": cursor, "model": "m", "baseUrl": "http://127.0.0.1:1/v1", "tools": [],
        "budget": {"model": 32, "tool": 64, "debug": 3}
    })
}

fn start_of(mode: crate::run::Mode, session_id: &str, cursor: i64) -> Start {
    Start {
        generation: 1,
        task_id: "7".into(),
        round: 1,
        submission_id: "sub-1".into(),
        mode,
        session_id: session_id.into(),
        cursor,
        model: "m".into(),
        base_url: "http://127.0.0.1:1/v1".into(),
    }
}

/// FakeEngine：按测试排好的事件与结论应答。
/// `wait_cancel` 为真时结论要等到收到 cancel 才可用（模拟真实引擎：回合在 cancel 之后才以 Cancelled 结束）。
#[derive(Default)]
struct FakeEngine {
    events: VecDeque<Event>,
    outcome: Option<Outcome>,
    outcome_after_respond: Option<Outcome>,
    wait_cancel: bool,
    begin_text: Option<String>,
    started: bool,
    session_open: bool,
    cancelled: Vec<String>,
    responded: Vec<(String, String, String)>,
    shutdowns: u32,
    cp: Checkpoint,
    cancel_signal: Option<std::sync::Arc<tokio::sync::Notify>>,
    cancel_flag: std::sync::Arc<std::sync::atomic::AtomicBool>,
}

impl FakeEngine {
    fn with_outcome(outcome: Outcome) -> Self {
        Self { outcome: Some(outcome), cp: Checkpoint { submission_id: "sub-1".into(), session_id: "sess-1".into(), turn_id: "turn-1".into(), cursor: 9 }, ..Default::default() }
    }
    fn events(mut self, evs: Vec<Event>) -> Self {
        self.events = evs.into();
        self
    }
    fn waiting_for_cancel(mut self) -> Self {
        self.wait_cancel = true;
        self.cancel_signal = Some(std::sync::Arc::new(tokio::sync::Notify::new()));
        self.cancel_flag = std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false));
        self
    }
}

impl Engine for FakeEngine {
    async fn open_session(&mut self, start: &Start) -> anyhow::Result<SessionRef> {
        self.session_open = true;
        Ok(SessionRef { id: if start.mode == Mode::New { "sess-1".into() } else { start.session_id.clone() }, cursor: 3 })
    }
    async fn begin(&mut self, _start: &Start, text: String) -> anyhow::Result<()> {
        self.begin_text = Some(text);
        self.started = true;
        Ok(())
    }
    async fn next(&mut self) -> FromEngine {
        // 没开始回合就没有消息：挂起，等协议循环被 TGW 的帧（cancel）那一侧唤醒
        if !self.started {
            return std::future::pending().await;
        }
        if let Some(ev) = self.events.pop_front() {
            return FromEngine::Event(ev);
        }
        // 模拟真实引擎：回合在 cancel 到达之后才以 Cancelled 结束。
        // 标志 + notify_one（存许可）：cancel 先到也不会丢通知。
        if self.wait_cancel {
            let flag = self.cancel_flag.clone();
            let signal = self.cancel_signal.clone();
            while !flag.load(std::sync::atomic::Ordering::SeqCst) {
                match signal.as_ref() {
                    Some(sig) => sig.notified().await,
                    None => return std::future::pending().await,
                }
            }
        }
        FromEngine::Outcome(Ok(self.outcome.clone().unwrap_or(Outcome::Completed)))
    }
    async fn cancel(&mut self, reason: String) -> anyhow::Result<()> {
        self.cancelled.push(reason);
        self.cancel_flag.store(true, std::sync::atomic::Ordering::SeqCst);
        if let Some(sig) = &self.cancel_signal {
            sig.notify_one();
        }
        Ok(())
    }
    async fn respond(&mut self, id: String, action: String, answer: String) -> anyhow::Result<()> {
        self.responded.push((id, action, answer));
        // 全部待办答复后引擎续跑，直到新的结论
        if let Some(next) = self.outcome_after_respond.take() {
            self.outcome = Some(next);
        }
        Ok(())
    }
    async fn shutdown(&mut self) {
        self.shutdowns += 1;
    }
    fn checkpoint(&self) -> Checkpoint {
        self.cp.clone()
    }
}

/// run_case：把 TGW 的帧写进管道，跑完 drive，返回退出码、Recorder 与引擎。
async fn run_case(start: &Start, script: Vec<(String, Value)>, mut engine: FakeEngine) -> (i32, Recorder, FakeEngine) {
    // TGW → 宿主的管道：start 由握手消费，其余的帧留给 drive。脚本全部写好再跑（数据量小，不会满）。
    let mut sender = Sender::new("run-1", 1);
    let mut input_bytes: Vec<u8> = Vec::new();
    input_bytes.extend(tgw_frame(&mut sender, START, start_body(mode_name(start.mode), &start.session_id, start.cursor)));
    for (kind, body) in script {
        input_bytes.extend(tgw_frame(&mut sender, &kind, body));
    }
    // 真实的 TGW 在收到终帧之前不会关管道：脚本用完之后读端要一直等着，而不是读到 EOF。
    let mut inbox = crate::run::spawn_reader(KeepOpen { buf: std::io::Cursor::new(input_bytes), done: false });
    let hs = crate::handshake::handshake(&mut inbox).await.expect("握手应成功");
    // 握手给出的发送端从 1 起编号（真实进程里 ready 是第 1 帧）；这里的 MemSink 从同一个发送端接着编号。
    let rec = Recorder::default();
    let sink = MemSink { sender: hs.sender, rec: rec.clone() };
    let mut wire = Wire::new(&hs.run_id, hs.start.generation, hs.tracker, Box::new(sink));
    // 10 秒兜底：协议循环卡住时测试失败而不是挂死
    let code = tokio::time::timeout(std::time::Duration::from_secs(10), drive(&hs.start, &mut inbox, &mut wire, &mut engine))
        .await
        .expect("drive 超时");
    (code, rec, engine)
}

/// KeepOpen 读完给定的字节后永远阻塞（不返回 EOF），模拟「TGW 还开着管道」。
struct KeepOpen {
    buf: std::io::Cursor<Vec<u8>>,
    done: bool,
}

impl std::io::Read for KeepOpen {
    fn read(&mut self, out: &mut [u8]) -> std::io::Result<usize> {
        if self.done {
            // 读线程里阻塞：协议循环靠 select 的另一侧（引擎消息）推进；测试的 10 秒兜底负责收尾
            std::thread::park();
            return Ok(0);
        }
        let n = std::io::Read::read(&mut self.buf, out)?;
        if n == 0 || self.buf.position() as usize == self.buf.get_ref().len() {
            self.done = true;
        }
        Ok(n)
    }
}

/// Feed 是「可以在运行中追加帧」的 TGW 读端：读完已有的字节后阻塞等待，`push` 追加一行并唤醒它。
///
/// 决定（decision）必须回应一条**已经发出**的 interaction，`replyTo` 是它的实际序号——
/// 而宿主在 interaction 之前发几条 progress 取决于引擎事件何时到达。所以这类用例不能把帧预先写好，
/// 要等看到宿主的帧再回（真实的 TGW 也是这样）。内部状态共享，`clone` 得到的副本与原件是同一个缓冲。
#[derive(Clone, Default)]
struct Feed {
    state: Arc<Mutex<FeedState>>,
    wake: Arc<std::sync::Condvar>,
}

#[derive(Default)]
struct FeedState {
    buf: Vec<u8>,
    pos: usize,
}

impl Feed {
    /// push 追加一帧（发送端的序号自动递增），并唤醒读端。
    fn push(&self, sender: &mut Sender, kind: &str, body: Value) {
        let mut line = sender.encode(kind, body).expect("编码 TGW 帧");
        line.push(b'\n');
        let mut st = self.state.lock().unwrap();
        st.buf.extend_from_slice(&line);
        self.wake.notify_all();
    }
}

impl std::io::Read for Feed {
    fn read(&mut self, out: &mut [u8]) -> std::io::Result<usize> {
        if out.is_empty() {
            return Ok(0);
        }
        let mut st = self.state.lock().unwrap();
        loop {
            if st.pos < st.buf.len() {
                let n = (st.buf.len() - st.pos).min(out.len());
                out[..n].copy_from_slice(&st.buf[st.pos..st.pos + n]);
                st.pos += n;
                return Ok(n);
            }
            // 还没有新帧：等 push。真实进程里这里阻塞在管道上；测试结束时读线程随进程结束。
            st = self.wake.wait(st).unwrap();
        }
    }
}


fn mode_name(m: Mode) -> &'static str {
    match m {
        Mode::New => "new",
        Mode::Resume => "resume",
        Mode::Continue => "continue",
    }
}

/// 应答式的用例：TGW 那一侧**看到宿主的帧之后**才回帧。
///
/// `on_frame` 收到宿主发出的每一帧（类型、body、序号），据此往 TGW → 宿主的管道里写回帧。
/// 决定类用例靠它拿到 interaction 的实际序号——宿主在 interaction 之前发几条 progress 取决于引擎事件
/// 何时到达，预先写好 `replyTo` 会与实际不符；而且提前把 decision 写进管道，宿主会在运行状态下读到它。
async fn run_reactive<F>(start: &Start, mut engine: FakeEngine, on_frame: F) -> (i32, Recorder, FakeEngine)
where
    F: Fn(&str, &Value, u32, &Feed, &mut Sender) + Send + 'static,
{
    /// 应答式的写端：记下发出的帧，并把每一帧（终帧除外）交给回调。
    struct ReactiveSink<F: Fn(&str, &Value, u32, &Feed, &mut Sender) + Send> {
        sender: Sender,
        rec: Recorder,
        feed: Feed,
        tgw: Mutex<Sender>, // TGW → 宿主方向：序号从 start 之后接着递增
        on_frame: F,
    }

    impl<F: Fn(&str, &Value, u32, &Feed, &mut Sender) + Send> crate::run::Sink for ReactiveSink<F> {
        fn send(&mut self, kind: &str, body: Value) -> std::io::Result<u32> {
            let seq = self.sender.send(&mut std::io::sink(), kind, body.clone())?;
            self.rec.frames.lock().unwrap().push((kind.to_owned(), body.clone()));
            if kind != crate::proto::END {
                // 终帧之后不再回调：TGW 收到终帧后不再发决定，回调也没有机会再写帧。
                let mut tgw = self.tgw.lock().unwrap();
                (self.on_frame)(kind, &body, seq, &self.feed, &mut tgw);
            }
            Ok(seq)
        }
    }

    // TGW → 宿主方向：start 是第 1 帧（握手消费），之后的帧由回调在看到宿主的帧之后发出。
    let feed = Feed::default();
    let mut tgw = Sender::new("run-1", 1);
    feed.push(&mut tgw, START, start_body(mode_name(start.mode), &start.session_id, start.cursor));
    let mut inbox = crate::run::spawn_reader(feed.clone());
    let hs = crate::handshake::handshake(&mut inbox).await.expect("握手应成功");
    // 握手给出的发送端已记下 start（第 1 帧），所以 TGW 方向的序号从 2 接着递增。
    let rec = Recorder::default();
    let sink = ReactiveSink {
        sender: hs.sender,
        rec: rec.clone(),
        feed: feed.clone(),
        tgw: Mutex::new(tgw),
        on_frame,
    };
    let mut wire = Wire::new(&hs.run_id, hs.start.generation, hs.tracker, Box::new(sink));
    // 10 秒兜底：协议循环卡住时测试失败而不是挂死
    let code = tokio::time::timeout(std::time::Duration::from_secs(10), drive(&hs.start, &mut inbox, &mut wire, &mut engine))
        .await
        .expect("drive 超时");
    (code, rec, engine)
}


/// 让 tokio 运行时跑一个 future。
fn block<F: std::future::Future>(f: F) -> F::Output {
    tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap().block_on(f)
}

#[test]
fn new_mode_sends_session_then_waits_for_ack_and_input() {
    let start = start_of(Mode::New, "", 0);
    let engine = FakeEngine::with_outcome(Outcome::Completed).events(vec![Event::Text("ok".into())]);
    let (code, rec, engine) = block(run_case(&start, vec![
        (ACK.to_owned(), json!({"through": 2})),
        (INPUT.to_owned(), json!({"submissionId": "sub-1", "text": "做这件事"})),
    ], engine));
    assert_eq!(code, EXIT_OK);
    // session → wait（暂停 TGW 的握手计时）→ 文本进度 → wait → end
    assert_eq!(rec.kinds(), vec!["session", "progress", "progress", "progress", "end"]);
    let progress = rec.bodies("progress");
    let kinds: Vec<&str> = progress.iter().map(|p| p["kind"].as_str().unwrap()).collect();
    assert_eq!(kinds, vec!["wait", "text", "wait"]);
    assert_eq!(rec.body("session")["sessionId"], "sess-1");
    assert_eq!(rec.body("session")["submissionId"], "sub-1");
    assert_eq!(rec.body("end")["status"], "completed");
    assert_eq!(rec.body("end")["turnId"], "turn-1");
    assert_eq!(engine.begin_text.as_deref(), Some("做这件事"));
    assert_eq!(engine.shutdowns, 1, "发终帧之前应关闭引擎");
}

#[test]
fn resume_mode_does_not_wait_for_input() {
    let start = start_of(Mode::Resume, "sess-1", 3);
    let engine = FakeEngine::with_outcome(Outcome::Completed);
    let (code, rec, engine) = block(run_case(&start, vec![], engine));
    assert_eq!(code, EXIT_OK);
    assert_eq!(rec.kinds(), vec!["progress", "end"]);
    assert_eq!(engine.begin_text.as_deref(), Some(""), "resume 不使用 input");
    assert!(engine.session_open);
}

#[test]
fn continue_mode_waits_for_input_without_a_session_frame() {
    let start = start_of(Mode::Continue, "sess-1", 3);
    let engine = FakeEngine::with_outcome(Outcome::Completed);
    let (code, rec, engine) = block(run_case(&start, vec![
        (INPUT.to_owned(), json!({"submissionId": "sub-1", "text": "接着做"})),
    ], engine));
    assert_eq!(code, EXIT_OK);
    assert_eq!(rec.kinds(), vec!["progress", "end"]);
    assert!(!rec.kinds().contains(&"session".to_owned()));
    assert_eq!(engine.begin_text.as_deref(), Some("接着做"));
}

#[test]
fn cancel_before_input_ends_without_starting_the_engine() {
    let start = start_of(Mode::Continue, "sess-1", 3);
    let engine = FakeEngine::with_outcome(Outcome::Completed);
    let (code, rec, engine) = block(run_case(&start, vec![
        (CANCEL.to_owned(), json!({"reason": "cancelled"})),
    ], engine));
    assert_eq!(code, EXIT_OK);
    assert_eq!(rec.body("end")["status"], "cancelled");
    assert!(engine.begin_text.is_none(), "取消在指令之前到达：不应开始回合");
}

#[test]
fn suspend_acks_then_ends_interrupted_with_all_pending() {
    let start = start_of(Mode::New, "", 0);
    let ix = Interrupt {
        id: "i-7".into(),
        session_id: "sess-1".into(),
        kind: "question",
        tool: String::new(),
        args: Value::Null,
        question: "可以吗？".into(),
        options: vec!["可以".into()],
        code: String::new(),
    };
    let engine = FakeEngine::with_outcome(Outcome::Interrupted(vec![ix]));
    // TGW 看到宿主的帧才回：session → ack 与 input；interaction → 用它的实际序号回 decision。
    let (code, rec, engine) = block(run_reactive(&start, engine, |kind, _body, seq, feed, tgw| {
        match kind {
            crate::proto::SESSION => {
                feed.push(tgw, ACK, json!({"through": seq}));
                feed.push(tgw, INPUT, json!({"submissionId": "sub-1", "text": "做"}));
            }
            "interaction" => {
                feed.push(tgw, DECISION, json!({
                    "replyTo": seq, "requestId": "ix-1", "sdkInteractionId": "i-7", "action": "suspend"
                }));
            }
            _ => {}
        }
    }));
    assert_eq!(code, EXIT_OK);
    let kinds = rec.kinds();
    assert!(kinds.contains(&"interaction".to_owned()), "应发出 interaction：{kinds:?}");
    let ix_body = rec.body("interaction");
    assert_eq!(ix_body["requestId"], "ix-1");
    assert_eq!(ix_body["sdkInteractionId"], "i-7");
    assert_eq!(ix_body["kind"], "question");
    assert_eq!(ix_body["question"], "可以吗？");
    // suspend：先 ack 再 end{interrupted, pending:[i-7]}
    let ack_pos = kinds.iter().position(|k| k == "ack").expect("suspend 前应有 ack");
    let end_pos = kinds.iter().position(|k| k == "end").expect("应有终帧");
    assert!(ack_pos < end_pos);
    let end = rec.body("end");
    assert_eq!(end["status"], "interrupted");
    assert_eq!(end["pending"], json!(["i-7"]));
    assert_eq!(engine.shutdowns, 1);
}

#[test]
fn approve_then_continue_resumes_until_completed() {
    let start = start_of(Mode::New, "", 0);
    let ix = Interrupt {
        id: "i-1".into(),
        session_id: "sess-1".into(),
        kind: "approval",
        tool: "app__create".into(),
        args: json!({"path": "a.txt"}),
        question: String::new(),
        options: vec![],
        code: String::new(),
    };
    let mut engine = FakeEngine::with_outcome(Outcome::Interrupted(vec![ix]));
    engine.outcome_after_respond = Some(Outcome::Completed);
    let (code, rec, engine) = block(run_reactive(&start, engine, |kind, _body, seq, feed, tgw| {
        match kind {
            crate::proto::SESSION => {
                feed.push(tgw, ACK, json!({"through": seq}));
                feed.push(tgw, INPUT, json!({"submissionId": "sub-1", "text": "做"}));
            }
            "interaction" => {
                feed.push(tgw, DECISION, json!({
                    "replyTo": seq, "requestId": "ix-1", "sdkInteractionId": "i-1", "action": "approve_once"
                }));
            }
            _ => {}
        }
    }));
    assert_eq!(code, EXIT_OK);
    assert_eq!(engine.responded, vec![("i-1".into(), "approve_once".into(), String::new())]);
    assert_eq!(rec.body("end")["status"], "completed", "答复后引擎续跑并完成");
}

#[test]
fn decision_with_wrong_reply_to_is_a_protocol_error() {
    // 契约第 8.1 节：decision.replyTo 是被响应的 interaction 的序号。对不上就是协议错误：
    // 不发终帧、以 4 退出，由 TGW 的退出报告裁决进核对（不能把一个来历不明的决定套到待办上）。
    let start = start_of(Mode::New, "", 0);
    let ix = Interrupt {
        id: "i-7".into(),
        session_id: "sess-1".into(),
        kind: "question".into(),
        tool: String::new(),
        args: Value::Null,
        question: "可以吗？".into(),
        options: vec!["可以".into()],
        code: String::new(),
    };
    let engine = FakeEngine::with_outcome(Outcome::Interrupted(vec![ix]));
    let (code, rec, engine) = block(run_reactive(&start, engine, |kind, _body, seq, feed, tgw| {
        match kind {
            crate::proto::SESSION => {
                feed.push(tgw, ACK, json!({"through": seq}));
                feed.push(tgw, INPUT, json!({"submissionId": "sub-1", "text": "做"}));
            }
            "interaction" => {
                // requestId 与 sdkInteractionId 都对，只有 replyTo 写成了别的序号
                feed.push(tgw, DECISION, json!({
                    "replyTo": seq + 1, "requestId": "ix-1", "sdkInteractionId": "i-7", "action": "approve_once"
                }));
            }
            _ => {}
        }
    }));
    assert_eq!(code, EXIT_PROTOCOL, "replyTo 不符应是协议错误（退出码 4）");
    assert!(rec.kinds().iter().all(|k| k != "end"), "协议错误时不发终帧：{:?}", rec.kinds());
    assert!(engine.responded.is_empty(), "对不上序号的决定不应交给引擎：{:?}", engine.responded);
    assert_eq!(engine.shutdowns, 1, "出错也要关闭引擎");
}

#[test]
fn cancelled_outcome_maps_to_cancelled_and_timeout_to_failed() {
    let start = start_of(Mode::Resume, "sess-1", 3);
    let engine = FakeEngine::with_outcome(Outcome::Cancelled).waiting_for_cancel();
    let (code, rec, _) = block(run_case(&start, vec![
        (CANCEL.to_owned(), json!({"reason": "timeout"})),
    ], engine));
    assert_eq!(code, EXIT_FAILED, "timeout 的终帧是 failed（退出码 3）");
    assert_eq!(rec.body("end")["status"], "failed");
    assert_eq!(rec.body("end")["detail"], "超过最长运行时长");
}

#[test]
fn limited_and_failed_outcomes_map_to_their_status() {
    let start = start_of(Mode::Resume, "sess-1", 3);
    let engine = FakeEngine::with_outcome(Outcome::Limited("model_call_limit".into()));
    let (code, rec, _) = block(run_case(&start, vec![], engine));
    assert_eq!(code, EXIT_OK);
    assert_eq!(rec.body("end")["status"], "limited");
    assert_eq!(rec.body("end")["detail"], "model_call_limit");

    let engine = FakeEngine::with_outcome(Outcome::Failed {
        provider: Some(crate::run::Diagnostic {
            category: "rate_limit".into(),
            retryable: true,
            http_status: Some(429),
            code: "rate_limit_exceeded".into(),
        }),
        detail: "failed".into(),
    });
    let (code, rec, _) = block(run_case(&start, vec![], engine));
    assert_eq!(code, EXIT_FAILED);
    let end = rec.body("end");
    assert_eq!(end["status"], "failed");
    assert_eq!(end["providerError"]["category"], "rate_limit");
    assert_eq!(end["providerError"]["http_status"], 429);
    assert_eq!(end["providerError"]["retryable"], true);
}

#[test]
fn progress_splits_long_text_and_reports_wait() {
    let start = start_of(Mode::Resume, "sess-1", 3);
    let long = "汉".repeat(2000);
    let engine = FakeEngine::with_outcome(Outcome::Completed).events(vec![
        Event::Wait,
        Event::Text(long.clone()),
    ]);
    let (code, rec, _) = block(run_case(&start, vec![], engine));
    assert_eq!(code, EXIT_OK);
    let progress = rec.bodies("progress");
    assert_eq!(progress[0]["kind"], "wait");
    let texts: Vec<String> = progress[1..].iter().filter(|p| p["kind"] == "text").map(|p| p["summary"].as_str().unwrap().to_owned()).collect();
    assert!(texts.len() > 1, "长文本应拆成多条 progress");
    assert_eq!(texts.concat(), long);
    for t in &texts {
        assert!(t.len() <= crate::proto::MAX_SUMMARY);
    }
}

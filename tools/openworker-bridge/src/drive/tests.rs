//! 协议循环的单元测试：假引擎、内存输出、脚本化的 TGW 帧。
//!
//! 覆盖 T505 的桥接要求：新建顺序（start → ready → session → ack → input）、续接不发 input、
//! 事件映射为 progress、中断与 suspend、cancel 在任何状态都被接受、结论到终帧的映射。

use std::collections::VecDeque;
use std::sync::{Arc, Mutex};

use serde_json::{json, Value};

use super::*;
use crate::proto::{Sender, START, TOOL_REQUEST, TOOL_RESULT};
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
    fn next_seq(&self) -> u32 {
        self.sender.sent() + 1
    }
}

// ---- 假的 TGW：读宿主发出的帧，按脚本回帧 ----

/// 组一行 TGW 发给宿主的帧（runId / generation / seq 自动递增）。
fn tgw_frame(sender: &mut Sender, kind: &str, body: Value) -> Vec<u8> {
    let mut line = sender.encode(kind, body).expect("编码 TGW 帧");
    line.push(b'\n');
    line
}

fn start_body(mode: &str, session_id: &str, cursor: i64, tools: &[String]) -> Value {
    json!({
        "taskId": "7", "round": 1, "submissionId": "sub-1", "mode": mode, "sessionId": session_id,
        "cursor": cursor, "model": "m", "baseUrl": "http://127.0.0.1:1/v1", "tools": tools,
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
        tools: crate::tools::aliases(),
    }
}

/// FakeEngine：按测试排好的事件与结论应答。
/// `wait_cancel` 为真时结论要等到收到 cancel 才可用（模拟真实引擎：回合在 cancel 之后才以 Cancelled 结束）。
#[derive(Default)]
struct FakeEngine {
    events: VecDeque<Event>,
    outcome: Option<Outcome>,
    outcome_after_respond: Option<Outcome>,
    /// 答复之后还有几批中断（一批一次工具调用）：respond 时按顺序取出，盖过 outcome_after_respond。
    outcomes_after_respond: std::collections::VecDeque<Outcome>,
    wait_cancel: bool,
    begin_text: Option<String>,
    started: bool,
    session_open: bool,
    cancelled: Vec<String>,
    responded: Vec<(String, String, String)>,
    /// 每条决定随带的 authorizationId（应用工具的 approve_once 带它，其余为空）。
    authorizations: Vec<(String, String)>,
    shutdowns: u32,
    cp: Checkpoint,
    cancel_signal: Option<std::sync::Arc<tokio::sync::Notify>>,
    cancel_flag: std::sync::Arc<std::sync::atomic::AtomicBool>,
    /// 外部放行：结论要等这个闸门打开。用来安排「某件事先发生、结论后到」的时序。
    hold: Option<std::sync::Arc<Hold>>,
}

/// 让测试在想要的时刻放行引擎的结论。
#[derive(Default)]
struct Hold {
    open: std::sync::atomic::AtomicBool,
    signal: tokio::sync::Notify,
}

impl Hold {
    fn release(&self) {
        self.open.store(true, std::sync::atomic::Ordering::SeqCst);
        self.signal.notify_one();
    }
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
    /// 结论要等调用方拿到的那把闸门放行（`Hold::release`）。
    fn holding_outcome(mut self) -> (Self, std::sync::Arc<Hold>) {
        let hold = std::sync::Arc::new(Hold::default());
        self.hold = Some(hold.clone());
        (self, hold)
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
        // 调用方要求：结论等外部放行（测试用它安排时序，例如「许可被答复之后回合才结束」）。
        if let Some(hold) = &self.hold {
            while !hold.open.load(std::sync::atomic::Ordering::SeqCst) {
                hold.signal.notified().await;
            }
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
    async fn respond(&mut self, id: String, action: String, answer: String, authorization_id: String) -> anyhow::Result<()> {
        self.authorizations.push((id.clone(), authorization_id));
        self.responded.push((id, action, answer));
        // 全部待办答复后引擎续跑，直到新的结论
        if let Some(next) = self.outcomes_after_respond.pop_front() {
            self.outcome = Some(next);
        } else if let Some(next) = self.outcome_after_respond.take() {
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
    input_bytes.extend(tgw_frame(&mut sender, START, start_body(mode_name(start.mode), &start.session_id, start.cursor, &start.tools)));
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
    let tools = crate::tools::ToolHost::new(wire.sink_handle());
    // 10 秒兜底：协议循环卡住时测试失败而不是挂死
    // 这些测试里没有引擎会向发送前闸门提问：协议循环拿到的是只有协议一侧的端点。
    let code = tokio::time::timeout(
        std::time::Duration::from_secs(10),
        drive(&hs.start, &mut inbox, &mut wire, &mut engine, &mut crate::gate::host_only(), &tools),
    )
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
async fn run_reactive<F>(start: &Start, engine: FakeEngine, on_frame: F) -> (i32, Recorder, FakeEngine)
where
    F: Fn(&str, &Value, u32, &Feed, &mut Sender) + Send + 'static,
{
    // 这些用例里没有引擎会向发送前闸门提问：协议循环拿到只有协议一侧的端点。
    run_reactive_with_host(start, engine, crate::gate::host_only(), None, on_frame).await
}

/// 同 `run_reactive`，但发送前闸门的协议一侧由调用方给（带特性的用例里它连着引擎一侧的询问器）。
/// `with_tools` 在应用工具的通道建好之后被调用一次（`None` 表示用例不需要）：用它模拟 SDK 的回调任务。
async fn run_reactive_with_host<F>(
    start: &Start,
    mut engine: FakeEngine,
    host: crate::gate::GateHost,
    with_tools: Option<&dyn Fn(std::sync::Arc<crate::tools::ToolHost>)>,
    on_frame: F,
) -> (i32, Recorder, FakeEngine)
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
        fn next_seq(&self) -> u32 {
            self.sender.sent() + 1
        }
    }

    // TGW → 宿主方向：start 是第 1 帧（握手消费），之后的帧由回调在看到宿主的帧之后发出。
    let feed = Feed::default();
    let mut tgw = Sender::new("run-1", 1);
    feed.push(&mut tgw, START, start_body(mode_name(start.mode), &start.session_id, start.cursor, &start.tools));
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
    let mut host = host;
    let tools = crate::tools::ToolHost::new(wire.sink_handle());
    if let Some(with) = with_tools {
        with(tools.clone());
    }
    // 10 秒兜底：协议循环卡住时测试失败而不是挂死
    let code = tokio::time::timeout(
        std::time::Duration::from_secs(10),
        drive(&hs.start, &mut inbox, &mut wire, &mut engine, &mut host, &tools),
    )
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
fn a_second_interrupt_batch_uses_a_new_interaction_request_id() {
    // 契约第 8.1 节：requestId 在一次运行内唯一。一次工具调用走一次引擎中断（一批待办）；同一回合里的
    // 第二次工具调用是第二批，requestId 必须是 ix-2——TGW 按请求号查重，重复的 ix-1 会被当成协议错误。
    let start = start_of(Mode::New, "", 0);
    let ix = |id: &str| Interrupt {
        id: id.into(),
        session_id: "sess-1".into(),
        kind: "approval",
        tool: "project__read".into(),
        args: json!({"path": "docs/a.txt"}),
        question: String::new(),
        options: vec![],
        code: String::new(),
    };
    let mut engine = FakeEngine::with_outcome(Outcome::Interrupted(vec![ix("i-1")]));
    engine.outcomes_after_respond.push_back(Outcome::Interrupted(vec![ix("i-2")]));
    engine.outcome_after_respond = Some(Outcome::Completed);
    let seen: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
    let seen2 = seen.clone();
    let (code, _rec, engine) = block(run_reactive(&start, engine, move |kind, body, seq, feed, tgw| {
        match kind {
            crate::proto::SESSION => {
                feed.push(tgw, ACK, json!({"through": seq}));
                feed.push(tgw, INPUT, json!({"submissionId": "sub-1", "text": "做"}));
            }
            "interaction" => {
                let rid = body["requestId"].as_str().unwrap_or("").to_owned();
                seen2.lock().unwrap().push(rid.clone());
                feed.push(tgw, DECISION, json!({
                    "replyTo": seq, "requestId": rid, "sdkInteractionId": body["sdkInteractionId"],
                    "action": "approve_once", "authorizationId": "auth-7-1"
                }));
            }
            _ => {}
        }
    }));
    assert_eq!(code, EXIT_OK);
    assert_eq!(*seen.lock().unwrap(), vec!["ix-1".to_owned(), "ix-2".to_owned()], "两批待办的请求号应跨批累计");
    assert_eq!(
        engine.responded,
        vec![
            ("i-1".into(), "approve_once".into(), String::new()),
            ("i-2".into(), "approve_once".into(), String::new())
        ]
    );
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

// ---- 发送前闸门接进协议循环（契约第 9 节） ----

/// 运行中收到一条没有等待中询问的 `model.permit`：丢弃，不影响回合（契约 9.3：重复回包不得再发请求）。
#[test]
fn a_permit_nobody_asked_for_is_dropped_and_the_turn_goes_on() {
    let start = start_of(Mode::New, "", 0);
    let engine = FakeEngine::with_outcome(Outcome::Completed).events(vec![Event::Text("ok".into())]);
    let (code, rec, _) = block(run_case(&start, vec![
        (ACK.to_owned(), json!({"through": 2})),
        (INPUT.to_owned(), json!({"submissionId": "sub-1", "text": "做这件事"})),
        (crate::proto::MODEL_PERMIT.to_owned(), json!({
            "replyTo": 2, "requestId": "reserve-1", "operationId": "attempt-x", "allowed": true,
            "remaining": {"model": 32, "tool": 64, "debug": 3}, "reason": ""
        })),
    ], engine));
    assert_eq!(code, EXIT_OK, "没有人等这条许可：不是协议错误");
    assert_eq!(rec.body("end")["status"], "completed");
    assert!(rec.bodies(crate::proto::MODEL_RESERVE).is_empty(), "宿主没有发过 model.reserve");
}

/// 预算拒绝与许可不确定在引擎里是同一个 reason（`tgw_budget`）。闸门没有给出过「不确定」时，
/// 终帧的 detail 就是 tgw_budget，TGW 据此转 paused/budget（契约 9.3）。引擎自带的限制原样上报。
#[test]
fn limited_detail_is_the_engine_reason_unless_the_gate_was_uncertain() {
    let start = start_of(Mode::Resume, "sess-1", 3);
    for (reason, detail) in [("model_call_limit", "model_call_limit"), (crate::gate::DETAIL_BUDGET, "tgw_budget")] {
        let engine = FakeEngine::with_outcome(Outcome::Limited(reason.to_owned()));
        let (code, rec, _) = block(run_case(&start, vec![], engine));
        assert_eq!(code, EXIT_OK);
        let end = rec.body("end");
        assert_eq!((end["status"].as_str(), end["detail"].as_str()), (Some("limited"), Some(detail)), "{reason}");
    }
}

/// 闸门得到过「不确定」的拒绝：同一个 reason 下终帧的 detail 改写成 permit_uncertain，
/// TGW 据此转 paused/reconcile（先核对），而不是 paused/budget（等人追加预算）。
#[cfg(feature = "tgw-request-gate")]
#[test]
fn limited_detail_reports_an_uncertain_permit() {
    let start = start_of(Mode::New, "", 0);
    // TGW 收到了 model.reserve 但不回应：闸门等满上限，带回去的是「不确定」。
    let (code, rec, got) = ask_and_answer(&start, Outcome::Limited(crate::gate::DETAIL_BUDGET.to_owned()), |_seq, _body, _feed, _tgw| {});
    assert!(matches!(&got, Err(crate::gate::Refusal::Uncertain { .. })), "{got:?}");
    assert_eq!(code, EXIT_OK);
    let end = rec.body("end");
    assert_eq!(end["status"], "limited");
    assert_eq!(end["detail"], crate::gate::DETAIL_UNCERTAIN);
}

#[cfg(feature = "tgw-request-gate")]
fn spawn_asker(gate: &std::sync::Arc<crate::gate::Gate>, operation_id: &'static str, summary: bool)
    -> tokio::task::JoinHandle<Result<crate::proto::Permit, crate::gate::Refusal>> {
    let gate = std::sync::Arc::clone(gate);
    tokio::spawn(async move { gate.ask(operation_id, "main", summary).await })
}

/// 一条 TGW 发来的 model.permit。
#[cfg(feature = "tgw-request-gate")]
fn permit_frame(reply_to: u32, request_id: &str, operation_id: &str, allowed: bool, reason: &str) -> Value {
    json!({
        "replyTo": reply_to, "requestId": request_id, "operationId": operation_id, "allowed": allowed,
        "remaining": {"model": 31, "tool": 64, "debug": 3}, "reason": reason
    })
}

/// 一次完整的往返：引擎里的提问者问 TGW 一次，协议循环把它转成 `model.reserve`，TGW 按 `reply` 应答，
/// 提问被答复之后回合才以 `outcome` 结束。
///
/// 「结论等提问被答复之后」是照实安排的：真实引擎里闸门是在回合任务内部被等着的，回合在闸门返回之前
/// 给不出结论。不这样的话，假引擎会在提问者被调度到之前就把结论交出去。
#[cfg(feature = "tgw-request-gate")]
fn ask_and_answer<F>(start: &Start, outcome: Outcome, reply: F) -> (i32, Recorder, Result<crate::proto::Permit, crate::gate::Refusal>)
where
    F: FnOnce(u32, &Value, &Feed, &mut Sender) + Send + 'static,
{
    let (engine, hold) = FakeEngine::with_outcome(outcome).holding_outcome();
    block(async move {
        let (gate, host) = crate::gate::channel_with(std::time::Duration::from_millis(500));
        let asker = spawn_asker(&gate, "attempt-a", false);
        let releaser = tokio::spawn(async move {
            let got = asker.await.expect("提问者不应 panic");
            hold.release();
            got
        });
        // 回调是 Fn（每来一帧调用一次），而应答只应发生一次：装进 Mutex<Option>，取出来用；
        // 第二次就是测试失败。用 Mutex 是因为 Fn 闭包里拿不到可变借用。
        let reply = std::sync::Mutex::new(Some(reply));
        let (code, rec, _) = run_reactive_with_host(&start, engine, host, None, move |kind, body, seq, feed, tgw| {
            match kind {
                crate::proto::SESSION => {
                    // 新建顺序（契约第 2 节）：session → ack → input
                    feed.push(tgw, ACK, json!({"through": seq}));
                    feed.push(tgw, INPUT, json!({"submissionId": "sub-1", "text": "做这件事"}));
                }
                crate::proto::MODEL_RESERVE => {
                    let reply = reply.lock().unwrap().take().expect("只应有一条 model.reserve");
                    reply(seq, &body, feed, tgw);
                }
                _ => {}
            }
        })
        .await;
        (code, rec, releaser.await.unwrap())
    })
}

/// 引擎要发一次模型请求 → 协议循环发 model.reserve（四个字段取自闸门给的与 start 带来的）
/// → TGW 回允许 → 引擎的提问得到放行（契约 9.3 的「允许」）。
#[cfg(feature = "tgw-request-gate")]
#[test]
fn the_loop_turns_a_gate_ask_into_model_reserve_and_back() {
    let start = start_of(Mode::New, "", 0);
    let (code, rec, got) = ask_and_answer(&start, Outcome::Completed, |seq, body, feed, tgw| {
        // 许可回的是 model.reserve 的序号；requestId / operationId 取自请求本身。
        feed.push(tgw, crate::proto::MODEL_PERMIT, permit_frame(
            seq, body["requestId"].as_str().unwrap(), body["operationId"].as_str().unwrap(), true, ""));
    });
    assert_eq!(code, EXIT_OK);
    let reserves = rec.bodies(crate::proto::MODEL_RESERVE);
    assert_eq!(reserves.len(), 1, "一次提问只发一条 model.reserve");
    assert_eq!(reserves[0], json!({
        "requestId": "reserve-1", "operationId": "attempt-a", "submissionId": "sub-1", "purpose": "inference"
    }));
    assert_eq!(rec.body("end")["status"], "completed");
    assert_eq!(got, Ok(crate::proto::Permit::Allowed { remaining: json!({"model": 31, "tool": 64, "debug": 3}) }));
}

/// TGW 明确不许可：引擎的提问得到「预算不足」，原因原样带回；它不是「不确定」。
#[cfg(feature = "tgw-request-gate")]
#[test]
fn a_tgw_denial_reaches_the_engine_as_budget() {
    let start = start_of(Mode::New, "", 0);
    let (code, rec, got) = ask_and_answer(&start, Outcome::Completed, |seq, body, feed, tgw| {
        feed.push(tgw, crate::proto::MODEL_PERMIT, permit_frame(
            seq, body["requestId"].as_str().unwrap(), body["operationId"].as_str().unwrap(), false, "model budget exhausted"));
    });
    assert_eq!(code, EXIT_OK);
    assert_eq!(rec.bodies(crate::proto::MODEL_RESERVE).len(), 1);
    assert_eq!(got, Err(crate::gate::Refusal::Budget { reason: "model budget exhausted".to_owned() }));
}

/// 许可的 operationId 与请求对不上：按「不确定」拒绝，引擎不会发出请求（契约 9.3）。
#[cfg(feature = "tgw-request-gate")]
#[test]
fn a_permit_for_another_operation_is_uncertain() {
    let start = start_of(Mode::New, "", 0);
    let (code, _, got) = ask_and_answer(&start, Outcome::Completed, |seq, body, feed, tgw| {
        feed.push(tgw, crate::proto::MODEL_PERMIT, permit_frame(
            seq, body["requestId"].as_str().unwrap(), "attempt-SOMEONE-ELSE", true, ""));
    });
    assert_eq!(code, EXIT_OK);
    assert!(matches!(&got, Err(crate::gate::Refusal::Uncertain { .. })), "{got:?}");
}

// ---- 应用工具（契约第 10 节）----

/// 一条应用工具的审批中断。
fn approval(id: &str, tool: &str, args: Value) -> Interrupt {
    Interrupt {
        id: id.into(),
        session_id: "sess-1".into(),
        kind: "approval",
        tool: tool.into(),
        args,
        question: String::new(),
        options: vec![],
        code: String::new(),
    }
}

/// 契约第 10.1 节：`start.tools` 必须与本进程注册的应用工具完全一致。TGW 以为的可用工具与引擎
/// 实际给模型的不一致时，任何一方都不知道一个工具名会不会被执行：按协议错误停止，不发终帧。
#[test]
fn start_tools_must_match_the_registered_tools() {
    let mut start = start_of(Mode::New, "", 0);
    start.tools = Vec::new();
    let engine = FakeEngine::with_outcome(Outcome::Completed);
    let (code, rec, engine) = block(run_case(&start, vec![], engine));
    assert_eq!(code, EXIT_PROTOCOL, "工具清单不一致是协议错误（退出码 4）");
    assert!(rec.kinds().iter().all(|k| k != "end"), "协议错误时不发终帧：{:?}", rec.kinds());
    assert!(!engine.session_open, "在打开会话之前就停下");
    assert_eq!(engine.shutdowns, 1, "出错也要关闭引擎");
}

/// 应用工具的 `approve_once` 必须带 `authorizationId`（回调按它向 TGW 引用这次授权）。缺了就不交付。
#[test]
fn an_app_tool_approval_without_authorization_is_not_delivered() {
    let start = start_of(Mode::New, "", 0);
    let ix = approval("i-1", "project__create", json!({"path": "a.txt", "content": "x"}));
    let engine = FakeEngine::with_outcome(Outcome::Interrupted(vec![ix]));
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
    assert_eq!(code, EXIT_PROTOCOL, "缺授权号的批准不交付给引擎");
    assert!(engine.responded.is_empty(), "决定不应交给引擎：{:?}", engine.responded);
    assert!(rec.kinds().iter().all(|k| k != "end"), "协议错误时不发终帧：{:?}", rec.kinds());
}

/// 带授权号的批准原样交给引擎：回调的关联门之后按这个授权号发 `tool.request`。
#[test]
fn an_app_tool_approval_carries_its_authorization_to_the_engine() {
    let start = start_of(Mode::New, "", 0);
    let ix = approval("i-1", "project__create", json!({"path": "a.txt", "content": "x"}));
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
                    "replyTo": seq, "requestId": "ix-1", "sdkInteractionId": "i-1", "action": "approve_once",
                    "authorizationId": "auth-7-1"
                }));
            }
            _ => {}
        }
    }));
    assert_eq!(code, EXIT_OK);
    assert_eq!(engine.responded, vec![("i-1".into(), "approve_once".into(), String::new())]);
    assert_eq!(engine.authorizations, vec![("i-1".into(), "auth-7-1".into())]);
    assert_eq!(rec.body("end")["status"], "completed", "答复后引擎续跑并完成");
}

/// 回调任务发出 `tool.request` 之后，协议循环在「运行中」把 TGW 的 `tool.result` 转交回回调。
/// 引擎的结论等回调拿到结果才给出：转交必须发生在运行期间。
#[test]
fn tool_result_reaches_the_callback_waiting_for_it() {
    use crate::tools::host::CallKey;
    let start = start_of(Mode::New, "", 0);
    let (engine, hold) = FakeEngine::with_outcome(Outcome::Completed).holding_outcome();
    let got: Arc<Mutex<Option<Result<(), String>>>> = Arc::new(Mutex::new(None));
    let spawn = |tools: Arc<crate::tools::ToolHost>| {
        let got = got.clone();
        let hold = hold.clone();
        tokio::spawn(async move {
            let args = json!({"path": "docs/a.txt", "offset": 0});
            tools.record_decided("i-1", "project__read", &args, "auth-7-1");
            tools.record_started("sess-1", Some("turn-1"), "call-1", Some("i-1"), "project__read", Some(&args));
            let key = CallKey {
                session: "sess-1".into(),
                turn: "turn-1".into(),
                call: "call-1".into(),
                tool: "project__read".into(),
            };
            let outcome = tools.invoke(args, key).await;
            *got.lock().unwrap() = Some(outcome.map(|_| ()).map_err(|e| format!("{e:#}")));
            hold.release();
        });
    };
    let (code, rec, _engine) = block(run_reactive_with_host(
        &start,
        engine,
        crate::gate::host_only(),
        Some(&spawn),
        |kind, body, seq, feed, tgw| {
            match kind {
                crate::proto::SESSION => {
                    feed.push(tgw, ACK, json!({"through": seq}));
                    feed.push(tgw, INPUT, json!({"submissionId": "sub-1", "text": "做"}));
                }
                TOOL_REQUEST => {
                    feed.push(tgw, TOOL_RESULT, json!({
                        "replyTo": seq, "requestId": body["requestId"], "callId": body["callId"],
                        "turnId": body["turnId"],
                        "result": {"ok": true, "code": "ok", "summary": "已读取", "data": {"content": "你好"}}
                    }));
                }
                _ => {}
            }
        },
    ));
    assert_eq!(code, EXIT_OK);
    assert_eq!(*got.lock().unwrap(), Some(Ok(())), "回调应拿到 TGW 的结果");
    let request = rec.body(TOOL_REQUEST);
    assert_eq!(request["requestId"], "tool-1");
    assert_eq!(request["sessionId"], "sess-1");
    assert_eq!(request["turnId"], "turn-1");
    assert_eq!(request["callId"], "call-1");
    assert_eq!(request["sdkInteractionId"], "i-1");
    assert_eq!(request["authorizationId"], "auth-7-1");
    assert_eq!(request["tool"], "project__read");
    let kinds = rec.kinds();
    let at = kinds.iter().position(|k| k == TOOL_REQUEST).expect("应发出 tool.request");
    assert_eq!(kinds[at - 1], "progress", "请求之前先发 progress{{wait}}");
    assert_eq!(rec.body("end")["status"], "completed");
}

/// 运行中收到一条没有等待中回调的 `tool.result`（重复、迟到）：丢弃，不影响回合（契约第 10.2 节第 8 步）。
#[test]
fn a_tool_result_nobody_asked_for_is_dropped_and_the_turn_goes_on() {
    let start = start_of(Mode::New, "", 0);
    let engine = FakeEngine::with_outcome(Outcome::Completed).events(vec![Event::Text("ok".into())]);
    let (code, rec, _) = block(run_case(&start, vec![
        (ACK.to_owned(), json!({"through": 2})),
        (INPUT.to_owned(), json!({"submissionId": "sub-1", "text": "做这件事"})),
        (TOOL_RESULT.to_owned(), json!({
            "replyTo": 2, "requestId": "tool-9", "callId": "call-9", "turnId": "turn-1",
            "result": {"ok": true, "code": "ok", "summary": "迟到"}
        })),
    ], engine));
    assert_eq!(code, EXIT_OK, "没有人等这条结果：不是协议错误");
    assert_eq!(rec.body("end")["status"], "completed");
}

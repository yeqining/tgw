//! 受管进程协议 v1 的宿主侧循环（契约第 2 节与第 8 节）。TGW 的对应实现在 `internal/scheduler/managed_serve.go`。
//!
//! 一次进程只跑一代：从标准输入读 `start`，按模式新建、续接或续作会话，把引擎的事件映射成 `progress`，
//! 把中断映射成 `interaction`，等 TGW 的 `decision`，最后发恰好一个 `end` 并退出。
//!
//! 宿主侧的状态（契约第 8.2 节）：
//!
//! ```text
//! await-start → start → (new) session → 等 ack → 等 input → running
//!                        (resume / continue) ────────────→ 等 input → running
//! running → running：引擎给事件就发 progress，给中断就发 interaction 并等 decision
//! cancel 在任何状态都被接受。
//! ```
//!
//! T505 阶段 TGW 对每一条中断都回 `suspend`：宿主收到后发 `ack`（待办已随 SDK 的会话存储持久化），
//! 再发 `end{interrupted, pending:[…]}` 并以 0 退出。其余决定（`approve_once / deny / answer / cancel`）
//! 在这里都实现了，接通在 T507。
//!
//! 这一层只面对 `Engine` trait（事件、结论、取消、关闭）；真实的 SDK 实现在 `engine.rs`。
//! 协议时序因此可以用假引擎测试，不必每次都链接并启动 runner。

use std::sync::Arc;

use serde_json::{json, Value};

use crate::proto::{clip, split_text, Frame, Line, LineReader, Sender, Tracker, ACK, END, MAX_DETAIL, MAX_SUMMARY, PROGRESS};

/// 退出码（契约第 8.3 节）：completed、cancelled、interrupted 是 0；failed 是 3。
/// 协议错误与内部错误用 4——它们没有终帧，由 TGW 的退出报告裁决（进核对）。
pub const EXIT_OK: i32 = 0;
pub const EXIT_FAILED: i32 = 3;
pub const EXIT_PROTOCOL: i32 = 4;

/// 引擎给宿主的一条进度。
#[derive(Debug, Clone, PartialEq)]
pub enum Event {
    /// 可显示的文本片段（助手的输出）。宿主按完整 UTF-8 字符拆成多条 `progress{text}`。
    Text(String),
    /// 计划更新、工具开始或结束等结构化步骤。`summary` 已经是一句脱敏的话。
    Step { kind: &'static str, summary: String },
    /// 宿主要等模型或工具：TGW 收到 `progress{wait}` 后暂停 30 秒 的握手计时；
    /// 之后收到任何非 wait 的帧就恢复计时，宿主不用发专门的帧。
    Wait,
}

/// 一条中断：SDK 的 `Interruption` 投影成协议的形状（`interaction` 帧）。
#[derive(Debug, Clone, PartialEq)]
pub struct Interrupt {
    pub id: String,
    pub session_id: String,
    pub kind: &'static str,
    pub tool: String,
    pub args: Value,
    pub question: String,
    pub options: Vec<String>,
    pub code: String,
}

impl Interrupt {
    /// 发出的 `interaction` 帧。`request_id` 由宿主生成，一次运行内唯一。
    pub fn frame(&self, request_id: &str, turn_id: &str) -> Value {
        let mut body = json!({
            "requestId": request_id,
            "sessionId": self.session_id,
            "turnId": turn_id,
            "sdkInteractionId": self.id,
            "kind": self.kind,
        });
        match self.kind {
            "approval" => {
                body["tool"] = json!(self.tool);
                body["args"] = self.args.clone();
            }
            "question" => {
                body["question"] = json!(self.question);
                body["options"] = json!(self.options);
            }
            _ => body["code"] = json!(self.code),
        }
        body
    }
}

/// 上游错误的脱敏诊断（契约第 6 节）。只用于展示，不参与额度定性。
#[derive(Debug, Clone, Default, PartialEq)]
pub struct Diagnostic {
    pub category: String,
    pub retryable: bool,
    pub http_status: Option<u16>,
    pub code: String,
}

/// 引擎一轮的结论（来自 `RunResult`，不能推断自自然语言）。
#[derive(Debug, Clone, PartialEq)]
pub enum Outcome {
    Completed,
    /// 等人决定。TGW 决定挂起时，这些中断的 SDK 号进终帧的 `pending`。
    Interrupted(Vec<Interrupt>),
    Cancelled,
    /// 引擎的回合以失败结束。`detail` 是脱敏的说明（如 limit_reached 的 reason）。
    Failed { provider: Option<Diagnostic>, detail: String },
    /// 引擎自带的步数或 token 上限到了（`limit_reached`）。它不等于 TGW 的预算拒绝，
    /// 由 TGW 按原因核对（契约第 8.3 节）；`detail` 是 limit_reached 的 reason。
    Limited(String),
}

/// 结论的检查点：提交号、会话、回合与游标。
#[derive(Debug, Clone, Default, PartialEq)]
pub struct Checkpoint {
    pub submission_id: String,
    pub session_id: String,
    pub turn_id: String,
    pub cursor: i64,
}

/// 引擎给协议循环的下一条消息。
#[derive(Debug)]
pub enum FromEngine {
    /// 一条进度。
    Event(Event),
    /// 这一轮的结论。之后不再有事件，直到下一次 `begin` 或 `respond`。
    Outcome(anyhow::Result<Outcome>),
}

/// 一代进程里引擎要做的事。`engine.rs` 用 SDK 实现；测试用假引擎。
///
/// 事件与结论都从 `next()` 来：协议循环把它与「读 TGW 的帧」放在同一个 `select!` 里，
/// 所以等模型、等工具、等结论的任何时候都能收到 `cancel`（契约第 8.2 节：cancel 在任何状态都被接受）。
pub trait Engine {
    /// 按 start 的 mode 打开或新建会话，返回会话引用。
    fn open_session(&mut self, start: &Start)
    -> impl std::future::Future<Output = anyhow::Result<SessionRef>> + Send;
    /// 开始工作：new / continue 发一条新提交（`text`）；resume 恢复原回合（不看 `text`）。
    fn begin(&mut self, start: &Start, text: String) -> impl std::future::Future<Output = anyhow::Result<()>> + Send;
    /// 引擎的下一条消息。可以被取消后再次调用：没有取走的消息不会丢。
    fn next(&mut self) -> impl std::future::Future<Output = FromEngine> + Send;
    /// 取消当前回合（TGW 发了 cancel）。之后结论是 Cancelled。
    fn cancel(&mut self, reason: String) -> impl std::future::Future<Output = anyhow::Result<()>> + Send;
    /// 把一条决定交给 SDK（按 SDK 交互号）。全部待办都有决定后，引擎自己续跑这一回合。
    /// `authorization_id` 是 TGW 随 `approve_once` 给的一次授权号：应用工具的决定交给引擎之前
    /// 要先登记它（契约第 10.2 节第 3 步）；其余动作为空串。
    fn respond(&mut self, sdk_interaction_id: String, action: String, answer: String, authorization_id: String)
    -> impl std::future::Future<Output = anyhow::Result<()>> + Send;
    /// 安全关闭：排空 SDK 事件、关闭会话存储。之后才报告终帧并退出（契约第 2 节）。
    fn shutdown(&mut self) -> impl std::future::Future<Output = ()> + Send;
    /// 当前检查点（发终帧与 session 帧时读）。
    fn checkpoint(&self) -> Checkpoint;
}

/// 写帧的出口：标准输出，或测试里的内存缓冲。逐帧冲刷。
pub trait Sink: Send {
    fn send(&mut self, kind: &str, body: Value) -> std::io::Result<u32>;
    /// 本方向下一帧将用的序号（已发出的加一）。发送之前需要知道序号的帧（`model.reserve`，
    /// 它的应答按 `replyTo` 回到这个序号）用它先登记。
    fn next_seq(&self) -> u32;
}

/// 标准输出版本。发送端由握手给出（ready 是本方向的第 1 帧）。
pub struct StdoutSink {
    out: std::io::Stdout,
    sender: Sender,
}

impl StdoutSink {
    pub fn new(sender: Sender) -> Self {
        Self { out: std::io::stdout(), sender }
    }
}

impl Sink for StdoutSink {
    fn send(&mut self, kind: &str, body: Value) -> std::io::Result<u32> {
        self.sender.send(&mut self.out, kind, body)
    }
    fn next_seq(&self) -> u32 {
        self.sender.sent() + 1
    }
}

/// TGW 的 `start` 帧。
#[derive(Debug, Clone, PartialEq)]
pub struct Start {
    pub generation: u32,
    pub task_id: String,
    pub round: u32,
    pub submission_id: String,
    pub mode: Mode,
    pub session_id: String,
    pub cursor: i64,
    pub model: String,
    pub base_url: String,
    /// `start.tools`：TGW 允许的应用工具（模型侧别名）。必须与本进程注册的名字一致（契约第 10.1 节）。
    pub tools: Vec<String>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Mode {
    New,
    Resume,
    Continue,
}

/// 打开会话的结果：`session` 帧要回给 TGW 的会话引用与游标。
#[derive(Debug, Clone, Default)]
pub struct SessionRef {
    pub id: String,
    pub cursor: i64,
}

/// 协议循环的收尾：协议或内部错误。此时**不发终帧**（发不出可信的结论），以 4 退出，
/// 由 TGW 按退出报告裁决并进核对（契约第 2 节：收不到可信退出记录不补成功）。
/// 已发出终帧的情况走返回值 `i32`。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Exit(pub String);

impl std::fmt::Display for Exit {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}", self.0)
    }
}

/// 终帧的 `status` 取值（契约第 8.3 节）。
pub const ST_COMPLETED: &str = "completed";
pub const ST_INTERRUPTED: &str = "interrupted";
pub const ST_FAILED: &str = "failed";
pub const ST_CANCELLED: &str = "cancelled";
pub const ST_LIMITED: &str = "limited";

// ---- 下面是循环体（drive、handshake、await_input、await_decision、end_frame）----

/// Inbox 是读线程送到协议循环的行。读线程阻塞在读管道上，主循环用 `tokio::select!` 同时等它和引擎事件。
pub struct Inbox {
    pub rx: tokio::sync::mpsc::UnboundedReceiver<Result<Line, String>>,
}

/// 起一个读线程：从 `reader` 逐行读进 Inbox，读到 EOF 或出错后退出。
pub fn spawn_reader<R: std::io::Read + Send + 'static>(reader: R) -> Inbox {
    let (tx, rx) = tokio::sync::mpsc::unbounded_channel();
    std::thread::Builder::new()
        .name("tgw-openworker-in".into())
        .spawn(move || {
            let mut lines = LineReader::new(reader);
            loop {
                let item = lines.read_line().map_err(|e| e.to_string());
                let stop = matches!(item, Ok(Line::Eof) | Err(_));
                if tx.send(item).is_err() || stop {
                    return;
                }
            }
        })
        .expect("起读线程");
    Inbox { rx }
}

/// Wire 是一代进程的协议端点：对端的序号核对与本方向的发送端。
///
/// 发送端放在共享句柄里：应用工具的回调跑在 SDK 自己的任务上，要发 `tool.request`（契约第 10 节）。
/// 序号在发送端里分配，发送端与句柄由同一把锁保护，两个任务同时发也不会拿到同一个序号。
pub struct Wire {
    run_id: String,
    generation: u32,
    tracker: Tracker,
    sink: Arc<std::sync::Mutex<Box<dyn Sink>>>,
    /// end_sent 保证恰好一个终帧。
    end_sent: bool,
}

impl Wire {
    /// new 组一个端点。`tracker` 来自握手（已记下 start 是 TGW 方向的第 1 帧）。
    pub fn new(run_id: &str, generation: u32, tracker: Tracker, sink: Box<dyn Sink>) -> Self {
        Self { run_id: run_id.to_owned(), generation, tracker, sink: Arc::new(std::sync::Mutex::new(sink)), end_sent: false }
    }

    /// 本方向的发送端句柄：应用工具的通道（`tools::ToolHost`）用它发帧。
    pub fn sink_handle(&self) -> Arc<std::sync::Mutex<Box<dyn Sink>>> {
        Arc::clone(&self.sink)
    }

    /// 发一帧。写失败说明 TGW 已不再读（它终止了这次执行）：按协议失败处理。
    pub fn send(&mut self, kind: &str, body: Value) -> Result<u32, Exit> {
        if kind == END {
            if self.end_sent {
                return Err(Exit("重复发送终帧".into()));
            }
            self.end_sent = true;
        }
        self.sink.lock().unwrap().send(kind, body).map_err(|e| {
            eprintln!("tgw-openworker：写 {kind} 帧失败：{e}");
            Exit(format!("写 {kind} 帧失败：{e}"))
        })
    }

    /// 读一帧并核对序号（异步：读线程把行送进 Inbox）。重复帧继续等下一帧；管道关闭是协议错误——
    /// TGW 不再写、也没有发 cancel，这次运行无法继续。
    pub async fn read(&mut self, inbox: &mut Inbox) -> Result<Frame, Exit> {
        loop {
            match inbox.rx.recv().await {
                Some(Ok(Line::Frame(raw))) if raw.is_empty() => continue,
                Some(Ok(Line::Frame(raw))) => match self.tracker.accept(&self.run_id, self.generation, &raw) {
                    Ok(Some(frame)) => return Ok(frame),
                    Ok(None) => continue,
                    Err(e) => {
                        eprintln!("tgw-openworker：{e}");
                        return Err(Exit(format!("对端的帧不合法：{e}")));
                    }
                },
                Some(Ok(Line::Eof)) | None => return Err(Exit("TGW 关闭了管道".into())),
                Some(Err(e)) => {
                    eprintln!("tgw-openworker：{e}");
                    return Err(Exit(e));
                }
            }
        }
    }

    /// 本方向下一帧将用的序号（见 `Sink::next_seq`）。
    pub fn next_seq(&self) -> u32 {
        self.sink.lock().unwrap().next_seq()
    }

    /// 发 `ack{through}`：告知 TGW 已持久化到哪一帧。
    pub fn ack(&mut self) -> Result<u32, Exit> {
        self.send(ACK, json!({ "through": self.tracker.through() }))
    }

    /// 发进度：文本按完整 UTF-8 字符拆片；步骤限长脱敏。
    pub fn progress(&mut self, event: &Event) -> Result<(), Exit> {
        match event {
            Event::Text(text) => {
                for part in split_text(text, MAX_SUMMARY) {
                    self.send(PROGRESS, json!({ "kind": "text", "summary": part, "cursor": 0 }))?;
                }
            }
            Event::Step { kind, summary } => {
                self.send(PROGRESS, json!({ "kind": kind, "summary": clip(summary, MAX_SUMMARY), "cursor": 0 }))?;
            }
            Event::Wait => {
                self.send(PROGRESS, json!({ "kind": "wait", "summary": "", "cursor": 0 }))?;
            }
        }
        Ok(())
    }
}

/// parse_start 解 start 的 body。
pub fn parse_start(generation: u32, body: &Value) -> anyhow::Result<Start> {
    let text = |k: &str| body[k].as_str().unwrap_or_default().to_owned();
    let submission_id = text("submissionId");
    let model = text("model");
    let base_url = text("baseUrl");
    let task_id = text("taskId");
    if task_id.is_empty() || submission_id.is_empty() || model.is_empty() || base_url.is_empty() {
        anyhow::bail!("start 缺少必填字段（taskId、submissionId、model、baseUrl）");
    }
    let mode = match text("mode").as_str() {
        "new" => Mode::New,
        "resume" => Mode::Resume,
        "continue" => Mode::Continue,
        other => anyhow::bail!("start.mode 是 {other:?}，只接受 new / resume / continue"),
    };
    let session_id = text("sessionId");
    let cursor = body["cursor"].as_i64().unwrap_or(0);
    if mode == Mode::New && (!session_id.is_empty() || cursor != 0) {
        anyhow::bail!("新建会话时 sessionId 与 cursor 应为空");
    }
    if mode != Mode::New && session_id.is_empty() {
        anyhow::bail!("{} 模式必须带 sessionId", text("mode"));
    }
    if !body["tools"].is_array() {
        anyhow::bail!("start.tools 应为数组（可为空数组）");
    }
    let tools = body["tools"]
        .as_array()
        .map(|items| items.iter().map(|v| v.as_str().unwrap_or_default().to_owned()).collect())
        .unwrap_or_default();
    // round 在线上是 JSON 数字；这里限定在 u32 内，避免把一个离谱的大数当成轮次。
    let round = match body["round"].as_u64() {
        Some(r) if (1..=u32::MAX as u64).contains(&r) => r as u32,
        _ => anyhow::bail!("start.round 应为正整数"),
    };
    Ok(Start { generation, task_id, round, submission_id, mode, session_id, cursor, model, base_url, tools })
}

/// end_frame 组终帧。`pending` 是仍未决定的中断的 SDK 号；非挂起终帧里为空数组。
pub(crate) fn end_frame(status: &str, cp: &Checkpoint, pending: Vec<String>, provider: Option<&Diagnostic>, detail: &str) -> Value {
    let mut body = json!({
        "status": status,
        "submissionId": cp.submission_id,
        "sessionId": cp.session_id,
        "cursor": cp.cursor,
        "pending": pending,
    });
    if !cp.turn_id.is_empty() {
        body["turnId"] = json!(cp.turn_id);
    }
    if let Some(p) = provider {
        let mut d = json!({ "category": p.category, "retryable": p.retryable });
        if let Some(status) = p.http_status {
            d["http_status"] = json!(status);
        }
        if !p.code.is_empty() {
            d["code"] = json!(p.code);
        }
        body["providerError"] = d;
    }
    if !detail.is_empty() {
        body["detail"] = json!(clip(detail, MAX_DETAIL));
    }
    body
}

/// end_for_cancel 是 TGW 发过 cancel 之后宿主被要求收尾时的终帧（契约第 8.3 节）：
/// reason=timeout 时状态用 failed 并写明超时；其余用 cancelled。
pub(crate) fn end_for_cancel(reason: &str, cp: &Checkpoint) -> Value {
    if reason == "timeout" {
        end_frame(ST_FAILED, cp, Vec::new(), None, "超过最长运行时长")
    } else {
        end_frame(ST_CANCELLED, cp, Vec::new(), None, "")
    }
}

// ---------------------------------------------------------------- 入口

/// `--run` 的入口：受管进程模式（契约第 8.6 节）。返回进程退出码。
pub fn run_main() -> i32 {
    let rt = match tokio::runtime::Builder::new_multi_thread().enable_all().build() {
        Ok(rt) => rt,
        Err(e) => {
            eprintln!("tgw-openworker：无法创建异步运行时：{e}");
            return EXIT_PROTOCOL;
        }
    };
    rt.block_on(run_process())
}

async fn run_process() -> i32 {
    let mut inbox = spawn_reader(std::io::stdin());
    let hs = match crate::handshake::handshake(&mut inbox).await {
        Ok(h) => h,
        Err(e) => {
            eprintln!("tgw-openworker：启动握手失败：{e}");
            return EXIT_PROTOCOL;
        }
    };
    // 先取 ready 的内容再移走发送端（ready_body 借用 hs）。
    let ready = hs.ready_body();
    let mut sink = StdoutSink::new(hs.sender);
    // ready 是本方向的第 1 帧（握手给出的发送端从 1 起编号）。
    if let Err(e) = sink.send(crate::proto::READY, ready) {
        eprintln!("tgw-openworker：写 ready 失败：{e}");
        return EXIT_PROTOCOL;
    }
    let mut wire = Wire::new(&hs.run_id, hs.start.generation, hs.tracker, Box::new(sink));
    // 发送前闸门（契约第 9 节）。注册必须先于引擎启动：引擎启动时就构造 Runtime，把读注册表的
    // 闭包装进它的模型，而 Harness::start() 就在构造 Runtime。不带特性 tgw-request-gate 的构建里
    // 引擎不提问，只有协议循环一侧（它照样处理 model.permit、照常定终帧的 detail）。
    #[cfg(feature = "tgw-request-gate")]
    let (gate, mut host) = crate::gate::channel();
    #[cfg(not(feature = "tgw-request-gate"))]
    let mut host = crate::gate::host_only();
    // 注册失败只有一个原因：这个进程已经注册过（进程级、只允许一次）。那是宿主自己的内部错误，
    // 发出的终帧不可信——不发终帧，以 4 退出，由 TGW 按退出报告裁决并进核对（契约第 2 节）。
    #[cfg(feature = "tgw-request-gate")]
    if let Err(e) = crate::gate::install(&gate) {
        eprintln!("tgw-openworker：{e:#}");
        return EXIT_PROTOCOL;
    }
    // 应用工具的通道与关联门（契约第 10 节）：回调与协议循环共用本方向的发送端。
    let tools = crate::tools::ToolHost::new(wire.sink_handle());
    let mut engine = match crate::engine::open(&hs.start, tools.clone()).await {
        Ok(e) => e,
        Err(e) => {
            eprintln!("tgw-openworker：引擎启动失败：{e:#}");
            let cp = Checkpoint { submission_id: hs.start.submission_id.clone(), ..Default::default() };
            let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), None, "引擎启动失败"));
            return EXIT_FAILED;
        }
    };
    crate::drive::drive(&hs.start, &mut inbox, &mut wire, &mut engine, &mut host, &tools).await
}

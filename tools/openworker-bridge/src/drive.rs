//! 受管进程协议 v1 的主循环（契约第 2 节与第 8 节）。握手与 ready 之后，从这里跑完一代：
//!
//!   new:      session → 等 ack → 等 input → 开始工作
//!   continue: 等 input → 开始工作（新提交号，沿用原会话）
//!   resume:   直接恢复原回合（TGW 不发 input）
//!
//! 工作期间同时等两件事：引擎的事件（发 progress）与 TGW 的帧（cancel / ack / decision / tool.result）。
//! 应用工具的回调在 SDK 自己的任务里跑（`tools`）：这里只把 `tool.result` 转交给它，并在把
//! `approve_once / deny` 交给引擎之前把决定登记进关联门（契约第 10 节）。
//! 等引擎的间隙不停发 `progress{wait}`，让 TGW 暂停 30 秒的握手计时（契约第 8.2 节）。
//! 结论出来后先 `shutdown`（排空 SDK 事件、关闭会话存储），再发恰好一个终帧并返回退出码。

use serde_json::json;

use crate::gate::{self, GateHost};
use crate::proto::{Frame, ACK, CANCEL, DECISION, END, INPUT, MODEL_PERMIT, MODEL_RESERVE, SESSION, TOOL_RESULT};
use crate::tools::{self, ToolHost};
use crate::run::{
    end_for_cancel, end_frame, Checkpoint, Engine, Event, Exit, Inbox, Mode, Outcome, Start, Wire, EXIT_FAILED,
    EXIT_OK, EXIT_PROTOCOL, ST_COMPLETED, ST_FAILED, ST_INTERRUPTED, ST_LIMITED,
};

/// cancel 的默认原因（TGW 没写 reason 时）。
const REASON_CANCELLED: &str = "cancelled";

/// 跑完一代。返回进程退出码。
pub async fn drive<E: Engine>(
    start: &Start,
    inbox: &mut Inbox,
    wire: &mut Wire,
    engine: &mut E,
    host: &mut GateHost,
    tools: &ToolHost,
) -> i32 {
    // start.tools 必须是四个固定组合之一（契约第 3、10.1 节）：TGW 以为的可用工具与引擎实际给
    // 模型的不一致时，任何一方都不知道工具名会不会被执行。按协议错误停止、不发终帧。
    if tools::validate_tools(&start.tools).is_none() {
        eprintln!(
            "tgw-openworker：start.tools 不是固定的应用工具组合：{:?}（无资料应为 {:?}）",
            start.tools,
            tools::aliases()
        );
        return broken(engine, Exit("start.tools 不是固定的应用工具组合".into())).await;
    }
    let session = match engine.open_session(start).await {
        Ok(s) => s,
        Err(e) => {
            eprintln!("tgw-openworker：打开会话失败：{e:#}");
            let cp = Checkpoint { submission_id: start.submission_id.clone(), session_id: start.session_id.clone(), ..Default::default() };
            let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), None, "打开会话失败"));
            engine.shutdown().await;
            return EXIT_FAILED;
        }
    };
    if start.mode == Mode::New {
        if let Err(exit) = wire.send(SESSION, json!({
            "sessionId": session.id, "submissionId": start.submission_id, "cursor": session.cursor
        })) {
            return broken(engine, exit).await;
        }
        match wait_ack(inbox, wire).await {
            Ok(Some(reason)) => {
                // 等 ack 时被取消：还没有发输入，没有副作用
                return early_cancel(engine, wire, &start.submission_id, &session.id, &reason).await;
            }
            Ok(None) => {}
            Err(exit) => return broken(engine, exit).await,
        }
    }
    if start.mode != Mode::Resume {
        let text = match wait_input(inbox, wire, &start.submission_id).await {
            Ok(InputResult::Text(t)) => t,
            Ok(InputResult::Cancelled(reason)) => {
                return early_cancel(engine, wire, &start.submission_id, &session.id, &reason).await;
            }
            Err(exit) => return broken(engine, exit).await,
        };
        if let Err(e) = engine.begin(start, text).await {
            eprintln!("tgw-openworker：开始回合失败：{e:#}");
            let cp = engine.checkpoint();
            let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), None, &format!("开始回合失败：{e:#}")));
            engine.shutdown().await;
            return EXIT_FAILED;
        }
    } else if let Err(e) = engine.begin(start, String::new()).await {
        eprintln!("tgw-openworker：恢复回合失败：{e:#}");
        let cp = engine.checkpoint();
        let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), None, &format!("恢复回合失败：{e:#}")));
        engine.shutdown().await;
        return EXIT_FAILED;
    }
    run_loop(start, inbox, wire, engine, host, tools).await
}

/// 结果：还有没有下一轮。
enum InputResult {
    Text(String),
    Cancelled(String),
}

/// 等 TGW 的 ack。`Ok(Some(reason))` 表示等到的是 cancel（在任何状态都被接受）。
async fn wait_ack(inbox: &mut Inbox, wire: &mut Wire) -> Result<Option<String>, Exit> {
    loop {
        let frame = wire.read(inbox).await?;
        match frame.kind.as_str() {
            ACK => return Ok(None),
            CANCEL => return Ok(Some(cancel_reason(&frame))),
            other => return Err(Exit(format!("等 ack 时收到 {other} 帧"))),
        }
    }
}

/// 等 TGW 的 input。
async fn wait_input(inbox: &mut Inbox, wire: &mut Wire, submission_id: &str) -> Result<InputResult, Exit> {
    loop {
        let frame = wire.read(inbox).await?;
        match frame.kind.as_str() {
            INPUT => {
                if frame.body["submissionId"].as_str() != Some(submission_id) {
                    return Err(Exit("input 的提交号与 start 不符".into()));
                }
                let text = frame.body["text"].as_str().unwrap_or_default().to_owned();
                return Ok(InputResult::Text(text));
            }
            CANCEL => return Ok(InputResult::Cancelled(cancel_reason(&frame))),
            ACK => {}
            other => return Err(Exit(format!("等 input 时收到 {other} 帧"))),
        }
    }
}

fn cancel_reason(frame: &Frame) -> String {
    frame.body["reason"].as_str().unwrap_or(REASON_CANCELLED).to_owned()
}

/// 指令发出之前就被取消：没有副作用，直接回终帧。
async fn early_cancel<E: Engine>(engine: &mut E, wire: &mut Wire, submission_id: &str, session_id: &str, reason: &str) -> i32 {
    let cp = Checkpoint { submission_id: submission_id.to_owned(), session_id: session_id.to_owned(), ..Default::default() };
    let _ = wire.send(END, end_for_cancel(reason, &cp));
    engine.shutdown().await;
    cancel_exit(reason)
}

/// 发过 cancel 之后的退出码：timeout 的终帧是 failed（退出码 3），其余是 cancelled（0）。
fn cancel_exit(reason: &str) -> i32 {
    if reason == "timeout" { EXIT_FAILED } else { EXIT_OK }
}

/// 协议或内部错误：不发终帧，以 4 退出（由 TGW 的退出报告裁决进核对）。
async fn broken<E: Engine>(engine: &mut E, exit: Exit) -> i32 {
    eprintln!("tgw-openworker：{exit}");
    engine.shutdown().await;
    EXIT_PROTOCOL
}

/// 主循环：等引擎的消息与 TGW 的帧，直到拿到最终结论并收尾。
///
/// 两边放在同一个 `select!` 里：等模型、等工具、等结论的任何时候都能收到 cancel（契约第 8.2 节）。
/// 引擎给中断时转去处理待办（`handle_interrupted`）；全部待办都有决定后引擎续跑，回到这里再等。
async fn run_loop<E: Engine>(
    start: &Start,
    inbox: &mut Inbox,
    wire: &mut Wire,
    engine: &mut E,
    host: &mut GateHost,
    tools: &ToolHost,
) -> i32 {
    let mut cancelled_by: Option<String> = None;
    // interaction 的 requestId 在一次运行内唯一（契约第 8.1 节）。引擎每中断一次是一批待办（一次工具调用
    // 就是一批），编号跨批累计：第二次调用不能再叫 ix-1，TGW 会按请求号重复处理成协议错误。
    let mut ix_serial: u32 = 0;
    loop {
        // 等引擎的时候暂停 TGW 的握手计时（契约第 8.2 节）：先发一条 wait；之后每来一条非 wait 的进度
        // TGW 就恢复计时，所以每条进度之后再补一条 wait。事件密集时 wait 与进度交替，
        // TGW 的计时器一直在 30 秒以内重新开始。
        if let Err(exit) = wire.progress(&Event::Wait) {
            return broken(engine, exit).await;
        }
        let outcome = match wait_outcome(inbox, wire, engine, host, tools, &start.submission_id, &mut cancelled_by).await {
            Ok(outcome) => outcome,
            Err(code) => return code,
        };
        let outcome = match outcome {
            Ok(o) => o,
            Err(e) => {
                eprintln!("tgw-openworker：等回合结论失败：{e:#}");
                let cp = engine.checkpoint();
                let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), None, &format!("等回合结论失败：{e:#}")));
                engine.shutdown().await;
                return EXIT_FAILED;
            }
        };
        match outcome {
            Outcome::Completed => {
                let cp = engine.checkpoint();
                engine.shutdown().await;
                let _ = wire.send(END, end_frame(ST_COMPLETED, &cp, Vec::new(), None, ""));
                let _ = start;
                return EXIT_OK;
            }
            Outcome::Limited(reason) => {
                let cp = engine.checkpoint();
                engine.shutdown().await;
                // 预算拒绝的两种情形在引擎里是同一个 reason（契约 9.3）：宿主按闸门实际得到的结果
                // 写 detail。得到过「不确定」的拒绝时写 permit_uncertain，TGW 转去核对而不是等人追加。
                let detail = if reason == gate::DETAIL_BUDGET && host.uncertain() {
                    gate::DETAIL_UNCERTAIN.to_owned()
                } else {
                    reason
                };
                let _ = wire.send(END, end_frame(ST_LIMITED, &cp, Vec::new(), None, &detail));
                return EXIT_OK;
            }
            Outcome::Failed { provider, detail } => {
                let cp = engine.checkpoint();
                engine.shutdown().await;
                let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), provider.as_ref(), &detail));
                return EXIT_FAILED;
            }
            Outcome::Cancelled => {
                let cp = engine.checkpoint();
                engine.shutdown().await;
                let reason = cancelled_by.clone().unwrap_or_else(|| REASON_CANCELLED.to_owned());
                let _ = wire.send(END, end_for_cancel(&reason, &cp));
                return cancel_exit(&reason);
            }
            Outcome::Interrupted(inters) => {
                if let Some(code) =
                    handle_interrupted(inbox, wire, engine, &inters, &mut cancelled_by, tools, &mut ix_serial).await
                {
                    return code;
                }
                // 全部待办都有决定，引擎已续跑：回到循环开头再等
            }
        }
    }
}

/// wait_outcome 等到这一轮的结论：期间把引擎的事件发成 progress，处理 TGW 的 cancel、ack 与
/// 许可应答（`model.permit`），并把发送前闸门的询问转成 `model.reserve`（契约第 9 节）。
/// 返回 `Ok(Err(..))` 表示引擎在取结论时出错（由调用方发 failed 终帧）。
async fn wait_outcome<E: Engine>(
    inbox: &mut Inbox,
    wire: &mut Wire,
    engine: &mut E,
    host: &mut GateHost,
    tools: &ToolHost,
    submission_id: &str,
    cancelled_by: &mut Option<String>,
) -> Result<anyhow::Result<Outcome>, i32> {
    // 闸门被丢弃（引擎一侧不再提问）之后 next() 立刻返回 None；那时关掉这一支，不让它空转。
    let mut gate_open = true;
    loop {
        enum Step {
            Engine(crate::run::FromEngine),
            Frame(Result<Frame, Exit>),
            /// 引擎要发一次模型请求，先问 TGW。
            Reserve(crate::gate::Ask),
        }
        let step = tokio::select! {
            msg = engine.next() => Step::Engine(msg),
            fr = wire.read(inbox) => Step::Frame(fr),
            // 闸门在回合任务里等着；它得到答复之前引擎给不出结论，所以与另两支互不抢先。
            ask = host.next(), if gate_open => match ask {
                Some(ask) => Step::Reserve(ask),
                None => {
                    gate_open = false;
                    continue;
                }
            },
        };
        match step {
            Step::Reserve(ask) => {
                // 先按即将发出的序号登记，再发帧：答复按 replyTo（这个序号）回到这条询问。
                let seq = wire.next_seq();
                let body = host.register(ask, seq, submission_id);
                if let Err(exit) = wire.send(MODEL_RESERVE, body) {
                    host.abandon();
                    return Err(broken(engine, exit).await);
                }
            }
            Step::Engine(crate::run::FromEngine::Event(ev)) => {
                if let Err(exit) = wire.progress(&ev) {
                    return Err(broken(engine, exit).await);
                }
                if let Err(exit) = wire.progress(&Event::Wait) {
                    return Err(broken(engine, exit).await);
                }
            }
            Step::Engine(crate::run::FromEngine::Outcome(outcome)) => return Ok(outcome),
            Step::Frame(Err(exit)) => return Err(broken(engine, exit).await),
            Step::Frame(Ok(frame)) => match frame.kind.as_str() {
                ACK => {}
                CANCEL => {
                    // 以第一个已接受者为准（契约第 3 节）：后续的 cancel 不再改变结论
                    let reason = cancel_reason(&frame);
                    if cancelled_by.is_none() {
                        if let Err(e) = engine.cancel(reason.clone()).await {
                            eprintln!("tgw-openworker：取消回合失败：{e:#}");
                        }
                        *cancelled_by = Some(reason);
                    }
                }
                MODEL_PERMIT => {
                    // 答复等待中的询问；不属于任何询问的（重复、迟到、没有可辨认的 replyTo）丢弃，
                    // 不是协议错误（契约 9.3：应答帧不合法归「许可不确定」）。
                    host.resolve(&frame.body);
                }
                TOOL_RESULT => {
                    // 应用工具的结果交给等它的回调；不属于任何等待中请求的（重复、迟到）丢弃，
                    // 不是协议错误（契约第 10.2 节第 8 步）。
                    tools.resolve(&frame.body);
                }
                other => {
                    return Err(broken(engine, Exit(format!("运行中收到 {other} 帧"))).await);
                }
            },
        }
    }
}

/// 处理挂起：发 interaction、等 decision。返回 `Some(退出码)` 表示这次执行到此为止；
/// `None` 表示所有待办都有决定，引擎已续跑，回到主循环。
async fn handle_interrupted<E: Engine>(
    inbox: &mut Inbox,
    wire: &mut Wire,
    engine: &mut E,
    inters: &[crate::run::Interrupt],
    cancelled_by: &mut Option<String>,
    tools: &ToolHost,
    serial: &mut u32,
) -> Option<i32> {
    if inters.is_empty() {
        let cp = engine.checkpoint();
        engine.shutdown().await;
        let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), None, "中断列表为空"));
        return Some(EXIT_FAILED);
    }
    // 每条 interaction 的 (requestId, sdkInteractionId, 实际发出的序号)。decision 用 requestId 与
    // sdkInteractionId 关联，replyTo 必须是这条 interaction 的序号（契约第 8.1 节）。
    // requestId 的编号由调用方按整次运行累计（serial），一批里的每一条各加 1。
    let mut ids: Vec<(String, String, u32)> = Vec::new();
    for ix in inters {
        *serial += 1;
        let request_id = format!("ix-{serial}");
        let turn_id = engine.checkpoint().turn_id;
        let body = ix.frame(&request_id, &turn_id);
        let seq = match wire.send("interaction", body) {
            Ok(seq) => seq,
            Err(exit) => return Some(broken(engine, exit).await),
        };
        ids.push((request_id, ix.id.clone(), seq));
    }
    let mut decided: std::collections::BTreeSet<String> = std::collections::BTreeSet::new();
    loop {
        let frame = match wire.read(inbox).await {
            Ok(f) => f,
            Err(exit) => return Some(broken(engine, exit).await),
        };
        match frame.kind.as_str() {
            ACK => {}
            CANCEL => {
                let reason = cancel_reason(&frame);
                let _ = engine.cancel(reason.clone()).await;
                *cancelled_by = Some(reason.clone());
                let cp = engine.checkpoint();
                engine.shutdown().await;
                let _ = wire.send(END, end_for_cancel(&reason, &cp));
                return Some(cancel_exit(&reason));
            }
            DECISION => {
                let body = &frame.body;
                let sdk_id = body["sdkInteractionId"].as_str().unwrap_or_default().to_owned();
                let request_id = body["requestId"].as_str().unwrap_or_default().to_owned();
                let reply_to = body["replyTo"].as_u64();
                let action = body["action"].as_str().unwrap_or_default().to_owned();
                let answer = body["answer"].as_str().unwrap_or_default().to_owned();
                let authorization_id = body["authorizationId"].as_str().unwrap_or_default().to_owned();
                let Some((_, _, sent_seq)) = ids.iter().find(|(r, s, _)| r == &request_id && s == &sdk_id) else {
                    return Some(broken(engine, Exit(format!("decision 对应不上任何 interaction：{request_id}/{sdk_id}"))).await);
                };
                if reply_to != Some(u64::from(*sent_seq)) {
                    return Some(broken(
                        engine,
                        Exit(format!("decision.replyTo 与 interaction 的序号不符：{request_id} 回应 {reply_to:?}，应为 {sent_seq}")),
                    )
                    .await);
                }
                match action.as_str() {
                    "suspend" => {
                        // 挂起：待办已随 SDK 的会话存储持久化。先 ack（告知 TGW 已持久化到哪一帧），
                        // 再发 interrupted 终帧（pending 是全部待办），退出 0（契约第 8.4 节）。
                        let pending: Vec<String> = inters.iter().map(|i| i.id.clone()).collect();
                        if let Err(exit) = wire.ack() {
                            return Some(broken(engine, exit).await);
                        }
                        let cp = engine.checkpoint();
                        engine.shutdown().await;
                        let _ = wire.send(END, end_frame(ST_INTERRUPTED, &cp, pending, None, "等待决定"));
                        return Some(EXIT_OK);
                    }
                    "approve_once" | "deny" | "answer" => {
                        // 应用工具的 approve_once 必须带 authorizationId（回调按它向 TGW 引用这次授权，
                        // 契约第 10.5 节）。缺了就不交付：没有可引用的一次授权，回调的关联门必然拒绝，
                        // 不如在这里停下。引擎自带工具（计划审批等）的批准不带授权号。
                        let app_tool = inters.iter().find(|i| i.id == sdk_id).is_some_and(|i| tools::is_app_alias(&i.tool));
                        if action == "approve_once" && app_tool && authorization_id.is_empty() {
                            return Some(broken(engine, Exit(format!("应用工具的 approve_once 没有带 authorizationId：{request_id}/{sdk_id}"))).await);
                        }
                        if let Err(e) = engine.respond(sdk_id.clone(), action.clone(), answer, authorization_id).await {
                            eprintln!("tgw-openworker：回复待办失败：{e:#}");
                            let cp = engine.checkpoint();
                            engine.shutdown().await;
                            let _ = wire.send(END, end_frame(ST_FAILED, &cp, Vec::new(), None, &format!("回复待办失败：{e:#}")));
                            return Some(EXIT_FAILED);
                        }
                        decided.insert(sdk_id);
                        if decided.len() == inters.len() {
                            // 全部已决：引擎已续跑这一回合，回到主循环等事件与结论
                            let _ = wire.ack();
                            return None;
                        }
                    }
                    "cancel" => {
                        let _ = engine.cancel(REASON_CANCELLED.to_owned()).await;
                        *cancelled_by = Some(REASON_CANCELLED.to_owned());
                        let cp = engine.checkpoint();
                        engine.shutdown().await;
                        let _ = wire.send(END, end_for_cancel(REASON_CANCELLED, &cp));
                        return Some(EXIT_OK);
                    }
                    other => {
                        return Some(broken(engine, Exit(format!("未知的 decision.action：{other}"))).await);
                    }
                }
            }
            TOOL_RESULT => {
                // 批量待办里前一条已批准并开始执行时，它的结果会在这时到达：转交给回调。
                tools.resolve(&frame.body);
            }
            other => {
                return Some(broken(engine, Exit(format!("等 decision 时收到 {other} 帧"))).await);
            }
        }
    }
}

#[cfg(test)]
mod tests;

//! 发送前闸门的宿主一侧（契约第 9 节）。
//!
//! 引擎在每一次模型请求发出之前调用闸门（上游补丁 `0002-tgw-request-gate`）。闸门跑在引擎的
//! 回合任务里，而读写协议帧的是协议循环（`drive`），两者通过这里的一条通道对话：
//!
//!   引擎任务        协议循环                      TGW
//!   闸门 ──Ask──▶ 收到 Ask，发 model.reserve ──▶ 预扣事务
//!        ◀──────── 收到 model.permit，回答 Ask ◀── model.permit
//!
//! 闸门等答复至多 `PERMIT_WAIT`（契约 8.2 的 30 秒控制应答时限）。四种结果（契约 9.3）：
//! 允许 → 放行；预算不足 → 拒绝并带回原因；等不到或应答对不上 → 拒绝，原因是「许可不确定」；
//! 等待中回合被取消 → 等待随回合任务一起被丢弃，不返回。
//!
//! 应答对不上分两种，结局相同、只是快慢不同：`replyTo` 指向一条等待中的询问但身份不符，立即以
//! 「不确定」答复那条询问；`replyTo` 指不到任何等待中的询问（重复、迟到、缺失），整帧丢弃，
//! 还在等的询问到超时为止。两者都不是协议错误。
//!
//! 闸门不认识「取消」：TGW 发 cancel 之后宿主调用 `session.cancel_by`，引擎丢弃正在跑的回合
//! future，闸门的等待随之中止（契约 9.4）。

use std::collections::BTreeMap;
use std::sync::{Arc, Mutex};
#[cfg(feature = "tgw-request-gate")]
use std::time::Duration;

use tokio::sync::{mpsc, oneshot};

use crate::proto::{self, Permit};

/// 等许可的上限：契约 8.2 的控制应答时限。只有引擎一侧用它（`channel`）。
#[cfg(feature = "tgw-request-gate")]
pub const PERMIT_WAIT: Duration = Duration::from_secs(30);

/// 终帧的 `detail`（契约 9.3）。两种拒绝在引擎里都记成 `limit_reached.reason == "tgw_budget"`
///（上游补丁写进 `turn.budget.stop_reason` 的值），从 `RunResult` 分不出来；宿主按闸门
/// 实际得到的结果选 `detail`，TGW 据此把前者转 `paused/budget`、后者转 `paused/reconcile`。
pub const DETAIL_BUDGET: &str = "tgw_budget";
pub const DETAIL_UNCERTAIN: &str = "permit_uncertain";

/// 闸门带回给引擎的拒绝。两种都让引擎置预算耗尽，区别只在终帧的 `detail`（契约 9.3）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Refusal {
    /// TGW 明确不许可：`reason` 说明哪一项预算用完。
    Budget { reason: String },
    /// 许可不确定：等不到 `model.permit`，或应答与发出的请求对不上，或请求本身没有稳定编号。
    Uncertain { why: String },
}

#[cfg(feature = "tgw-request-gate")]
impl Refusal {
    /// 给人看的原因，进引擎的事件（`turn_budget_denied.reason`）。
    pub fn text(&self) -> String {
        match self {
            Refusal::Budget { reason } => reason.clone(),
            Refusal::Uncertain { why } => format!("{DETAIL_UNCERTAIN}：{why}"),
        }
    }
}

/// 闸门向协议循环提出的一次询问。`Ok` 只会是允许；两种拒绝都在 `Err` 里。
#[derive(Debug)]
pub struct Ask {
    /// 引擎这一次发送的稳定编号（`CallContext.action`）。
    pub operation_id: String,
    /// 帧里的 `purpose`。
    pub purpose: &'static str,
    /// 把结果送回闸门。发送失败说明闸门已经不在等（回合被取消，等待随 future 被丢弃）。
    pub reply: oneshot::Sender<Result<Permit, Refusal>>,
}

/// 一条已发出、还在等答复的询问。
#[derive(Debug)]
struct Pending {
    request_id: String,
    operation_id: String,
    reply: oneshot::Sender<Result<Permit, Refusal>>,
}

/// 闸门与协议循环共享的状态。
#[derive(Debug, Default)]
struct Shared {
    pending: BTreeMap<u32, Pending>,
    /// 本代进程里闸门是否给出过「不确定」的拒绝（超时、应答对不上、没有稳定编号）。
    uncertain: bool,
}

impl Shared {
    fn mark_uncertain(&mut self) {
        self.uncertain = true;
    }
}

/// 协议循环一侧：收询问、登记等待中的答复。`drive` 在与引擎事件同一个 `select!` 里等 `next()`。
#[derive(Debug)]
pub struct GateHost {
    rx: mpsc::Receiver<Ask>,
    shared: Arc<Mutex<Shared>>,
    /// 本代进程里发过的 `model.reserve` 个数，用来编 `requestId`（`reserve-<序号>`，契约 8.1）。
    asked: u32,
}

impl GateHost {
    /// 发一条询问之前调用：编出帧体并登记等待。`seq` 是本方向即将发出的那一帧的序号。
    pub fn register(&mut self, ask: Ask, seq: u32, submission_id: &str) -> serde_json::Value {
        self.asked += 1;
        let request_id = proto::reserve_request_id(self.asked);
        let body = proto::reserve_body(&request_id, &ask.operation_id, submission_id, ask.purpose);
        let pending = Pending { request_id, operation_id: ask.operation_id, reply: ask.reply };
        self.shared.lock().unwrap().pending.insert(seq, pending);
        body
    }

    /// 取下一条询问；闸门已被丢弃时返回 `None`。
    pub async fn next(&mut self) -> Option<Ask> {
        self.rx.recv().await
    }

    /// 本代进程里闸门是否得到过「不确定」的拒绝：终帧 `detail` 据此是 `permit_uncertain` 还是
    /// `tgw_budget`。
    pub fn uncertain(&self) -> bool {
        self.shared.lock().unwrap().uncertain
    }

    /// 收到 `model.permit`：按 `replyTo` 找到等待中的询问，核对身份后把结果交给闸门。
    /// 返回真表示已答复一条询问；假表示这帧不属于任何等待中的询问（重复、迟到，或没有可辨认的
    /// `replyTo`），丢弃——还在等的那条会按超时得到「不确定」。两种丢弃都不是协议错误（契约 9.3：
    /// 应答帧不合法归「许可不确定」，回合照常以 limited 结束，由 TGW 转去核对）。
    pub fn resolve(&mut self, body: &serde_json::Value) -> bool {
        let Some(reply_to) = body["replyTo"].as_u64().and_then(|raw| u32::try_from(raw).ok()) else {
            return false;
        };
        let removed = self.shared.lock().unwrap().pending.remove(&reply_to);
        let Some(p) = removed else {
            return false;
        };
        // TGW 明确不许可是「预算不足」；应答对不上是「不确定」。两者都作为拒绝交给闸门，
        // `Ok` 只表示允许。
        let answer = match proto::parse_permit(body, reply_to, &p.request_id, &p.operation_id) {
            Ok(allowed @ Permit::Allowed { .. }) => Ok(allowed),
            Ok(Permit::Denied { reason }) => Err(Refusal::Budget { reason }),
            Err(e) => {
                self.shared.lock().unwrap().mark_uncertain();
                // 裸消息：`ProtocolError` 的 Display 带「协议错误：」前缀，那会把一次应答对不上说成协议错误
                Err(Refusal::Uncertain { why: e.0 })
            }
        };
        // 发送失败说明闸门已不在等（回合被取消）：结果丢弃，没有副作用
        let _ = p.reply.send(answer);
        true
    }

    /// 协议循环退出前调用：把仍在等答复的询问以「不确定」结掉，闸门不会永远挂着。
    pub fn abandon(&mut self) {
        let left = std::mem::take(&mut self.shared.lock().unwrap().pending);
        for (_, p) in left {
            let _ = p.reply.send(Err(Refusal::Uncertain { why: "协议循环已结束".to_owned() }));
        }
    }
}

/// 引擎一侧的询问器。协议循环退出后通道失效：那时询问按「不确定」拒绝，回合不再发出请求。
///
/// 只在特性 `tgw-request-gate` 下存在：引擎在那个特性下才调用闸门（`install`）。协议循环
/// 一侧（`GateHost`）无条件编译，所以不带特性的构建与测试里，协议逻辑照样编得进去、测得到。
#[cfg(feature = "tgw-request-gate")]
#[derive(Debug)]
pub struct Gate {
    tx: mpsc::Sender<Ask>,
    shared: Arc<Mutex<Shared>>,
    /// 等许可的上限。正式运行是 `PERMIT_WAIT`；测试里调短，不必每次等满 30 秒。
    wait: Duration,
}

#[cfg(feature = "tgw-request-gate")]
impl Gate {
    /// 问一次 TGW。`Err` 一律是拒绝；带 `Ok(Permit::Allowed)` 时才发请求。
    /// crate 内可见：协议循环的测试用它扮演「引擎里的提问者」。
    pub(crate) async fn ask(&self, operation_id: &str, engine_purpose: &str, summary: bool) -> Result<Permit, Refusal> {
        let uncertain = |shared: &Mutex<Shared>, why: String| {
            shared.lock().unwrap().mark_uncertain();
            Err(Refusal::Uncertain { why })
        };
        // 没有稳定编号的请求在重放时得不到同一答复，不能许可；用途不认识的同样不发帧。
        if operation_id.is_empty() {
            return uncertain(&self.shared, "请求没有账目编号".to_owned());
        }
        if operation_id.len() > proto::MAX_OPERATION_ID {
            return uncertain(&self.shared, format!("账目编号过长（{} 字节）", operation_id.len()));
        }
        let Some(purpose) = proto::purpose_name(engine_purpose, summary) else {
            return uncertain(&self.shared, format!("不认识的用途 {engine_purpose:?}"));
        };
        let (reply, rx) = oneshot::channel();
        let ask = Ask { operation_id: operation_id.to_owned(), purpose, reply };
        if self.tx.send(ask).await.is_err() {
            return uncertain(&self.shared, "协议循环已结束".to_owned());
        }
        match tokio::time::timeout(self.wait, rx).await {
            Ok(Ok(got)) => got,
            Ok(Err(_)) => uncertain(&self.shared, "协议循环放弃了这条询问".to_owned()),
            Err(_) => uncertain(&self.shared, format!("{} 毫秒内没有等到 model.permit", self.wait.as_millis())),
        }
    }
}

/// 只建协议循环一侧（不带特性 `tgw-request-gate` 的构建）：没有引擎会提问，`next()` 恒返回 `None`。
pub fn host_only() -> GateHost {
    let (_tx, rx) = mpsc::channel::<Ask>(64);
    GateHost { rx, shared: Arc::new(Mutex::new(Shared::default())), asked: 0 }
}

/// 建一对通道端：`gate` 注册进引擎，`host` 交给协议循环。
#[cfg(feature = "tgw-request-gate")]
pub fn channel() -> (Arc<Gate>, GateHost) {
    channel_with(PERMIT_WAIT)
}

/// 同 `channel`，但等许可的上限由调用方给（测试用）。
#[cfg(feature = "tgw-request-gate")]
pub fn channel_with(wait: Duration) -> (Arc<Gate>, GateHost) {
    let (tx, rx) = mpsc::channel::<Ask>(64);
    let shared = Arc::new(Mutex::new(Shared::default()));
    let host = GateHost { rx, shared: shared.clone(), asked: 0 };
    (Arc::new(Gate { tx, shared, wait }), host)
}

/// 把询问器包成引擎要的类型并注册（进程级，只能注册一次）。只在特性 `tgw-request-gate` 下存在：
/// 引擎侧的 `Model::request` 在那个特性下才调用闸门。必须在引擎启动之前调用——`Runtime` 构造时
/// 把读注册表的闭包装进它的基础模型，而 `Harness::start()` 就在构造 `Runtime`。
#[cfg(feature = "tgw-request-gate")]
pub fn install(gate: &Arc<Gate>) -> anyhow::Result<()> {
    let gate = Arc::clone(gate);
    let registered: openworker_runtime::model::RequestGate = Arc::new(move |info| {
        let gate = Arc::clone(&gate);
        Box::pin(async move {
            gate.ask(&info.action, info.purpose, info.summary)
                .await
                .map(|_| ())
                .map_err(|refusal| refusal.text())
        })
    });
    openworker_runtime::runtime::Runtime::set_request_gate(registered)
        .map_err(|e| anyhow::anyhow!("注册发送前闸门失败：{e:#}"))
}

#[cfg(test)]
#[path = "gate_tests.rs"]
mod tests;

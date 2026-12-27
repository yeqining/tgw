//! 发送前闸门的单元测试（契约第 9 节）：协议循环一侧的登记、许可的核对、放弃；
//! 带特性时再测引擎一侧（`Gate::ask`）的拒绝与超时。
//! 不需要引擎：直接向协议循环一侧送询问，再送许可。

use super::*;
#[cfg(feature = "tgw-request-gate")]
use crate::proto::PURPOSE_INFERENCE;

fn permit(reply_to: u32, request_id: &str, operation_id: &str, allowed: bool, reason: &str) -> serde_json::Value {
    serde_json::json!({
        "replyTo": reply_to, "requestId": request_id, "operationId": operation_id,
        "allowed": allowed, "remaining": {"model": 31, "tool": 64, "debug": 3}, "reason": reason
    })
}

/// 送一条询问并登记到序号 `seq`，返回取答复的接收端。
fn asked(host: &mut GateHost, operation_id: &str, seq: u32) -> oneshot::Receiver<Result<Permit, Refusal>> {
    let (reply, rx) = oneshot::channel();
    let ask = Ask { operation_id: operation_id.to_owned(), purpose: "inference", reply };
    host.register(ask, seq, "sub-1");
    rx
}

#[test]
fn register_numbers_requests_and_carries_the_engine_identity() {
    let mut host = host_only();
    let rx1 = asked(&mut host, "attempt-a", 7);
    let rx2 = asked(&mut host, "attempt-b", 8);
    // register 返回帧体：requestId 按发出的条数编号（这是第三条），带引擎的操作号、提交号与用途。
    let (reply, _rx) = oneshot::channel();
    let body = host.register(Ask { operation_id: "attempt-c".to_owned(), purpose: "inference", reply }, 9, "sub-1");
    assert_eq!(body, serde_json::json!({
        "requestId": "reserve-3", "operationId": "attempt-c", "submissionId": "sub-1", "purpose": "inference"
    }));
    drop((rx1, rx2));
}

#[tokio::test]
async fn a_matching_permit_reaches_the_gate() {
    let mut host = host_only();
    let rx = asked(&mut host, "attempt-a", 7);
    // 登记时用的 requestId 是 reserve-1；序号是 7。
    let ok = permit(7, "reserve-1", "attempt-a", true, "");
    assert!(host.resolve(&ok), "答复了等待中的询问");
    assert_eq!(rx.await.unwrap(), Ok(Permit::Allowed { remaining: serde_json::json!({"model": 31, "tool": 64, "debug": 3}) }));
    assert!(!host.uncertain());
}

#[tokio::test]
async fn a_deny_carries_tgw_reason_and_is_not_uncertain() {
    let mut host = host_only();
    let rx = asked(&mut host, "attempt-a", 7);
    let no = permit(7, "reserve-1", "attempt-a", false, "model budget exhausted");
    assert!(host.resolve(&no));
    assert_eq!(rx.await.unwrap(), Err(Refusal::Budget { reason: "model budget exhausted".to_owned() }));
    assert!(!host.uncertain(), "明确的预算不足不是「不确定」");
}

#[tokio::test]
async fn a_permit_for_another_request_is_uncertain() {
    let mut host = host_only();
    let rx = asked(&mut host, "attempt-a", 7);
    let wrong = permit(7, "reserve-1", "attempt-XYZ", true, "");
    assert!(host.resolve(&wrong), "指向一条等待中的询问：以「不确定」答复它");
    assert_eq!(rx.await.unwrap(), Err(Refusal::Uncertain { why: "model.permit.operationId 是 \"attempt-XYZ\"，应为 \"attempt-a\"".to_owned() }));
    assert!(host.uncertain());
}

#[tokio::test]
async fn a_permit_nobody_waits_for_is_dropped() {
    let mut host = host_only();
    let rx = asked(&mut host, "attempt-a", 7);
    let late = permit(8, "reserve-1", "attempt-a", true, "");
    assert!(!host.resolve(&late), "序号 8 上没有等待中的询问：丢弃");
    let dup = permit(7, "reserve-1", "attempt-a", true, "");
    assert!(host.resolve(&dup), "第一次：答复了等待中的询问");
    assert!(!host.resolve(&dup), "同一帧再来一次：已答复过，丢弃");
    assert_eq!(rx.await.unwrap(), Ok(Permit::Allowed { remaining: serde_json::json!({"model": 31, "tool": 64, "debug": 3}) }));
    assert!(!host.uncertain());
}

#[tokio::test]
async fn a_permit_without_a_usable_reply_to_is_dropped_not_an_error() {
    // 契约 9.3：应答帧不合法归「许可不确定」，不是协议错误。这条询问还在等：它之后照样能被正确的许可答复。
    let mut host = host_only();
    let rx = asked(&mut host, "attempt-a", 7);
    let missing = serde_json::json!({"requestId": "reserve-1", "operationId": "attempt-a", "allowed": true});
    assert!(!host.resolve(&missing), "没有 replyTo：丢弃");
    let textual = serde_json::json!({"replyTo": "7", "requestId": "reserve-1", "operationId": "attempt-a", "allowed": true});
    assert!(!host.resolve(&textual), "replyTo 不是整数：丢弃");
    let huge = serde_json::json!({"replyTo": u64::MAX, "requestId": "reserve-1", "operationId": "attempt-a", "allowed": true});
    assert!(!host.resolve(&huge), "replyTo 超出序号范围：丢弃");
    assert!(!host.uncertain(), "丢弃不改变任何等待中询问的状态");
    let ok = permit(7, "reserve-1", "attempt-a", true, "");
    assert!(host.resolve(&ok));
    assert_eq!(rx.await.unwrap(), Ok(Permit::Allowed { remaining: serde_json::json!({"model": 31, "tool": 64, "debug": 3}) }));
}

#[tokio::test]
async fn abandon_ends_every_waiting_ask_as_uncertain() {
    let mut host = host_only();
    let rx1 = asked(&mut host, "attempt-a", 7);
    let rx2 = asked(&mut host, "attempt-b", 8);
    host.abandon();
    assert_eq!(rx1.await.unwrap(), Err(Refusal::Uncertain { why: "协议循环已结束".to_owned() }));
    assert_eq!(rx2.await.unwrap(), Err(Refusal::Uncertain { why: "协议循环已结束".to_owned() }));
    assert!(!host.uncertain(), "放弃时闸门已不在等，这个标志只记闸门实际带回去的拒绝");
}

#[cfg(feature = "tgw-request-gate")]
#[tokio::test]
async fn ask_without_a_stable_operation_id_never_sends_a_frame() {
    let (gate, mut host) = channel();
    let got = gate.ask("", "main", false).await;
    assert_eq!(got, Err(Refusal::Uncertain { why: "请求没有账目编号".to_owned() }));
    let long = "a".repeat(proto::MAX_OPERATION_ID + 1);
    assert!(matches!(gate.ask(&long, "main", false).await, Err(Refusal::Uncertain { .. })));
    assert!(matches!(gate.ask("attempt-a", "bogus", false).await, Err(Refusal::Uncertain { why }) if why.contains("不认识的用途")));
    assert!(host.uncertain());
    // 协议循环一侧什么也没收到
    assert!(tokio::time::timeout(Duration::from_millis(50), host.next()).await.is_err());
}

#[cfg(feature = "tgw-request-gate")]
#[tokio::test]
async fn ask_times_out_when_no_permit_comes() {
    // 等待上限调短到 200 毫秒：正式运行是 30 秒（PERMIT_WAIT），这里只验证超时这一条路径。
    let (gate, mut host) = channel_with(Duration::from_millis(200));
    let asking = tokio::spawn(async move { gate.ask("attempt-a", "main", false).await });
    let ask = tokio::time::timeout(Duration::from_secs(2), host.next()).await.unwrap().expect("应收到询问");
    assert_eq!(ask.operation_id, "attempt-a");
    assert_eq!(ask.purpose, PURPOSE_INFERENCE);
    // 不答复：闸门等满上限才放弃，带回去的是「不确定」。
    let got = tokio::time::timeout(Duration::from_secs(5), asking).await.expect("闸门应在等待上限之后放弃").unwrap();
    // 按引用匹配：`why` 是借用，`got` 之后还能用于失败时的输出。
    assert!(matches!(&got, Err(Refusal::Uncertain { why }) if why.contains("200 毫秒内没有等到 model.permit")), "{got:?}");
    assert!(host.uncertain());
}

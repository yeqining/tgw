//! 受管进程协议的握手（契约第 2 节、第 8.2 节）：读 `start`，解出本次运行的身份，回 `ready`。
//!
//! start 是宿主读到的第一帧，此时它还不知道 runId 与代次——这两个字段只能从这一帧本身读出来。
//! 所以这里先用普通 JSON 解析取出它们，再用 `proto::decode` 按这对身份严格核对整帧。

use serde_json::{json, Value};

use crate::proto::{decode, Line, Sender, Tracker, START};
use crate::run::{parse_start, Inbox, Mode, Start};

/// 读出来的 start、本方向的发送端（序号从 1 起，ready 是第 1 帧）与对端的序号核对器
/// （已记下 start 是第 1 帧，之后的帧从 2 起）。
pub struct Handshake {
    pub run_id: String,
    pub start: Start,
    pub sender: Sender,
    pub tracker: Tracker,
}

impl Handshake {
    /// 组 ready 帧：协议、引擎版本、桥接版本与能力。前三项必须与发行清单一致（契约第 8.3 节）。
    pub fn ready_body(&self) -> Value {
        json!({
            "protocol": crate::PROTOCOL,
            "engineVersion": crate::engine_version(),
            "bridgeVersion": env!("CARGO_PKG_VERSION"),
            "capabilities": crate::CAPABILITIES,
        })
    }
}

/// 握手：读到合法的 start 才返回 `Ok`。任何读错误、截断、非法帧都返回 `Err`（原因已写到 stderr）。
pub async fn handshake(inbox: &mut Inbox) -> Result<Handshake, String> {
    let raw = loop {
        match inbox.rx.recv().await {
            Some(Ok(Line::Frame(raw))) if raw.is_empty() => continue,
            Some(Ok(Line::Frame(raw))) => break raw,
            Some(Ok(Line::Eof)) | None => return Err("TGW 在发送 start 之前关闭了管道".into()),
            Some(Err(e)) => return Err(format!("读 start 失败：{e}")),
        }
    };
    // 先只取身份：decode 需要 runId 与代次，它们就在这一帧里。
    let env: Value = serde_json::from_slice(&raw).map_err(|e| format!("start 不是合法的 JSON：{e}"))?;
    let run_id = match env["runId"].as_str() {
        Some(r) if !r.is_empty() => r.to_owned(),
        _ => return Err("start 没有 runId".into()),
    };
    let generation = match env["generation"].as_u64() {
        Some(g) if g >= 1 && g <= u32::MAX as u64 => g as u32,
        _ => return Err("start 的代次不是正整数".into()),
    };
    let frame = decode(&run_id, generation, &raw).map_err(|e| format!("start：{e}"))?;
    if frame.kind != START {
        return Err(format!("第一帧应是 start，实测 {}", frame.kind));
    }
    let start = parse_start(generation, &frame.body).map_err(|e| format!("start：{e}"))?;
    let sender = Sender::new(&run_id, generation);
    // start 是 TGW 方向的第 1 帧：记进核对器，之后的帧从 2 起。
    let mut tracker = Tracker::new();
    tracker.accept(&run_id, generation, &raw).map_err(|e| format!("start：{e}"))?;
    Ok(Handshake { run_id, start, sender, tracker })
}

/// ready 之后的第一步：按模式决定要不要发 session、等 ack、等 input（契约第 8.2 节）。
///
///   - `new`：发 session → 等 ack → 等 input
///   - `continue`：等 input（带原会话引用，新提交号）
///   - `resume`：都不做，直接恢复原回合
pub enum AfterReady {
    SessionThenInput,
    Input,
    Resume,
}

/// after_ready 给出模式对应的下一步。
pub fn after_ready(mode: Mode) -> AfterReady {
    match mode {
        Mode::New => AfterReady::SessionThenInput,
        Mode::Continue => AfterReady::Input,
        Mode::Resume => AfterReady::Resume,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn handshake_reads_start_and_numbers_ready_from_one() {
        let start = json!({
            "v": 1, "runId": "run-9", "generation": 4, "seq": 1, "type": "start",
            "body": {"taskId": "7", "round": 1, "submissionId": "sub-1", "mode": "new",
                     "sessionId": "", "cursor": 0, "model": "m", "baseUrl": "http://127.0.0.1:1/v1",
                     "tools": [], "budget": {"model": 32, "tool": 64, "debug": 3}}
        });
        let mut inbox = crate::run::spawn_reader(std::io::Cursor::new((start.to_string() + "\n").into_bytes()));
        let hs = tokio::runtime::Runtime::new().unwrap().block_on(handshake(&mut inbox)).unwrap();
        assert_eq!(hs.run_id, "run-9");
        assert_eq!(hs.start.generation, 4);
        assert_eq!(hs.start.mode, Mode::New);
        assert_eq!(hs.sender.sent(), 0);
        let ready = hs.ready_body();
        assert_eq!(ready["protocol"], 1);
        assert_eq!(ready["engineVersion"], crate::engine_version());
        assert_eq!(ready["capabilities"], json!(["application_callbacks", "application_tools", "context_tools"]));
    }

    #[test]
    fn handshake_rejects_missing_run_id_and_wrong_first_frame() {
        let no_run = json!({"v": 1, "runId": "", "generation": 1, "seq": 1, "type": "start", "body": {}});
        let mut inbox = crate::run::spawn_reader(std::io::Cursor::new((no_run.to_string() + "\n").into_bytes()));
        assert!(tokio::runtime::Runtime::new().unwrap().block_on(handshake(&mut inbox)).is_err());

        let not_start = json!({"v": 1, "runId": "r", "generation": 1, "seq": 1, "type": "cancel", "body": {"reason": "cancelled"}});
        let mut inbox = crate::run::spawn_reader(std::io::Cursor::new((not_start.to_string() + "\n").into_bytes()));
        assert!(tokio::runtime::Runtime::new().unwrap().block_on(handshake(&mut inbox)).is_err());
    }

    #[test]
    fn handshake_rejects_truncated_start() {
        let mut inbox = crate::run::spawn_reader(std::io::Cursor::new(b"{\"v\":1,\"runId\":".to_vec()));
        assert!(tokio::runtime::Runtime::new().unwrap().block_on(handshake(&mut inbox)).is_err());
    }

    #[test]
    fn after_ready_follows_the_mode() {
        assert!(matches!(after_ready(Mode::New), AfterReady::SessionThenInput));
        assert!(matches!(after_ready(Mode::Continue), AfterReady::Input));
        assert!(matches!(after_ready(Mode::Resume), AfterReady::Resume));
    }
}

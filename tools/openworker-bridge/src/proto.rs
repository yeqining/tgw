//! 受管进程协议 v1 的宿主侧编解码（契约第 2 节与第 8 节）。与 TGW 的 `internal/workerproto` 对应。
//!
//! 这里只有纯逻辑，不依赖引擎：帧的封装与校验、按行读写（逐行限长 1 MiB）、长文本按完整 UTF-8
//! 字符拆成有序片段。协议循环在 `run.rs`。
//!
//! 两端对帧都是严格的：拒绝重复的 JSON 键、未知的顶层字段、与本次运行不符的 runId / generation、
//! 不连续的 seq。冲突、缺帧和未知类型按协议错误结束本次运行。

use std::collections::{BTreeMap, BTreeSet};
use std::io::{self, BufRead, BufReader, Read, Write};

/// 协议版本。
pub const VERSION: u32 = 1;
/// 一帧（整行，含封套）的字节上限。
pub const MAX_FRAME: usize = 1 << 20;
/// `progress.summary` 的字节上限。
pub const MAX_SUMMARY: usize = 4096;
/// `end.detail` 的字节上限。
pub const MAX_DETAIL: usize = 2048;

/// 帧类型。
pub const START: &str = "start";
pub const READY: &str = "ready";
pub const SESSION: &str = "session";
pub const INPUT: &str = "input";
pub const PROGRESS: &str = "progress";
pub const ACK: &str = "ack";
pub const DECISION: &str = "decision";
pub const CANCEL: &str = "cancel";
pub const END: &str = "end";
/// 模型请求发出前的预扣（宿主 → TGW）与它的应答（TGW → 宿主）。契约第 9 节。
pub const MODEL_RESERVE: &str = "model.reserve";
pub const MODEL_PERMIT: &str = "model.permit";
/// 应用工具的一次调用与它的结果（契约第 10 节）。
pub const TOOL_REQUEST: &str = "tool.request";
pub const TOOL_RESULT: &str = "tool.result";

/// 预扣的用途。8.3 定的三个值；引擎里其余几种用途如实上报它自己的小写名称
///（`auto_approver`、`guardrail`、`helper`、`title`，契约 9.2）。只在特性
/// `tgw-request-gate` 下使用（`purpose_name`），与它同进退。
#[cfg(feature = "tgw-request-gate")]
pub const PURPOSE_INFERENCE: &str = "inference";
#[cfg(feature = "tgw-request-gate")]
pub const PURPOSE_COMPACTION: &str = "compaction";
#[cfg(feature = "tgw-request-gate")]
pub const PURPOSE_SUMMARY: &str = "summary";

/// 协议错误：本次运行无法继续（冲突、缺帧、截断、未知类型）。TGW 会按待核对处理。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProtocolError(pub String);

impl std::fmt::Display for ProtocolError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "协议错误：{}", self.0)
    }
}

impl std::error::Error for ProtocolError {}

pub type Result<T> = std::result::Result<T, ProtocolError>;

fn err<T>(message: impl Into<String>) -> Result<T> {
    Err(ProtocolError(message.into()))
}

// ---------------------------------------------------------------- 严格解析

/// `Strict` 是拒绝重复键的 `serde_json::Value`。
///
/// serde_json 解析 `Value` 时遇到重复的键取后者、不报错；协议帧由两端自己的程序生成，不存在
/// 「多一个键也无妨」的兼容需要，宽松只会让伪造的帧蒙混过关。所以这里自己遍历一遍：任何对象里
/// 出现同名键就报错。
pub struct Strict(pub serde_json::Value);

impl<'de> serde::Deserialize<'de> for Strict {
    fn deserialize<D: serde::Deserializer<'de>>(d: D) -> std::result::Result<Self, D::Error> {
        struct V;
        impl<'de> serde::de::Visitor<'de> for V {
            type Value = Strict;

            fn expecting(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
                f.write_str("任意 JSON 值")
            }

            fn visit_bool<E>(self, v: bool) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::Bool(v)))
            }
            fn visit_i64<E>(self, v: i64) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::from(v)))
            }
            fn visit_u64<E>(self, v: u64) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::from(v)))
            }
            fn visit_f64<E>(self, v: f64) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::from(v)))
            }
            fn visit_str<E>(self, v: &str) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::from(v)))
            }
            fn visit_string<E>(self, v: String) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::from(v)))
            }
            fn visit_none<E>(self) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::Null))
            }
            fn visit_unit<E>(self) -> std::result::Result<Strict, E> {
                Ok(Strict(serde_json::Value::Null))
            }
            fn visit_seq<S: serde::de::SeqAccess<'de>>(self, mut seq: S) -> std::result::Result<Strict, S::Error> {
                let mut items = Vec::new();
                while let Some(Strict(v)) = seq.next_element()? {
                    items.push(v);
                }
                Ok(Strict(serde_json::Value::Array(items)))
            }
            fn visit_map<M: serde::de::MapAccess<'de>>(self, mut map: M) -> std::result::Result<Strict, M::Error> {
                let mut seen = BTreeSet::new();
                let mut out = serde_json::Map::new();
                while let Some(key) = map.next_key::<String>()? {
                    if !seen.insert(key.clone()) {
                        return Err(serde::de::Error::custom(format!("对象里有重复的键 {key:?}")));
                    }
                    let Strict(v) = map.next_value()?;
                    out.insert(key, v);
                }
                Ok(Strict(serde_json::Value::Object(out)))
            }
        }
        d.deserialize_any(V)
    }
}

// ---------------------------------------------------------------- 封套

/// 一帧解开的封套。`body` 是按类型再解到具体结构里的对象。
#[derive(Debug, Clone)]
pub struct Frame {
    /// 代次已在 `Tracker::accept` 里核对过；留着是为了排障时能看到帧的完整身份。
    #[allow(dead_code)]
    pub generation: u32,
    pub seq: u32,
    pub kind: String,
    pub body: serde_json::Value,
}

const ENVELOPE_KEYS: [&str; 6] = ["v", "runId", "generation", "seq", "type", "body"];

/// 把一行解成帧并核对封套（版本、runId、generation、type、body 是对象）。序号由 `Tracker` 核对。
pub fn decode(run_id: &str, generation: u32, raw: &[u8]) -> Result<Frame> {
    if raw.len() > MAX_FRAME {
        return err(format!("帧 {} 字节，超过上限 {MAX_FRAME}", raw.len()));
    }
    let text = std::str::from_utf8(raw).map_err(|_| ProtocolError("帧不是合法的 UTF-8".into()))?;
    let mut de = serde_json::Deserializer::from_str(text);
    let Strict(value) = <Strict as serde::Deserialize>::deserialize(&mut de)
        .map_err(|e| ProtocolError(format!("不是合法的协议帧：{e}")))?;
    if !de.end().is_ok() {
        return err("一行里有多余的内容");
    }
    let mut object = match value {
        serde_json::Value::Object(m) => m,
        _ => return err("不是合法的协议帧：顶层不是对象"),
    };
    if let Some(unknown) = object.keys().find(|k| !ENVELOPE_KEYS.contains(&k.as_str())) {
        return err(format!("未知的顶层字段 {unknown:?}"));
    }
    let v = object.remove("v").and_then(|v| v.as_u64()).unwrap_or(0);
    if v != VERSION as u64 {
        return err(format!("协议版本是 {v}，本端是 {VERSION}"));
    }
    let got_run = object.remove("runId").and_then(|v| v.as_str().map(str::to_owned)).unwrap_or_default();
    if got_run != run_id {
        return err(format!("runId 是 {got_run:?}，本运行是 {run_id:?}"));
    }
    let got_gen = object.remove("generation").and_then(|v| v.as_u64()).unwrap_or(0);
    if got_gen != generation as u64 {
        return err(format!("代次是 {got_gen}，本运行是第 {generation} 代"));
    }
    let seq = object.remove("seq").and_then(|v| v.as_u64()).unwrap_or(0);
    if seq < 1 || seq > u32::MAX as u64 {
        return err(format!("seq 是 {seq}，应为正整数"));
    }
    let kind = object.remove("type").and_then(|v| v.as_str().map(str::to_owned)).unwrap_or_default();
    if kind.is_empty() {
        return err("没有 type");
    }
    let body = object.remove("body").unwrap_or(serde_json::Value::Null);
    if !body.is_object() {
        return err(format!("{kind} 帧的 body 不是对象"));
    }
    Ok(Frame { generation, seq: seq as u32, kind, body })
}

// ---------------------------------------------------------------- 序号

/// 核对对端（TGW）发来的帧的序号：期望的下一序号接受并前进；更小的序号里，同字节的重复帧丢弃、
/// 不同字节是冲突；更大的序号是缺帧。
#[derive(Debug, Default)]
pub struct Tracker {
    next: u32,
    lines: BTreeMap<u32, Vec<u8>>,
}

impl Tracker {
    pub fn new() -> Self {
        Self { next: 1, lines: BTreeMap::new() }
    }

    /// 核对并接受一帧的原始行。`Ok(None)` 表示这是重复帧（丢弃，不产生副作用）。
    pub fn accept(&mut self, run_id: &str, generation: u32, raw: &[u8]) -> Result<Option<Frame>> {
        let frame = decode(run_id, generation, raw)?;
        if frame.seq < self.next {
            return match self.lines.get(&frame.seq) {
                Some(prev) if prev.as_slice() == raw => Ok(None),
                _ => err(format!("第 {} 帧与已收到的同序号帧内容不同（冲突）", frame.seq)),
            };
        }
        if frame.seq > self.next {
            return err(format!("帧序号 {} 与期望的 {} 不符（缺帧）", frame.seq, self.next));
        }
        self.lines.insert(frame.seq, raw.to_vec());
        self.next += 1;
        Ok(Some(frame))
    }

    /// 已收到的最大连续序号（写进 `ack.through`）。
    pub fn through(&self) -> u32 {
        self.next - 1
    }
}

// ---------------------------------------------------------------- 发送

/// 给本方向的帧编号（从 1 连续递增）并编码。
#[derive(Debug)]
pub struct Sender {
    run_id: String,
    generation: u32,
    seq: u32,
}

impl Sender {
    pub fn new(run_id: impl Into<String>, generation: u32) -> Self {
        Self { run_id: run_id.into(), generation, seq: 0 }
    }

    /// 已发出的最后一帧的序号。
    pub fn sent(&self) -> u32 {
        self.seq
    }

    /// 把下一帧编成一行（不含换行）。失败时不占用序号。
    pub fn encode(&mut self, kind: &str, body: serde_json::Value) -> Result<Vec<u8>> {
        if !body.is_object() {
            return err(format!("{kind} 帧的 body 不是对象"));
        }
        let line = serde_json::to_vec(&serde_json::json!({
            "v": VERSION,
            "runId": self.run_id,
            "generation": self.generation,
            "seq": self.seq + 1,
            "type": kind,
            "body": body,
        }))
        .map_err(|e| ProtocolError(format!("编码 {kind} 帧失败：{e}")))?;
        if line.len() > MAX_FRAME {
            return err(format!("{kind} 帧 {} 字节，超过上限 {MAX_FRAME}", line.len()));
        }
        self.seq += 1;
        Ok(line)
    }

    /// 写出一帧（加换行并冲刷）。写失败说明 TGW 已不再读：本次运行无法继续。
    pub fn send<W: Write>(&mut self, out: &mut W, kind: &str, body: serde_json::Value) -> io::Result<u32> {
        let mut line = self
            .encode(kind, body)
            .map_err(|e| io::Error::new(io::ErrorKind::InvalidData, e.to_string()))?;
        let seq = self.seq;
        line.push(b'\n');
        out.write_all(&line)?;
        out.flush()?;
        Ok(seq)
    }
}

// ---------------------------------------------------------------- 按行读

/// 读一行的结果。
#[derive(Debug, PartialEq)]
pub enum Line {
    /// 一帧（去掉行尾的换行与回车）。空行由调用方跳过。
    Frame(Vec<u8>),
    /// 对端关闭了管道。
    Eof,
}

/// 按行读协议帧，逐行限长。
///
///   - 行首读到 EOF：返回 `Eof`。
///   - 行没有换行就遇到 EOF：截断，报错。
///   - 超过 `MAX_FRAME` 字节还没遇到换行：报错，并把这行剩余部分丢弃（不把半行当帧）。
pub struct LineReader<R> {
    inner: BufReader<R>,
}

impl<R: Read> LineReader<R> {
    pub fn new(inner: R) -> Self {
        Self { inner: BufReader::with_capacity(64 * 1024, inner) }
    }

    pub fn read_line(&mut self) -> Result<Line> {
        let mut buf: Vec<u8> = Vec::new();
        loop {
            let chunk = self.inner.fill_buf().map_err(|e| ProtocolError(format!("读管道失败：{e}")))?;
            if chunk.is_empty() {
                if buf.is_empty() {
                    return Ok(Line::Eof);
                }
                return err(format!("帧在换行之前被截断（已收 {} 字节）", buf.len()));
            }
            match chunk.iter().position(|&b| b == b'\n') {
                Some(pos) => {
                    let take = pos.min(MAX_FRAME.saturating_sub(buf.len()) + 1);
                    buf.extend_from_slice(&chunk[..take]);
                    self.inner.consume(pos + 1);
                    break;
                }
                None => {
                    let room = MAX_FRAME + 2 - buf.len();
                    let take = chunk.len().min(room);
                    buf.extend_from_slice(&chunk[..take]);
                    let consumed = chunk.len();
                    self.inner.consume(consumed);
                    if buf.len() > MAX_FRAME + 1 {
                        // 已确定超长：丢弃到行尾，让下一行照常可读
                        self.skip_to_line_end()?;
                        return err(format!("一帧超过 {MAX_FRAME} 字节"));
                    }
                }
            }
        }
        if buf.last() == Some(&b'\r') {
            buf.pop();
        }
        if buf.len() > MAX_FRAME {
            return err(format!("一帧超过 {MAX_FRAME} 字节"));
        }
        Ok(Line::Frame(buf))
    }

    /// 把当前行的剩余部分读完（超长行已经越界）。
    fn skip_to_line_end(&mut self) -> Result<()> {
        loop {
            let chunk = self.inner.fill_buf().map_err(|e| ProtocolError(format!("读管道失败：{e}")))?;
            if chunk.is_empty() {
                return Ok(());
            }
            match chunk.iter().position(|&b| b == b'\n') {
                Some(pos) => {
                    self.inner.consume(pos + 1);
                    return Ok(());
                }
                None => {
                    let n = chunk.len();
                    self.inner.consume(n);
                }
            }
        }
    }
}

// ---------------------------------------------------------------- 文本

/// 把一段长文本按完整 UTF-8 字符拆成若干段，每段经 JSON 编码后（含引号）不超过 `max_bytes`。
/// 返回的段按序拼接即原文。空文本返回一个空段。
pub fn split_text(text: &str, max_bytes: usize) -> Vec<String> {
    let max_bytes = max_bytes.max(16);
    if text.is_empty() {
        return vec![String::new()];
    }
    let mut out = Vec::new();
    let mut cur = String::new();
    let mut size = 2usize; // 两个引号
    for ch in text.chars() {
        let n = serde_json::to_string(&ch.to_string()).map(|s| s.len() - 2).unwrap_or(6);
        if !cur.is_empty() && size + n > max_bytes {
            out.push(std::mem::take(&mut cur));
            size = 2;
        }
        cur.push(ch);
        size += n;
    }
    if !cur.is_empty() {
        out.push(cur);
    }
    out
}

/// 把字符串截到至多 `max_bytes` 字节（按完整字符），被截断时以「…」结尾。
pub fn clip(text: &str, max_bytes: usize) -> String {
    if text.len() <= max_bytes {
        return text.to_owned();
    }
    const ELLIPSIS: &str = "…";
    let limit = max_bytes.saturating_sub(ELLIPSIS.len()).max(ELLIPSIS.len());
    let mut cut = 0;
    for (i, ch) in text.char_indices() {
        if i + ch.len_utf8() > limit {
            break;
        }
        cut = i + ch.len_utf8();
    }
    if cut == 0 {
        return ELLIPSIS.to_owned();
    }
    format!("{}{ELLIPSIS}", &text[..cut])
}

// ---------------------------------------------------------------- 预扣帧

/// `model.reserve` 的字节上限之外再给字段一个上限：帧体是 TGW 写进数据库的键，不接受没有边界的字符串。
/// `MAX_OPERATION_ID` 只有引擎一侧的询问器检查（`gate::Gate::ask`），与它同进退。
#[cfg(feature = "tgw-request-gate")]
pub const MAX_OPERATION_ID: usize = 256;
pub const MAX_REASON: usize = 512;

/// 组一帧 `model.reserve`（契约 9.2）。`operation_id` 是引擎这一次发送的稳定编号，
/// 同一次发送重放时相同；`purpose` 是引擎里的小写用途名。
pub fn reserve_body(request_id: &str, operation_id: &str, submission_id: &str, purpose: &str) -> serde_json::Value {
    serde_json::json!({
        "requestId": request_id,
        "operationId": operation_id,
        "submissionId": submission_id,
        "purpose": purpose,
    })
}

/// 请求号：`reserve-<本方向的序号>`，一次运行内唯一（契约 8.1）。序号由调用方给，
/// 这里只拼出形状，便于测试。
pub fn reserve_request_id(seq: u32) -> String {
    format!("reserve-{seq}")
}

/// 引擎里的用途名 → 帧里的 `purpose`（契约 9.2 的映射表）。主请求按是否收尾摘要分成
/// `inference` 与 `summary`，压缩是 `compaction`；其余几种如实上报引擎里的小写名称
///（它们也是真实的模型请求，按 FR-518 一样要预扣）。名字不认识的返回 `None`：不编进帧里。
///
/// 只有引擎一侧的询问器用它（`gate::Gate::ask`），所以与它同进退：只在特性
/// `tgw-request-gate` 下编译。
#[cfg(feature = "tgw-request-gate")]
pub fn purpose_name(engine_purpose: &str, summary: bool) -> Option<&'static str> {
    match (engine_purpose, summary) {
        ("main", true) => Some(PURPOSE_SUMMARY),
        ("main", false) => Some(PURPOSE_INFERENCE),
        ("compaction", _) => Some(PURPOSE_COMPACTION),
        ("auto_approver", _) => Some("auto_approver"),
        ("guardrail", _) => Some("guardrail"),
        ("helper", _) => Some("helper"),
        ("title", _) => Some("title"),
        ("probe", _) => Some("probe"),
        _ => None,
    }
}

/// 许可的三种确定结果。第四种（被打断）不走返回值：等待许可的 future 随回合任务被丢弃。
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Permit {
    /// 允许：发出这一次请求。`remaining` 是 TGW 报告的余额，只用于排障。
    Allowed { remaining: serde_json::Value },
    /// 预算不足：TGW 明确不许可，`reason` 说明哪一项用完。
    Denied { reason: String },
}

/// 解 `model.permit` 并核对它与发出的请求一致。任何不一致都是 `Err`：调用方按「许可不确定」
/// 处理，不发请求（契约 9.3：应答帧不合法、`operationId` 对不上）。
pub fn parse_permit(body: &serde_json::Value, reply_to: u32, request_id: &str, operation_id: &str) -> Result<Permit> {
    let got_reply = body["replyTo"].as_u64();
    if got_reply != Some(u64::from(reply_to)) {
        return err(format!("model.permit.replyTo 是 {got_reply:?}，应为 {reply_to}"));
    }
    let got_request = str_field(body, "requestId")?;
    if got_request != request_id {
        return err(format!("model.permit.requestId 是 {got_request:?}，应为 {request_id:?}"));
    }
    let got_operation = str_field(body, "operationId")?;
    if got_operation != operation_id {
        return err(format!("model.permit.operationId 是 {got_operation:?}，应为 {operation_id:?}"));
    }
    let Some(allowed) = body["allowed"].as_bool() else {
        return err("model.permit.allowed 缺失或不是布尔值");
    };
    if allowed {
        return Ok(Permit::Allowed { remaining: body["remaining"].clone() });
    }
    let reason = body["reason"].as_str().unwrap_or_default().to_owned();
    if reason.is_empty() {
        return err("model.permit 不许可但没有原因");
    }
    Ok(Permit::Denied { reason: clip(&reason, MAX_REASON) })
}

/// 取一个非空字符串字段。
fn str_field(body: &serde_json::Value, name: &str) -> Result<String> {
    match body[name].as_str() {
        Some(s) if !s.is_empty() => Ok(s.to_owned()),
        _ => err(format!("model.permit.{name} 缺失")),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn line(seq: u32, kind: &str, body: serde_json::Value) -> Vec<u8> {
        serde_json::to_vec(&serde_json::json!({
            "v": 1, "runId": "run-1", "generation": 3, "seq": seq, "type": kind, "body": body
        }))
        .unwrap()
    }

    #[test]
    fn sender_numbers_from_one_and_keeps_identity() {
        let mut s = Sender::new("run-1", 3);
        let a = s.encode(READY, serde_json::json!({"protocol": 1})).unwrap();
        let b = s.encode(SESSION, serde_json::json!({})).unwrap();
        assert_eq!(s.sent(), 2);
        let fa: serde_json::Value = serde_json::from_slice(&a).unwrap();
        assert_eq!(fa["seq"], 1);
        assert_eq!(fa["runId"], "run-1");
        assert_eq!(fa["generation"], 3);
        assert_eq!(fa["v"], 1);
        assert_eq!(fa["type"], "ready");
        let fb: serde_json::Value = serde_json::from_slice(&b).unwrap();
        assert_eq!(fb["seq"], 2);
    }

    #[test]
    fn sender_rejects_non_object_body_without_burning_a_seq() {
        let mut s = Sender::new("run-1", 1);
        assert!(s.encode(READY, serde_json::json!([1, 2])).is_err());
        assert_eq!(s.sent(), 0);
    }

    #[test]
    fn tracker_accepts_in_order_and_rejects_gap() {
        let mut t = Tracker::new();
        assert!(t.accept("run-1", 3, &line(1, START, serde_json::json!({}))).unwrap().is_some());
        assert_eq!(t.through(), 1);
        assert!(t.accept("run-1", 3, &line(3, ACK, serde_json::json!({"through": 1}))).is_err(), "缺帧");
        assert_eq!(t.through(), 1);
    }

    #[test]
    fn tracker_drops_identical_repeat_and_rejects_conflict() {
        let mut t = Tracker::new();
        let a = line(1, START, serde_json::json!({"a": 1}));
        assert!(t.accept("run-1", 3, &a).unwrap().is_some());
        assert!(t.accept("run-1", 3, &a).unwrap().is_none(), "同序号同字节：重复帧");
        let other = line(1, START, serde_json::json!({"a": 2}));
        assert!(t.accept("run-1", 3, &other).is_err(), "同序号不同字节：冲突");
    }

    #[test]
    fn decode_rejects_wrong_identity_and_version() {
        let raw = line(1, START, serde_json::json!({}));
        assert!(decode("run-2", 3, &raw).is_err(), "runId 不符");
        assert!(decode("run-1", 2, &raw).is_err(), "代次不符");
        let mut v: serde_json::Value = serde_json::from_slice(&raw).unwrap();
        v["v"] = serde_json::json!(2);
        assert!(decode("run-1", 3, v.to_string().as_bytes()).is_err(), "版本不符");
    }

    #[test]
    fn decode_rejects_unknown_top_level_field_and_duplicate_keys() {
        let mut v: serde_json::Value = serde_json::from_slice(&line(1, START, serde_json::json!({}))).unwrap();
        v["extra"] = serde_json::json!(1);
        assert!(decode("run-1", 3, v.to_string().as_bytes()).is_err(), "未知的顶层字段");
        let dup = br#"{"v":1,"v":1,"runId":"run-1","generation":3,"seq":1,"type":"start","body":{}}"#;
        assert!(decode("run-1", 3, dup).is_err(), "重复的顶层键");
        let dup_body = br#"{"v":1,"runId":"run-1","generation":3,"seq":1,"type":"start","body":{"a":1,"a":2}}"#;
        assert!(decode("run-1", 3, dup_body).is_err(), "body 里重复的键");
        let dup_nested = br#"{"v":1,"runId":"run-1","generation":3,"seq":1,"type":"start","body":{"a":{"b":1,"b":2}}}"#;
        assert!(decode("run-1", 3, dup_nested).is_err(), "嵌套对象里重复的键");
    }

    #[test]
    fn decode_rejects_non_object_body_and_bad_seq() {
        let body7 = br#"{"v":1,"runId":"run-1","generation":3,"seq":1,"type":"start","body":7}"#;
        assert!(decode("run-1", 3, body7).is_err());
        let zero = br#"{"v":1,"runId":"run-1","generation":3,"seq":0,"type":"start","body":{}}"#;
        assert!(decode("run-1", 3, zero).is_err());
        let trailing = br#"{"v":1,"runId":"run-1","generation":3,"seq":1,"type":"start","body":{}} x"#;
        assert!(decode("run-1", 3, trailing).is_err(), "一行里有多余的内容");
    }

    #[test]
    fn line_reader_frames_eof_and_truncation() {
        let mut r = LineReader::new(&b"a\nb\r\n"[..]);
        assert_eq!(r.read_line().unwrap(), Line::Frame(b"a".to_vec()));
        assert_eq!(r.read_line().unwrap(), Line::Frame(b"b".to_vec()));
        assert_eq!(r.read_line().unwrap(), Line::Eof);

        let mut r = LineReader::new(&b"half"[..]);
        assert!(r.read_line().is_err(), "没有换行的最后一行是截断");
    }

    #[test]
    fn line_reader_rejects_overlong_line_and_keeps_reading() {
        let mut input = vec![b'x'; MAX_FRAME + 10];
        input.extend_from_slice(b"\n{\"v\":1}\n");
        let mut r = LineReader::new(&input[..]);
        assert!(r.read_line().is_err(), "超长行");
        assert_eq!(r.read_line().unwrap(), Line::Frame(b"{\"v\":1}".to_vec()), "下一行照常可读");
    }

    #[test]
    fn line_reader_accepts_a_line_exactly_at_the_limit() {
        let mut input = vec![b'x'; MAX_FRAME - 1];
        input.push(b'\n');
        let mut r = LineReader::new(&input[..]);
        match r.read_line().unwrap() {
            Line::Frame(f) => assert_eq!(f.len(), MAX_FRAME - 1),
            other => panic!("应为帧：{other:?}"),
        }
    }

    #[test]
    fn split_text_keeps_every_character_in_order() {
        let text = "汉字abc".repeat(400);
        let parts = split_text(&text, 100);
        assert!(parts.len() > 1);
        assert_eq!(parts.concat(), text);
        for p in &parts {
            let encoded = serde_json::to_string(p).unwrap();
            assert!(encoded.len() <= 100, "每段编码后不超过上限：{}", encoded.len());
        }
        assert_eq!(split_text("", 4096), vec![String::new()]);
    }

    #[test]
    fn split_text_covers_escaped_characters() {
        // 引号与反斜杠在 JSON 里各占两个字节：拆段也要把它们算进去。
        let text = "\"\\".repeat(200);
        let parts = split_text(&text, 64);
        assert_eq!(parts.concat(), text);
        for p in &parts {
            assert!(serde_json::to_string(p).unwrap().len() <= 64);
        }
    }

    #[test]
    fn clip_respects_character_boundaries() {
        assert_eq!(clip("abc", 10), "abc");
        let got = clip("汉字汉字", 7);
        assert!(got.ends_with('…'));
        assert!(got.chars().all(|c| c == '汉' || c == '字' || c == '…'));
        assert!(got.len() <= 7);
    }

    #[cfg(feature = "tgw-request-gate")]
    #[test]
    fn purpose_maps_the_seven_engine_purposes() {
        // 契约 9.2：主请求按是否收尾摘要分开；压缩是 compaction；其余如实上报小写名。
        assert_eq!(purpose_name("main", false), Some(PURPOSE_INFERENCE));
        assert_eq!(purpose_name("main", true), Some(PURPOSE_SUMMARY));
        assert_eq!(purpose_name("compaction", false), Some(PURPOSE_COMPACTION));
        assert_eq!(purpose_name("compaction", true), Some(PURPOSE_COMPACTION));
        assert_eq!(purpose_name("auto_approver", false), Some("auto_approver"));
        assert_eq!(purpose_name("guardrail", false), Some("guardrail"));
        assert_eq!(purpose_name("helper", false), Some("helper"));
        assert_eq!(purpose_name("title", false), Some("title"));
        assert_eq!(purpose_name("probe", false), Some("probe"));
        assert_eq!(purpose_name("", false), None, "没有账目上下文的请求不编码");
        assert_eq!(purpose_name("bogus", false), None, "不认识的用途不编码");
    }

    #[cfg(feature = "tgw-request-gate")]
    #[test]
    fn reserve_body_carries_the_four_fields() {
        let b = reserve_body("reserve-7", "attempt-abc", "sub-1", PURPOSE_INFERENCE);
        assert_eq!(b["requestId"], "reserve-7");
        assert_eq!(b["operationId"], "attempt-abc");
        assert_eq!(b["submissionId"], "sub-1");
        assert_eq!(b["purpose"], "inference");
        assert_eq!(reserve_request_id(7), "reserve-7");
    }

    #[test]
    fn parse_permit_accepts_a_matching_allow_or_deny() {
        let ok = serde_json::json!({"replyTo": 4, "requestId": "reserve-3", "operationId": "attempt-abc", "allowed": true, "remaining": {"model": 31, "tool": 64, "debug": 3}});
        assert_eq!(
            parse_permit(&ok, 4, "reserve-3", "attempt-abc"),
            Ok(Permit::Allowed { remaining: serde_json::json!({"model": 31, "tool": 64, "debug": 3}) })
        );
        let no = serde_json::json!({"replyTo": 4, "requestId": "reserve-3", "operationId": "attempt-abc", "allowed": false, "reason": "model budget exhausted"});
        assert_eq!(
            parse_permit(&no, 4, "reserve-3", "attempt-abc"),
            Ok(Permit::Denied { reason: "model budget exhausted".to_owned() })
        );
    }

    #[test]
    fn parse_permit_rejects_mismatch_and_incomplete() {
        let base = serde_json::json!({"replyTo": 4, "requestId": "reserve-3", "operationId": "attempt-abc", "allowed": true});
        assert!(parse_permit(&base, 5, "reserve-3", "attempt-abc").is_err(), "replyTo 不符");
        assert!(parse_permit(&base, 4, "reserve-4", "attempt-abc").is_err(), "requestId 不符");
        assert!(parse_permit(&base, 4, "reserve-3", "attempt-xyz").is_err(), "operationId 不符");
        let mut no_bool = base.clone();
        no_bool.as_object_mut().unwrap().remove("allowed");
        assert!(parse_permit(&no_bool, 4, "reserve-3", "attempt-abc").is_err(), "没有 allowed");
        let no_reason = serde_json::json!({"replyTo": 4, "requestId": "reserve-3", "operationId": "attempt-abc", "allowed": false});
        assert!(parse_permit(&no_reason, 4, "reserve-3", "attempt-abc").is_err(), "不许可但没有原因");
    }
}

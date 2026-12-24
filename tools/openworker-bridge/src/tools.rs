//! 应用工具（契约第 10、11 节）：六个 `project.*` 工具的描述符与名字、规范化参数摘要，
//! 以及回调里的关联门（`host`）。
//!
//! 引擎在 `Approvals::Always` 下把每个应用工具调用先挂起等审批；TGW 的决定由协议循环（`drive`）
//! 交给引擎，引擎这才发 `tool_started` 并在另一个任务里调用回调：
//!
//! ```text
//!   协议循环                                   回调任务                TGW
//!   interaction ──────────────────────────────────────────────────▶ 判定、落库
//!   decision(approve_once, authorizationId) ◀──────────────────── decision
//!   登记已决定 → respond(引擎)
//!   事件泵：tool_started → 登记 (session, turn, call) → 交互号
//!                                             关联门：映射 ↔ 已决定 ↔ 回调参数
//!                                             progress{wait} + tool.request ─▶ 二次核对、执行
//!   tool.result ◀─────────────────────────────────────────────── tool.result
//!   resolve(requestId) ─────────────────────▶ 回调得到结果，答复引擎
//! ```
//!
//! 关联门不过（没有映射、一对多、工具或参数不一致、重复放行）或等不到结果：回调以**未声明**的失败
//! 结束，引擎随即结束本轮（契约第 4 节第 4 条）。TGW 明确回的 `ok:false` 是声明的失败
//! （`ToolFailure`），模型看到原因、本轮继续。

use serde_json::{json, Value};

pub mod host;

#[cfg(test)]
mod tests;

pub use host::ToolHost;

/// 逻辑命名空间与六个工具名（顺序即 `start.tools` 的顺序，契约第 10.1、11.3 节）。
/// `check` 是 T506a 接通的调试检查：只有提交时勾选的预设可用。
pub const NAMESPACE: &str = "project";
pub const NAMES: [&str; 6] = ["list", "search", "read", "create", "patch", "check"];

/// `ready.capabilities` 里报告应用工具的项。
pub const CAPABILITY: &str = "application_tools";

/// 逻辑名 → 模型侧别名（引擎把 `.` 换成 `__`）。
pub fn alias(name: &str) -> String {
    format!("{NAMESPACE}__{name}")
}

/// 逻辑名 → 注册用的限定名。
pub fn qualified(name: &str) -> String {
    format!("{NAMESPACE}.{name}")
}

/// `start.tools` 应该是什么：六个别名。
pub fn aliases() -> Vec<String> {
    NAMES.iter().map(|n| alias(n)).collect()
}

/// `start.tools` 是否就是这六个别名（顺序无关）。
pub fn tools_match(given: &[String]) -> bool {
    let mut want = aliases();
    let mut got: Vec<String> = given.to_vec();
    want.sort();
    got.sort();
    want == got
}

/// 规范化 JSON：对象按键排序，数组与标量保持。三个来源（决定、tool_started、回调）各自解析成
/// `Value` 之后按同一规则规范化再算摘要，键序不同不算差异。
pub fn canonical(value: &Value) -> Value {
    match value {
        Value::Object(map) => {
            let mut keys: Vec<&String> = map.keys().collect();
            keys.sort();
            Value::Object(keys.into_iter().map(|k| (k.clone(), canonical(&map[k]))).collect())
        }
        Value::Array(items) => Value::Array(items.iter().map(canonical).collect()),
        other => other.clone(),
    }
}

/// 参数摘要：规范化 JSON 的 SHA-256（十六进制）。参数不是对象（工具参数只能是对象）时没有摘要。
pub fn digest(args: &Value) -> Option<String> {
    args.is_object().then(|| openworker_runtime::bundle::digest(canonical(args).to_string().as_bytes()))
}

/// 各工具给模型的说明。描述符（说明、schema、版本）在发布之后不再改：引擎按状态目录记住它们的
/// 指纹，变了再注册会被拒绝（改描述符要换 agent 标识，契约第 10.1 节）。
fn description(name: &str) -> &'static str {
    match name {
        "list" => "列出工作目录里的文件与子目录（相对工作目录的路径）。敏感文件、版本控制与缓存目录不在结果里。",
        "search" => "在工作目录的文本文件里按字面查找一行文字（区分大小写），返回相对路径、行号与该行内容。",
        "read" => "分段读取一个 UTF-8 文本文件。每段最多 64 KiB，返回整文件的摘要 version 与下一个字节位置 nextOffset；从非 0 的位置续读必须带上上一段返回的 version。",
        "create" => "新建一个 UTF-8 文本文件（已存在则失败）。路径相对工作目录。",
        "patch" => "修改一个文本文件：oldText 必须在 baseDigest 那一版里逐字只出现一次，用它换成 newText。先用 read 取得 version，把它作为 baseDigest。",
        "check" => "运行一项已预授权的检查预设（只供调试）。id 是提交任务时勾选的检查预设编号；没有勾选的不可用。结果只供修复参考，不代替交付后的验收。",
        _ => "",
    }
}

/// 各工具的输入 schema：封闭结构（`additionalProperties: false`），字段与契约第 10.3 节一致。
fn schema(name: &str) -> Value {
    let path = json!({"type": "string", "description": "相对工作目录的路径"});
    match name {
        "list" => json!({
            "type": "object",
            "properties": {
                "path": path,
                "offset": {"type": "integer", "minimum": 0, "description": "分页起点，缺省 0"},
                "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "每页条数，缺省 50"}
            },
            "required": ["path"],
            "additionalProperties": false
        }),
        "search" => json!({
            "type": "object",
            "properties": {
                "path": path,
                "query": {"type": "string", "description": "要查找的文字（字面匹配，区分大小写）"},
                "offset": {"type": "integer", "minimum": 0, "description": "分页起点，缺省 0"},
                "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "每页条数，缺省 50"}
            },
            "required": ["path", "query"],
            "additionalProperties": false
        }),
        "read" => json!({
            "type": "object",
            "properties": {
                "path": path,
                "offset": {"type": "integer", "minimum": 0, "description": "起始字节，缺省 0"},
                "length": {"type": "integer", "minimum": 1, "maximum": 65536, "description": "本段最多字节数，缺省 65536"},
                "version": {"type": "string", "description": "上一段返回的整文件摘要；offset 非 0 时必填"}
            },
            "required": ["path"],
            "additionalProperties": false
        }),
        "create" => json!({
            "type": "object",
            "properties": {"path": path, "content": {"type": "string", "description": "文件的全部内容（UTF-8 文本）"}},
            "required": ["path", "content"],
            "additionalProperties": false
        }),
        "patch" => json!({
            "type": "object",
            "properties": {
                "path": path,
                "baseDigest": {"type": "string", "description": "要修改的那一版的整文件摘要（read 返回的 version）"},
                "oldText": {"type": "string", "description": "要被替换的原文字（必须恰好出现一次）"},
                "newText": {"type": "string", "description": "替换成的新文字"}
            },
            "required": ["path", "baseDigest", "oldText", "newText"],
            "additionalProperties": false
        }),
        "check" => json!({
            "type": "object",
            "properties": {
                "id": {"type": "string", "description": "检查预设的编号（提交任务时勾选的那一项）"}
            },
            "required": ["id"],
            "additionalProperties": false
        }),
        _ => json!({"type": "object", "properties": {}, "additionalProperties": false}),
    }
}

/// 组六个工具：回调都走同一个 `ToolHost::call`（关联门 + `tool.request`）。
pub fn registry(host: std::sync::Arc<ToolHost>) -> Vec<openworker_sdk::Tool> {
    NAMES
        .iter()
        .map(|name| {
            let inner = host.clone();
            openworker_sdk::Tool::new(*name)
                .description(description(name))
                .input_schema(schema(name))
                .version("1")
                .handler(move |args, ctx| {
                    let host = inner.clone();
                    async move { host.call(args, ctx).await }
                })
        })
        .collect()
}

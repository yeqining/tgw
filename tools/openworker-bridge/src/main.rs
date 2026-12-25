// TGW 的受管执行宿主。
//
// T505a 阶段只有契约第 7 节（specs/006-openworker-execution/contracts/execution.md）规定的两个自检入口：
// 它们不调用模型、不读状态目录、不写任何文件。受管进程协议（第 2 节）由 T505 在这里实现。
//
//   tgw-openworker --version     一行 JSON：{"protocol","engineVersion","bridgeVersion","capabilities"}
//   tgw-openworker --self-test   找到同目录的 runner，整读算摘要，启动它做一次握手后关闭；
//                                一行 JSON：{"ok":true,"runner":"<SHA-256>"}，失败时 ok=false 并附 message
//
// runner 的查找与引擎一致：宿主所在目录下的 openworker-harness(.exe)。不看 OPENWORKER_EXECUTABLE——
// TGW 启动受管进程时不设这个环境变量（plan.md 第 2 节「两个可执行文件」）。

use openworker_sdk::{ClientOptions, Harness, Sandbox};
use serde_json::json;
use std::path::{Path, PathBuf};
use std::time::Duration;

// 与 build.rs 共用同一份「读上游 workspace 版本」的代码（cargo test 不跑 build.rs 的测试，所以在这里也引入）。
#[path = "../build-support/sdk_version.rs"]
mod sdk_version;

// 受管进程协议 v1（T505）：编解码、握手、协议循环与 SDK 引擎。gate 是发送前闸门的宿主一侧
//（T505b，契约第 9 节）：通道与协议逻辑无条件编译，只有注册进引擎那一步依赖特性 tgw-request-gate。
mod drive;
mod engine;
mod gate;
mod handshake;
mod proto;
mod run;
mod tools;

/// 受管进程协议的版本（契约第 2 节的 v1）。
const PROTOCOL: u32 = 1;

/// 宿主报告的能力。清单里的 capabilities 必须与这一份相同（T511 增加 context_tools）。
const CAPABILITIES: &[&str] = &["application_callbacks", tools::CAPABILITY, tools::CONTEXT_CAPABILITY];

fn main() {
    let args: Vec<String> = std::env::args().skip(1).collect();
    match args.as_slice() {
        [one] if one == "--version" => version(),
        [one] if one == "--self-test" => self_test(),
        // 受管进程模式：TGW 用双向管道启动它（契约第 8.6 节）。标准输入、标准输出是协议管道，
        // 标准错误只写诊断。
        [one] if one == "--run" => std::process::exit(run::run_main()),
        _ => {
            eprintln!("用法：tgw-openworker --version | --self-test | --run");
            std::process::exit(2);
        }
    }
}

fn host_dir() -> PathBuf {
    std::env::current_exe()
        .ok()
        .and_then(|p| p.parent().map(Path::to_path_buf))
        .unwrap_or_else(|| PathBuf::from("."))
}

fn runner_path() -> PathBuf {
    let name = if cfg!(windows) { "openworker-harness.exe" } else { "openworker-harness" };
    host_dir().join(name)
}

/// engineVersion 取自锁定的 SDK。宿主是独立工程，路径依赖的版本不在本包的 CARGO_PKG_VERSION 里，
/// 所以由 build.rs 在构建期从上游 workspace 清单的 [workspace.package] 读出、经 rustc-env 写进来
///（环境变量 TGW_SDK_VERSION 只是编译期传递的通道，运行时不需要它：TGW 启动自检时不设环境变量）。
pub(crate) fn engine_version() -> String {
    version_from(Some(env!("TGW_SDK_VERSION")))
}

/// 纯函数：取值的规范化。空串与缺省一样是「未知」。
fn version_from(value: Option<&str>) -> String {
    match value {
        Some(v) if !v.trim().is_empty() => v.trim().to_owned(),
        _ => "unknown".to_owned(),
    }
}

fn print_line(value: &serde_json::Value) {
    println!("{}", value);
}

fn version() {
    print_line(&json!({
        "protocol": PROTOCOL,
        "engineVersion": engine_version(),
        "bridgeVersion": env!("CARGO_PKG_VERSION"),
        "capabilities": CAPABILITIES,
    }));
    // 版本未知说明构建脚本没能读到上游版本：退出码非 0，TGW 的自检会按 failed 处理。
    if engine_version() == "unknown" {
        std::process::exit(1);
    }
}

fn fail_self_test(message: String) -> ! {
    let mut out = json!({"ok": false, "runner": ""});
    out["message"] = json!(clip(&message));
    print_line(&out);
    std::process::exit(1)
}

/// 原因截到 500 个字符（契约第 7 节）。
fn clip(s: &str) -> String {
    let trimmed = s.trim();
    let mut out: String = trimmed.chars().take(500).collect();
    if trimmed.chars().count() > 500 {
        out.push('…');
    }
    out
}

fn self_test() {
    let runner = runner_path();
    let bytes = match std::fs::read(&runner) {
        Ok(b) => b,
        Err(e) => fail_self_test(format!("找不到同目录的 runner {}：{}", runner.display(), e)),
    };
    // 用引擎自己的摘要函数：与引擎启动时整读宿主、续跑时整读 runner 算的是同一个值。
    let digest = openworker_runtime::bundle::digest(&bytes);

    // 启动 runner 做一次握手后关闭。状态目录用系统临时目录里一个独立的空目录，结束时删掉：
    // 自检不读也不写 TGW 的状态目录。
    let rt = match tokio::runtime::Builder::new_multi_thread().enable_all().build() {
        Ok(rt) => rt,
        Err(e) => fail_self_test(format!("无法创建异步运行时：{}", e)),
    };
    let outcome = rt.block_on(handshake(&runner));
    if let Err(e) = outcome {
        fail_self_test(format!("runner 没有通过握手：{}", e));
    }
    print_line(&json!({"ok": true, "runner": digest}));
}

async fn handshake(runner: &Path) -> anyhow::Result<()> {
    let scratch = std::env::temp_dir().join(format!("tgw-openworker-selftest-{}", std::process::id()));
    std::fs::create_dir_all(&scratch)?;
    let result = Harness::builder()
        .sandbox(Sandbox::Off)
        .state_dir(&scratch)
        .persist_sessions(false)
        .executable(runner)
        .options(ClientOptions {
            // 首次启动要整读 runner 算摘要，慢盘上超过默认的 60 秒。
            request_timeout: Duration::from_secs(300),
            shutdown_timeout: Duration::from_secs(60),
        })
        .start()
        .await;
    let outcome = match result {
        Ok(harness) => {
            harness.shutdown().await?;
            Ok(())
        }
        Err(e) => Err(e.into()),
    };
    // 临时状态目录不属于任何会话，握手结束后清掉。
    let _ = std::fs::remove_dir_all(&scratch);
    outcome.map(|_| ())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn clip_keeps_short_text_unchanged() {
        assert_eq!(clip("  runner 没有响应  "), "runner 没有响应");
        assert_eq!(clip(""), "");
    }

    #[test]
    fn clip_cuts_at_500_characters_not_bytes() {
        // 600 个汉字：按字符截断是 500 个字符，按字节会截在半个字上。
        let long = "字".repeat(600);
        let got = clip(&long);
        assert_eq!(got.chars().count(), 501, "500 个字符加一个省略号");
        assert!(got.ends_with('…'));
        assert!(got.chars().take(500).all(|c| c == '字'));
    }

    #[test]
    fn clip_counts_characters_for_mixed_text() {
        let s = format!("{}{}", "a".repeat(499), "汉字");
        let got = clip(&s);
        assert_eq!(got.chars().count(), 501);
        assert!(got.ends_with('…'));
    }

    #[test]
    fn protocol_and_capabilities_match_the_contract() {
        assert_eq!(PROTOCOL, 1, "契约第 2 节的 v1");
        assert_eq!(CAPABILITIES, ["application_callbacks", "application_tools", "context_tools"]);
    }

    #[test]
    fn runner_path_is_next_to_the_host() {
        let p = runner_path();
        let name = p.file_name().and_then(|n| n.to_str()).unwrap_or("");
        if cfg!(windows) {
            assert_eq!(name, "openworker-harness.exe");
        } else {
            assert_eq!(name, "openworker-harness");
        }
        assert_eq!(p.parent(), Some(host_dir().as_path()), "runner 与宿主同目录");
    }

    #[test]
    fn version_from_normalizes_whitespace_and_missing() {
        assert_eq!(version_from(None), "unknown");
        assert_eq!(version_from(Some("")), "unknown");
        assert_eq!(version_from(Some("   ")), "unknown");
        assert_eq!(version_from(Some(" 0.1.0-beta.7 ")), "0.1.0-beta.7");
    }

    #[test]
    fn engine_version_is_compiled_in_from_the_sdk_manifest() {
        // build.rs 从上游 workspace 清单读出的版本（third_party/openworker/build/harness/Cargo.toml）：
        // 不是 unknown，形如 x.y.z 或带的预发布后缀。
        let v = engine_version();
        assert_ne!(v, "unknown", "构建期应读到了 openworker-sdk 的版本");
        assert!(v.split('.').count() >= 3, "版本应至少三段：{v}");
        assert!(v.chars().all(|c| c.is_ascii_alphanumeric() || c == '.' || c == '-' || c == '+'), "版本字符不合法：{v}");
    }
}

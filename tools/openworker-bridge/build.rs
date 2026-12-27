// 把引擎版本在构建期写进二进制：宿主是独立工程，路径依赖 openworker-sdk 的版本不在本包的
// CARGO_PKG_VERSION 里，而 `--version` 报告的 engineVersion 必须在 TGW 启动自检（不设任何环境变量）时可得。
//
// SDK 的清单写 `version.workspace = true`，版本在上游 workspace 根的 `[workspace.package]` 里。本脚本按
// 宿主工程声明的相对路径找到那份清单，读出 `version`；找不到或格式不对就让构建失败，而不是悄悄报「未知」。
//
// 解析逻辑与它的单元测试在 build-support/sdk_version.rs：cargo test 不运行 build.rs 里的测试，
// 所以同一份代码也由 src/main.rs 的测试引入。

#[path = "build-support/sdk_version.rs"]
mod sdk_version;

use std::path::PathBuf;

fn main() {
    // CARGO_MANIFEST_DIR 是 cargo 给构建脚本的本包目录；上游副本的路径与 Cargo.toml 里的路径依赖一致。
    let manifest_dir = PathBuf::from(std::env::var("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR"));
    let sdk_manifest = manifest_dir
        .join("../../third_party/openworker/build/harness/harness-sdk/Cargo.toml")
        .canonicalize()
        .expect("找不到 openworker-sdk 的清单（third_party/openworker/build/ 还没合成？先运行 scripts/openworker-build.ps1）");
    // 沿目录向上找 workspace 根：harness-sdk 的版本继承自它。
    let workspace_manifest = sdk_manifest
        .parent()
        .and_then(|p| p.parent())
        .map(|p| p.join("Cargo.toml"))
        .filter(|p| p.is_file())
        .expect("找不到上游 workspace 的根清单");
    let text = std::fs::read_to_string(&workspace_manifest).expect("读上游 workspace 清单");
    let version = sdk_version::workspace_version(&text)
        .unwrap_or_else(|| panic!("{} 的 [workspace.package] 里没有 version", workspace_manifest.display()));
    println!("cargo:rustc-env=TGW_SDK_VERSION={version}");
    println!("cargo:rerun-if-changed={}", workspace_manifest.display());
    println!("cargo:rerun-if-changed={}", sdk_manifest.display());
}

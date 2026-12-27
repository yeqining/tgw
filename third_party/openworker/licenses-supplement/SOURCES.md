# 补充许可全文的来源

下面 11 个依赖发布到 crates.io 时没有附带许可文件（`Cargo.toml` 里有 `license` 字段，crate 目录里没有
`LICENSE*`）。为避免这些组件的许可在发行包里缺失，这里保存了从各项目上游仓库取回的许可全文，
`scripts/openworker-licenses.ps1` 在找到本目录时用它代替缺失的文件。文件原样保存（LF）。

取得日期：2026-12-21。来源均为 GitHub 仓库指定提交或标签下的文件，经 GitHub Contents API 取原始字节。

| 组件 | 版本 | 取回的仓库与提交 | 仓库内路径 | 存放文件 | SHA-256 |
| --- | --- | --- | --- | --- | --- |
| `agent-client-protocol` | 5.9.0 | `agentclientprotocol/rust-sdk` @ `ba6ead7e57b622fa7bc8ceb07c9c7a93dec3ddd0` | `LICENSE` | `agent-client-protocol/LICENSE.txt` | `6ed4f049cce59e05197d585bdf8a39980b45d546d6ea718ee344555f3a867c3a` |
| `agent-client-protocol-derive` | 5.9.0 | 同上（同一仓库、同一提交） | `LICENSE` | `agent-client-protocol-derive/LICENSE.txt` | `6ed4f049cce59e05197d585bdf8a39980b45d546d6ea718ee344555f3a867c3a` |
| `agent-client-protocol-schema` | 1.25.0 | `agentclientprotocol/agent-client-protocol` @ `2326d480c710350a8fc88c6b73e759befccec3f2` | `LICENSE` | `agent-client-protocol-schema/LICENSE.txt` | `f250d08cee4549b22b3b4aaaf3a743473336fd280316df5d0340717e5127a221` |
| `opentelemetry` | 0.33.1 | `open-telemetry/opentelemetry-rust` @ `372ebbc74d4dba71bb9820732f57f7316b4e7a1e` | `LICENSE` | `opentelemetry/LICENSE.txt` | `c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4` |
| `opentelemetry-http` | 0.33.1 | 同上（同一仓库、同一提交） | `LICENSE` | `opentelemetry-http/LICENSE.txt` | `c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4` |
| `opentelemetry-otlp` | 0.33.1 | 同上（同一仓库、同一提交） | `LICENSE` | `opentelemetry-otlp/LICENSE.txt` | `c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4` |
| `opentelemetry-proto` | 0.33.1 | 同上（同一仓库、同一提交） | `LICENSE` | `opentelemetry-proto/LICENSE.txt` | `c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4` |
| `opentelemetry_sdk` | 0.33.1 | 同上（同一仓库、同一提交） | `LICENSE` | `opentelemetry_sdk/LICENSE.txt` | `c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4` |
| `uuid-simd` | 0.8.0 | `Nugine/simd` @ `d74c030d9dc4f3cae02146d1f497ff62726ef09a` | `LICENSE` | `uuid-simd/LICENSE.txt` | `71674605ec4c087fe9eb534e3e4f9e26eb2e4aabcd76a29fd156c6a844d44b3d` |
| `vsimd` | 0.8.0 | 同上（同一仓库、同一提交） | `LICENSE` | `vsimd/LICENSE.txt` | `71674605ec4c087fe9eb534e3e4f9e26eb2e4aabcd76a29fd156c6a844d44b3d` |
| `winapi-x86_64-pc-windows-gnu` | 0.4.0 | `retep998/winapi-rs` @ `5b1829956ef6`（该 crate 没有 `.cargo_vcs_info.json`，取仓库默认分支当前 HEAD 的许可文件；`Cargo.toml` 声明 `MIT/Apache-2.0`） | `LICENSE-MIT`、`LICENSE-APACHE` | `winapi-x86_64-pc-windows-gnu/LICENSE-MIT.txt`、`LICENSE-APACHE.txt` | `ce7bc3499fee93d5022ef430d5e4201e79a6d9154f3974e42f41349f0569e09b`、`b40930bbcf80744c86c46a12bc9da056641d722716c378f5659b9e555ef833e1` |

前十个组件的提交来自各自 crate 里 `.cargo_vcs_info.json` 记录的打包提交（与发布包内容对应）；标签与版本号对应的
提交经 GitHub 许可证 API 核对过许可类型（Apache-2.0 / MIT），与各 crate `Cargo.toml` 的 `license` 字段一致。
每个组件的 `VERSION` 文件记录适用的版本，版本变了脚本会报错而不是误用旧文件。

`scripts/openworker-licenses.ps1` 对缓存里有许可文件的组件直接用 crate 自带的文件，只在没有文件时才读本目录，
所以这里的副本不会覆盖上游自带的声明。

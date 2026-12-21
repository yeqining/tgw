// 从上游 workspace 清单里读 openworker 各 crate 的版本。
// 被 build.rs 在构建期用来写 engineVersion，也被 src/main.rs 的单元测试引入（cargo test 不跑 build.rs 的测试）。
//
// SDK 的清单写 `version.workspace = true`，版本在上游 workspace 根的 `[workspace.package]` 段里。

/// 读 `[workspace.package]` 段的 `version = "…"`。只在确定的段里找，不接受别的段的 version。
pub fn workspace_version(text: &str) -> Option<String> {
    let mut in_section = false;
    for line in text.lines() {
        let line = line.trim();
        if line.starts_with('[') {
            in_section = line == "[workspace.package]";
            continue;
        }
        if !in_section {
            continue;
        }
        if let Some(rest) = line.strip_prefix("version") {
            let rest = rest.trim_start();
            if let Some(value) = rest.strip_prefix('=') {
                let value = value.trim();
                if value.len() >= 2 && value.starts_with('"') && value.ends_with('"') {
                    return Some(value[1..value.len() - 1].to_owned());
                }
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::workspace_version;

    #[test]
    fn reads_version_from_workspace_package_only() {
        let text = "[package]\nversion = \"0.4.0\"\n\n[workspace.package]\nversion = \"0.1.0-beta.7\"\nedition = \"2021\"\n";
        assert_eq!(workspace_version(text).as_deref(), Some("0.1.0-beta.7"));
    }

    #[test]
    fn ignores_versions_outside_the_section() {
        assert_eq!(workspace_version("[package]\nversion = \"1.2.3\"\n"), None);
        assert_eq!(workspace_version("[workspace]\nversion = \"1.2.3\"\n[workspace.package]\nedition = \"2021\"\n"), None);
        assert_eq!(workspace_version(""), None);
    }

    #[test]
    fn rejects_non_string_or_malformed_values() {
        assert_eq!(workspace_version("[workspace.package]\nversion.workspace = true\n"), None);
        assert_eq!(workspace_version("[workspace.package]\nversion = 7\n"), None);
    }

    #[test]
    fn accepts_spaces_around_the_equals_sign() {
        assert_eq!(workspace_version("[workspace.package]\nversion   =   \"9.9.9\"\n").as_deref(), Some("9.9.9"));
    }
}

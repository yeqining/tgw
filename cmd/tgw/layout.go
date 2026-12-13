package main

import "tgw/internal/workspace"

// resolveLayout 决定本次启动用哪种工作区布局（specs/003-project-workspace plan.md「目录布局」）。
//   - 命令行 --data-dir 或环境变量 TGW_DATA_DIR 任一非空：兼容布局（库在所给目录的根下）。
//     v0.1/v0.2 的测试、演练脚本与多实例部署都靠它，行为与旧版本一致。
//   - 都为空：默认布局，在 tgw.exe 同级生成隐藏的 .tgw 与 .tmp。
//
// 返回错误表示目录无法创建，调用方应终止启动。
func resolveLayout(dataDirFlag, dataDirEnv string) (*workspace.Layout, error) {
	v := dataDirFlag
	if v == "" {
		v = dataDirEnv
	}
	return workspace.Resolve(v)
}

// resolveLayoutDefaultAt 是默认布局的可注入版本：以 base 代替可执行文件目录，仅供单测使用。
func resolveLayoutDefaultAt(base string) (*workspace.Layout, error) {
	return workspace.ResolveWithBase(base, "")
}

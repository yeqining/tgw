package cli

import (
	"fmt"
	"strings"
)

// defaultSpecGuide 是没有规格文档时的缺省引导（原 scheduler.SpecGuide，随 008 T739 迁到这里；
// 待 CLI 子代理按工作台口径合并重写）。
const defaultSpecGuide = `TGW 默认要求先有规格文档：agent 无人值守时，规格文档是它唯一的行为依据。
请先用 spec kit 在工作目录里生成（在你的 agent 里执行）：

  /speckit.specify 你要做的功能
  /speckit.plan
  /speckit.tasks

生成后重新提交。确定不需要规格文档，可以跳过它（命令行加 --no-spec，看板勾选「跳过规格文档」）；
任务会被标记，看板上有醒目提示。`

// FormatSpecMissing 按 contracts/cli.md 第 4.1.1 节生成「没有规格文档」的引导文案（T158、T160）。
// 优先采用服务端返回的 guide（与看板保持一致），缺省时回落到本地常量。
func FormatSpecMissing(cwd, serverGuide string) string {
	guide := strings.TrimSpace(serverGuide)
	if guide == "" {
		guide = strings.TrimSpace(defaultSpecGuide)
	}
	var b strings.Builder
	if strings.TrimSpace(cwd) != "" {
		fmt.Fprintf(&b, "工作目录 %s 下没有找到规格文档（specs/*/spec.md）。\n\n", cwd)
	} else {
		b.WriteString("当前工作目录下没有找到规格文档（specs/*/spec.md）。\n\n")
	}
	b.WriteString(guide)
	b.WriteByte('\n')
	return b.String()
}

// FormatSpecAmbiguous 按 contracts/cli.md 第 4.1 节生成「多份规格文档」的候选提示（T158、T160）。
func FormatSpecAmbiguous(cwd string, candidates []string) string {
	var b strings.Builder
	if strings.TrimSpace(cwd) != "" {
		fmt.Fprintf(&b, "工作目录 %s 下有多份规格文档，请用 --spec 指定用哪一份：\n", cwd)
	} else {
		b.WriteString("工作目录下有多份规格文档，请用 --spec 指定用哪一份：\n")
	}
	for _, c := range candidates {
		fmt.Fprintf(&b, "  - %s\n", c)
	}
	b.WriteString("示例：tgw task submit \"任务描述\" --spec <路径>\n")
	return b.String()
}

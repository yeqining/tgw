package cli

import (
	"fmt"
	"strings"

	"tgw/internal/scheduler"
)

// FormatSpecMissing 按 contracts/cli.md 第 4.1.1 节生成「没有规格文档」的引导文案（T158、T160）。
// 优先采用服务端返回的 guide（与看板保持一致），缺省时回落到 scheduler.SpecGuide。
func FormatSpecMissing(cwd, serverGuide string) string {
	guide := strings.TrimSpace(serverGuide)
	if guide == "" {
		guide = strings.TrimSpace(scheduler.SpecGuide)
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

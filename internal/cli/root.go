// Package cli 实现 `tgw task …` 命令行子命令（contracts/cli.md；008 T724、T742、T743）。
// v0.5 起命令行是任务工作台接口的普通客户端：不绕过访问保护，不直接改数据库，
// 不访问已退役的旧任务接口，也不代用户批准待办决定。
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// Run 执行 `tgw task <subcommand> ...`，args 是 `task` 之后的参数切片。返回进程退出码。
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, taskUsage)
		return ExitUsage
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, taskUsage)
		return ExitOK
	case "submit":
		return runSubmit(ctx, rest, stdout, stderr)
	case "list", "ls":
		return runList(ctx, rest, stdout, stderr)
	case "show":
		return runShow(ctx, rest, stdout, stderr)
	case "cancel":
		return runAction(ctx, "cancel", "已取消", rest, stdout, stderr)
	case "retry":
		return runAction(ctx, "retry", "已提交重试", rest, stdout, stderr)
	case "pause":
		return runAction(ctx, "pause", "已暂停", rest, stdout, stderr)
	case "resume":
		return runAction(ctx, "resume", "已继续", rest, stdout, stderr)
	case "priority":
		return runPriority(ctx, rest, stdout, stderr)
	case "rework":
		return runRework(ctx, rest, stdout, stderr)
	case "budget":
		return runBudget(ctx, rest, stdout, stderr)
	case "acceptance":
		return runAcceptance(ctx, rest, stdout, stderr)
	case "approve", "allow", "decisions", "decision", "decide", "answer":
		// T742、FR-718：命令行不得代用户批准或回答待办决定，一律拒绝且不发任何请求。
		fmt.Fprintln(stderr, approvalRefusedMessage)
		return ExitRejected
	default:
		fmt.Fprintf(stderr, "未知的子命令「%s」。\n\n%s", sub, taskUsage)
		return ExitUsage
	}
}

const taskUsage = `用法：tgw task <子命令> [参数与选项]

子命令（v0.5 起面向 OpenWorker 任务工作台，任务号形如 ow-…）：
  submit [任务描述] [选项]     提交即时任务或创建计划（--kind instant|once|cron）
  list [选项]                  列出工作台任务（默认只列非终态，--all 含终态）
  show <ow-id> [选项]          查看任务与验收（--follow 等执行结束，--wait-acceptance 等验收）
  cancel <ow-id>               取消任务
  retry <ow-id>                重试任务
  pause <ow-id>                暂停任务
  resume <ow-id>               继续已暂停的任务
  priority <ow-id> <P>         调整优先级（high | medium | low）
  rework <ow-id> --reason ...  退回返工并开新一轮
  budget <ow-id>               追加一轮预算
  acceptance <ow-id> [选项]    查看验收；--rerun 仅重检，--confirm 确认，--reject --reason 退回

常用连接选项（各子命令通用）：
  --url <http://host:port>     指定 TGW 地址（默认自动发现）
  --data-dir <DIR>             指定数据目录（用于只读读取监听地址）

说明：旧数字编号与 /tasks/<id> 链接已退役，命令行会直接拒绝（退出码 4）；
命令行不代用户批准或回答待办决定，请在任务工作台里由使用者本人处理。
`

// reorderFlags 把写在位置参数后面的选项重排到前面，让 Go 标准库 flag.FlagSet 可以解析
// 诸如 `tgw task submit "任务描述" --priority high` 或 `tgw task show ow-1 --follow` 这样的写法。
// valueFlags 列出需要紧跟一个参数值的长/短选项名（不含前导横杠）。遇到 `--` 后停止重排。
func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			// --flag=value 形式已经自带值，不吃下一个参数
			if !strings.Contains(a, "=") {
				name := strings.TrimLeft(a, "-")
				if valueFlags[name] && i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

// stringSliceFlag 支持可重复出现的选项（如 --state queued --state running）。
type stringSliceFlag []string

func (f *stringSliceFlag) String() string { return strings.Join(*f, ",") }
func (f *stringSliceFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			*f = append(*f, p)
		}
	}
	return nil
}

// addApprovalFlags 注册用于识别并拒绝的「代批准」选项（T742：命令行不得代用户批准）。
// 它们不产生任何功能，只在解析后给出明确说明，且在发出任何 HTTP 请求之前拒绝。
func addApprovalFlags(fs *flag.FlagSet) {
	for _, name := range []string{"approve", "auto-approve", "allow", "yes", "auto-answer"} {
		fs.Bool(name, false, "（不支持）命令行不代用户批准")
	}
}

// checkApprovalFlags 在解析后检查是否带了代批准一类的选项。
func checkApprovalFlags(fs *flag.FlagSet) error {
	var found string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "approve", "auto-approve", "allow", "yes", "auto-answer":
			if found == "" {
				found = f.Name
			}
		}
	})
	if found != "" {
		return fmt.Errorf("命令行不代用户批准（--%s 已禁用）：%s", found, approvalRefusedMessage)
	}
	return nil
}

// writeTaskIDError 把任务号解析错误写到 stderr：已退役的旧编号退出码 4，非法写法退出码 2。
func writeTaskIDError(err error, stderr io.Writer) int {
	var re *retiredTaskIDError
	if errors.As(err, &re) {
		fmt.Fprintln(stderr, re.Error())
		return ExitNotFound
	}
	fmt.Fprintln(stderr, err.Error())
	return ExitUsage
}

// writeClientError 按 contracts/cli.md 第 5 节把客户端错误写到 stderr 并返回对应的退出码。
func writeClientError(err error, taskID string, stderr io.Writer) int {
	if errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}
	if ce, ok := isConnectErr(err); ok {
		fmt.Fprintln(stderr, ce.Error())
		return ExitConnect
	}
	if ae, ok := asAPIErr(err); ok {
		if ae.Status == http.StatusNotFound || ae.Code == "not_found" {
			if taskID != "" {
				fmt.Fprintf(stderr, "没有任务 %s。\n", taskID)
			} else {
				fmt.Fprintln(stderr, ae.Error())
			}
			return ExitNotFound
		}
		fmt.Fprintln(stderr, ae.Error())
		if len(ae.Agents) > 0 {
			fmt.Fprintln(stderr, "当前可用的 agent：")
			for _, a := range ae.Agents {
				fmt.Fprintf(stderr, "  - %s（%s，#%d）\n", a.Name, a.Kind, a.ID)
			}
		}
		switch ae.Status {
		case http.StatusServiceUnavailable:
			// 008 契约第 4 节：停用或组件不可用时 503，不伪装成空列表。
			switch ae.Code {
			case "workbench_disabled":
				fmt.Fprintln(stderr, "工作台未启用：请在 TGW 看板的「任务工作台」页启用后再试。")
			case "not_ready":
				fmt.Fprintln(stderr, "工作台正在启动，请稍后重试。")
			case "":
			default:
				fmt.Fprintln(stderr, "工作台暂不可用：请在 TGW 看板的工作台入口查看组件状态并修复后重试。")
			}
			return ExitRejected
		case http.StatusConflict, http.StatusUnprocessableEntity, http.StatusForbidden, http.StatusNotImplemented:
			return ExitRejected
		case http.StatusBadRequest:
			return ExitUsage
		default:
			return ExitTaskFailed
		}
	}
	fmt.Fprintln(stderr, err.Error())
	return ExitTaskFailed
}

// writeJSONLine 规范地输出一行 JSON（保留服务端原始字节，补末尾换行）。
func writeJSONLine(w io.Writer, raw []byte) {
	trimmed := strings.TrimSpace(string(raw))
	fmt.Fprintln(w, trimmed)
}

// Package cli 实现 `tgw task …` 命令行子命令（contracts/cli.md；tasks.md T124、T125、T127、T158、T160）。
// 命令行是普通的看板 HTTP 接口客户端，不绕过访问保护，也不直接修改数据库。
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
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
	default:
		fmt.Fprintf(stderr, "未知的子命令「%s」。\n\n%s", sub, taskUsage)
		return ExitUsage
	}
}

const taskUsage = `用法：tgw task <子命令> [参数与选项]

子命令：
  submit [任务描述] [选项]     提交一个任务
  list [选项]                  列出任务（默认只列非终态，--all 含终态）
  show <id> [选项]             查看任务与验收（--follow 等执行结束，--wait-acceptance 等验收）
  cancel <id>                  取消任务
  retry <id>                   重试失败的任务，或立即重试等待额度的任务
  pause <id>                   暂停任务
  resume <id>                  继续已暂停或让路中的任务

常用连接选项（各子命令通用）：
  --url <http://host:port>     指定 TGW 地址（默认自动发现，见 --help）
  --data-dir <DIR>             指定数据目录（用于只读读取监听地址）
`

// reorderFlags 把写在位置参数后面的选项重排到前面，让 Go 标准库 flag.FlagSet 可以解析
// 诸如 `tgw task submit "任务描述" --priority high` 或 `tgw task show 7 --follow` 这样的写法。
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

// parseTaskID 解析任务编号（正整数）；失败时往 stderr 打印提示并返回 false。
func parseTaskID(raw string, stderr io.Writer) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(stderr, "无效的任务编号「%s」：请提供正整数编号。\n", raw)
		return 0, false
	}
	return id, true
}

// writeClientError 按 contracts/cli.md 第 5 节把客户端错误写到 stderr 并返回对应的退出码。
func writeClientError(err error, taskID int64, stderr io.Writer) int {
	if errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}
	if ce, ok := isConnectErr(err); ok {
		fmt.Fprintln(stderr, ce.Error())
		return ExitConnect
	}
	if ae, ok := asAPIErr(err); ok {
		if ae.Status == http.StatusNotFound || ae.Code == "not_found" {
			if taskID > 0 {
				fmt.Fprintf(stderr, "没有任务 #%d。\n", taskID)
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
		case http.StatusConflict, http.StatusUnprocessableEntity:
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

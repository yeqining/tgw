package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
)

type actionOpts struct {
	ID      int64
	JSON    bool
	URL     string
	DataDir string
}

var actionValueFlags = map[string]bool{
	"url":      true,
	"data-dir": true,
}

func parseActionArgs(name string, args []string) (actionOpts, error) {
	var o actionOpts
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&o.JSON, "json", false, "以 JSON 输出")
	fs.StringVar(&o.URL, "url", "", "TGW 地址")
	fs.StringVar(&o.DataDir, "data-dir", "", "数据目录")

	if err := fs.Parse(reorderFlags(args, actionValueFlags)); err != nil {
		return o, fmt.Errorf("参数错误：%w", err)
	}
	if fs.NArg() != 1 {
		return o, fmt.Errorf("请指定一个任务编号：tgw task %s <id>", name)
	}
	id, ok := parseTaskID(fs.Arg(0), io.Discard)
	if !ok {
		return o, fmt.Errorf("无效的任务编号「%s」：请提供正整数编号", fs.Arg(0))
	}
	o.ID = id
	return o, nil
}

// runAction 处理 cancel / retry / pause / resume 四个任务操作子命令（contracts/cli.md 4.4 节）。
func runAction(ctx context.Context, action, doneLabel string, args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprintf(stdout, "用法：tgw task %s <id> [--json] [--url <URL>] [--data-dir <DIR>]\n", action)
			return ExitOK
		}
	}
	o, err := parseActionArgs(action, args)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return ExitUsage
	}

	baseURL := ResolveEndpoint(EndpointOpts{FlagURL: o.URL, FlagDataDir: o.DataDir})
	client := NewClient(baseURL)

	raw, err := client.Post(ctx, fmt.Sprintf("/api/tasks/%d/%s", o.ID, action), nil)
	if err != nil {
		return writeClientError(err, o.ID, stderr)
	}
	if o.JSON {
		writeJSONLine(stdout, raw)
		return ExitOK
	}
	fmt.Fprintf(stdout, "任务 #%d %s。\n", o.ID, doneLabel)
	return ExitOK
}

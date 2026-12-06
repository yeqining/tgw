// Command fakeupstream 是演练用的假上游：按控制端点设定的模式，模仿 OpenAI 或 Anthropic
// 协议对推理请求作出响应。核心逻辑在同目录的 fakeupstream 包里，这里只负责参数与启停。
//
//	go run ./tools/fakeupstream -listen 127.0.0.1:9901 -name A
//
// 行为说明见 specs/001-token-gateway/quickstart.md 第 3 节。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"tgw/tools/fakeupstream/fakeupstream"
)

const defaultListen = "127.0.0.1:9901"

// cliOptions 是命令行参数。
type cliOptions struct {
	listen string
	name   string
	proto  fakeupstream.Proto
}

var usageText = `fakeupstream 是演练用的假上游：按控制端点设定的模式，模仿 OpenAI 或 Anthropic 协议响应。

示例：
  go run ./tools/fakeupstream -listen 127.0.0.1:9901 -name A

参数：
`

var usageFooter = `
控制端点：
  POST /__control   {"mode":"ok|status500|auth401|rate_limit|quota_exhausted|slow|mid_fail","delayMs":0,"retryAfter":0,"resetIn":0}
  GET  /__stats     {"requests":<推理请求数>,"controlRequests":<控制请求数>}
`

// parseFlags 解析参数；协议是否合法留给 fakeupstream.New 判断。
func parseFlags(fs *flag.FlagSet, args []string) (cliOptions, error) {
	var o cliOptions
	var proto string
	fs.StringVar(&o.listen, "listen", defaultListen, "监听地址")
	fs.StringVar(&o.name, "name", "fake", "上游名，用于日志与响应文本")
	fs.StringVar(&proto, "proto", string(fakeupstream.ProtoOpenAI), "模仿的协议：openai 或 anthropic")
	fs.Usage = func() {
		out := fs.Output()
		_, _ = fmt.Fprint(out, usageText)
		fs.PrintDefaults()
		_, _ = fmt.Fprint(out, usageFooter)
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	o.proto = fakeupstream.Proto(proto)
	return o, nil
}

func main() {
	opts, err := parseFlags(flag.CommandLine, os.Args[1:])
	if err != nil {
		os.Exit(2)
	}
	logger := log.New(os.Stderr, fmt.Sprintf("fakeupstream[%s] ", opts.name), log.LstdFlags|log.Lmsgprefix)

	u, err := fakeupstream.New(fakeupstream.Options{Name: opts.name, Proto: opts.proto, Logger: logger})
	if err != nil {
		logger.Fatalf("启动失败：%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		logger.Print("收到退出信号，正在关闭")
		_ = u.Close()
	}()

	logger.Printf("假上游 %q 监听 %s：协议 %s，推理端点 POST %s，控制端点 POST /__control 与 GET /__stats",
		opts.name, opts.listen, opts.proto, opts.proto.Path())
	if err := u.ListenAndServe(opts.listen); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Fatalf("监听 %s 失败：%v（地址是否已被占用？）", opts.listen, err)
	}
}

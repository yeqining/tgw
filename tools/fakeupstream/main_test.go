package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"tgw/tools/fakeupstream/fakeupstream"
)

// runMainEnv 让测试二进制以真正的 main 运行：子进程里再执行一次自己。
const runMainEnv = "FAKEUPSTREAM_TEST_RUN_MAIN"

// TestMain 先于测试框架解析参数，所以带 -listen 等自定义参数的子进程能在这里直接运行 main。
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func newTestFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("fakeupstream", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func TestParseFlagsDefaults(t *testing.T) {
	got, err := parseFlags(newTestFlagSet(), nil)
	if err != nil {
		t.Fatalf("parseFlags 返回错误：%v", err)
	}
	want := cliOptions{listen: "127.0.0.1:9901", name: "fake", proto: fakeupstream.ProtoOpenAI}
	if got != want {
		t.Errorf("默认值是 %+v，期望 %+v", got, want)
	}
}

func TestParseFlagsValues(t *testing.T) {
	got, err := parseFlags(newTestFlagSet(), []string{"-listen", "127.0.0.1:9902", "-name", "B", "-proto", "anthropic"})
	if err != nil {
		t.Fatalf("parseFlags 返回错误：%v", err)
	}
	want := cliOptions{listen: "127.0.0.1:9902", name: "B", proto: fakeupstream.ProtoAnthropic}
	if got != want {
		t.Errorf("解析结果是 %+v，期望 %+v", got, want)
	}

	if _, err := parseFlags(newTestFlagSet(), []string{"-proto"}); err == nil {
		t.Error("缺参数值时应返回错误")
	}
	if _, err := parseFlags(newTestFlagSet(), []string{"-no-such-flag"}); err == nil {
		t.Error("未知参数时应返回错误")
	}
}

// TestUsageMentionsControlEndpoints 保证 -help 里写清了控制端点的用法。
func TestUsageMentionsControlEndpoints(t *testing.T) {
	fs := flag.NewFlagSet("fakeupstream", flag.ContinueOnError)
	var out bytes.Buffer
	fs.SetOutput(&out)
	_, _ = parseFlags(fs, []string{"-h"})
	usage := out.String()
	for _, want := range []string{"-listen", "-name", "-proto", "/__control", "/__stats", "mid_fail", "resetIn"} {
		if !strings.Contains(usage, want) {
			t.Errorf("-help 输出里没有 %q：\n%s", want, usage)
		}
	}
}

// TestMainServesRequests 用测试二进制拉起真正的 main：参数解析、监听、控制端点
// 都走一遍。这同时说明 go build ./tools/fakeupstream 产出的是可用的程序。
func TestMainServesRequests(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	cmd := exec.Command(os.Args[0], "-listen", addr, "-name", "E2E", "-proto", "anthropic")
	cmd.Env = append(os.Environ(), runMainEnv+"=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动子进程失败：%v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	baseURL := "http://" + addr
	waitHTTP(t, baseURL)

	ctx := context.Background()
	if _, err := fakeupstream.PostControl(ctx, baseURL, fakeupstream.Control{Mode: fakeupstream.ModeStatus500}); err != nil {
		t.Fatalf("PostControl 返回错误：%v", err)
	}
	resp, err := httpPost(ctx, baseURL+"/v1/messages", `{"model":"m"}`)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status500 模式下返回 %d，期望 500", resp.StatusCode)
	}
	stats, err := fakeupstream.GetStats(ctx, baseURL)
	if err != nil {
		t.Fatalf("GetStats 返回错误：%v", err)
	}
	if stats != (fakeupstream.Stats{Requests: 1, ControlRequests: 1}) {
		t.Errorf("计数是 %+v，期望 requests=1 controlRequests=1", stats)
	}
	if !strings.Contains(stderr.String(), `假上游 "E2E" 监听 `+addr) {
		t.Errorf("启动日志里没有监听信息：\n%s", stderr.String())
	}
}

func httpPost(ctx context.Context, url, body string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req)
}

func waitHTTP(t *testing.T, baseURL string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := fakeupstream.GetStats(context.Background(), baseURL); err == nil {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("10 秒内 %s 没有可访问", baseURL)
}

package integration

import (
	"bufio"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
	"tgw/tools/fakeupstream/fakeupstream"
)

// TestStreamPushesChanges 对应规格 FR-049 与契约第 11 节：运行状态与统计的变化要在 5 秒内推送到 /api/stream，
// 看板收到后重新拉取，不需要手动刷新。
func TestStreamPushesChanges(t *testing.T) {
	e := New(t)
	a, _, ua, ub, g, key := e.pair("coding-test")

	resp, err := e.Client.Get(e.Server.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("事件流的状态或类型不对：status=%d content-type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for name := range resp.Header {
		if strings.HasPrefix(strings.ToLower(name), "access-control-allow") {
			t.Errorf("事件流响应不应带 CORS 头：%s", name)
		}
	}

	// 读出事件名交给管道：每个事件以空行结束，「event: x」一行给出事件名。
	names := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		current := ""
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				current = strings.TrimPrefix(line, "event: ")
			case line == "":
				if current != "" {
					names <- current
					current = ""
				}
			}
		}
		close(names)
	}()

	// expect 等待指定的事件出现，最多 wait（统计类事件由网关每秒合并发出一次）。
	expect := func(what string, wait time.Duration, want ...string) {
		t.Helper()
		seen := map[string]bool{}
		deadline := time.After(wait)
		for len(seen) < len(want) {
			select {
			case name, ok := <-names:
				if !ok {
					t.Fatalf("%s：事件流被关闭", what)
				}
				for _, w := range want {
					if name == w {
						seen[w] = true
					}
				}
			case <-deadline:
				t.Fatalf("%s：%.0f 秒内没有等到 %v（收到 %v）", what, wait.Seconds(), want, seen)
			}
		}
	}

	// 一次正常的调用不改变任何上游的状态，但统计与阈值用量变了。
	e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "正常调用")
	expect("调用之后", 5*time.Second, "calls.changed", "thresholds.changed")

	// 被拒绝的调用同样记入日志（规格 FR-052）。
	e.wants(e.Chat("sk-tgw-wrong", "coding-test", false), http.StatusUnauthorized, "无效的 Key")
	expect("被拒绝的调用之后", 5*time.Second, "calls.changed")

	// 配置变更立即推送。
	e.AddUpstream("another", e.DeadPort(), model.ProtocolOpenAI, modelFake)
	expect("配置变更之后", 5*time.Second, "config.changed")

	// 上游连续失败被下架：运行状态变了。
	a.Set(fakeupstream.ModeStatus500)
	e.until("上游 A 下架", 30, func() bool {
		e.Chat(key, "coding-test", false)
		return e.Runtime(ua).AutoState == model.AutoEjected
	})
	expect("上游下架之后", 5*time.Second, "runtime.changed")

	// 人工上下架。
	e.wants(e.API(http.MethodPost, "/api/upstreams/"+strconv.FormatInt(ub, 10)+"/pin", nil), http.StatusOK, "手动下架")
	expect("手动下架之后", 5*time.Second, "runtime.changed")
	e.wants(e.API(http.MethodPost, "/api/upstreams/"+strconv.FormatInt(ub, 10)+"/unpin", nil), http.StatusOK, "手动上架")
	expect("手动上架之后", 5*time.Second, "runtime.changed")

	// 立即检测：探测计入调用记录，运行状态（最近探测结果）也变了。
	e.wants(e.API(http.MethodPost, "/api/upstreams/"+strconv.FormatInt(ub, 10)+"/probe", nil), http.StatusOK, "立即检测")
	expect("检测之后", 5*time.Second, "calls.changed", "runtime.changed")

	// 对外 Key 的阈值达到上限：用量与日志一起变化。
	e.AddThreshold(onKey(keyID(e, key), "再来 1 次", model.WindowFixed, model.HourMS, 1))
	e.wants(e.Chat(key, "coding-test", false), http.StatusOK, "额度内的调用")
	e.wants(e.Chat(key, "coding-test", false), http.StatusTooManyRequests, "阈值拒绝")
	expect("阈值达到上限之后", 5*time.Second, "thresholds.changed", "calls.changed")

	_ = g
}

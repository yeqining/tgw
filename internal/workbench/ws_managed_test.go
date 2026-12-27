package workbench

// T721：受管任务的会话只订阅（contracts/workbench-api.md 第 1 节「会话授权」、第 3 节「会话受管判定」）。
// 升级 /workbench/ws/session/<id> 并校验票据后，TGW 向侧车 GET /internal/tgw/sessions/{id}/managed 问是否受管：
// 受管时浏览器发来的数据消息（批准含拒绝、重试、改模式、切模型、发消息、停止、应答）一律丢弃并回 input_rejected，
// 连接保持，侧车事件照常转发；普通会话保持 allowFrame；事件流保持只读；查询失败 fail-closed 拒绝整条升级；
// 旧侧车没有这个内部路由（404）时按非受管兼容（仅兼容旧侧车，新侧车必须实现这个路由）。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWebSocketManagedSessionSubscribeOnly(t *testing.T) {
	m, srv := newProxyServer(t, true)
	_, token, reason := m.endpoint()
	if reason != nil {
		t.Fatal(reason)
	}
	dial := func(t *testing.T, target string) *wsClient {
		t.Helper()
		ticket, err := m.NewTicket(target)
		if err != nil {
			t.Fatal(err)
		}
		c, res := wsDial(t, srv, target, srv.URL, "openworker", ticket)
		if c == nil || res.StatusCode != http.StatusSwitchingProtocols {
			t.Fatalf("升级 %s 应成功，实际 %+v", target, res)
		}
		return c
	}
	readType := func(t *testing.T, c *wsClient, want string) {
		t.Helper()
		op, payload := c.read(t)
		var m struct {
			Type string `json:"type"`
		}
		if op != 0x1 || json.Unmarshal(payload, &m) != nil || m.Type != want {
			t.Fatalf("应收到 %s，实际 opcode=%d payload=%s", want, op, payload)
		}
	}

	t.Run("受管会话只订阅", func(t *testing.T) {
		sidecarHits(t, m)
		const target = "/workbench/ws/session/managed-1?agent=code"
		c := dial(t, target)
		// 侧车推来的 hello 与事件照常转发（只订阅）。
		readType(t, c, "hello")
		readType(t, c, "event")
		// 批准（含拒绝）、重试、改模式、切模型、发消息、停止、回答提问、二进制帧：全部丢弃并回 input_rejected。
		for _, frame := range []string{
			`{"type":"approval","decision":"allow"}`,
			`{"type":"approval","decision":"once"}`,
			`{"type":"approval","decision":"deny"}`,
			`{"type":"retry"}`,
			`{"type":"set_mode","mode":"auto-approve"}`,
			`{"type":"set_model","model":"gpt-x"}`,
			`{"type":"user_message","text":"你好"}`,
			`{"type":"interrupt"}`,
			`{"type":"question_response","answer":"用方案 A"}`,
		} {
			c.sendText(t, frame)
			c.expectNotice(t, "受管任务会话只订阅：不能通过连接批准、重试、改模式或切换模型")
		}
		c.send(t, 0x2, []byte{0, 1, 2}, true)
		c.expectNotice(t, "受管任务会话只订阅：不能通过连接批准、重试、改模式或切换模型")
		// 控制帧照常转发：ping 之后发关闭帧，侧车回应关闭帧，连接仍然可用。
		c.send(t, 0x9, []byte("p"), true)
		c.send(t, 0x8, []byte{0x03, 0xe8}, true)
		if op, _ := c.read(t); op != 0x8 {
			t.Fatalf("关闭后应收到关闭帧（中间不该有别的帧），实际 opcode=%d", op)
		}
		hits := sidecarHits(t, m)
		want := []string{`ws open /ws/session/managed-1?agent=code protocols="openworker, ` + token + `"`}
		if strings.Join(hits, "\n") != strings.Join(want, "\n") {
			t.Fatalf("受管会话的浏览器消息不应到侧车：\n想要 %q\n实际 %q", want, hits)
		}
	})

	t.Run("普通会话保持原策略", func(t *testing.T) {
		sidecarHits(t, m)
		const target = "/workbench/ws/session/s-normal?agent=code"
		c := dial(t, target)
		readType(t, c, "hello")
		// 普通会话仍按 allowFrame：拒绝与切模型放行，放行类批准、改模式、重发被拒绝。
		c.sendText(t, `{"type":"approval","decision":"deny"}`)
		c.expectEcho(t, `{"type":"approval","decision":"deny"}`)
		c.sendText(t, `{"type":"set_model","model":"gpt-x"}`)
		c.expectEcho(t, `{"type":"set_model","model":"gpt-x"}`)
		c.sendText(t, `{"type":"approval","decision":"allow"}`)
		c.expectNotice(t, "普通对话不开放放行类的决定：写入与检查请创建任务")
		c.sendText(t, `{"type":"set_mode","mode":"auto-approve"}`)
		c.expectNotice(t, "普通对话不能更改执行模式：写入与检查请创建任务")
		c.sendText(t, `{"type":"retry"}`)
		c.expectNotice(t, "不能在这里重新触发：请重新发送消息")
		c.send(t, 0x8, []byte{0x03, 0xe8}, true)
		c.read(t)
	})

	t.Run("事件流不受影响", func(t *testing.T) {
		sidecarHits(t, m)
		const events = "/workbench/ws/events"
		ticket, err := m.NewTicket(events)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := wsDial(t, srv, events, srv.URL, "openworker", ticket)
		if op, payload := c.read(t); op != 0x1 || !strings.Contains(string(payload), `"automation_run_started"`) {
			t.Fatalf("应收到侧车推的事件，实际 opcode=%d payload=%s", op, payload)
		}
		// 事件流只读：数据消息静默丢弃、不提示；关闭帧直接回应。
		c.sendText(t, `{"type":"user_message","text":"不该到侧车"}`)
		c.sendText(t, `{"type":"approval","decision":"allow"}`)
		c.send(t, 0x8, []byte{0x03, 0xe8}, true)
		if op, _ := c.read(t); op != 0x8 {
			t.Fatalf("关闭后应收到关闭帧（中间不该有别的帧），实际 opcode=%d", op)
		}
		hits := sidecarHits(t, m)
		if len(hits) != 1 || !strings.HasPrefix(hits[0], `ws open /ws/events protocols="openworker, `) {
			t.Fatalf("事件流只该有一次连接，不该收到数据帧：%q", hits)
		}
	})

	t.Run("受管判定查询失败按 fail-closed 拒绝升级", func(t *testing.T) {
		sidecarHits(t, m)
		for _, id := range []string{"managed-500", "managed-badjson"} {
			target := "/workbench/ws/session/" + id
			ticket, err := m.NewTicket(target)
			if err != nil {
				t.Fatal(err)
			}
			c, res := wsDial(t, srv, target, srv.URL, "openworker", ticket)
			if c != nil {
				c.conn.Close()
				t.Fatalf("%s：受管判定失败时不应升级成功", id)
			}
			raw, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(raw), `"code":"upstream_unavailable"`) {
				t.Fatalf("%s：受管判定失败应 503 upstream_unavailable，实际 %d：%s", id, res.StatusCode, raw)
			}
		}
		if hits := sidecarHits(t, m); len(hits) != 0 {
			t.Fatalf("判定失败时不应连到侧车的连接端点：%q", hits)
		}
	})

	t.Run("旧侧车 404 按非受管兼容", func(t *testing.T) {
		// 仅兼容不带受管判定路由的旧侧车（真实旧侧车对任何会话都回答 404）；新侧车必须实现这个内部路由。
		sidecarHits(t, m)
		const target = "/workbench/ws/session/managed-old"
		c := dial(t, target)
		readType(t, c, "hello")
		readType(t, c, "event")
		c.sendText(t, `{"type":"approval","decision":"deny"}`)
		c.expectEcho(t, `{"type":"approval","decision":"deny"}`)
		c.send(t, 0x8, []byte{0x03, 0xe8}, true)
		c.read(t)
	})
}

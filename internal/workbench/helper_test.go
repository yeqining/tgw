package workbench

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 假侧车：把测试程序自己复制成 openworker-server.exe。环境变量 TGW_TEST_SIDECAR=1 时 TestHelperSidecar
// 不做断言，而是按上游侧车的方式起一个最小服务——在状态目录写锁文件（记自己的 pid），提供两步握手用到的
// /v1/health 与 /v1/capabilities，并且像上游一样在状态目录被别的引擎占着时以退出码 3 退出。
// 其余 /v1/ 路径与两个连接端点是给代理用例用的（见 echoRequest、fakeSessionSocket）：把收到的请求与消息记进 hits
// （经 /__hits 读取），并原样回显，代理用例据此判断哪些真的到了侧车、带着什么。
// TGW_TEST_SIDECAR_MODE：unauth（一律 401）、hang（不提供 /v1/health）、spawn（再拉起一个假侧车后自己退出，
// 用来造「启动它的进程已经不在」的遗留侧车）、badversion / badprotocol / badpid / noready / ready-unauth
// （/internal/ready 报告的构建版本、协议版本、进程号不对，或者这个接口不认令牌、不存在：造不配套的侧车）。
// 另外按补丁 0008 的样子提供 /internal/ready、/internal/tgw/settings 与 /internal/tgw/features/* 的最小实现，
// 让 TGW 的外联开关与固定动作用例有地方可转发。
const fakeSidecarVersion = "0.4.0-test"

func TestHelperSidecar(t *testing.T) {
	if os.Getenv("TGW_TEST_SIDECAR") != "1" {
		t.Skip("只在作为假侧车的子进程里运行")
	}
	os.Exit(helperSidecar())
}

func helperSidecar() int {
	// 参数在「--」之后：--host 127.0.0.1 --port <端口>（与上游侧车的命令行一致）。
	port := ""
	args := os.Args
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
		}
	}
	for i, a := range args {
		if a == "--port" && i+1 < len(args) {
			port = args[i+1]
		}
	}
	state := os.Getenv("COWORKER_STATE_DIR")
	token := os.Getenv("COWORKER_API_TOKEN")
	if state == "" || token == "" || port == "" {
		fmt.Fprintln(os.Stderr, "fake sidecar: missing --port, COWORKER_STATE_DIR or COWORKER_API_TOKEN")
		return 2
	}
	mode := os.Getenv("TGW_TEST_SIDECAR_MODE")
	if mode == "spawn" {
		self, _ := os.Executable()
		cmd := exec.Command(self, "-test.run=^TestHelperSidecar$", "--", "--port", port)
		cmd.Env = append(baseEnv(), "TGW_TEST_SIDECAR=1", "TGW_TEST_SIDECAR_MODE=", "COWORKER_STATE_DIR="+state, "COWORKER_API_TOKEN="+token)
		if err := cmd.Start(); err != nil {
			return 4
		}
		return 0
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return 4
	}
	lock := filepath.Join(state, LockFile)
	if pid, ok := holderPID(lock); ok && pid != os.Getpid() && pidAlive(pid) {
		fmt.Fprintf(os.Stderr, "error: another engine (pid %d) already holds the state dir %s\n", pid, state)
		return 3
	}
	if err := os.WriteFile(lock, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return 4
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return 4
	}
	fmt.Println("fake sidecar listening on", port)
	mux := http.NewServeMux()
	if mode != "hang" {
		mux.HandleFunc("/v1/health", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})
	}
	mux.HandleFunc("/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if mode == "unauth" || r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"missing or invalid OpenWorker sidecar token"}`))
			return
		}
		var names []string
		for _, kv := range os.Environ() {
			if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "TGW_") || strings.HasPrefix(k, "COWORKER_") {
				names = append(names, k)
			}
		}
		sort.Strings(names)
		w.Header().Add("Set-Cookie", "side=1; Path=/") // 上游的 CORS 中间件会带这类头，代理应剥掉
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"mode": "desktop", "pid": os.Getpid(), "env": names, "seen": seenHeaders(r, token),
			"stateDir": state, "gateway": os.Getenv("TGW_GATEWAY_BASE_URL"), "lock": os.Getenv("COWORKER_STATE_LOCK"),
			"exitWithParent": os.Getenv("COWORKER_EXIT_WITH_PARENT"), "parentPid": os.Getenv("COWORKER_PARENT_PID"),
			"key": os.Getenv("TGW_WORKBENCH_KEY"), "models": os.Getenv("TGW_WORKBENCH_MODELS"),
			"model": os.Getenv("TGW_WORKBENCH_MODEL"), "internalUrl": os.Getenv("TGW_WORKBENCH_INTERNAL_URL"),
			"internalToken": os.Getenv("TGW_WORKBENCH_INTERNAL_TOKEN"),
		})
	})
	mux.HandleFunc("/v1/__exit", func(http.ResponseWriter, *http.Request) { os.Exit(7) })
	mux.HandleFunc("/internal/ready", func(w http.ResponseWriter, r *http.Request) {
		if mode == "ready-unauth" || r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if mode == "noready" {
			http.NotFound(w, r)
			return
		}
		version, protocol, pid := fakeSidecarVersion, sidecarReadyProtocol, os.Getpid()
		switch mode {
		case "badversion":
			version = "0.0.0-old"
		case "badprotocol":
			protocol = sidecarReadyProtocol + 1
		case "badpid":
			pid++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"version": version, "protocol": protocol, "pid": pid})
	})
	mux.HandleFunc("/internal/tgw/", fakeTGWInternal(token))
	if mode != "hang" { // hang 模式连 /v1/health 也不该有应答
		mux.HandleFunc("/v1/", echoRequest(token)) // 其余 /v1/ 路径：记下并回显
	}
	mux.HandleFunc("/ws/session/", fakeSessionSocket(token))
	mux.HandleFunc("/ws/events", fakeEventsSocket(token))
	mux.HandleFunc("/__hits", func(w http.ResponseWriter, r *http.Request) { // 只供用例直接读取，代理到不了这里
		if r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			recordHits(nil)
		}
		_ = json.NewEncoder(w).Encode(hitsSnapshot())
	})
	_ = http.Serve(ln, mux)
	return 0
}

// hits 是假侧车收到的请求与消息（方法、路径或消息正文），代理用例据此判断哪些真的到了侧车。
var (
	hitsMu sync.Mutex
	hits   []string
)

func recordHit(format string, a ...any) {
	hitsMu.Lock()
	defer hitsMu.Unlock()
	hits = append(hits, fmt.Sprintf(format, a...))
}

func recordHits(v []string) {
	hitsMu.Lock()
	defer hitsMu.Unlock()
	hits = v
}

func hitsSnapshot() []string {
	hitsMu.Lock()
	defer hitsMu.Unlock()
	return append([]string(nil), hits...)
}

// sidecarHits 读取并清空假侧车记下的请求与消息。
func sidecarHits(t *testing.T, m *Manager) []string {
	t.Helper()
	base, token, reason := m.endpoint()
	if reason != nil {
		t.Fatal(reason)
	}
	call := func(method string) []byte {
		req, _ := http.NewRequest(method, base+"/__hits", nil)
		req.Header.Set("X-OpenWorker-Token", token)
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("读取假侧车的记录失败：status=%d body=%s", res.StatusCode, raw)
		}
		return raw
	}
	raw := call(http.MethodGet)
	call(http.MethodPost) // 读完即清空
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// seenHeaders 取出代理用例关心的请求头：令牌是否正确，以及不该转过去的那些。
func seenHeaders(r *http.Request, token string) map[string]string {
	return map[string]string{
		"tokenOK": strconv.FormatBool(r.Header.Get("X-OpenWorker-Token") == token),
		"method":  r.Method, "uri": r.URL.RequestURI(), "host": r.Host,
		"actor": r.Header.Get("X-OpenWorker-Actor"), "cookie": r.Header.Get("Cookie"),
		"session": r.Header.Get("X-TGW-Session"), "origin": r.Header.Get("Origin"), "referer": r.Header.Get("Referer"),
		"forwarded": r.Header.Get("X-Forwarded-For"), "org": r.Header.Get("X-OCW-Org"), "otherToken": r.Header.Get("X-OpenWorker-Other"),
	}
}

// echoRequest 记下这个请求，并把它回显给调用方：方法、路径、正文、令牌是否正确与若干请求头。
func echoRequest(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		recordHit("%s %s %s", r.Method, r.URL.RequestURI(), body)
		w.Header().Add("Set-Cookie", "side=1; Path=/")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		seen := seenHeaders(r, token)
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"method": r.Method, "uri": r.URL.RequestURI(), "body": string(body), "seen": seen})
	}
}

// fakeOutboundFeatures 与侧车 tgw_outbound.FEATURES 相同的键、标题与「由 TGW 管理」标记。
var fakeOutboundFeatures = []struct {
	key, title string
	managed    bool
}{
	{"auto_update", "自动更新", true},
	{"telemetry", "遥测", false},
	{"cloud_account", "云账户与 OAuth broker", false},
	{"connectors", "托管连接器", false},
	{"remote_machines", "远程机器", false},
	{"cloud_machines", "云端机器", false},
	{"downloads", "模型与工具下载", false},
	{"web_search", "联网搜索与网页读取", false},
	{"voice", "语音输入", false},
}

// fakeTGWInternal 是 /internal/tgw/* 的假实现：外联开关的读写（版本、确认、管理项、未知项）与固定动作的
// 开关检查；动作通过时把 TGW 转来的正文原样放进 echo，供用例核对白名单字段。
func fakeTGWInternal(token string) http.HandlerFunc {
	var (
		mu      sync.Mutex
		version int
		enabled = map[string]bool{}
	)
	snapshot := func() map[string]any {
		features := make([]map[string]any, 0, len(fakeOutboundFeatures))
		for _, f := range fakeOutboundFeatures {
			features = append(features, map[string]any{
				"key": f.key, "title": f.title, "enabled": enabled[f.key], "managed": f.managed,
				"scope": map[string]string{"data": "假数据", "recipient": "假接收方", "effect": "假后果"},
			})
		}
		return map[string]any{"version": version, "features": features}
	}
	fail := func(w http.ResponseWriter, status int, code, message string) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/internal/tgw/settings" && r.Method == http.MethodGet:
			mu.Lock()
			out := snapshot()
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(out)
		case r.URL.Path == "/internal/tgw/settings" && r.Method == http.MethodPatch:
			recordHit("PATCH /internal/tgw/settings %s", body)
			var req struct {
				Version  *int                      `json:"version"`
				Outbound map[string]map[string]any `json:"outbound"`
			}
			if json.Unmarshal(body, &req) != nil || req.Version == nil || req.Outbound == nil {
				fail(w, http.StatusBadRequest, "invalid_request", "需要 {version, outbound}")
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if *req.Version != version {
				fail(w, http.StatusConflict, "version_conflict", "版本已变化")
				return
			}
			next := map[string]bool{}
			for k, v := range enabled {
				next[k] = v
			}
			for key, spec := range req.Outbound {
				index := -1
				for i, f := range fakeOutboundFeatures {
					if f.key == key {
						index = i
					}
				}
				if index < 0 {
					fail(w, http.StatusBadRequest, "unknown_feature", "没有这个外联项："+key)
					return
				}
				if fakeOutboundFeatures[index].managed {
					fail(w, http.StatusUnprocessableEntity, "managed_by_tgw", "由 TGW 管理，工作台设置不能修改")
					return
				}
				on, ok := spec["enabled"].(bool)
				if !ok {
					fail(w, http.StatusBadRequest, "outbound_error", "开关必须是 true 或 false")
					return
				}
				if on && spec["confirm"] != true {
					fail(w, http.StatusBadRequest, "confirm_required", "开启前须确认外发范围")
					return
				}
				if on {
					next[key] = true
				} else {
					delete(next, key)
				}
			}
			enabled, version = next, version+1
			_ = json.NewEncoder(w).Encode(snapshot())
		case strings.HasPrefix(r.URL.Path, "/internal/tgw/features/") && r.Method == http.MethodPost:
			rest := strings.TrimPrefix(r.URL.Path, "/internal/tgw/features/")
			feature, action, ok := strings.Cut(rest, "/")
			if !ok {
				http.NotFound(w, r)
				return
			}
			recordHit("feature %s/%s %s", feature, action, body)
			mu.Lock()
			on := enabled[feature]
			mu.Unlock()
			if !on {
				fail(w, http.StatusForbidden, "outbound_disabled", feature+" 已关闭")
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if len(body) == 0 {
				body = []byte("null")
			}
			_, _ = fmt.Fprintf(w, `{"echo":%s}`, body)
		case strings.HasPrefix(r.URL.Path, "/internal/tgw/sessions/") && strings.HasSuffix(r.URL.Path, "/managed") && r.Method == http.MethodGet:
			// 会话受管判定（T721）：managed- 开头的会话号按受管回答；managed-500 / managed-badjson / managed-old
			// 分别模拟查询失败与不带这个路由的旧侧车。不记进 hits，免得影响其它用例对转发记录的核对。
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/internal/tgw/sessions/"), "/managed")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			switch {
			case id == "managed-500":
				fail(w, http.StatusInternalServerError, "internal_error", "假侧车：受管判定失败")
			case id == "managed-badjson":
				_, _ = w.Write([]byte("<not json>"))
			case id == "managed-old": // 模拟旧侧车：真实旧侧车没有这个路由，对任何会话都回答 404
				fail(w, http.StatusNotFound, "not_found", "假侧车：没有受管判定路由")
			case strings.HasPrefix(id, "managed"):
				_ = json.NewEncoder(w).Encode(map[string]any{"managed": true, "taskId": "ow-1", "state": "running"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"managed": false})
			}
		case r.URL.Path == "/internal/tgw/drafts/dispatch" || strings.HasPrefix(r.URL.Path, "/internal/tgw/plans") ||
			strings.HasPrefix(r.URL.Path, "/internal/tgw/tasks"):
			// 任务类接口的转发（T721、T724）：记下方法、完整地址与正文并回显；含 ow-conflict / ow-missing 的
			// 路径模拟侧车的 409 与 404，供用例核对状态码与错误体原样带回。
			recordHit("forward %s %s %s", r.Method, r.URL.RequestURI(), body)
			if strings.Contains(r.URL.Path, "ow-conflict") {
				fail(w, http.StatusConflict, "version_conflict", "假侧车：版本冲突")
				return
			}
			if strings.HasSuffix(r.URL.Path, "/tasks/ow-missing") {
				fail(w, http.StatusNotFound, "not_found", "假侧车：任务不存在")
				return
			}
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			enc := json.NewEncoder(w)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(map[string]any{"method": r.Method, "uri": r.URL.RequestURI(), "body": string(body)})
		default:
			http.NotFound(w, r)
		}
	}
}

// fakeSessionSocket 模拟上游的会话连接：只认子协议清单里的令牌，应答 openworker；连上先推一条 hello，
// 之后把收到的每条文本消息原样回显（包在 echo 里），收到关闭帧回关闭帧。
func fakeSessionSocket(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Sec-WebSocket-Protocol"), token) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(brw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: openworker\r\n\r\n", wsAcceptKey(r.Header.Get("Sec-WebSocket-Key")))
		brw.Flush()
		recordHit("ws open %s protocols=%q", r.URL.RequestURI(), r.Header.Get("Sec-WebSocket-Protocol"))
		hello, _ := json.Marshal(map[string]any{"type": "hello", "data": map[string]string{"uri": r.URL.RequestURI()}})
		_ = writeServerFrame(conn, 0x1, hello)
		if strings.Contains(r.URL.Path, "/session/managed") {
			// 受管会话（T721）：连上后再推一条事件，供用例核对只订阅时侧车事件仍然转发。
			_ = writeServerFrame(conn, 0x1, []byte(`{"type":"event","data":{"text":"managed event"}}`))
		}
		var message []byte // 分片的消息收齐再回显：代理转过来的帧序必须能拼回原消息
		for {
			_, op, payload, fin, err := readFrame(brw.Reader)
			if err != nil {
				return
			}
			if op == 0x8 {
				_ = writeServerFrame(conn, 0x8, payload)
				return
			}
			if op >= 0x8 {
				continue
			}
			if op != 0x0 && message != nil {
				recordHit("ws 乱序 %s", payload)
				return
			}
			message = append(message, payload...)
			if !fin {
				continue
			}
			recordHit("ws message %s", message)
			echo, _ := json.Marshal(map[string]any{"type": "echo", "data": map[string]string{"text": string(message)}})
			_ = writeServerFrame(conn, 0x1, echo)
			message = nil
		}
	}
}

// fakeEventsSocket 模拟上游的全局事件流：连上推一条事件；上游忽略收到的帧，这里也只等断开。
func fakeEventsSocket(token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Sec-WebSocket-Protocol"), token) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(brw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: openworker\r\n\r\n", wsAcceptKey(r.Header.Get("Sec-WebSocket-Key")))
		brw.Flush()
		_ = writeServerFrame(conn, 0x1, []byte(`{"type":"automation_run_started","data":{"id":"a1"}}`))
		recordHit("ws open %s protocols=%q", r.URL.RequestURI(), r.Header.Get("Sec-WebSocket-Protocol"))
		for {
			_, op, payload, _, err := readFrame(brw.Reader)
			if err != nil {
				return
			}
			if op == 0x8 {
				_ = writeServerFrame(conn, 0x8, payload)
				return
			}
			if op < 0x8 { // 能读到的数据帧都记下：只读的事件流不该收到任何数据帧
				recordHit("ws events inbound %s", payload)
			}
		}
	}
}

// wsAcceptKey 按 RFC 6455 算出握手应答里的 Sec-WebSocket-Accept。
func wsAcceptKey(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// wsClient 是用例里的浏览器：裸 TCP 上的最小 WebSocket 客户端（发带掩码的帧，读不带掩码的帧）。
type wsClient struct {
	conn net.Conn
	br   *bufio.Reader
}

// wsDial 向 httptest 服务发起升级。返回应答；升级成功时附带连接。key 固定，便于核对应答里的 Accept。
func wsDial(t *testing.T, srv *httptest.Server, target, origin string, protocols ...string) (*wsClient, *http.Response) {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	var req strings.Builder
	fmt.Fprintf(&req, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", target, u.Host, wsTestKey)
	if len(protocols) > 0 {
		fmt.Fprintf(&req, "Sec-WebSocket-Protocol: %s\r\n", strings.Join(protocols, ", "))
	}
	if origin != "" {
		fmt.Fprintf(&req, "Origin: %s\r\n", origin)
	}
	req.WriteString("\r\n")
	if _, err := conn.Write([]byte(req.String())); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("读升级应答失败：%v", err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
		res.Body.Close()
		return nil, &http.Response{StatusCode: res.StatusCode, Header: res.Header, Body: io.NopCloser(bytes.NewReader(raw))}
	}
	return &wsClient{conn: conn, br: br}, res
}

const wsTestKey = "dGhlIHNhbXBsZSBub25jZQ==" // RFC 6455 第 1.3 节的示例密钥

// send 发一帧（带掩码），写失败时结束用例。fin 为假时分片发送。
func (c *wsClient) send(t *testing.T, opcode byte, payload []byte, fin bool) {
	t.Helper()
	if _, err := c.conn.Write(c.frame(opcode, payload, fin)); err != nil {
		t.Fatalf("发送帧失败：%v", err)
	}
}

// sendQuiet 发一帧并忽略写错误：对端可能已经按预期关闭了连接。
func (c *wsClient) sendQuiet(opcode byte, payload []byte, fin bool) {
	_, _ = c.conn.Write(c.frame(opcode, payload, fin))
}

// frame 组出一个带掩码的客户端帧。
func (c *wsClient) frame(opcode byte, payload []byte, fin bool) []byte {
	head := []byte{opcode}
	if fin {
		head[0] |= 0x80
	}
	switch n := len(payload); {
	case n < 126:
		head = append(head, 0x80|byte(n))
	case n < 1<<16:
		head = append(head, 0x80|126, byte(n>>8), byte(n))
	default:
		head = append(head, 0x80|127, 0, 0, 0, 0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	mask := []byte{0x37, 0xfa, 0x21, 0x3d}
	head = append(head, mask...)
	wire := make([]byte, len(payload))
	for i := range payload {
		wire[i] = payload[i] ^ mask[i&3]
	}
	return append(head, wire...)
}

func (c *wsClient) sendText(t *testing.T, text string) {
	t.Helper()
	c.send(t, 0x1, []byte(text), true)
}

// sendRaw 原样写出给定的字节，用来发不符合协议的帧。
func (c *wsClient) sendRaw(t *testing.T, raw ...byte) {
	t.Helper()
	if _, err := c.conn.Write(raw); err != nil {
		t.Fatal(err)
	}
}

// read 读服务端发来的一帧。
func (c *wsClient) read(t *testing.T) (byte, []byte) {
	t.Helper()
	var head [2]byte
	if _, err := io.ReadFull(c.br, head[:]); err != nil {
		t.Fatalf("连接在下一帧之前就结束了：%v", err)
	}
	if head[1]&0x80 != 0 {
		t.Fatal("服务端发来的帧不应带掩码")
	}
	n := int64(head[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			t.Fatal(err)
		}
		n = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			t.Fatal(err)
		}
		n = int64(binary.BigEndian.Uint64(ext[:]))
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		t.Fatalf("帧正文不完整：%v", err)
	}
	return head[0] & 0x0f, payload
}

// expectEcho 等一条 echo，并核对正文。
func (c *wsClient) expectEcho(t *testing.T, want string) {
	t.Helper()
	op, payload := c.read(t)
	var m struct {
		Type string `json:"type"`
		Data struct {
			Text string `json:"text"`
		} `json:"data"`
	}
	if op != 0x1 || json.Unmarshal(payload, &m) != nil || m.Type != "echo" {
		t.Fatalf("想要 echo，实际 opcode=%d payload=%s", op, payload)
	}
	if m.Data.Text != want {
		t.Fatalf("侧车回显的正文不对：\n想要 %q\n实际 %q", want, m.Data.Text)
	}
}

// expectNotice 等一条「没有转发」的提示，并核对原因。
func (c *wsClient) expectNotice(t *testing.T, want string) {
	t.Helper()
	op, payload := c.read(t)
	var m struct {
		Type string `json:"type"`
		Data struct {
			Error string `json:"error"`
		} `json:"data"`
	}
	if op != 0x1 || json.Unmarshal(payload, &m) != nil || m.Type != "input_rejected" || m.Data.Error != want {
		t.Fatalf("提示不对：opcode=%d payload=%s，想要 %q", op, payload, want)
	}
}

// newFakePackage 造一个侧车包目录：openworker-server.exe 是测试程序自己的副本，manifest.json 记着它的摘要。
func newFakePackage(t *testing.T, version string) (pkgDir, stateDir string) {
	t.Helper()
	root := t.TempDir()
	pkgDir = filepath.Join(root, "workbench")
	stateDir = filepath.Join(root, "state")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sum, err := copyFile(self, filepath.Join(pkgDir, sidecarExeName()))
	if err != nil {
		t.Fatal(err)
	}
	writeManifest(t, pkgDir, PackageManifest{Version: version, UpstreamCommit: "test-commit", SidecarVersion: fakeSidecarVersion,
		Sidecar: &Tree{Digest: "test", Files: map[string]string{sidecarExeName(): sum}}})
	return pkgDir, stateDir
}

func writeManifest(t *testing.T, pkgDir string, mf PackageManifest) {
	t.Helper()
	raw, _ := json.Marshal(mf)
	if err := os.WriteFile(filepath.Join(pkgDir, ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyFile(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// newTestManager 用假侧车装配一个 Manager。
func newTestManager(pkgDir, stateDir, mode string) *Manager {
	extra := []string{"TGW_TEST_SIDECAR=1"}
	if mode != "" {
		extra = append(extra, "TGW_TEST_SIDECAR_MODE="+mode)
	}
	return New(Options{
		Version: "0.4.0", PackageDir: pkgDir, StateDir: stateDir,
		BaseURL:      func() string { return "http://127.0.0.1:18787" },
		Key:          func() (string, error) { return "sk-workbench-test-key", nil },
		ReadyTimeout: 10 * time.Second,
		SidecarArgs: func(port int) []string {
			return []string{"-test.run=^TestHelperSidecar$", "--", "--host", "127.0.0.1", "--port", strconv.Itoa(port)}
		},
		ExtraEnv: extra,
	})
}

// sidecarCaps 带令牌访问假侧车的 /v1/capabilities，并解析它报回的事实。
func sidecarCaps(t *testing.T, m *Manager) (map[string]any, int) {
	t.Helper()
	base, token, reason := m.endpoint()
	if reason != nil {
		t.Fatal(reason)
	}
	code, raw, err := get(&http.Client{Timeout: 2 * time.Second}, base+"/v1/capabilities", token)
	if err != nil || code != http.StatusOK {
		t.Fatalf("访问假侧车失败：status=%d err=%v body=%s", code, err, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, code
}

func hasEnv(names []any, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

func waitUntil(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cond()
}

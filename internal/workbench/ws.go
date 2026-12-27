package workbench

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ticket 是浏览器建立工作台连接用的短时单次票据（contracts/workbench-api.md 第 1 节「会话授权」）。
// 升级请求是 GET，看板守卫不查会话，所以连接入口单独核对来源与票据：票据只能经受保护的
// POST /api/workbench/ws-ticket 取得，绑定一个连接地址，30 秒内用一次；重连要重新取票。
type ticket struct {
	target  string
	expires time.Time
}

const (
	ticketTTL     = 30 * time.Second
	wsSubprotocol = "openworker"
	// wsMaxMessage 是单条消息的上限，与侧车相同（coworker/server/app.py 的 _WS_MAX_FRAME_BYTES）。
	wsMaxMessage  = 16 << 20
	wsDialTimeout = 5 * time.Second
	// wsDrain 是一端结束后留给另一端把剩余数据写完的时间。
	wsDrain = 3 * time.Second

	closeProtocol = 1002
	closeTooBig   = 1009
)

var (
	wsSessionPath = regexp.MustCompile(`^/workbench/ws/session/[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	errWSProtocol = errors.New("工作台连接的帧不符合协议")
	errWSTooBig   = errors.New("工作台连接的消息过大")
	// errReadOnlyStream：全局事件流只读，浏览器发来的数据消息一律不转发。
	errReadOnlyStream = &Error{Code: CodeBypassForbidden, Message: "事件流只读"}
	// errManagedReadOnly：受管任务的会话只订阅，浏览器发来的数据消息一律不转发（T721）。
	errManagedReadOnly = &Error{Code: CodeBypassForbidden, Message: "受管任务会话只订阅：不能通过连接批准、重试、改模式或切换模型"}
)

// NewTicket 给浏览器签发一张连接票据：只对 target 这一个工作台连接地址有效，30 秒内用一次。
// 工作台没有就绪时不签发，返回与代理相同的原因。
func (m *Manager) NewTicket(target string) (string, error) {
	if !validWSTarget(target) {
		return "", coded(CodeBypassForbidden, "这个工作台连接地址不开放：%s", target)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != StateReady || m.proc == nil {
		return "", m.reasonLocked()
	}
	now := time.Now()
	for id, t := range m.tickets { // 顺手清掉过期的
		if now.After(t.expires) {
			delete(m.tickets, id)
		}
	}
	id := randomHex(32)
	if m.tickets == nil {
		m.tickets = map[string]ticket{}
	}
	m.tickets[id] = ticket{target: target, expires: now.Add(ticketTTL)}
	return id, nil
}

// consumeTicket 用掉一张票据。不存在、用过、过期或不是这个地址的都不通过；查过即删。
func (m *Manager) consumeTicket(id, target string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[id]
	if ok {
		delete(m.tickets, id)
	}
	return ok && !time.Now().After(t.expires) && t.target == target
}

// wsTarget 返回这次升级请求对应的工作台连接地址（路径，带查询串），也是票据绑定的对象。
func wsTarget(r *http.Request) string {
	if r.URL.RawQuery != "" {
		return r.URL.Path + "?" + r.URL.RawQuery
	}
	return r.URL.Path
}

// validWSTarget 报告一个连接地址是否可以代理：只有会话连接与全局事件流两种（contracts/sidecar.md 第 3 节）。
// 上游的机器通道（/ws/machine、/ws/machines/…）与云机器通道不开放。会话连接的查询串里编着工作目录，
// 中文和长路径编出来比原路径长几倍，所以上限放到 4096 字节（contracts/workbench-api.md 第 1 节）。
func validWSTarget(target string) bool {
	if len(target) > 4096 || strings.ContainsAny(target, "#\r\n") {
		return false
	}
	u, err := url.ParseRequestURI(target)
	if err != nil || u.Path != strings.SplitN(target, "?", 2)[0] {
		return false
	}
	return u.Path == wsPrefix+"events" || wsSessionPath.MatchString(u.Path)
}

// serveWebSocket 把 /workbench/ws/<rest> 代理到侧车的 /ws/<rest>：升级前核对来源与票据，
// 握手时用浏览器选的子协议 openworker 加上侧车令牌；之后浏览器发给侧车的每条消息先过 allowFrame，
// 不放行的丢掉并给浏览器一条提示，其余方向原样转发。浏览器与页面脚本不接触侧车令牌。
func (m *Manager) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSONError(w, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "工作台连接只接受 GET")
		return
	}
	base, token, reason := m.endpoint()
	if reason != nil {
		m.unavailable(w, r, reason, false)
		return
	}
	target := wsTarget(r)
	if !validWSTarget(target) {
		writeJSONError(w, http.StatusForbidden, CodeBypassForbidden, "这个工作台连接地址不开放："+r.URL.Path)
		return
	}
	origin := r.Header.Get("Origin")
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host) {
		writeJSONError(w, http.StatusForbidden, CodeCrossOrigin, "连接来源与看板不同源")
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || !headerLists(r.Header.Get("Connection"), "upgrade") ||
		r.Header.Get("Sec-WebSocket-Key") == "" || r.Header.Get("Sec-WebSocket-Version") != "13" {
		writeJSONError(w, http.StatusUpgradeRequired, CodeUpgradeRequired, "需要 WebSocket 升级请求")
		return
	}
	id := wsTicket(r.Header.Values("Sec-WebSocket-Protocol"))
	if id == "" || !m.consumeTicket(id, target) {
		writeJSONError(w, http.StatusForbidden, CodeTicketInvalid, "连接票据无效或已使用，请重新取票")
		return
	}
	// T721：会话连接升级前问侧车这个会话是否受管。受管任务只订阅，浏览器发来的数据消息一律不转发；
	// 判定失败（连不上、5xx、内部令牌不对或应答不合法）按 fail-closed 拒绝整条升级，不当作普通会话放行。
	managed := false
	if strings.HasPrefix(target, wsPrefix+"session/") {
		path := target
		if i := strings.IndexByte(path, '?'); i >= 0 {
			path = path[:i]
		}
		ok, reason := m.sessionManaged(r.Context(), strings.TrimPrefix(path, wsPrefix+"session/"))
		if reason != nil {
			writeJSONError(w, http.StatusServiceUnavailable, reason.Code, reason.Message)
			return
		}
		managed = ok
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, CodeUpstream, "无法建立工作台连接")
		return
	}
	conn, brw, hijackErr := hj.Hijack()
	if hijackErr != nil {
		return
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		// 对端不告而别（休眠、断网）时靠保活探针发现，及时收掉两边的连接与协程。
		_ = tcp.SetKeepAliveConfig(net.KeepAliveConfig{Idle: 60 * time.Second, Interval: 15 * time.Second, Count: 4})
	}
	m.relayWebSocket(conn, brw, base, token, target, r.Header.Get("Sec-WebSocket-Key"), managed)
}

// sessionManaged 问侧车某个会话是否属于受管任务：GET /internal/tgw/sessions/{session_id}/managed →
// {managed, taskId?, state?}（contracts/workbench-api.md 第 3 节「会话受管判定」）。用现有内部地址与令牌。
// 返回 (managed, nil) 或失败原因。旧侧车没有这个内部路由（404）时按非受管兼容；其余连不上、5xx、
// 内部令牌不被接受或应答不是合法 JSON 都返回带码的 Error，调用方拒绝升级（fail-closed）。
func (m *Manager) sessionManaged(ctx context.Context, sessionID string) (bool, *Error) {
	status, body, err := m.sidecarInternal(ctx, http.MethodGet, "/internal/tgw/sessions/"+sessionID+"/managed", nil)
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return false, nil // 旧侧车没有受管判定接口：按非受管兼容
	case http.StatusUnauthorized:
		return false, coded(CodeUpstream, "工作台进程不接受内部令牌")
	default:
		return false, coded(CodeUpstream, "无法确认工作台会话是否受管（%d）", status)
	}
	var out struct {
		Managed bool `json:"managed"`
	}
	if json.Unmarshal(body, &out) != nil {
		return false, coded(CodeUpstream, "工作台进程的受管判定应答不是合法的 JSON")
	}
	return out.Managed, nil
}

// wsTicket 从子协议清单里取出票据：浏览器的清单是 openworker 加一张票据，多出来的都不算。
func wsTicket(values []string) string {
	id := ""
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" || strings.EqualFold(part, wsSubprotocol) {
				continue
			}
			if id != "" {
				return ""
			}
			id = part
		}
	}
	return id
}

func headerLists(header, token string) bool {
	for _, part := range strings.Split(header, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

// relayWebSocket 完成与侧车的握手，然后在两条连接之间转发，直到任何一端结束。
// managed 为真时（受管任务的会话）浏览器发来的数据消息一律不转发，只订阅（T721）。
func (m *Manager) relayWebSocket(conn net.Conn, brw *bufio.ReadWriter, base, token, target, key string, managed bool) {
	browser := &lockedConn{Conn: conn}
	defer browser.Close()
	side, sideReader, accept, err := dialSidecarWS(base, token, target, key)
	if err != nil || accept == "" {
		// 侧车没有应答，或者不接受这次升级：不透传它的响应（里面的状态与令牌有关）。
		hijackedError(brw, http.StatusBadGateway, "工作台进程没有接受连接")
		return
	}
	defer side.Close()
	// 应答里的 Sec-WebSocket-Accept 由侧车按浏览器的密钥算出，原样带回，浏览器据此确认这次握手。
	fmt.Fprintf(brw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\nSec-WebSocket-Protocol: %s\r\n\r\n", accept, wsSubprotocol)
	brw.Flush()

	done := make(chan struct{}, 2)
	go func() { // 侧车 → 浏览器：原样转发；侧车结束后关掉浏览器连接
		_, _ = io.Copy(browser, sideReader)
		browser.Close()
		done <- struct{}{}
	}()
	go func() { // 浏览器 → 侧车：逐条检查
		closed := relayClientFrames(brw.Reader, side, browser, strings.HasPrefix(target, wsPrefix+"events"), managed)
		if !closed {
			side.Close() // 浏览器不告而别，或者发来无法继续解析的帧
		}
		done <- struct{}{}
	}()
	<-done
	select { // 浏览器正常关闭时，等侧车回关闭帧并结束；最多等这么久
	case <-done:
	case <-time.After(wsDrain):
	}
}

func hijackedError(w *bufio.ReadWriter, status int, message string) {
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: application/json; charset=utf-8\r\nCache-Control: no-store\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s",
		status, http.StatusText(status), len(message)+1, message+"\n")
	w.Flush()
}

// dialSidecarWS 向侧车发起升级。侧车只认子协议清单里的令牌；它只回 openworker，浏览器那边由 relayWebSocket 回。
// 返回侧车连接、读了应答头之后的读缓冲，与应答里的 Sec-WebSocket-Accept（升级被拒时为空）。
// 不向侧车转交扩展协商（没有压缩），所以浏览器发来的帧都是未压缩的完整帧，可以逐条检查。
func dialSidecarWS(base, token, target, key string) (net.Conn, *bufio.Reader, string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, nil, "", err
	}
	side, err := net.DialTimeout("tcp", u.Host, wsDialTimeout)
	if err != nil {
		return nil, nil, "", err
	}
	path, query, _ := strings.Cut(strings.TrimPrefix(target, prefix), "?")
	req := &http.Request{
		Method: http.MethodGet,
		URL:    &url.URL{Path: path, RawQuery: query},
		Header: http.Header{
			"Upgrade":                {"websocket"},
			"Connection":             {"Upgrade"},
			"Sec-Websocket-Version":  {"13"},
			"Sec-Websocket-Key":      {key},
			"Sec-Websocket-Protocol": {wsSubprotocol + ", " + token},
		},
		Host: u.Host,
	}
	if err := req.Write(side); err != nil {
		side.Close()
		return nil, nil, "", err
	}
	reader := bufio.NewReader(side)
	res, err := http.ReadResponse(reader, req)
	if err != nil {
		side.Close()
		return nil, nil, "", err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		side.Close()
		return nil, nil, "", nil
	}
	return side, reader, res.Header.Get("Sec-Websocket-Accept"), nil
}

// relayClientFrames 读浏览器发来的帧：控制帧直接转发；数据消息收齐后交给 allowFrame，
// 放行的原样转给侧车，不放行的丢掉并给浏览器一条提示（上游界面对 input_rejected 的处理是显示一条警告，
// 不断开连接）。subscribeOnly 为真时（全局事件流是只读的）所有数据消息都丢弃；managed 为真时（受管任务的会话）
// 数据消息一律不转发，只订阅（T721）。
// 浏览器发来关闭帧并已转给侧车时返回真；其余情况（浏览器不告而别、无法继续解析的帧）返回假。
func relayClientFrames(br *bufio.Reader, dst net.Conn, browser *lockedConn, subscribeOnly, managed bool) (closed bool) {
	var (
		pending [][]byte // 分片消息的各个原始帧，整条消息通过后一起转给侧车
		message []byte   // 分片消息累计的正文
		open    byte     // 正在接收的消息类型，0 表示没有未收尾的消息
	)
	closeWith := func(code uint16) {
		_ = writeServerFrame(browser, 0x8, []byte{byte(code >> 8), byte(code)})
	}
	for {
		raw, opcode, payload, fin, err := readFrame(br)
		if err != nil {
			switch {
			case errors.Is(err, errWSTooBig):
				closeWith(closeTooBig)
			case errors.Is(err, errWSProtocol):
				closeWith(closeProtocol)
			}
			return false
		}
		if opcode >= 0x8 { // close、ping、pong：不分片，也不检查
			_, err := dst.Write(raw)
			if opcode == 0x8 || err != nil {
				return opcode == 0x8 && err == nil
			}
			continue
		}
		if (opcode == 0 && open == 0) || (opcode != 0 && open != 0) {
			closeWith(closeProtocol) // 续帧没有开头，或者上一条没收尾又开始新的一条
			return false
		}
		if opcode != 0 {
			open = opcode
		}
		message = append(message, payload...)
		pending = append(pending, raw)
		if len(message) > wsMaxMessage { // 分片累计也受单条消息上限约束
			closeWith(closeTooBig)
			return false
		}
		if !fin {
			continue
		}
		reason := allowFrame(open, message)
		if subscribeOnly {
			reason = errReadOnlyStream
		} else if managed {
			reason = allowManagedFrame(open, message)
		}
		frames := pending
		open, message, pending = 0, nil, nil
		if reason != nil {
			if !subscribeOnly {
				writeNotice(browser, reason.Message)
			}
			continue
		}
		for _, frame := range frames {
			if _, err := dst.Write(frame); err != nil {
				return false
			}
		}
	}
}

// readFrame 读一个浏览器发来的帧。返回原始字节（原样转发用）、类型码与去掉掩码的正文（检查用）。
// 浏览器是客户端，帧必须带掩码；没有协商扩展，RSV 位必须为 0。
func readFrame(br *bufio.Reader) (raw []byte, opcode byte, payload []byte, fin bool, err error) {
	head := make([]byte, 2)
	if _, err = io.ReadFull(br, head); err != nil {
		return
	}
	fin, opcode = head[0]&0x80 != 0, head[0]&0x0f
	if head[0]&0x70 != 0 || head[1]&0x80 == 0 {
		err = errWSProtocol
		return
	}
	length := int64(head[1] & 0x7f)
	var ext []byte
	switch length {
	case 126:
		ext = make([]byte, 2)
		if _, err = io.ReadFull(br, ext); err != nil {
			return
		}
		length = int64(binary.BigEndian.Uint16(ext))
	case 127:
		ext = make([]byte, 8)
		if _, err = io.ReadFull(br, ext); err != nil {
			return
		}
		length = int64(binary.BigEndian.Uint64(ext))
		if length < 0 || length > wsMaxMessage {
			err = errWSTooBig
			return
		}
	}
	if length > wsMaxMessage {
		err = errWSTooBig
		return
	}
	mask := make([]byte, 4)
	if _, err = io.ReadFull(br, mask); err != nil {
		return
	}
	wire := make([]byte, length) // 线上原有的字节（带掩码），原样转发用
	if _, err = io.ReadFull(br, wire); err != nil {
		return
	}
	payload = make([]byte, length) // 去掉掩码的副本，检查用
	for i := range wire {
		payload[i] = wire[i] ^ mask[i&3]
	}
	raw = append(append(append(head, ext...), mask...), wire...)
	return raw, opcode, payload, fin, nil
}

// writeServerFrame 往浏览器写一个不带掩码的帧（代理在浏览器这一侧是服务端）。
func writeServerFrame(w io.Writer, opcode byte, payload []byte) error {
	head := []byte{0x80 | opcode}
	switch n := len(payload); {
	case n < 126:
		head = append(head, byte(n))
	case n < 1<<16:
		head = append(head, 126, byte(n>>8), byte(n))
	default:
		head = append(head, 127, 0, 0, 0, 0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	_, err := w.Write(append(head, payload...))
	return err
}

// writeNotice 按上游的消息格式告诉浏览器：这条消息没有转发。
func writeNotice(w io.Writer, message string) {
	payload, err := json.Marshal(map[string]any{"type": "input_rejected", "data": map[string]string{"error": message}})
	if err == nil {
		_ = writeServerFrame(w, 0x1, payload)
	}
}

// lockedConn 串行化两个方向对浏览器连接的写入（侧车转来的帧，以及不放行时的提示），并保证只关闭一次。
type lockedConn struct {
	net.Conn
	mu   sync.Mutex
	once sync.Once
}

func (c *lockedConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Conn.Write(p)
}

func (c *lockedConn) Close() error {
	c.once.Do(func() { c.Conn.Close() })
	return nil
}

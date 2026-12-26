// Package drill 是端到端的故障演练（quickstart.md 第 4、5 节）：启动真实的 TGW 进程与假上游进程，
// 按场景驱动并断言规格里的成功标准。
//
// 与 tests/integration 的区别：这里不改时钟、不走进程内接线，测到的数字可以直接作为验收证据。
// 运行：go test ./tests/drill/... -v（约 4 分钟，其中一部分是真实的等待）。
package drill

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

const modelFake = "fake-model"

// fake 是一个正在运行的假上游进程。
type fake struct {
	name string
	base string
	cmd  *exec.Cmd
	log  *bytes.Buffer
}

// gateway 是一个正在运行的 TGW 进程。
type gateway struct {
	cmd     *exec.Cmd
	base    string
	port    int
	dataDir string
	token   string
	client  *http.Client
	log     *bytes.Buffer
}

var (
	tgwBin       string
	fakeBin      string
	fakeAgentBin string
	dataDir      string

	// 演练共用的四个上游：A、B 是假上游，Dead 连不上，C 是 Anthropic 协议的假上游。
	upA, upB, upDead, upC int64
	fakeA, fakeB, fakeC   *fake
	deadBase              string
	gw                    *gateway

	// procs 是本次演练启动的全部子进程（假上游与网关），TestMain 收尾时逐个停掉。
	// 网关在 startGateway 里登记，所以 restart() 重启出来的新进程也在里面——
	// 只记最初那一个的话，收尾时停掉的是早已退出的旧进程，重启后的那个还活着、
	// 占着临时目录里的 tgw.exe，目录就删不掉了。
	procs []*exec.Cmd
)

func TestMain(m *testing.M) {
	os.Exit(runAll(m))
}

func runAll(m *testing.M) int {
	root := repoRoot()
	tmp, err := os.MkdirTemp("", "tgw-drill-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "演练：创建临时目录失败：", err)
		return 1
	}
	defer func() {
		// 先停子进程、等它们退出，再删目录：Windows 下可执行文件还被进程占着时删不掉。
		// 删除失败要报出来——悄悄吞掉的话每跑一次就留下四十多 MB（系统盘的临时目录里曾经积了
		// 十个这样的目录）。stopProcess 里的 Wait 会等到进程真正退出。
		for i := len(procs) - 1; i >= 0; i-- {
			stopProcess(procs[i])
		}
		// Windows 下进程刚退出后的几十毫秒内，可执行文件镜像句柄可能还在内核释放中，短暂重试后再报错
		var rmErr error
		for range 20 {
			if rmErr = os.RemoveAll(tmp); rmErr == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if rmErr != nil {
			fmt.Fprintln(os.Stderr, "演练：清理临时目录失败（"+tmp+"）：", rmErr)
		}
	}()
	binDir := filepath.Join(tmp, "bin")
	dataDir = filepath.Join(tmp, "data")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "演练：创建目录失败：", err)
		return 1
	}

	// 构建真实的可执行文件：与使用者拿到的程序是同一份代码。
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	tgwBin = filepath.Join(binDir, "tgw"+suffix)
	fakeBin = filepath.Join(binDir, "fakeupstream"+suffix)
	fakeAgentBin = filepath.Join(binDir, "fakeagent"+suffix)
	for _, b := range []struct{ out, pkg string }{
		{tgwBin, "./cmd/tgw"},
		{fakeBin, "./tools/fakeupstream"},
		{fakeAgentBin, "./tools/fakeagent"},
	} {
		if err := build(root, b.out, b.pkg); err != nil {
			fmt.Fprintln(os.Stderr, "演练：构建失败：", err)
			return 1
		}
	}

	// 假上游。
	startFake := func(name, proto string) (*fake, error) {
		f, err := startFakeUpstream(fakeBin, name, proto, freePort())
		if err != nil {
			return nil, err
		}
		procs = append(procs, f.cmd)
		return f, nil
	}
	if fakeA, err = startFake("A", "openai"); err != nil {
		return fail(err)
	}
	if fakeB, err = startFake("B", "openai"); err != nil {
		return fail(err)
	}
	if fakeC, err = startFake("C", "anthropic"); err != nil {
		return fail(err)
	}
	deadBase = "http://" + reserveDeadPort()

	// 网关：监听端口由环境变量 TGW_LISTEN 指定，不占用使用者正在运行的实例的 8787。
	gw, err = startGateway(dataDir, "127.0.0.1", freePort())
	if err != nil {
		return fail(err)
	}

	code := func() int {
		upA = mustCreate("/api/upstreams", map[string]any{
			"name": "A", "baseUrl": fakeA.base, "protocol": "openai", "credential": "sk-drill-a", "models": []string{modelFake}})
		upB = mustCreate("/api/upstreams", map[string]any{
			"name": "B", "baseUrl": fakeB.base, "protocol": "openai", "credential": "sk-drill-b", "models": []string{modelFake}})
		upDead = mustCreate("/api/upstreams", map[string]any{
			"name": "Dead", "baseUrl": deadBase, "protocol": "openai", "credential": "sk-drill-dead", "models": []string{modelFake}})
		upC = mustCreate("/api/upstreams", map[string]any{
			"name": "C", "baseUrl": fakeC.base, "protocol": "anthropic", "credential": "sk-drill-c", "models": []string{modelFake}})
		// 冷却缩短到 2 秒、不加抖动：演练不必每次等 30 秒，规格里的翻倍规则照常生效。
		configure(func(h map[string]any) {
			h["cooldownBaseMs"] = 2000
			h["cooldownMaxMs"] = 8000
			h["cooldownJitterMs"] = 0
		})
		return m.Run()
	}()
	return code
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "演练：", err)
	return 1
}

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	root, err := filepath.Abs(filepath.Join(filepath.Dir(file), "..", ".."))
	if err != nil {
		panic(err)
	}
	return root
}

func build(root, out, pkg string) error {
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = root
	outb, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go build %s：%v\n%s", pkg, err, outb)
	}
	return nil
}

// freePort 取一个当前空闲的本机端口。
func freePort() int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// reserveDeadPort 返回一个确定没有进程在监听的地址（刚关闭的监听端口）。
func reserveDeadPort() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func startFakeUpstream(bin, name, proto string, port int) (*fake, error) {
	f := &fake{name: name, base: "http://127.0.0.1:" + strconv.Itoa(port), log: &bytes.Buffer{}}
	f.cmd = exec.Command(bin, "-listen", "127.0.0.1:"+strconv.Itoa(port), "-name", name, "-proto", proto)
	f.cmd.Stdout, f.cmd.Stderr = f.log, f.log
	if err := f.cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动假上游 %s：%w", name, err)
	}
	if err := waitReady(f.base+"/__stats", 10*time.Second); err != nil {
		stopProcess(f.cmd)
		return nil, fmt.Errorf("假上游 %s 没有就绪：%w\n%s", name, err, f.log.String())
	}
	return f, nil
}

// startGatewayExe 用指定的可执行文件启动一个 TGW 进程；exe 为空时用共用的 tgwBin。
// v0.4 的受管引擎按「tgw.exe 同目录的发行清单」发现，受管演练因此要启动放在发行目录里的那一份。
func startGatewayExe(exe, dir, addr string, port int) (*gateway, error) {
	if exe == "" {
		exe = tgwBin
	}
	g := &gateway{base: "http://127.0.0.1:" + strconv.Itoa(port), port: port, dataDir: dir,
		client: &http.Client{Timeout: 60 * time.Second}, log: &bytes.Buffer{}}
	g.cmd = exec.Command(exe, "--data-dir", dir)
	g.cmd.Env = append(os.Environ(),
		"TGW_LISTEN="+net.JoinHostPort(addr, strconv.Itoa(port)),
		"TGW_NO_BROWSER=1",
	)
	g.cmd.Stdout, g.cmd.Stderr = g.log, g.log
	if err := g.cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 TGW：%w", err)
	}
	if err := waitReady(g.base+"/api/health", 30*time.Second); err != nil {
		stopProcess(g.cmd)
		return nil, fmt.Errorf("TGW 没有就绪：%w\n%s", err, g.log.String())
	}
	var sess struct {
		Token            string `json:"token"`
		ListenOverridden bool   `json:"listenOverridden"`
		ListenPort       int    `json:"listenPort"`
		RestartRequired  bool   `json:"restartRequired"`
	}
	r := send(g.client, http.MethodGet, g.base+"/api/session", nil, nil)
	if r.status != http.StatusOK || json.Unmarshal(r.body, &sess) != nil || sess.Token == "" {
		stopProcess(g.cmd)
		return nil, fmt.Errorf("读取会话失败：status=%d body=%s", r.status, r.body)
	}
	g.token = sess.Token
	// 环境变量指定的监听地址生效，并且看板知道它来自启动参数（不算「等待重启生效」）。
	if !sess.ListenOverridden || sess.ListenPort != port || sess.RestartRequired {
		stopProcess(g.cmd)
		return nil, fmt.Errorf("TGW_LISTEN 没有生效：%+v", sess)
	}
	var settings struct {
		ListenOverridden bool `json:"listenOverridden"`
	}
	r = send(g.client, http.MethodGet, g.base+"/api/settings", nil, nil)
	if r.status != http.StatusOK || json.Unmarshal(r.body, &settings) != nil || !settings.ListenOverridden {
		stopProcess(g.cmd)
		return nil, fmt.Errorf("设置页应说明监听地址来自启动参数：status=%d body=%s", r.status, r.body)
	}
	// 登记到收尾清单：无论从哪里启动（初次、restart、监听范围的用例），TestMain 结束时都会停掉它。
	// 已退出的旧句柄留在清单里无妨，stopProcess 对它们什么都不做。
	procs = append(procs, g.cmd)
	return g, nil
}

func startGateway(dir, addr string, port int) (*gateway, error) {
	return startGatewayExe("", dir, addr, port)
}

func stopProcess(c *exec.Cmd) {
	if c != nil && c.Process != nil {
		_ = c.Process.Kill()
		_ = c.Wait()
	}
}

func waitReady(url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := (&http.Client{Timeout: 2 * time.Second}).Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("%.0f 秒内 %s 没有返回 200", timeout.Seconds(), url)
}

// restart 结束网关进程并在同一个数据目录、同一个端口上重新启动（相当于崩溃后重启）。
func restart() error {
	port := gw.port
	stopProcess(gw.cmd)
	// 等端口释放，否则新进程监听失败。
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 200*time.Millisecond)
		if err != nil {
			break
		}
		c.Close()
		time.Sleep(100 * time.Millisecond)
	}
	next, err := startGateway(dataDir, "127.0.0.1", port)
	if err != nil {
		return err
	}
	gw = next
	return nil
}

// ---------------------------------------------------------------------------
// HTTP 工具
// ---------------------------------------------------------------------------

// resp 是一次 HTTP 响应；firstByte 是从发出请求到读到正文第一个字节的时间。
type resp struct {
	status    int
	header    http.Header
	body      []byte
	firstByte time.Duration
	total     time.Duration
}

func send(client *http.Client, method, url string, body []byte, headers map[string]string) resp {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		panic(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	start := time.Now()
	res, err := client.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	r := resp{status: res.StatusCode, header: res.Header}
	buf := make([]byte, 32*1024)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 && r.firstByte == 0 {
			r.firstByte = time.Since(start)
		}
		r.body = append(r.body, buf[:n]...)
		if err != nil {
			break
		}
	}
	r.total = time.Since(start)
	return r
}

var plainClient = &http.Client{Timeout: 60 * time.Second}

// api 调用看板接口：写操作自动带会话令牌；out 不为 nil 时把响应解析成 JSON。
func (g *gateway) api(method, path string, body any, out any) resp {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	r := send(g.client, method, g.base+path, raw, map[string]string{"X-TGW-Session": g.token})
	if out != nil && r.status < 300 {
		if err := json.Unmarshal(r.body, out); err != nil {
			panic(fmt.Sprintf("%s %s 的响应不是 JSON：%v\n%s", method, path, err, r.body))
		}
	}
	return r
}

// mustCreate 新增一个对象并返回它的 id；失败时演练无法继续，直接终止。
func mustCreate(path string, body any) int64 {
	var v struct {
		ID int64 `json:"id"`
	}
	r := gw.api("POST", path, body, &v)
	if r.status >= 300 || v.ID == 0 {
		fmt.Fprintf(os.Stderr, "POST %s 失败：status=%d body=%s\n", path, r.status, r.body)
		os.Exit(1)
	}
	return v.ID
}

// configure 修改健康判定的全局默认值并保存（立即生效）。
func configure(fn func(h map[string]any)) {
	var cur struct {
		Health map[string]any `json:"health"`
	}
	if r := gw.api("GET", "/api/settings", nil, &cur); r.status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "读取设置失败：status=%d body=%s\n", r.status, r.body)
		os.Exit(1)
	}
	fn(cur.Health)
	if r := gw.api("PUT", "/api/settings", map[string]any{"health": cur.Health}, nil); r.status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "保存设置失败：status=%d body=%s\n", r.status, r.body)
		os.Exit(1)
	}
}

// chat 以 OpenAI Chat Completions 协议发起一次调用。
func (g *gateway) chat(key, modelName string, stream bool) resp {
	body := fmt.Sprintf(`{"model":%q,"max_tokens":16,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, modelName, stream)
	return send(g.client, http.MethodPost, g.base+"/v1/chat/completions", []byte(body),
		map[string]string{"Authorization": "Bearer " + key})
}

// message 以 Anthropic Messages 协议发起一次调用。
func (g *gateway) message(key, modelName string, stream bool) resp {
	body := fmt.Sprintf(`{"model":%q,"max_tokens":16,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, modelName, stream)
	return send(g.client, http.MethodPost, g.base+"/v1/messages", []byte(body),
		map[string]string{"x-api-key": key, "anthropic-version": "2023-06-01"})
}

func (f *fake) set(mode string, extra map[string]any) {
	ctl := map[string]any{"mode": mode}
	for k, v := range extra {
		ctl[k] = v
	}
	raw, _ := json.Marshal(ctl)
	r := send(plainClient, http.MethodPost, f.base+"/__control", raw, nil)
	if r.status != http.StatusOK {
		panic(fmt.Sprintf("设置假上游 %s 的行为失败：status=%d body=%s", f.name, r.status, r.body))
	}
}

func (f *fake) requests() int64 {
	r := send(plainClient, http.MethodGet, f.base+"/__stats", nil, nil)
	var v struct {
		Requests int64 `json:"requests"`
	}
	if err := json.Unmarshal(r.body, &v); err != nil {
		panic(err)
	}
	return v.Requests
}

// ---------------------------------------------------------------------------
// 看板接口上的对象
// ---------------------------------------------------------------------------

type upstreamView struct {
	ID      int64 `json:"id"`
	Runtime struct {
		EffectiveState       string `json:"effectiveState"`
		Reason               string `json:"reason"`
		Since                *int64 `json:"since"`
		RecoverAt            *int64 `json:"recoverAt"`
		BackoffUntil         *int64 `json:"backoffUntil"`
		InRecovery           bool   `json:"inRecovery"`
		NeedsManual          bool   `json:"needsManual"`
		ConsecutiveFailures  int    `json:"consecutiveFailures"`
		ConsecutiveEjections int    `json:"consecutiveEjections"`
		// Models 逐个模型给出状态（2026-12-21 起健康判定按「上游 + 模型」进行）。
		Models []struct {
			Model          string `json:"model"`
			EffectiveState string `json:"effectiveState"`
			Reason         string `json:"reason"`
			NextTrialAt    *int64 `json:"nextTrialAt"`
		} `json:"models"`
	} `json:"runtime"`
}

func (g *gateway) upstream(id int64) upstreamView {
	var list []upstreamView
	r := g.api("GET", "/api/upstreams", nil, &list)
	if r.status != http.StatusOK {
		panic(fmt.Sprintf("读取上游失败：status=%d body=%s", r.status, r.body))
	}
	for _, u := range list {
		if u.ID == id {
			return u
		}
	}
	panic(fmt.Sprintf("找不到上游 %d", id))
}

type thresholdView struct {
	ID         int64 `json:"id"`
	LimitCount int64 `json:"limitCount"`
	Usage      struct {
		Used    int64 `json:"used"`
		ResetAt int64 `json:"resetAt"`
	} `json:"usage"`
}

func (g *gateway) thresholdsOf(ownerType string, ownerID int64) []thresholdView {
	var list []thresholdView
	r := g.api("GET", fmt.Sprintf("/api/thresholds?ownerType=%s&ownerId=%d", ownerType, ownerID), nil, &list)
	if r.status != http.StatusOK {
		panic(fmt.Sprintf("读取阈值失败：status=%d body=%s", r.status, r.body))
	}
	return list
}

func (g *gateway) callByID(id string) *model.Call {
	var c model.Call
	r := g.api("GET", "/api/calls/"+id, nil, &c)
	if r.status != http.StatusOK {
		panic(fmt.Sprintf("读取调用 %s 失败：status=%d body=%s", id, r.status, r.body))
	}
	return &c
}

// calls 按查询条件返回调用记录（最多 500 条）。
func (g *gateway) calls(query string) []*model.Call {
	var page struct {
		Items []*model.Call `json:"items"`
	}
	r := g.api("GET", "/api/calls?pageSize=500&"+query, nil, &page)
	if r.status != http.StatusOK {
		panic(fmt.Sprintf("读取调用记录失败：status=%d body=%s", r.status, r.body))
	}
	return page.Items
}

func (g *gateway) relist(id int64) {
	path := fmt.Sprintf("/api/upstreams/%d/relist", id)
	if r := g.api("POST", path, nil, nil); r.status != http.StatusOK {
		panic(fmt.Sprintf("POST %s 失败：status=%d body=%s", path, r.status, r.body))
	}
}

// ---------------------------------------------------------------------------
// 场景工具
// ---------------------------------------------------------------------------

// bundle 是一个场景专用的 token group 与对外 Key。
type bundle struct {
	model   string
	key     string
	keyID   int64
	groupID int64
}

// newKey 新建一个 token group（成员由 id 指定）和一个绑定它的对外 Key。
func newKey(t *testing.T, modelName string, members ...int64) bundle {
	t.Helper()
	ms := make([]map[string]any, 0, len(members))
	for _, id := range members {
		ms = append(ms, map[string]any{"upstreamId": id, "upstreamModel": modelFake, "weight": 1})
	}
	g := mustCreate("/api/groups", map[string]any{"modelName": modelName, "members": ms})
	var k struct {
		ID  int64  `json:"id"`
		Key string `json:"key"`
	}
	r := gw.api("POST", "/api/keys", map[string]any{"name": "drill-" + modelName, "groupIds": []int64{g}}, &k)
	if r.status >= 300 || k.Key == "" {
		t.Fatalf("创建对外 Key 失败：status=%d body=%s", r.status, r.body)
	}
	return bundle{model: modelName, key: k.Key, keyID: k.ID, groupID: g}
}

func (b bundle) chat(stream bool) resp { return gw.chat(b.key, b.model, stream) }

// addThreshold 给对象加一条「拦截」模式的阈值。
func addThreshold(t *testing.T, ownerType string, ownerID int64, name, kind string, sizeMS, limit int64) {
	t.Helper()
	body := map[string]any{"ownerType": ownerType, "ownerId": ownerID, "name": name, "windowKind": kind,
		"windowSizeMs": sizeMS, "limitCount": limit, "mode": "enforce"}
	if r := gw.api("POST", "/api/thresholds", body, nil); r.status >= 300 {
		t.Fatalf("新增阈值失败：status=%d body=%s", r.status, r.body)
	}
}

// withTimeouts 临时修改健康判定的全局默认值，测试结束后恢复。
func withTimeouts(t *testing.T, fn func(h map[string]any)) {
	t.Helper()
	var cur struct {
		Health map[string]any `json:"health"`
	}
	if r := gw.api("GET", "/api/settings", nil, &cur); r.status != http.StatusOK {
		t.Fatalf("读取设置失败：status=%d", r.status)
	}
	before := make(map[string]any, len(cur.Health))
	for k, v := range cur.Health {
		before[k] = v
	}
	fn(cur.Health)
	if r := gw.api("PUT", "/api/settings", map[string]any{"health": cur.Health}, nil); r.status != http.StatusOK {
		t.Fatalf("保存设置失败：status=%d body=%s", r.status, r.body)
	}
	t.Cleanup(func() {
		_ = gw.api("PUT", "/api/settings", map[string]any{"health": before}, nil)
	})
}

// reset 把共用上游恢复到初始状态：假上游正常应答，上游在架且没有人工下架或待处理标记。
func reset(t *testing.T) {
	t.Helper()
	fakeA.set("ok", nil)
	fakeB.set("ok", nil)
	fakeC.set("ok", nil)
	for _, id := range []int64{upA, upB, upDead, upC} {
		_ = gw.api("POST", fmt.Sprintf("/api/upstreams/%d/unpin", id), nil, nil)
		gw.relist(id)
	}
}

// waitState 等待上游进入指定状态；超时返回 false。
func waitState(id int64, state string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if gw.upstream(id).Runtime.EffectiveState == state {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// drive 不停地调用，直到条件满足或达到次数上限。返回条件是否满足，以及最后一次的响应与调用记录。
func drive(b bundle, max int, cond func(r resp, c *model.Call) bool) (bool, resp, *model.Call) {
	var last resp
	var call *model.Call
	for i := 0; i < max; i++ {
		last = b.chat(false)
		call = gw.callByID(last.header.Get("X-TGW-Request-Id"))
		if cond(last, call) {
			return true, last, call
		}
	}
	return false, last, call
}

func hasAttempt(c *model.Call, upstreamID int64, outcome model.AttemptOutcome) bool {
	return c != nil && slices.ContainsFunc(c.Attempts, func(a model.Attempt) bool {
		return a.UpstreamID == upstreamID && a.Outcome == outcome
	})
}

// servedOnlyBy 报告这次调用只由指定上游承接、没有经过切换。
func servedOnlyBy(c *model.Call, upstreamID int64) bool {
	return c != nil && len(c.Attempts) == 1 && c.Attempts[0].UpstreamID == upstreamID &&
		c.Attempts[0].Outcome == model.AttemptSuccess
}

// secrets 是各上游的凭据与地址：演练期间返回给调用方的任何内容都不应出现它们（规格 SC-008）。
func secrets() []string {
	return []string{"sk-drill-a", "sk-drill-b", "sk-drill-c", "sk-drill-dead", fakeA.base, fakeB.base, fakeC.base, deadBase}
}

// assertOpaque 断言一个返回给调用方的响应不含上游信息，并且能用请求标识在调用日志里检索到。
func assertOpaque(t *testing.T, r resp) {
	t.Helper()
	for _, s := range secrets() {
		if strings.Contains(string(r.body), s) {
			t.Errorf("返回给调用方的响应里出现了上游信息 %q：%s", s, r.body)
		}
	}
	id := r.header.Get("X-TGW-Request-Id")
	if id == "" {
		t.Errorf("响应应带 X-TGW-Request-Id：%v", r.header)
		return
	}
	if c := gw.callByID(id); c.RequestID != id {
		t.Errorf("应能用请求标识 %s 检索到这次调用", id)
	}
}

// percentile 返回第 p 百分位（p 取 0 到 100）。
func percentile(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := int(p/100*float64(len(sorted))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// skipLegacyScheduler 用在依赖旧任务调度器的用例开头。v0.5 起主程序不再装配旧调度器（008 T703、FR-719）：
// 旧任务零启动、零写入，这些用例失去了被测对象，随 008 阶段四（T739）与旧调度器一起删除。被跳过的用例不算证据。
func skipLegacyScheduler(t *testing.T) {
	t.Helper()
	t.Skip("旧任务调度器自 v0.5 起不再由主程序启动（008 T703）；用例随阶段四删除")
}

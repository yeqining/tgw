package integration

// v0.2 US1 的集成测试（tasks.md T114）：agent 的扫描、登记、启用与两档配置，逐项走真实的 HTTP 往返，
// 每个操作后查数据库验证不变式「Key 绑定的组恰好等于各档 token_group_id 的集合」（规格 FR-146）。

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"tgw/internal/model"
	"tgw/internal/store"
)

// agentJSON 是看板返回的 agent 对象里测试关心的字段（contracts/dashboard-api.md 2.2）。
type agentJSON struct {
	ID               int64  `json:"id"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	SupportsSubagent bool   `json:"supportsSubagent"`
	ExePath          string `json:"exePath"`
	Version          string `json:"version"`
	Enabled          bool   `json:"enabled"`
	UnattendedAck    bool   `json:"unattendedAck"`
	CmdTemplate      string `json:"cmdTemplate"`
	MaxRunMS         *int64 `json:"maxRunMs"`
	MaxConcurrent    *int   `json:"maxConcurrent"`
	BaseURL          string `json:"baseUrl"`
	Key              *struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Hint   string `json:"hint"`
		Status string `json:"status"`
	} `json:"key"`
	Main *struct {
		GroupID    int64  `json:"groupId"`
		GroupLabel string `json:"groupLabel"`
		ModelName  string `json:"modelName"`
	} `json:"main"`
	Subagent *struct {
		GroupID    int64  `json:"groupId"`
		GroupLabel string `json:"groupLabel"`
		ModelName  string `json:"modelName"`
	} `json:"subagent"`
	RunningCount int `json:"runningCount"`
}

func (a *agentJSON) keyID() int64 {
	if a.Key == nil {
		return 0
	}
	return a.Key.ID
}

// errJSON 是错误响应：{"error":{"code":"…","message":"…"}}，group_invalid 时多一个 groups 列表。
type errJSON struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Groups  []struct {
			ID        int64  `json:"id"`
			Label     string `json:"label"`
			ModelName string `json:"modelName"`
		} `json:"groups"`
	} `json:"error"`
}

func (e *Env) decodeErr(r Resp) errJSON {
	e.t.Helper()
	var v errJSON
	e.decode(r, &v)
	return v
}

var (
	fakeAgentOnce sync.Once
	fakeAgentDir  string
	fakeAgentPath string
	fakeAgentErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if fakeAgentDir != "" {
		_ = os.RemoveAll(fakeAgentDir)
	}
	if fakeManagedDir != "" {
		_ = os.RemoveAll(fakeManagedDir)
	}
	os.Exit(code)
}

// fakeAgentBin 编译 tools/fakeagent，返回二进制路径（整个包只编译一次）。
func fakeAgentBin(t *testing.T) string {
	t.Helper()
	fakeAgentOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tgw-int-fakeagent-*")
		if err != nil {
			fakeAgentErr = fmt.Errorf("创建临时目录失败：%w", err)
			return
		}
		fakeAgentDir = dir
		bin := filepath.Join(dir, exeName("fakeagent"))
		root, _ := filepath.Abs(filepath.Join("..", ".."))
		cmd := exec.Command("go", "build", "-o", bin, "./tools/fakeagent")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeAgentErr = fmt.Errorf("编译 fakeagent 失败：%v\n%s", err, out)
			return
		}
		fakeAgentPath = bin
	})
	if fakeAgentErr != nil {
		t.Fatal(fakeAgentErr)
	}
	return fakeAgentPath
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// scanFakeAgents 把假 agent 二进制分别复制成 claude 与 codex 放进一个临时目录，并只扫描这个目录。
// 返回扫描到的结果（按种类排序）。
func (e *Env) scanFakeAgents(bin string) map[string]map[string]any {
	e.t.Helper()
	dir := e.t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		data, err := os.ReadFile(bin)
		if err != nil {
			e.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, exeName(name)), data, 0o755); err != nil {
			e.t.Fatal(err)
		}
	}
	r := e.API("POST", "/api/agents/scan", map[string]any{"paths": []string{dir}})
	e.wants(r, 200, "扫描")
	var v struct {
		Found      []map[string]any `json:"found"`
		Registered []int64          `json:"registered"`
	}
	e.decode(r, &v)
	if v.Registered == nil {
		e.t.Errorf("扫描响应的 registered 应是数组（可为空），得到 null")
	}
	byKind := map[string]map[string]any{}
	for _, f := range v.Found {
		byKind[f["kind"].(string)] = f
	}
	if len(byKind) != 2 {
		e.t.Errorf("应扫到 claude-code 与 codex 两个假 agent，得到 %d 个：%v", len(byKind), v.Found)
	}
	for kind, f := range byKind {
		for _, field := range []string{"name", "exePath", "version"} {
			if s, _ := f[field].(string); s == "" {
				e.t.Errorf("扫描结果 %s 的 %s 应非空：%v", kind, field, f)
			}
		}
		want := filepath.Join(dir, exeName(map[string]string{"claude-code": "claude", "codex": "codex"}[kind]))
		if got, _ := f["exePath"].(string); !samePath(got, want) {
			e.t.Errorf("扫描结果 %s 的 exePath 应是 %s，得到 %s", kind, want, got)
		}
	}
	return byKind
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// getAgent 取 agent 对象并断言 200。
func (e *Env) getAgent(id int64) *agentJSON {
	e.t.Helper()
	r := e.API("GET", "/api/agents/"+strconv.FormatInt(id, 10), nil)
	e.wants(r, 200, "取 agent")
	var a agentJSON
	e.decode(r, &a)
	return &a
}

// keyGroups 直接查数据库：一个 Key 绑定的 token group（升序）。
func (e *Env) keyGroups(keyID int64) []int64 {
	e.t.Helper()
	rows, err := e.Store.DB().Query("SELECT token_group_id FROM key_groups WHERE key_id = ? ORDER BY token_group_id", keyID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var g int64
		if err := rows.Scan(&g); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

// tierGroups 直接查数据库：一个 agent 各档的 token_group_id（升序）。
func (e *Env) tierGroups(agentID int64) []int64 {
	e.t.Helper()
	rows, err := e.Store.DB().Query("SELECT token_group_id FROM agent_tiers WHERE agent_id = ? ORDER BY token_group_id", agentID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var g int64
		if err := rows.Scan(&g); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

// assertInvariant 验证 FR-146 的不变式，并顺带确认未启用的 agent 没有 Key、已启用的恰有一个。
func (e *Env) assertInvariant(agentID int64, what string) {
	e.t.Helper()
	var keyID sql.NullInt64
	var enabled int
	if err := e.Store.DB().QueryRow("SELECT key_id, enabled FROM agent_profiles WHERE id = ?", agentID).Scan(&keyID, &enabled); err != nil {
		e.t.Fatal(err)
	}
	if enabled == 0 {
		if keyID.Valid {
			e.t.Errorf("%s：未启用的 agent 不应持有 Key，得到 key_id=%d", what, keyID.Int64)
		}
		return
	}
	if !keyID.Valid {
		e.t.Fatalf("%s：已启用的 agent 应持有 Key", what)
	}
	k := e.keyGroups(keyID.Int64)
	g := e.tierGroups(agentID)
	if fmt.Sprint(k) != fmt.Sprint(g) {
		e.t.Errorf("%s：不变式被破坏——Key %d 绑定的组 %v ≠ 各档的组 %v", what, keyID.Int64, k, g)
	}
}

// agentSecret 直接查数据库：留存的 Key 密文是否为空。
func (e *Env) agentSecretCleared(agentID int64) bool {
	e.t.Helper()
	var n int
	if err := e.Store.DB().QueryRow("SELECT COUNT(*) FROM agent_profiles WHERE id = ? AND key_secret_ct IS NULL AND key_secret_nonce IS NULL", agentID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n == 1
}

// keyStatus 直接查数据库：一个 Key 的状态。
func (e *Env) keyStatus(keyID int64) string {
	e.t.Helper()
	var s string
	if err := e.Store.DB().QueryRow("SELECT status FROM issued_keys WHERE id = ?", keyID).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

// noPlaintextOnDisk 把数据目录下的每个文件读出来，断言不含 Key 明文。
func (e *Env) noPlaintextOnDisk(plaintext string) {
	e.t.Helper()
	if plaintext == "" {
		e.t.Fatal("要检查的明文为空")
	}
	var hit []string
	err := filepath.WalkDir(e.Dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), plaintext) {
			hit = append(hit, path)
		}
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if len(hit) > 0 {
		e.t.Errorf("Key 明文落盘了：%v", hit)
	}
}

// registerFake 登记扫描结果里的一个 agent，返回 id。
func (e *Env) registerFake(found map[string]any, name string) int64 {
	e.t.Helper()
	r := e.API("POST", "/api/agents", map[string]any{
		"kind": found["kind"], "name": name, "exePath": found["exePath"], "version": found["version"]})
	if r.Status != 201 {
		e.t.Fatalf("登记 %s 失败：status=%d body=%s", name, r.Status, r.Body)
	}
	var a agentJSON
	e.decode(r, &a)
	return a.ID
}

func TestV2AgentsLifecycle(t *testing.T) {
	e := New(t)
	ctx := context.Background()
	// 先建两个 token group（主配置与子 agent 配置各一个）与一个用来换组的第三个
	up := e.AddUpstream("A", e.FakeUpstream("A", "openai").URL(), model.ProtocolOpenAI, modelFake)
	gMain := e.AddGroup("m-main", Member{Upstream: up, Model: modelFake})
	gSub := e.AddGroup("m-sub", Member{Upstream: up, Model: modelFake})
	gNew := e.AddGroup("m-new", Member{Upstream: up, Model: modelFake})

	bin := fakeAgentBin(t)
	found := e.scanFakeAgents(bin)
	claude := e.registerFake(found["claude-code"], "claude-code")
	codex := e.registerFake(found["codex"], "codex")

	// 未启用的 agent：key 为 null、main 为空壳（groupId 0），supportsSubagent 由种类决定
	a := e.getAgent(claude)
	if a.Enabled || a.Key != nil {
		t.Errorf("刚登记的 agent 不应启用、不应有 Key：%+v", a)
	}
	if !a.SupportsSubagent {
		t.Errorf("claude-code 应支持子 agent 配置")
	}
	if c := e.getAgent(codex); c.SupportsSubagent {
		t.Errorf("codex 不应支持子 agent 配置")
	}
	e.assertInvariant(claude, "登记后")

	// PATCH 启动参数
	r := e.API("PATCH", "/api/agents/"+itoa(claude), map[string]any{"maxRunMs": 60000, "maxConcurrent": 2, "cmdTemplate": "echo hi"})
	e.wants(r, 200, "修改启动参数")
	a = e.getAgent(claude)
	if a.MaxRunMS == nil || *a.MaxRunMS != 60000 || a.MaxConcurrent == nil || *a.MaxConcurrent != 2 || a.CmdTemplate != "echo hi" {
		t.Errorf("启动参数没有生效：%+v", a)
	}
	// 取值不合法 → 422
	r = e.API("PATCH", "/api/agents/"+itoa(claude), map[string]any{"maxRunMs": 10})
	e.wants(r, 422, "最长运行时长过小")

	// 启用：不带 ackUnattended → 422 unattended_ack_required，且 agent 不被启用（FR-107）
	r = e.API("POST", "/api/agents/"+itoa(claude)+"/enable", map[string]any{"mainGroupId": gMain})
	e.wants(r, 422, "启用不带确认")
	if er := e.decodeErr(r); er.Error.Code != "unattended_ack_required" {
		t.Errorf("错误码应为 unattended_ack_required，得到 %s", er.Error.Code)
	}
	if a = e.getAgent(claude); a.Enabled || a.Key != nil {
		t.Errorf("被拒绝的启用不应生效：%+v", a)
	}
	// 不带 mainGroupId、组不存在 → 422 group_invalid，error.groups 列出可用的组
	for _, body := range []map[string]any{{"ackUnattended": true}, {"ackUnattended": true, "mainGroupId": 99999}} {
		r = e.API("POST", "/api/agents/"+itoa(claude)+"/enable", body)
		e.wants(r, 422, "启用时组无效")
		er := e.decodeErr(r)
		if er.Error.Code != "group_invalid" {
			t.Errorf("错误码应为 group_invalid，得到 %s", er.Error.Code)
		}
		var ids []int64
		for _, g := range er.Error.Groups {
			ids = append(ids, g.ID)
			if g.Label == "" || g.ModelName == "" {
				t.Errorf("groups 列表的每一项应有 label 与 modelName：%+v", g)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		if fmt.Sprint(ids) != fmt.Sprint([]int64{gMain, gSub, gNew}) {
			t.Errorf("groups 应列出全部可用的 token group，得到 %v", ids)
		}
	}
	if a = e.getAgent(claude); a.Enabled {
		t.Errorf("被拒绝的启用不应生效")
	}
	// 请求体里的 baseUrl 不被接受：接入地址由 TGW 自己决定
	r = e.API("POST", "/api/agents/"+itoa(claude)+"/enable", map[string]any{
		"ackUnattended": true, "mainGroupId": gMain, "baseUrl": "http://evil.example:9"})
	e.wants(r, 200, "启用")
	var en struct {
		ID           int64  `json:"id"`
		Enabled      bool   `json:"enabled"`
		BaseURL      string `json:"baseUrl"`
		KeyPlaintext string `json:"keyPlaintext"`
		KeyHint      string `json:"keyHint"`
	}
	e.decode(r, &en)
	if !en.Enabled || en.KeyPlaintext == "" || en.KeyHint == "" {
		t.Fatalf("启用响应应含 enabled、keyPlaintext、keyHint：%+v", en)
	}
	if en.BaseURL != "http://127.0.0.1:8787" {
		t.Errorf("接入地址应是 TGW 自己的监听地址，得到 %q", en.BaseURL)
	}
	plain1 := en.KeyPlaintext
	a = e.getAgent(claude)
	key1 := a.keyID()
	if !a.Enabled || a.Key == nil || a.Key.Status != "active" || a.Key.Name != "agent:claude-code" {
		t.Fatalf("启用后应有处于 active 的 Key agent:claude-code：%+v", a)
	}
	if a.Main == nil || a.Main.GroupID != gMain || a.Main.ModelName != "m-main" || a.Main.GroupLabel != "m-main" {
		t.Errorf("启用后 main 应绑定主配置的组：%+v", a.Main)
	}
	if a.Subagent != nil {
		t.Errorf("刚启用的 agent 不应有子 agent 配置：%+v", a.Subagent)
	}
	if a.BaseURL != "http://127.0.0.1:8787" {
		t.Errorf("agent 对象的 baseUrl 应是 TGW 自己的监听地址，得到 %q", a.BaseURL)
	}
	if !strings.HasPrefix(plain1, "sk-tgw-") || a.Key.Hint == plain1 || len(a.Key.Hint) >= len(plain1) {
		t.Errorf("Key 掩码应是掩码而不是明文：hint=%q", a.Key.Hint)
	}
	if e.agentSecretCleared(claude) {
		t.Errorf("启用后应留存 Key 的密文（启动 agent 时要用）")
	}
	e.noPlaintextOnDisk(plain1)
	e.assertInvariant(claude, "启用后")

	// 用这把 Key 能通过该组调用 TGW（规格 US1 场景 5），别的组不行
	e.wants(e.Chat(plain1, "m-main", false), 200, "agent 的 Key 调用主配置的组")
	e.wants(e.Chat(plain1, "m-sub", false), 403, "agent 的 Key 不能调用未绑定的组")

	// 任何接口都读不到明文（FR-105）
	for _, path := range []string{"/api/agents", "/api/agents/" + itoa(claude), "/api/keys", "/api/keys/" + itoa(key1)} {
		body := string(e.API("GET", path, nil).Body)
		if strings.Contains(body, plain1) {
			t.Errorf("%s 泄露了 Key 明文", path)
		}
	}

	// 设置子 agent 配置：两档都有、key.id 不变（FR-146）
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/subagent", map[string]any{"groupId": gSub})
	e.wants(r, 200, "设置子 agent 配置")
	a = e.getAgent(claude)
	if a.keyID() != key1 || a.Subagent == nil || a.Subagent.GroupID != gSub || a.Subagent.ModelName != "m-sub" {
		t.Errorf("设置子 agent 配置后：%+v", a)
	}
	if a.Main == nil || a.Main.GroupID != gMain {
		t.Errorf("设置子 agent 配置不应改动主配置：%+v", a.Main)
	}
	if got := e.keyGroups(key1); fmt.Sprint(got) != fmt.Sprint([]int64{gMain, gSub}) {
		t.Errorf("Key 应绑定两个组，得到 %v", got)
	}
	e.assertInvariant(claude, "设置子 agent 配置后")
	// 现在 Key 也能调用子 agent 配置的组了
	e.wants(e.Chat(plain1, "m-sub", false), 200, "设置后 agent 的 Key 能调用子 agent 配置的组")

	// 与主配置相同 → 409 group_unchanged，消息说明两档不能相同；绑定不变
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/subagent", map[string]any{"groupId": gMain})
	e.wants(r, 409, "子 agent 配置与主配置相同")
	er := e.decodeErr(r)
	if er.Error.Code != "group_unchanged" || !strings.Contains(er.Error.Message, "两档不能相同") {
		t.Errorf("应得到 group_unchanged 且说明两档不能相同，得到 %+v", er.Error)
	}
	// 与当前相同 → 409 group_unchanged（另一种情形，消息不同）
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/subagent", map[string]any{"groupId": gSub})
	e.wants(r, 409, "子 agent 配置与当前相同")
	er = e.decodeErr(r)
	if er.Error.Code != "group_unchanged" || strings.Contains(er.Error.Message, "两档不能相同") {
		t.Errorf("与当前相同应得到 group_unchanged 但不是「两档不能相同」，得到 %+v", er.Error)
	}
	// 组不存在 → 422 group_invalid，绑定不变
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/subagent", map[string]any{"groupId": 99999})
	e.wants(r, 422, "子 agent 配置的组不存在")
	if er = e.decodeErr(r); er.Error.Code != "group_invalid" {
		t.Errorf("错误码应为 group_invalid，得到 %s", er.Error.Code)
	}
	if got := e.keyGroups(key1); fmt.Sprint(got) != fmt.Sprint([]int64{gMain, gSub}) {
		t.Errorf("被拒绝的操作不应改动 Key 的绑定，得到 %v", got)
	}
	e.assertInvariant(claude, "子 agent 配置被拒绝后")

	// 换主配置的组：main 改变、subagent 不变、key.id 不变
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/main-group", map[string]any{"groupId": gNew})
	e.wants(r, 200, "换主配置的组")
	a = e.getAgent(claude)
	if a.keyID() != key1 || a.Main == nil || a.Main.GroupID != gNew {
		t.Errorf("换主配置后：%+v", a)
	}
	if a.Subagent == nil || a.Subagent.GroupID != gSub {
		t.Errorf("换主配置不应改动子 agent 配置：%+v", a.Subagent)
	}
	if got := e.keyGroups(key1); fmt.Sprint(got) != fmt.Sprint([]int64{gSub, gNew}) {
		t.Errorf("Key 的绑定应换成新的两个组，得到 %v", got)
	}
	e.assertInvariant(claude, "换主配置后")
	// 与当前相同、与子 agent 配置相同 → 409 group_unchanged
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/main-group", map[string]any{"groupId": gNew})
	e.wants(r, 409, "主配置与当前相同")
	if er = e.decodeErr(r); er.Error.Code != "group_unchanged" {
		t.Errorf("错误码应为 group_unchanged，得到 %s", er.Error.Code)
	}
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/main-group", map[string]any{"groupId": gSub})
	e.wants(r, 409, "主配置与子 agent 配置相同")
	er = e.decodeErr(r)
	if er.Error.Code != "group_unchanged" || !strings.Contains(er.Error.Message, "两档不能相同") {
		t.Errorf("应得到 group_unchanged 且说明两档不能相同，得到 %+v", er.Error)
	}
	// 换回去，后面继续用 gMain 当主配置
	e.wants(e.API("PUT", "/api/agents/"+itoa(claude)+"/main-group", map[string]any{"groupId": gMain}), 200, "换回主配置")
	e.assertInvariant(claude, "换回主配置后")

	// 清除子 agent 配置：subagent 为 null、key.id 不变、绑定只剩主配置
	r = e.API("DELETE", "/api/agents/"+itoa(claude)+"/subagent", nil)
	e.wants(r, 200, "清除子 agent 配置")
	a = e.getAgent(claude)
	if a.keyID() != key1 || a.Subagent != nil {
		t.Errorf("清除子 agent 配置后：%+v", a)
	}
	if got := e.keyGroups(key1); fmt.Sprint(got) != fmt.Sprint([]int64{gMain}) {
		t.Errorf("清除后 Key 应只绑主配置的组，得到 %v", got)
	}
	e.assertInvariant(claude, "清除子 agent 配置后")
	// 没有子 agent 配置时再清除 → 404
	e.wants(e.API("DELETE", "/api/agents/"+itoa(claude)+"/subagent", nil), 404, "重复清除子 agent 配置")

	// 停用：吊销 Key、清除密文；两档的行保留（这里只剩 main）
	e.wants(e.API("POST", "/api/agents/"+itoa(claude)+"/disable", nil), 200, "停用")
	a = e.getAgent(claude)
	if a.Enabled || a.Key != nil {
		t.Errorf("停用后不应再启用、不应持有 Key：%+v", a)
	}
	if s := e.keyStatus(key1); s != "revoked" {
		t.Errorf("停用后旧 Key 应被吊销，得到 %s", s)
	}
	if !e.agentSecretCleared(claude) {
		t.Errorf("停用后应清除 Key 的密文")
	}
	if got := e.tierGroups(claude); fmt.Sprint(got) != fmt.Sprint([]int64{gMain}) {
		t.Errorf("停用后两档的行应保留以便重新启用时沿用，得到 %v", got)
	}
	e.wants(e.Chat(plain1, "m-main", false), 401, "吊销后的 Key 不能再用")

	// 对未启用的 agent（支持子 agent 配置的种类）设置子 agent 配置 → 409 agent_disabled
	r = e.API("PUT", "/api/agents/"+itoa(claude)+"/subagent", map[string]any{"groupId": gSub})
	e.wants(r, 409, "对未启用的 agent 设置子 agent 配置")
	if er = e.decodeErr(r); er.Error.Code != "agent_disabled" {
		t.Errorf("错误码应为 agent_disabled，得到 %s", er.Error.Code)
	}

	// 已启用的 agent 不能删除 → 409 agent_enabled。先把 claude 重新启用
	r = e.API("POST", "/api/agents/"+itoa(claude)+"/enable", map[string]any{"ackUnattended": true, "mainGroupId": gMain})
	e.wants(r, 200, "再次启用")
	e.decode(r, &en)
	plain2 := en.KeyPlaintext
	a = e.getAgent(claude)
	key2 := a.keyID()
	if key2 == key1 || plain2 == plain1 {
		t.Errorf("再次启用应得到新的 Key：key %d→%d", key1, key2)
	}
	if s := e.keyStatus(key1); s != "revoked" {
		t.Errorf("旧 Key 应仍是吊销状态，得到 %s", s)
	}
	if got := e.keyGroups(key2); fmt.Sprint(got) != fmt.Sprint([]int64{gMain}) {
		t.Errorf("再次启用应沿用保留的两档，得到 %v", got)
	}
	if a.Key.Name != "agent:claude-code" {
		t.Errorf("新 Key 的名字应是 agent:claude-code，得到 %q", a.Key.Name)
	}
	// 旧 Key 改名让位（名字唯一）；旧 Key 的行还在
	var oldName string
	if err := e.Store.DB().QueryRow("SELECT name FROM issued_keys WHERE id = ?", key1).Scan(&oldName); err != nil {
		e.t.Fatal(err)
	}
	if oldName == "agent:claude-code" {
		t.Errorf("旧 Key 应改名让位，名字仍是 %q", oldName)
	}
	e.noPlaintextOnDisk(plain2)
	e.assertInvariant(claude, "再次启用后")

	// 已启用 → 删除被拒
	r = e.API("DELETE", "/api/agents/"+itoa(claude), nil)
	e.wants(r, 409, "删除已启用的 agent")
	if er = e.decodeErr(r); er.Error.Code != "agent_enabled" {
		t.Errorf("错误码应为 agent_enabled，得到 %s", er.Error.Code)
	}

	// 停用后有非终态任务指定它 → agent_in_use
	e.wants(e.API("POST", "/api/agents/"+itoa(claude)+"/disable", nil), 200, "再次停用")
	task, err := e.Store.CreateTask(ctx, &store.TaskInput{Cwd: e.Dir, UserPrompt: "有个任务排着",
		FullPrompt: "有个任务排着", AgentID: &claude})
	if err != nil {
		e.t.Fatal(err)
	}
	r = e.API("DELETE", "/api/agents/"+itoa(claude), nil)
	e.wants(r, 409, "删除仍有任务的 agent")
	if er = e.decodeErr(r); er.Error.Code != "agent_in_use" {
		t.Errorf("错误码应为 agent_in_use，得到 %s", er.Error.Code)
	}
	// 任务进入终态后可以删除（取消任务的接口在 Phase 6 实现；这里直接走存储层把任务置为终态）
	if _, err := e.Store.TransitionTx(ctx, nil, task.ID, model.TaskCancelled, "测试", model.SourceUser); err != nil {
		e.t.Fatal(err)
	}
	e.wants(e.API("DELETE", "/api/agents/"+itoa(claude), nil), 204, "删除登记")
	// 两档的行一并删除
	if got := e.tierGroups(claude); len(got) != 0 {
		t.Errorf("删除登记后两档的行应一并删除，得到 %v", got)
	}
	e.wants(e.API("GET", "/api/agents/"+itoa(claude), nil), 404, "删除后取不到")
}

// TestV2AgentsCodexNoSubagent：Codex 不支持子 agent 配置——对它调 PUT …/subagent 得到 subagent_unsupported，
// key.id 与绑定都不变。
func TestV2AgentsCodexNoSubagent(t *testing.T) {
	e := New(t)
	up := e.AddUpstream("A", e.FakeUpstream("A", "openai").URL(), model.ProtocolOpenAI, modelFake)
	gMain := e.AddGroup("m-main", Member{Upstream: up, Model: modelFake})
	gSub := e.AddGroup("m-sub", Member{Upstream: up, Model: modelFake})

	bin := fakeAgentBin(t)
	found := e.scanFakeAgents(bin)
	codex := e.registerFake(found["codex"], "codex")
	e.wants(e.API("POST", "/api/agents/"+itoa(codex)+"/enable",
		map[string]any{"ackUnattended": true, "mainGroupId": gMain}), 200, "启用 codex")
	a := e.getAgent(codex)
	key := a.keyID()
	if a.SupportsSubagent || a.Subagent != nil {
		t.Fatalf("codex 的 supportsSubagent 应为假、subagent 应为 null：%+v", a)
	}
	e.assertInvariant(codex, "启用 codex 后")

	r := e.API("PUT", "/api/agents/"+itoa(codex)+"/subagent", map[string]any{"groupId": gSub})
	e.wants(r, 422, "对 codex 设置子 agent 配置")
	er := e.decodeErr(r)
	if er.Error.Code != "subagent_unsupported" {
		t.Errorf("错误码应为 subagent_unsupported，得到 %s", er.Error.Code)
	}
	a = e.getAgent(codex)
	if a.keyID() != key || a.Subagent != nil {
		t.Errorf("被拒绝的操作不应改动 key.id 与子 agent 配置：%+v", a)
	}
	if got := e.keyGroups(key); fmt.Sprint(got) != fmt.Sprint([]int64{gMain}) {
		t.Errorf("Key 应仍只绑定主配置的组，得到 %v", got)
	}
	e.assertInvariant(codex, "codex 被拒绝后")
}

// TestV2AgentsNoGroup：数据库里一个 token group 都没有时，启用被拒并提示先建 token group。
func TestV2AgentsNoGroup(t *testing.T) {
	e := New(t)
	bin := fakeAgentBin(t)
	found := e.scanFakeAgents(bin)
	id := e.registerFake(found["claude-code"], "claude-code")
	r := e.API("POST", "/api/agents/"+itoa(id)+"/enable", map[string]any{"ackUnattended": true, "mainGroupId": 1})
	e.wants(r, 422, "没有 token group 时启用")
	er := e.decodeErr(r)
	if er.Error.Code != "group_invalid" || len(er.Error.Groups) != 0 {
		t.Errorf("应得到 group_invalid 且 groups 为空，得到 %+v", er.Error)
	}
	if !strings.Contains(er.Error.Message, "token group") {
		t.Errorf("应提示先建 token group，得到 %q", er.Error.Message)
	}
}

// TestV2AgentsDisablePausesRunning：agent 有任务正在执行时停用它 → 进程被终止、任务转「已暂停」、
// 会话标识保留（规格 FR-104）。重新启用后对这些任务点「继续」，轮到它时续接原来的会话。
// 此前 V2AgentsLifecycle 里的停用发生在没有任务执行的时候，FR-104 的这一半没有被测试执行过。
func TestV2AgentsDisablePausesRunning(t *testing.T) {
	se, agentID, _ := specEnv(t, script(
		map[string]any{"session": "new"},
		map[string]any{"sleepMs": 20_000, "unlessResume": true}, // 首次执行占住执行位，直到被暂停；续接直接往下走
		map[string]any{"call": 1},
	))

	task := postTask(t, se, "disable-while-running", map[string]any{"agentId": agentID})
	se.WaitState(task.ID, model.TaskRunning)
	sid := se.WaitSession(task.ID)
	if sid == "" {
		t.Fatal("前置：应取到会话标识")
	}

	se.wants(se.API("POST", "/api/agents/"+itoa(agentID)+"/disable", nil), 200, "停用正在执行的 agent")

	// 任务被暂停，而不是继续跑完或被判失败
	se.WaitState(task.ID, model.TaskPaused)
	detail := getTask(t, se.Env, task.ID, "")
	if len(detail.Runs) != 1 {
		t.Fatalf("应有一条执行记录，得到 %d", len(detail.Runs))
	}
	if r := detail.Runs[0]; r.EndReason != model.RunPaused || r.FinishedAt == nil {
		t.Errorf("停用应终止这次执行且 end_reason = paused，得到 end_reason=%q finished=%v", r.EndReason, r.FinishedAt)
	}
	if detail.SessionID == nil || *detail.SessionID != sid {
		t.Errorf("停用应保留会话标识 %q，得到 %v", sid, detail.SessionID)
	}

	// 重新启用（沿用停用前的那一档），再点继续：轮到它时续接原来的会话
	var en struct {
		KeyPlaintext string `json:"keyPlaintext"`
	}
	r := se.API("POST", "/api/agents/"+itoa(agentID)+"/enable", map[string]any{"ackUnattended": true, "mainGroupId": 1})
	se.wants(r, 200, "重新启用")
	se.decode(r, &en)

	se.wants(se.API("POST", "/api/tasks/"+itoa(task.ID)+"/resume", nil), 202, "继续被停用暂停的任务")
	done := se.WaitState(task.ID, model.TaskDone)
	if done.SessionID == nil || *done.SessionID != sid {
		t.Errorf("续接应沿用原会话标识 %q，得到 %v", sid, done.SessionID)
	}
	runs := getTask(t, se.Env, task.ID, "").Runs
	if len(runs) != 2 || !runs[1].Resumed {
		t.Errorf("应有两次执行且第二次是续接，得到 %d 次，resumed=%v", len(runs), len(runs) > 1 && runs[1].Resumed)
	}
	if runs[1].EndReason != model.RunSuccess {
		t.Errorf("续接的那次应以 success 结束，得到 %q", runs[1].EndReason)
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

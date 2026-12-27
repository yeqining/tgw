package drill

// T705（008）：真实进程里的工作台入口。没有启用时 /workbench/ 是「未启用」的说明页，/workbench/api/ 与连接入口
// 一律 503 workbench_disabled，连接票据不签发；看板与网关照常；不创建工作台状态目录，也不拉起侧车。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tgwcrypto "tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

func workbenchErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Error.Code == "" {
		t.Fatalf("响应不是看板错误体：%v（%s）", err, body)
	}
	return out.Error.Code
}

func TestV5DrillWorkbenchEntryDisabled(t *testing.T) {
	dir := t.TempDir()
	port := freePort()
	g, err := startGateway(dir, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	defer stopProcess(g.cmd)
	page := func(method, path, body string, headers map[string]string) resp {
		return send(g.client, method, g.base+path, []byte(body), headers)
	}
	html := map[string]string{"Accept": "text/html,application/xhtml+xml"}
	session := map[string]string{"X-TGW-Session": g.token}

	// 直接访问启用页仍是看板，不能由 ServeMux 自动补斜杠跳到未启用的工作台。
	home := page(http.MethodGet, "/", "", html)
	entry := page(http.MethodGet, "/workbench", "", html)
	if home.status != http.StatusOK || entry.status != http.StatusOK || string(entry.body) != string(home.body) {
		t.Fatalf("看板首页 %d，工作台启用页 %d，应返回同一份看板文档", home.status, entry.status)
	}

	// /workbench/ 是说明页：说明未启用、网关不受影响，并链接回看板的工作台入口；不缓存。
	for _, path := range []string{"/workbench/", "/workbench/s/s1"} {
		r := page(http.MethodGet, path, "", html)
		body := string(r.body)
		if r.status != http.StatusServiceUnavailable || !strings.Contains(body, "任务工作台未启用") ||
			!strings.Contains(body, `href="/workbench"`) || !strings.Contains(body, `href="/"`) ||
			!strings.HasPrefix(r.header.Get("Content-Type"), "text/html") || r.header.Get("Cache-Control") != "no-store" {
			t.Errorf("未启用时 %s 应是说明页，实际 %d：%s（头 %v）", path, r.status, body, r.header)
		}
	}

	// 接口与连接入口：503 workbench_disabled，不伪装成空结果。
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/workbench/api/sessions"}, {http.MethodGet, "/workbench/api/automations"},
		{http.MethodPost, "/workbench/api/sessions/s1"}, {http.MethodGet, "/workbench/ws/session/s1"},
	} {
		r := page(c.method, c.path, `{}`, session)
		if r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "workbench_disabled" {
			t.Errorf("未启用时 %s %s 应 503 workbench_disabled，实际 %d：%s", c.method, c.path, r.status, r.body)
		}
	}

	// 连接票据：没有会话凭证不签发；有凭证但未启用时说明原因。
	const good = `{"target":"/workbench/ws/session/s1"}`
	if r := page(http.MethodPost, "/api/workbench/ws-ticket", good, nil); r.status != http.StatusUnauthorized || workbenchErrorCode(t, r.body) != "missing_session" {
		t.Errorf("没有会话凭证不应签发票据，实际 %d：%s", r.status, r.body)
	}
	if r := page(http.MethodPost, "/api/workbench/ws-ticket", good, session); r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "workbench_disabled" {
		t.Errorf("未启用时不应签发票据，实际 %d：%s", r.status, r.body)
	}

	// Host 不是本机地址：拒绝。
	req, _ := http.NewRequest(http.MethodGet, g.base+"/workbench/", nil)
	req.Host = "evil.example"
	res, err := g.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 512)
	n, _ := res.Body.Read(raw)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || workbenchErrorCode(t, raw[:n]) != "forbidden_host" {
		t.Errorf("Host 不是本机地址应 403 forbidden_host，实际 %d：%s", res.StatusCode, raw[:n])
	}

	// 状态接口（T707）：真实进程里如实报告未启用与组件缺失（演练用的程序旁边没有侧车包）。
	var status struct {
		State      string `json:"state"`
		Code       string `json:"code"`
		Components struct {
			OK   bool   `json:"ok"`
			Code string `json:"code"`
		} `json:"components"`
	}
	if r := page(http.MethodGet, "/api/workbench", "", nil); r.status != http.StatusOK || json.Unmarshal(r.body, &status) != nil ||
		status.State != "stopped" || status.Code != "" || status.Components.OK || status.Components.Code != "component_missing" {
		t.Errorf("GET /api/workbench 应报告 stopped 与组件缺失，实际 %d：%s", r.status, r.body)
	}

	// 没有启用就没有工作台状态目录。
	if _, err := os.Stat(filepath.Join(dir, "workbench")); !os.IsNotExist(err) {
		t.Errorf("未启用时不应创建工作台状态目录（err=%v）", err)
	}

	// 侧车回调 TGW 的内部服务（T706）在真实进程里挂上了，但工作台没有运行：没有有效令牌，一律 401，读不到任何东西。
	for _, c := range []struct{ method, path, body, token string }{
		{http.MethodPost, "/internal/workbench/evaluate", `{"version":1,"tasks":[]}`, "guess"},
		{http.MethodPost, "/internal/workbench/evaluate", `{"version":1,"tasks":[]}`, ""},
		{http.MethodPost, "/internal/workbench/evidence", `{"kind":"calls","action":"a1","execution":"ow-1/1"}`, "guess"},
	} {
		headers := map[string]string{}
		if c.token != "" {
			headers["X-TGW-Workbench-Token"] = c.token
		}
		if r := page(c.method, c.path, c.body, headers); r.status != http.StatusUnauthorized || workbenchErrorCode(t, r.body) != "unauthorized" {
			t.Errorf("工作台没有运行时 %s 应 401 unauthorized，实际 %d：%s", c.path, r.status, r.body)
		}
	}
}

// ---------------------------------------------------------------------------
// T741 / T743（008 SC-712、FR-718、FR-719）：升级前后网关数据逐项一致、旧任务零展示零启动、
// 旧数字编号不命中新工作台任务；启用工作台后新任务出现，停用再启用与重启后仍保留。
// ---------------------------------------------------------------------------

type v5UpCfg struct {
	ID             int64    `json:"id"`
	Name           string   `json:"name"`
	BaseURL        string   `json:"baseUrl"`
	Protocol       string   `json:"protocol"`
	CredentialHint string   `json:"credentialHint"`
	IsSubscription bool     `json:"isSubscription"`
	Models         []string `json:"models"`
	Note           string   `json:"note"`
	CreatedAt      int64    `json:"createdAt"`
	UpdatedAt      int64    `json:"updatedAt"`
}

type v5MemberCfg struct {
	UpstreamID    int64  `json:"upstreamId"`
	UpstreamName  string `json:"upstreamName"`
	UpstreamModel string `json:"upstreamModel"`
	Weight        int64  `json:"weight"`
}

type v5GroupCfg struct {
	RoutingStrategy string        `json:"routingStrategy"`
	ID              int64         `json:"id"`
	ModelName       string        `json:"modelName"`
	Note            string        `json:"note"`
	Members         []v5MemberCfg `json:"members"`
	KeyCount        int           `json:"keyCount"`
	CreatedAt       int64         `json:"createdAt"`
	UpdatedAt       int64         `json:"updatedAt"`
}

type v5ThrUsage struct {
	Used            int64  `json:"used"`
	Remaining       int64  `json:"remaining"`
	WindowStart     *int64 `json:"windowStart"`
	WindowEnd       *int64 `json:"windowEnd"`
	ResetAt         *int64 `json:"resetAt"`
	EnforcedSince   *int64 `json:"enforcedSince"`
	LastTriggeredAt *int64 `json:"lastTriggeredAt"`
}

type v5ThrView struct {
	ID           int64      `json:"id"`
	OwnerType    string     `json:"ownerType"`
	OwnerID      int64      `json:"ownerId"`
	Name         string     `json:"name"`
	Unit         string     `json:"unit"`
	WindowKind   string     `json:"windowKind"`
	WindowSizeMS int64      `json:"windowSizeMs"`
	Timezone     string     `json:"timezone"`
	LimitCount   int64      `json:"limitCount"`
	Mode         string     `json:"mode"`
	OwnerName    string     `json:"ownerName"`
	Usage        v5ThrUsage `json:"usage"`
}

type v5KeyGroupRef struct {
	ID        int64  `json:"id"`
	ModelName string `json:"modelName"`
}

type v5KeyView struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	KeyHint    string          `json:"keyHint"`
	Status     string          `json:"status"`
	ExpiresAt  *int64          `json:"expiresAt"`
	Groups     []v5KeyGroupRef `json:"groups"`
	Thresholds []v5ThrView     `json:"thresholds"`
	LastUsedAt *int64          `json:"lastUsedAt"`
	CreatedAt  int64           `json:"createdAt"`
}

func v5GetJSON(t *testing.T, g *gateway, path string, out any) {
	t.Helper()
	if r := g.api(http.MethodGet, path, nil, out); r.status != http.StatusOK {
		t.Fatalf("GET %s：status=%d body=%s", path, r.status, r.body)
	}
}

func v5KeyOf(t *testing.T, keys []v5KeyView, id int64) v5KeyView {
	t.Helper()
	for _, k := range keys {
		if k.ID == id {
			return k
		}
	}
	t.Fatalf("Key %d 不在列表里：%+v", id, keys)
	return v5KeyView{}
}

func v5CallDetails(t *testing.T, g *gateway) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, c := range g.calls("") {
		var detail map[string]any
		v5GetJSON(t, g, "/api/calls/"+c.RequestID, &detail)
		out[c.RequestID] = detail
	}
	return out
}

// TestV5DrillUpgradeSc712GatewayParity 按 SC-712 逐项核对一次合成工作区升级：
// 上游与模型组（名称/对外模型名/成员）、存量 Key（掩码、绑定组权限、有效/已停用/已吊销）、
// 未过期阈值窗口计数、历史调用记录逐字段不变；旧任务不展示不启动，旧数字编号不命中新工作台任务；
// 没有随包侧车时启用被拒（component_missing），不建专属 Key 与工作台目录。
func TestV5DrillUpgradeSc712GatewayParity(t *testing.T) {
	decoy := t.TempDir()
	marker := filepath.Join(decoy, "coworker.db")
	if err := os.WriteFile(marker, []byte("decoy"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COWORKER_STATE_DIR", decoy)

	dir := t.TempDir()
	port := freePort()
	g, err := startGateway(dir, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 升级前的网关数据：一个上游（两个模型）、两个模型组、三个 Key 与一条 5 小时 3 次的窗口阈值。
	var up struct {
		ID int64 `json:"id"`
	}
	upgradeCreate(t, g, "/api/upstreams", map[string]any{
		"name": "SC712-A", "baseUrl": fakeA.base, "protocol": "openai", "credential": "sk-sc712-upstream",
		"models": []string{modelFake, "other-model"},
	}, &up)
	var grp, otherGrp struct {
		ID int64 `json:"id"`
	}
	upgradeCreate(t, g, "/api/groups", map[string]any{"modelName": "upgrade-model", "members": []map[string]any{
		{"upstreamId": up.ID, "upstreamModel": modelFake, "weight": 1}}}, &grp)
	upgradeCreate(t, g, "/api/groups", map[string]any{"modelName": "other-model", "members": []map[string]any{
		{"upstreamId": up.ID, "upstreamModel": "other-model", "weight": 1}}}, &otherGrp)
	var live, dead, revoked upgradeKey
	upgradeCreate(t, g, "/api/keys", map[string]any{"name": "sc712-live", "groupIds": []int64{grp.ID}}, &live)
	upgradeCreate(t, g, "/api/keys", map[string]any{"name": "sc712-dead", "groupIds": []int64{grp.ID}}, &dead)
	upgradeCreate(t, g, "/api/keys", map[string]any{"name": "sc712-revoked", "groupIds": []int64{grp.ID}}, &revoked)
	upgradeCreate(t, g, "/api/thresholds", map[string]any{
		"ownerType": "issued_key", "ownerId": live.ID, "name": "sc712-window",
		"windowKind": "fixed", "windowSizeMs": 5 * 3600 * 1000, "limitCount": 3, "mode": "enforce",
	}, nil)
	if r := g.api(http.MethodPost, fmt.Sprintf("/api/keys/%d/disable", dead.ID), nil, nil); r.status >= 300 {
		t.Fatalf("停用 Key 失败：status=%d body=%s", r.status, r.body)
	}
	if r := g.api(http.MethodPost, fmt.Sprintf("/api/keys/%d/revoke", revoked.ID), nil, nil); r.status >= 300 {
		t.Fatalf("吊销 Key 失败：status=%d body=%s", r.status, r.body)
	}
	for i := 0; i < 2; i++ {
		if r := g.chat(live.Key, "upgrade-model", false); r.status != http.StatusOK {
			t.Fatalf("升级前的第 %d 次调用失败：status=%d body=%s", i+1, r.status, r.body)
		}
	}
	if r := g.chat(live.Key, "other-model", false); r.status != http.StatusForbidden {
		t.Fatalf("升级前绑定组以外的模型应 403，实际 %d：%s", r.status, r.body)
	}
	if r := g.chat(dead.Key, "upgrade-model", false); r.status != http.StatusUnauthorized {
		t.Fatalf("升级前已停用的 Key 应 401，实际 %d：%s", r.status, r.body)
	}
	if r := g.chat(revoked.Key, "upgrade-model", false); r.status != http.StatusUnauthorized {
		t.Fatalf("升级前已吊销的 Key 应 401，实际 %d：%s", r.status, r.body)
	}

	// 2. 记录升级前的网关数据。
	var upsBefore []v5UpCfg
	v5GetJSON(t, g, "/api/upstreams", &upsBefore)
	var groupsBefore []v5GroupCfg
	v5GetJSON(t, g, "/api/groups", &groupsBefore)
	var keysBefore []v5KeyView
	v5GetJSON(t, g, "/api/keys", &keysBefore)
	var thrBefore []v5ThrView
	v5GetJSON(t, g, fmt.Sprintf("/api/thresholds?ownerType=issued_key&ownerId=%d", live.ID), &thrBefore)
	if len(upsBefore) != 1 || len(groupsBefore) != 2 || len(keysBefore) != 3 || len(thrBefore) != 1 {
		t.Fatalf("升级前的对象数不对：up=%d groups=%d keys=%d thresholds=%d", len(upsBefore), len(groupsBefore), len(keysBefore), len(thrBefore))
	}
	if thrBefore[0].Usage.Used != 2 || thrBefore[0].Usage.Remaining != 1 || thrBefore[0].LimitCount != 3 ||
		thrBefore[0].WindowKind != "fixed" || thrBefore[0].WindowSizeMS != 5*3600*1000 {
		t.Fatalf("升级前阈值用量不对：%+v", thrBefore[0])
	}
	if thrBefore[0].Usage.ResetAt == nil || *thrBefore[0].Usage.ResetAt <= time.Now().UnixMilli() {
		t.Fatalf("测试前提：5 小时窗口应未过期，ResetAt=%v", thrBefore[0].Usage.ResetAt)
	}
	keyBefore := map[string]v5KeyView{}
	for _, k := range keysBefore {
		keyBefore[k.Name] = k
		switch k.Name {
		case "sc712-live":
			if k.Status != "active" || k.KeyHint == "" || len(k.Groups) != 1 || k.Groups[0].ID != grp.ID || k.Groups[0].ModelName != "upgrade-model" {
				t.Errorf("有效 Key 的掩码/状态/绑定组不对：%+v", k)
			}
			if k.KeyHint == live.Key {
				t.Error("Key 掩码不应是明文")
			}
		case "sc712-dead":
			if k.Status != "disabled" || len(k.Groups) != 1 || k.Groups[0].ID != grp.ID {
				t.Errorf("已停用 Key 的状态/绑定组不对：%+v", k)
			}
		case "sc712-revoked":
			if k.Status != "revoked" || len(k.Groups) != 1 || k.Groups[0].ID != grp.ID {
				t.Errorf("已吊销 Key 的状态/绑定组不对：%+v", k)
			}
		}
	}
	callsBefore := v5CallDetails(t, g)
	if len(callsBefore) < 5 {
		t.Fatalf("升级前调用记录太少：%d", len(callsBefore))
	}
	stopProcess(g.cmd)

	// 3. 在库里放三种旧任务状态（排队、运行中、等额度），记录升级前的状态摘要。
	ctx := context.Background()
	mk, err := tgwcrypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, dir, model.Real(), mk)
	if err != nil {
		t.Fatal(err)
	}
	var oldTaskIDs []int64
	for i, state := range []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskWaitingQuota} {
		task, err := st.CreateTask(ctx, &store.TaskInput{Cwd: dir, UserPrompt: fmt.Sprintf("SC712 旧任务 %d", i),
			FullPrompt: fmt.Sprintf("SC712 旧任务 %d", i), NoSpec: true})
		if err != nil {
			t.Fatalf("造旧任务失败：%v", err)
		}
		if _, err := st.DB().Exec(`UPDATE tasks SET state = ? WHERE id = ?`, state, task.ID); err != nil {
			t.Fatal(err)
		}
		oldTaskIDs = append(oldTaskIDs, task.ID)
	}
	st.Close()
	tasksBefore := upgradeTasksDigest(t, dir)

	// 4. 同一个数据目录、同一个端口重新启动（相当于升级到 v0.5 后启动）。
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+fmt.Sprint(port), 200*time.Millisecond); err == nil {
			c.Close()
			time.Sleep(100 * time.Millisecond)
			continue
		}
		break
	}
	g2, err := startGatewayExe("", dir, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	defer stopProcess(g2.cmd)
	time.Sleep(2 * time.Second) // 旧调度器若还在，这时早该动过旧任务了

	// 5. 旧任务零展示：旧任务接口整体 503 scheduler_unavailable；旧数字编号不命中新工作台任务。
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/tasks", nil},
		{http.MethodGet, "/api/tasks/7", nil},
		{http.MethodGet, fmt.Sprintf("/api/tasks/%d", oldTaskIDs[0]), nil},
		{http.MethodGet, "/api/tasks/cwds", nil},
		{http.MethodPost, "/api/tasks/7/pause", nil},
		{http.MethodGet, "/api/agents", nil},
	} {
		r := g2.api(c.method, c.path, c.body, nil)
		if r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "scheduler_unavailable" {
			t.Errorf("旧任务路径 %s %s 应 503 scheduler_unavailable，实际 %d：%s", c.method, c.path, r.status, r.body)
		}
	}
	// 旧数字编号 API 与未启用的新工作台接口：不返回任何任务。
	for _, c := range []struct {
		method, path string
		body         any
		status       int
		code         string
	}{
		{http.MethodGet, "/api/workbench/tasks", nil, http.StatusServiceUnavailable, "workbench_disabled"},
		{http.MethodGet, "/api/workbench/tasks/7", nil, http.StatusNotFound, "not_found"},
		{http.MethodGet, fmt.Sprintf("/api/workbench/tasks/%d", oldTaskIDs[0]), nil, http.StatusNotFound, "not_found"},
		{http.MethodGet, fmt.Sprintf("/api/workbench/tasks/ow-%d", oldTaskIDs[0]), nil, http.StatusServiceUnavailable, "workbench_disabled"},
		{http.MethodPost, "/api/workbench/plans", map[string]any{"kind": "instant", "instruction": "旧计划", "acceptance": "manual", "confirm": true}, http.StatusServiceUnavailable, "workbench_disabled"},
	} {
		r := g2.api(c.method, c.path, c.body, nil)
		if r.status != c.status || workbenchErrorCode(t, r.body) != c.code {
			t.Errorf("%s %s 应 %d %s，实际 %d：%s", c.method, c.path, c.status, c.code, r.status, r.body)
		}
	}

	// 6. 升级后、发起新调用之前：上游/模型组/Key/阈值/历史调用逐项与升级前相同。
	var upsAfter []v5UpCfg
	v5GetJSON(t, g2, "/api/upstreams", &upsAfter)
	if !reflect.DeepEqual(upsBefore, upsAfter) {
		t.Errorf("升级后上游配置变了：\n前 %+v\n后 %+v", upsBefore, upsAfter)
	}
	var groupsAfter []v5GroupCfg
	v5GetJSON(t, g2, "/api/groups", &groupsAfter)
	if !reflect.DeepEqual(groupsBefore, groupsAfter) {
		t.Errorf("升级后模型组（名称/对外模型名/成员）变了：\n前 %+v\n后 %+v", groupsBefore, groupsAfter)
	}
	var keysAfter []v5KeyView
	v5GetJSON(t, g2, "/api/keys", &keysAfter)
	// lastUsedAt 是使用时间戳（升级前那次调用的异步回写可能晚于快照），不属于掩码、状态、绑定组与窗口计数；
	// 其余字段必须逐项一致。
	withoutLastUsed := func(keys []v5KeyView) []v5KeyView {
		out := make([]v5KeyView, len(keys))
		for i, k := range keys {
			k.LastUsedAt = nil
			out[i] = k
		}
		return out
	}
	if !reflect.DeepEqual(withoutLastUsed(keysBefore), withoutLastUsed(keysAfter)) {
		t.Errorf("升级后 Key（掩码、状态、绑定组、阈值用量）变了：\n前 %+v\n后 %+v", keysBefore, keysAfter)
	}
	var thrAfter []v5ThrView
	v5GetJSON(t, g2, fmt.Sprintf("/api/thresholds?ownerType=issued_key&ownerId=%d", live.ID), &thrAfter)
	if !reflect.DeepEqual(thrBefore, thrAfter) {
		t.Errorf("升级后未到期的阈值窗口变了：\n前 %+v\n后 %+v", thrBefore, thrAfter)
	}
	callsAfter := v5CallDetails(t, g2)
	for id, before := range callsBefore {
		after, ok := callsAfter[id]
		if !ok {
			t.Errorf("升级前的调用记录 %s 不见了", id)
			continue
		}
		if !reflect.DeepEqual(before, after) {
			t.Errorf("升级前的调用记录 %s 字段变了：\n前 %v\n后 %v", id, before, after)
		}
	}

	// 7. 原 Key 照常可用，权限与状态不变；窗口计数跨升级保留：第 3 次通过，第 4 次仍被 429 拦下。
	if r := g2.chat(live.Key, "upgrade-model", false); r.status != http.StatusOK {
		t.Fatalf("升级后原有效 Key 调用失败：status=%d body=%s", r.status, r.body)
	}
	if r := g2.chat(live.Key, "other-model", false); r.status != http.StatusForbidden {
		t.Fatalf("升级后绑定组以外的模型应仍 403，实际 %d：%s", r.status, r.body)
	}
	if r := g2.chat(dead.Key, "upgrade-model", false); r.status != http.StatusUnauthorized {
		t.Fatalf("升级后已停用 Key 应仍 401，实际 %d：%s", r.status, r.body)
	}
	if r := g2.chat(revoked.Key, "upgrade-model", false); r.status != http.StatusUnauthorized {
		t.Fatalf("升级后已吊销 Key 应仍 401，实际 %d：%s", r.status, r.body)
	}
	if r := g2.chat(live.Key, "upgrade-model", false); r.status != http.StatusTooManyRequests {
		t.Fatalf("窗口用量应跨升级保留：第 4 次调用应 429，实际 %d %s", r.status, r.body)
	}
	var thrFinal []v5ThrView
	v5GetJSON(t, g2, fmt.Sprintf("/api/thresholds?ownerType=issued_key&ownerId=%d", live.ID), &thrFinal)
	if len(thrFinal) != 1 || thrFinal[0].Usage.Used != 3 || thrFinal[0].Usage.Remaining != 0 {
		t.Fatalf("第 4 次被拒后窗口计数应为 3/0，实际 %+v", thrFinal)
	}
	if !reflect.DeepEqual(thrFinal[0].Usage.ResetAt, thrBefore[0].Usage.ResetAt) ||
		!reflect.DeepEqual(thrFinal[0].Usage.WindowEnd, thrBefore[0].Usage.WindowEnd) {
		t.Errorf("窗口没有重置：升级前 resetAt=%v windowEnd=%v，之后 resetAt=%v windowEnd=%v",
			thrBefore[0].Usage.ResetAt, thrBefore[0].Usage.WindowEnd, thrFinal[0].Usage.ResetAt, thrFinal[0].Usage.WindowEnd)
	}
	// 历史调用仍逐字段不变，新调用已追加。
	callsLater := v5CallDetails(t, g2)
	for id, before := range callsBefore {
		if after := callsLater[id]; !reflect.DeepEqual(before, after) {
			t.Errorf("新调用之后旧调用记录 %s 被改动了：\n前 %v\n后 %v", id, before, after)
		}
	}
	if len(callsLater) < len(callsBefore)+4 {
		t.Errorf("升级后的新调用没有全部记入：前 %d，后 %d", len(callsBefore), len(callsLater))
	}
	// 模型组配置与 Key 掩码/绑定关系仍一致（Key 的窗口用量已变，单独比不含用量的字段）。
	var groupsLater []v5GroupCfg
	v5GetJSON(t, g2, "/api/groups", &groupsLater)
	if !reflect.DeepEqual(groupsBefore, groupsLater) {
		t.Errorf("新调用之后模型组配置变了：\n前 %+v\n后 %+v", groupsBefore, groupsLater)
	}
	var keysLater []v5KeyView
	v5GetJSON(t, g2, "/api/keys", &keysLater)
	for _, name := range []string{"sc712-live", "sc712-dead", "sc712-revoked"} {
		was, now := keyBefore[name], v5KeyOf(t, keysLater, keyBefore[name].ID)
		if was.KeyHint != now.KeyHint || was.Status != now.Status || !reflect.DeepEqual(was.Groups, now.Groups) || !reflect.DeepEqual(was.ExpiresAt, now.ExpiresAt) {
			t.Errorf("Key %s 的掩码/状态/绑定组变了：前 %+v 后 %+v", name, was, now)
		}
	}

	// 8. 没有随包侧车：启用被拒（409 component_missing），不建专属 Key、不建模型组映射、不建状态目录。
	r := g2.api(http.MethodPost, "/api/workbench/enable", map[string]any{"groupId": grp.ID, "confirm": true}, nil)
	if r.status != http.StatusConflict || workbenchErrorCode(t, r.body) != "component_missing" {
		t.Errorf("缺组件时启用应 409 component_missing，实际 %d：%s", r.status, r.body)
	}
	var wbStatus struct {
		State   string `json:"state"`
		Enabled bool   `json:"enabled"`
	}
	v5GetJSON(t, g2, "/api/workbench", &wbStatus)
	if wbStatus.Enabled {
		t.Errorf("缺组件启用失败后工作台不应标记为已启用：%+v", wbStatus)
	}
	var wbModels struct {
		Groups []any `json:"groups"`
	}
	v5GetJSON(t, g2, "/api/workbench/models", &wbModels)
	if len(wbModels.Groups) != 0 {
		t.Errorf("未启用时 /api/workbench/models 应没有组，实际 %+v", wbModels.Groups)
	}
	var keysEnd []v5KeyView
	v5GetJSON(t, g2, "/api/keys", &keysEnd)
	if len(keysEnd) != len(keysBefore) {
		t.Errorf("启用失败不应创建专属 Key：前 %d 个，后 %d 个", len(keysBefore), len(keysEnd))
	}
	if _, err := os.Stat(filepath.Join(dir, "workbench")); !os.IsNotExist(err) {
		t.Errorf("启用失败后不应创建工作台状态目录（err=%v）", err)
	}
	// 旧任务相关的表逐表一致：零启动、零写入、零移交。
	tasksAfter := upgradeTasksDigest(t, dir)
	for name, want := range tasksBefore {
		if tasksAfter[name] != want {
			t.Errorf("旧任务表 %s 被改动了：%s → %s", name, want, tasksAfter[name])
		}
	}
	data, err := os.ReadFile(marker)
	entries, _ := os.ReadDir(decoy)
	if err != nil || string(data) != "decoy" || len(entries) != 1 {
		t.Errorf("诱饵目录被读写过：内容 %q、条目 %d、err=%v", data, len(entries), err)
	}
	stopProcess(g2.cmd)
}

// TestV5DrillCLIOldNumericIDsRetired：真实 tgw.exe 子进程对旧数字编号（7、#7、/tasks/7 等）
// 以退出码 4 本地拒绝并提示退役，零网络请求（T742、T743、SC-712）。
func TestV5DrillCLIOldNumericIDsRetired(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	ctx := context.Background()
	cases := [][]string{
		{"show", "7"}, {"show", "#7"}, {"show", "/tasks/7"}, {"show", "#/tasks/7"}, {"show", "#/tasks/7?x=1"},
		{"cancel", "7"}, {"retry", "7"}, {"pause", "7"}, {"resume", "7"}, {"priority", "7", "high"},
		{"rework", "7", "--reason", "原因"}, {"budget", "7"}, {"acceptance", "7"},
	}
	for _, args := range cases {
		full := append([]string{"task"}, args...)
		full = append(full, "--url", srv.URL)
		code, _, errOut, _ := runTGWCLI(ctx, nil, full...)
		if code != 4 {
			t.Errorf("%v 应退出码 4，得到 %d（stderr=%s）", args, code, errOut)
		}
		if !strings.Contains(errOut, "退役") {
			t.Errorf("%v 应提示已退役：%s", args, errOut)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("旧数字编号必须在本地拒绝，不得发任何请求，实际发出 %d 次", hits.Load())
	}
}

// v5FakeSidecarMain 是 SC-712 启用/重启验证用的最小假侧车：只实现 TGW 需要的手续
// （/v1/health、/v1/capabilities、/internal/ready、外联设置）与任务接口（建计划即建任务、
// 列表与详情读回），任务存在 COWORKER_STATE_DIR/fake_tasks.json，重启后仍在。
const v5FakeSidecarMain = `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

type task struct {
	ID          string ` + "`json:\"id\"`" + `
	Title       string ` + "`json:\"title\"`" + `
	Instruction string ` + "`json:\"instruction\"`" + `
	State       string ` + "`json:\"state\"`" + `
	Priority    string ` + "`json:\"priority\"`" + `
	Executor    string ` + "`json:\"executor\"`" + `
	CreatedAt   int64  ` + "`json:\"createdAt\"`" + `
	UpdatedAt   int64  ` + "`json:\"updatedAt\"`" + `
	Version     int64  ` + "`json:\"version\"`" + `
}

var (
	mu        sync.Mutex
	tasksFile string
)

func load() []task {
	raw, err := os.ReadFile(tasksFile)
	if err != nil {
		return nil
	}
	var list []task
	_ = json.Unmarshal(raw, &list)
	return list
}

func save(list []task) {
	raw, _ := json.Marshal(list)
	_ = os.WriteFile(tasksFile, raw, 0o600)
}

func main() {
	host := "127.0.0.1"
	port := 0
	for i := 1; i+1 < len(os.Args); i++ {
		switch os.Args[i] {
		case "--host":
			host = os.Args[i+1]
		case "--port":
			fmt.Sscanf(os.Args[i+1], "%d", &port)
		}
	}
	token := os.Getenv("COWORKER_API_TOKEN")
	stateDir := os.Getenv("COWORKER_STATE_DIR")
	if stateDir == "" {
		stateDir = "."
	}
	_ = os.MkdirAll(stateDir, 0o700)
	tasksFile = filepath.Join(stateDir, "fake_tasks.json")
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); os.Exit(0) }()
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		writeJSON(w, 200, map[string]any{"mode": "desktop", "pid": os.Getpid()})
	})
	mux.HandleFunc("/internal/ready", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		writeJSON(w, 200, map[string]any{"version": "0.4.0-fake", "protocol": 1, "pid": os.Getpid()})
	})
	mux.HandleFunc("/internal/tgw/", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		list := load()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/internal/tgw/plans":
			var req struct {
				Confirm     bool   ` + "`json:\"confirm\"`" + `
				Instruction string ` + "`json:\"instruction\"`" + `
				Title       string ` + "`json:\"title\"`" + `
			}
			_ = json.Unmarshal(body, &req)
			if !req.Confirm {
				writeJSON(w, 400, map[string]any{"error": map[string]string{"code": "confirm_required", "message": "需要 confirm"}})
				return
			}
			id := fmt.Sprintf("ow-%d", len(list)+1)
			title := req.Title
			if title == "" {
				title = req.Instruction
			}
			if title == "" {
				title = "新任务"
			}
			list = append(list, task{ID: id, Title: title, Instruction: title, State: "queued", Priority: "medium", Executor: "openworker", CreatedAt: 1, UpdatedAt: 1, Version: 1})
			save(list)
			writeJSON(w, 201, map[string]any{"planId": "plan-" + id, "taskId": id})
		case r.Method == http.MethodGet && r.URL.Path == "/internal/tgw/tasks":
			writeJSON(w, 200, map[string]any{"items": list, "total": len(list), "page": 1, "pageSize": 50})
		case r.Method == http.MethodGet && len(r.URL.Path) > len("/internal/tgw/tasks/") && r.URL.Path[:len("/internal/tgw/tasks/")] == "/internal/tgw/tasks/":
			id := r.URL.Path[len("/internal/tgw/tasks/"):]
			for _, t := range list {
				if t.ID == id {
					writeJSON(w, 200, t)
					return
				}
			}
			writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "not_found", "message": "任务不存在"}})
		case r.Method == http.MethodGet && r.URL.Path == "/internal/tgw/settings":
			feats := []map[string]any{}
			for _, k := range []string{"auto_update", "telemetry", "cloud_account", "connectors", "remote_machines", "cloud_machines", "downloads", "web_search", "voice"} {
				feats = append(feats, map[string]any{"key": k, "title": k, "scope": map[string]string{"data": "d", "recipient": "r", "effect": "e"}, "enabled": false, "managed": k == "auto_update"})
			}
			writeJSON(w, 200, map[string]any{"version": 0, "features": feats})
		default:
			writeJSON(w, 200, map[string]any{"ok": true, "method": r.Method, "path": r.URL.Path})
		}
	})
	_ = http.ListenAndServe(fmt.Sprintf("%s:%d", host, port), mux)
}
`

func v5BuildFakeSidecar(t *testing.T, out string) {
	t.Helper()
	mod := filepath.Join(t.TempDir(), "fakesidecar")
	if err := os.MkdirAll(mod, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module fakesidecar\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod, "main.go"), []byte(v5FakeSidecarMain), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = mod
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建假侧车失败：%v\n%s", err, raw)
	}
}

func v5FileSHA(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func v5WaitWorkbenchReady(t *testing.T, g *gateway, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var st struct {
			State   string `json:"state"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if r := g.api(http.MethodGet, "/api/workbench", nil, &st); r.status == http.StatusOK && st.State == "ready" {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	var last map[string]any
	_ = g.api(http.MethodGet, "/api/workbench", nil, &last)
	t.Fatalf("%v 内工作台没有就绪：%v\n%s", timeout, last, g.log.String())
}

// TestV5DrillWorkbenchEnabledWithFakeSidecarKeepsNewTasks：用最小假侧车驱动真实的 TGW 进程核对
// 「启用后新任务才出现；停用再启用与重启后仍保留；旧数字编号不会命中新任务」（T741、T743、SC-712）。
// 假侧车不是真实 OpenWorker，只模拟工作台的任务读写与持久化；真实侧车的任务执行见阶段二、三演练。
func TestV5DrillWorkbenchEnabledWithFakeSidecarKeepsNewTasks(t *testing.T) {
	// 模拟便携版解包，程序旁有组件，数据目录旁没有组件。
	root := t.TempDir()
	pkgDir := filepath.Join(root, "workbench")
	exe := filepath.Join(root, filepath.Base(tgwBin))
	copyExecutable(t, tgwBin, exe)
	stateData := filepath.Join(root, "user", "data")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateData, 0o700); err != nil {
		t.Fatal(err)
	}
	sidecarExe := filepath.Join(pkgDir, "openworker-server.exe")
	v5BuildFakeSidecar(t, sidecarExe)
	manifest, _ := json.Marshal(map[string]any{
		"version": "0.5.0", "upstreamCommit": "fake-sidecar", "sidecarVersion": "0.4.0-fake",
		"patches": []any{},
		"sidecar": map[string]any{"digest": "fake", "files": map[string]string{"openworker-server.exe": v5FileSHA(t, sidecarExe)}},
	})
	if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 30 {
			if err := os.RemoveAll(root); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	})

	g, err := startGatewayExe(exe, stateData, "127.0.0.1", freePort())
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopProcess(g.cmd)
			stopped = true
		}
	}
	defer stop()

	var up struct {
		ID int64 `json:"id"`
	}
	upgradeCreate(t, g, "/api/upstreams", map[string]any{
		"name": "fake-wb-up", "baseUrl": fakeA.base, "protocol": "openai", "credential": "sk-fake-wb",
		"models": []string{modelFake},
	}, &up)
	var grp struct {
		ID int64 `json:"id"`
	}
	upgradeCreate(t, g, "/api/groups", map[string]any{"modelName": "fake-wb-model", "members": []map[string]any{
		{"upstreamId": up.ID, "upstreamModel": modelFake, "weight": 1}}}, &grp)
	var oldKey upgradeKey
	upgradeCreate(t, g, "/api/keys", map[string]any{"name": "fake-wb-old", "groupIds": []int64{grp.ID}}, &oldKey)

	// 启用前：新任务接口都是 workbench_disabled，旧数字编号不命中工作台任务。
	if r := g.api(http.MethodGet, "/api/workbench/tasks", nil, nil); r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "workbench_disabled" {
		t.Fatalf("启用前任务列表应 503 workbench_disabled，实际 %d：%s", r.status, r.body)
	}
	if r := g.api(http.MethodPost, "/api/workbench/plans", map[string]any{"kind": "instant", "instruction": "早于启用", "acceptance": "manual", "confirm": true}, nil); r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "workbench_disabled" {
		t.Fatalf("启用前创建计划应 503 workbench_disabled，实际 %d：%s", r.status, r.body)
	}
	if r := g.api(http.MethodGet, "/api/workbench/tasks/7", nil, nil); r.status != http.StatusNotFound || workbenchErrorCode(t, r.body) != "not_found" {
		t.Fatalf("旧数字编号 /api/workbench/tasks/7 应 404 not_found，实际 %d：%s", r.status, r.body)
	}

	// 启用工作台（真实接口创建专属 Key、拉起假侧车并完成就绪握手）。
	r := g.api(http.MethodPost, "/api/workbench/enable", map[string]any{"groupId": grp.ID, "confirm": true}, nil)
	if r.status != http.StatusCreated {
		t.Fatalf("首次启用应 201，实际 %d：%s", r.status, r.body)
	}
	v5WaitWorkbenchReady(t, g, 15*time.Second)
	var wb struct {
		State   string `json:"state"`
		Enabled bool   `json:"enabled"`
		Key     *struct {
			ID   int64  `json:"id"`
			Mask string `json:"mask"`
		} `json:"key"`
		Group *struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"group"`
	}
	v5GetJSON(t, g, "/api/workbench", &wb)
	if wb.State != "ready" || !wb.Enabled || wb.Key == nil || wb.Key.ID == 0 || wb.Key.Mask == "" || wb.Group == nil || wb.Group.ID != grp.ID {
		t.Fatalf("启用后的状态不对：%+v", wb)
	}
	wbKeyID := wb.Key.ID
	var models struct {
		Groups []struct {
			ID     int64    `json:"id"`
			Models []string `json:"models"`
		} `json:"groups"`
	}
	v5GetJSON(t, g, "/api/workbench/models", &models)
	if len(models.Groups) != 1 || models.Groups[0].ID != grp.ID {
		t.Fatalf("工作台模型清单应只有绑定组：%+v", models)
	}
	if r := g.api(http.MethodGet, "/api/workbench/tasks", nil, nil); r.status != http.StatusOK || !strings.Contains(string(r.body), `"total":0`) {
		t.Fatalf("启用后、建任务前应为空列表，实际 %d：%s", r.status, r.body)
	}

	// 通过看板接口创建即时计划（假侧车在同一请求里建任务 ow-1），新任务只在启用后出现。
	var plan struct {
		PlanID string `json:"planId"`
		TaskID string `json:"taskId"`
	}
	if r := g.api(http.MethodPost, "/api/workbench/plans", map[string]any{
		"kind": "instant", "instruction": "新任务", "acceptance": "manual", "confirm": true}, &plan); r.status != http.StatusCreated || plan.TaskID != "ow-1" {
		t.Fatalf("创建即时计划应 201 并返回 ow-1，实际 %d：%s", r.status, r.body)
	}
	var tasks struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
		Total int `json:"total"`
	}
	v5GetJSON(t, g, "/api/workbench/tasks", &tasks)
	if tasks.Total != 1 || len(tasks.Items) != 1 || tasks.Items[0].ID != "ow-1" || tasks.Items[0].Title != "新任务" {
		t.Fatalf("启用后应能看到新任务 ow-1：%+v", tasks)
	}
	var detail struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	v5GetJSON(t, g, "/api/workbench/tasks/ow-1", &detail)
	if detail.ID != "ow-1" {
		t.Fatalf("任务详情不对：%+v", detail)
	}
	// 旧数字编号仍不命中新任务：旧 /api/tasks/7 是退役语义，/api/workbench/tasks/7 是 404。
	if r := g.api(http.MethodGet, "/api/tasks/7", nil, nil); r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "scheduler_unavailable" {
		t.Errorf("旧 /api/tasks/7 应 503 scheduler_unavailable，实际 %d：%s", r.status, r.body)
	}
	if r := g.api(http.MethodGet, "/api/workbench/tasks/7", nil, nil); r.status != http.StatusNotFound || workbenchErrorCode(t, r.body) != "not_found" {
		t.Errorf("旧数字编号不能命中新任务：/api/workbench/tasks/7 应 404 not_found，实际 %d：%s", r.status, r.body)
	}

	// 命令行（真实 tgw.exe 子进程）看到同一个新任务；旧数字编号退出 4。
	ctx := context.Background()
	code, out, errOut, _ := runTGWCLI(ctx, nil, "task", "list", "--url", g.base)
	if code != 0 || !strings.Contains(out, "ow-1") || !strings.Contains(out, "新任务") {
		t.Errorf("task list 应列出 ow-1 与标题，得到 code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut, _ = runTGWCLI(ctx, nil, "task", "show", "ow-1", "--url", g.base)
	if code != 0 || !strings.Contains(out, "ow-1") || !strings.Contains(out, "新任务") {
		t.Errorf("task show ow-1 应退出 0 并显示任务，得到 code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, errOut, _ = runTGWCLI(ctx, nil, "task", "show", "7", "--url", g.base)
	if code != 4 || !strings.Contains(errOut, "退役") {
		t.Errorf("task show 7 应退出 4 并提示退役，得到 code=%d err=%q", code, errOut)
	}

	// 停用：任务接口不可读；再启用同一组复用专属 Key，新任务仍在。
	if r := g.api(http.MethodPost, "/api/workbench/disable", nil, nil); r.status != http.StatusAccepted {
		t.Fatalf("停用应 202，实际 %d：%s", r.status, r.body)
	}
	if r := g.api(http.MethodGet, "/api/workbench/tasks", nil, nil); r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "workbench_disabled" {
		t.Errorf("停用后任务列表应 503 workbench_disabled，实际 %d：%s", r.status, r.body)
	}
	if r := g.api(http.MethodPost, "/api/workbench/enable", map[string]any{"groupId": grp.ID, "confirm": true}, nil); r.status != http.StatusOK {
		t.Fatalf("同组再启用应 200（幂等复用专属 Key），实际 %d：%s", r.status, r.body)
	}
	v5WaitWorkbenchReady(t, g, 15*time.Second)
	var keys []v5KeyView
	v5GetJSON(t, g, "/api/keys", &keys)
	var wbKey *v5KeyView
	for i := range keys {
		if keys[i].ID == wbKeyID {
			wbKey = &keys[i]
		}
	}
	if wbKey == nil || wbKey.ID != wbKeyID || wbKey.Status != "active" || len(wbKey.Groups) != 1 || wbKey.Groups[0].ID != grp.ID {
		t.Errorf("停用再启用后应复用同一专属 Key 并保持绑定组：%+v（keys=%+v）", wbKey, keys)
	}
	var tasksAgain struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Total int `json:"total"`
	}
	v5GetJSON(t, g, "/api/workbench/tasks", &tasksAgain)
	if tasksAgain.Total != 1 || len(tasksAgain.Items) != 1 || tasksAgain.Items[0].ID != "ow-1" {
		t.Errorf("停用再启用后新任务应仍在：%+v", tasksAgain)
	}

	// 重启：同一数据目录、同一程序目录；已启用的工作台自动拉起侧车，新任务与专属 Key 引用仍保留。
	port := g.port
	stop()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if c, derr := net.DialTimeout("tcp", "127.0.0.1:"+fmt.Sprint(port), 200*time.Millisecond); derr != nil {
			break
		} else {
			c.Close()
		}
	}
	g2, err := startGatewayExe(exe, stateData, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	g = g2
	stopped = false
	v5WaitWorkbenchReady(t, g2, 15*time.Second)
	v5GetJSON(t, g2, "/api/workbench/tasks", &tasksAgain)
	if tasksAgain.Total != 1 || len(tasksAgain.Items) != 1 || tasksAgain.Items[0].ID != "ow-1" {
		t.Errorf("重启后新任务应仍在：%+v", tasksAgain)
	}
	var wbAfter struct {
		Enabled bool `json:"enabled"`
		Key     *struct {
			ID int64 `json:"id"`
		} `json:"key"`
	}
	v5GetJSON(t, g2, "/api/workbench", &wbAfter)
	if !wbAfter.Enabled || wbAfter.Key == nil || wbAfter.Key.ID != wbKeyID {
		t.Errorf("重启后启用状态与专属 Key 应保留：%+v（原 key=%d）", wbAfter, wbKeyID)
	}
	code, out, errOut, _ = runTGWCLI(ctx, nil, "task", "list", "--url", g2.base)
	if code != 0 || !strings.Contains(out, "ow-1") {
		t.Errorf("重启后 task list 仍应列出 ow-1，得到 code=%d out=%q err=%q", code, out, errOut)
	}
	if r := g2.api(http.MethodGet, "/api/tasks/7", nil, nil); r.status != http.StatusServiceUnavailable || workbenchErrorCode(t, r.body) != "scheduler_unavailable" {
		t.Errorf("重启后旧 /api/tasks/7 仍应 503 scheduler_unavailable，实际 %d：%s", r.status, r.body)
	}
	if r := g2.api(http.MethodGet, "/api/workbench/tasks/7", nil, nil); r.status != http.StatusNotFound || workbenchErrorCode(t, r.body) != "not_found" {
		t.Errorf("重启后 /api/workbench/tasks/7 仍应 404 not_found，实际 %d：%s", r.status, r.body)
	}
	// 原网关调用仍走绑定组（升级/启用不改变原有 Key 的权限）。
	if r := g2.chat(oldKey.Key, "fake-wb-model", false); r.status != http.StatusOK {
		t.Errorf("启用工作台后原网关 Key 调用失败：status=%d body=%s", r.status, r.body)
	}
	stop()
}

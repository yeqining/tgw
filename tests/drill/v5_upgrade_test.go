package drill

// T703（008，FR-719）：升级只沿用 Token 网关数据。主程序不再装配旧调度器、恢复与清扫——
// 带存量 Key、未到期窗口、历史调用与残留任务的旧工作区启动后，旧任务零启动、零写入，原 Key 与阈值窗口照旧可用；
// 空工作区启动时不建工作台目录，也不读写别的目录。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
	"tgw/internal/store"
)

type upgradeKey struct {
	ID     int64  `json:"id"`
	Key    string `json:"key"`
	Hint   string `json:"keyHint"`
	Status string `json:"status"`
}

func upgradeCreate(t *testing.T, g *gateway, path string, body any, out any) {
	t.Helper()
	if r := g.api(http.MethodPost, path, body, out); r.status >= 300 {
		t.Fatalf("POST %s 失败：status=%d body=%s", path, r.status, r.body)
	}
}

// upgradeTasksDigest 给旧任务相关的表逐行取摘要。升级前后必须逐表一致：旧任务零写入。
func upgradeTasksDigest(t *testing.T, dir string) map[string]string {
	t.Helper()
	ctx := context.Background()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, dir, model.Real(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	db := st.DB()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'
		AND (name LIKE 'task%' OR name LIKE 'worker%' OR name IN ('acceptance_history', 'agent_profiles', 'agent_tiers'))
		ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	if len(tables) < 15 {
		t.Fatalf("旧任务相关的表只找到 %d 张：%v", len(tables), tables)
	}
	out := map[string]string{}
	for _, name := range tables {
		r, err := db.Query(`SELECT * FROM "` + name + `" ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := r.Columns()
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		n := 0
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for _, v := range vals {
				fmt.Fprintf(h, "%v|", v)
			}
			h.Write([]byte("\n"))
			n++
		}
		r.Close()
		out[name] = fmt.Sprintf("%d:%s", n, hex.EncodeToString(h.Sum(nil))[:16])
	}
	return out
}

func upgradeCallIDs(t *testing.T, g *gateway, keyID int64) map[string]bool {
	t.Helper()
	var page struct {
		Items []struct {
			ID        int64  `json:"id"`
			RequestID string `json:"requestId"`
		} `json:"items"`
		Total int `json:"total"`
	}
	r := g.api(http.MethodGet, fmt.Sprintf("/api/calls?keyId=%d&pageSize=100", keyID), nil, &page)
	if r.status != http.StatusOK {
		t.Fatalf("读取调用记录失败：status=%d body=%s", r.status, r.body)
	}
	out := map[string]bool{}
	for _, c := range page.Items {
		out[c.RequestID] = true
	}
	return out
}

func TestV5DrillUpgradeKeepsGatewayDataOnly(t *testing.T) {
	// 诱饵：另一个目录里的 OpenWorker 状态与旁边的文件夹。未启用工作台时主程序不读也不写它们。
	decoy := t.TempDir()
	marker := filepath.Join(decoy, "coworker.db")
	if err := os.WriteFile(marker, []byte("decoy"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COWORKER_STATE_DIR", decoy)

	// 1. 用真实接口造出旧工作区的网关数据：上游、组、两个 Key、一条 5 小时 3 次的窗口阈值、两次调用。
	dir := t.TempDir()
	port := freePort()
	g, err := startGateway(dir, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	var up struct {
		ID int64 `json:"id"`
	}
	upgradeCreate(t, g, "/api/upstreams", map[string]any{
		"name": "A", "baseUrl": fakeA.base, "protocol": "openai", "credential": "sk-upgrade-a", "models": []string{modelFake}}, &up)
	var grp struct {
		ID int64 `json:"id"`
	}
	upgradeCreate(t, g, "/api/groups", map[string]any{"modelName": "upgrade-model", "members": []map[string]any{
		{"upstreamId": up.ID, "upstreamModel": modelFake, "weight": 1}}}, &grp)
	var live, dead upgradeKey
	upgradeCreate(t, g, "/api/keys", map[string]any{"name": "upgrade-live", "groupIds": []int64{grp.ID}}, &live)
	upgradeCreate(t, g, "/api/keys", map[string]any{"name": "upgrade-dead", "groupIds": []int64{grp.ID}}, &dead)
	upgradeCreate(t, g, "/api/thresholds", map[string]any{"ownerType": "issued_key", "ownerId": live.ID, "name": "窗口",
		"windowKind": "fixed", "windowSizeMs": 5 * 3600 * 1000, "limitCount": 3, "mode": "enforce"}, nil)
	if r := g.api(http.MethodPost, fmt.Sprintf("/api/keys/%d/disable", dead.ID), nil, nil); r.status >= 300 {
		t.Fatalf("停用 Key 失败：status=%d body=%s", r.status, r.body)
	}
	for i := 0; i < 2; i++ {
		if r := g.chat(live.Key, "upgrade-model", false); r.status != http.StatusOK {
			t.Fatalf("升级前的第 %d 次调用失败：status=%d body=%s", i+1, r.status, r.body)
		}
	}
	deadBefore := g.chat(dead.Key, "upgrade-model", false).status
	if deadBefore == http.StatusOK {
		t.Fatal("已停用的 Key 在升级前竟然能调用")
	}
	keysBefore := []upgradeKey{} // GET /api/keys 直接返回数组
	if r := g.api(http.MethodGet, "/api/keys", nil, &keysBefore); r.status != http.StatusOK || len(keysBefore) != 2 {
		t.Fatalf("升级前读取 Key 失败：status=%d body=%s", r.status, r.body)
	}
	oldCalls := upgradeCallIDs(t, g, live.ID)
	stopProcess(g.cmd)

	// 2. 留在库里的旧任务：排队、运行中、等额度三种状态，都是旧调度器启动时会去动的那种。
	ctx := context.Background()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, dir, model.Real(), key)
	if err != nil {
		t.Fatal(err)
	}
	for i, state := range []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskWaitingQuota} {
		task, err := st.CreateTask(ctx, &store.TaskInput{Cwd: dir, UserPrompt: fmt.Sprintf("旧任务 %d", i),
			FullPrompt: fmt.Sprintf("旧任务 %d", i), NoSpec: true})
		if err != nil {
			t.Fatalf("造旧任务失败：%v", err)
		}
		if _, err := st.DB().Exec(`UPDATE tasks SET state = ? WHERE id = ?`, state, task.ID); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	before := upgradeTasksDigest(t, dir)

	// 3. 相当于升级后启动：同一个数据目录、同一个端口。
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
	time.Sleep(3 * time.Second) // 旧调度器若还在，第一轮调度早该动过这些任务了

	// 旧任务接口整体停用，不展示旧任务。
	r := g2.api(http.MethodGet, "/api/tasks", nil, nil)
	if r.status != http.StatusServiceUnavailable {
		t.Fatalf("GET /api/tasks 应返回 503，实际 %d %s", r.status, r.body)
	}
	// 原 Key 照常可用；未到期的窗口用量没有被重置：第 3 次通过，第 4 次被窗口拦下。
	if r := g2.chat(live.Key, "upgrade-model", false); r.status != http.StatusOK {
		t.Fatalf("升级后原 Key 调用失败：status=%d body=%s", r.status, r.body)
	}
	if r := g2.chat(live.Key, "upgrade-model", false); r.status != http.StatusTooManyRequests {
		t.Fatalf("窗口用量应跨升级保留：第 4 次调用应返回 429，实际 %d %s", r.status, r.body)
	}
	if got := g2.chat(dead.Key, "upgrade-model", false).status; got != deadBefore {
		t.Fatalf("已停用 Key 的拒绝状态变了：升级前 %d，升级后 %d", deadBefore, got)
	}
	keys := []upgradeKey{} // GET /api/keys 直接返回数组
	if r := g2.api(http.MethodGet, "/api/keys", nil, &keys); r.status != http.StatusOK || len(keys) != 2 {
		t.Fatalf("读取 Key 失败：status=%d body=%s", r.status, r.body)
	}
	if !reflect.DeepEqual(keys, keysBefore) {
		t.Errorf("Key 的编号、掩码或状态变了：升级前 %+v，升级后 %+v", keysBefore, keys)
	}
	// 历史调用仍在：升级前的两条记录还在，之后又多了新的。
	newCalls := upgradeCallIDs(t, g2, live.ID)
	for id := range oldCalls {
		if !newCalls[id] {
			t.Errorf("升级前的调用 %s 在调用记录里找不到了", id)
		}
	}
	if len(newCalls) < len(oldCalls)+1 {
		t.Errorf("升级后的新调用没有记进调用记录：升级前 %d 条，升级后 %d 条", len(oldCalls), len(newCalls))
	}
	stopProcess(g2.cmd)

	// 旧任务相关的表逐表一致：零启动、零写入。
	after := upgradeTasksDigest(t, dir)
	for name, want := range before {
		if after[name] != want {
			t.Errorf("表 %s 在启动后被改动了：%s → %s", name, want, after[name])
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "workbench")); !os.IsNotExist(err) {
		t.Errorf("启用工作台之前不应创建工作台状态目录（err=%v）", err)
	}

	// 4. 空工作区：正常启动，不建工作台目录。
	empty := t.TempDir()
	g3, err := startGateway(empty, "127.0.0.1", freePort())
	if err != nil {
		t.Fatal(err)
	}
	defer stopProcess(g3.cmd)
	if r := g3.api(http.MethodGet, "/api/health", nil, nil); r.status != http.StatusOK {
		t.Fatalf("空工作区的网关不可用：status=%d", r.status)
	}
	if _, err := os.Stat(filepath.Join(empty, "workbench")); !os.IsNotExist(err) {
		t.Errorf("空工作区启动后不应创建工作台状态目录（err=%v）", err)
	}
	// 诱饵目录原样：内容没变，也没有多出文件。
	data, err := os.ReadFile(marker)
	entries, _ := os.ReadDir(decoy)
	if err != nil || string(data) != "decoy" || len(entries) != 1 {
		t.Errorf("诱饵目录被读写过：内容 %q、条目 %d、err=%v", data, len(entries), err)
	}
}

package admin

// T712（008）：工作台启用、停用、重试与专属 Key；GET /api/workbench 与 /api/workbench/models。
// 用真实存储 + 假侧车（admin 测试程序自己的副本，见 TestHelperWorkbenchSidecar）核对：
// 未确认 / 缺组件 / 组不存在或空、首次启用 201、重复启用幂等、停用后再启用复用 Key、换组被拒、
// 密钥不明文入库、侧车环境里的专属 Key 与模型清单、已启用时重新装配后自动拉起，以及 T721/T724 的守卫接线。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/health"
	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/threshold"
	"tgw/internal/workbench"
)

// adminFakeSidecarVersion 是假侧车 /internal/ready 报告的构建版本（写进测试包的 manifest。
const adminFakeSidecarVersion = "0.4.0-test"

// TestHelperWorkbenchSidecar 作为假侧车运行：测试程序被复制成 openworker-server.exe，带
// -test.run=^TestHelperWorkbenchSidecar$ 与 TGW_ADMIN_TEST_SIDECAR=1 启动。它按上游侧车的方式提供
// /v1/health、/v1/capabilities 与受保护的 /internal/ready，并把收到的专属 Key、模型清单与网关地址
// 写到 TGW_ADMIN_TEST_ENV_FILE，供用例核对注入侧车环境的值。
func TestHelperWorkbenchSidecar(t *testing.T) {
	if os.Getenv("TGW_ADMIN_TEST_SIDECAR") != "1" {
		t.Skip("只在作为假侧车的子进程里运行")
	}
	os.Exit(adminHelperSidecar())
}

func adminHelperSidecar() int {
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
	token := os.Getenv("COWORKER_API_TOKEN")
	if token == "" || port == "" {
		fmt.Fprintln(os.Stderr, "fake admin sidecar: missing --port or COWORKER_API_TOKEN")
		return 2
	}
	if out := os.Getenv("TGW_ADMIN_TEST_ENV_FILE"); out != "" {
		raw, _ := json.Marshal(map[string]string{
			"key":         os.Getenv("TGW_WORKBENCH_KEY"),
			"models":      os.Getenv("TGW_WORKBENCH_MODELS"),
			"model":       os.Getenv("TGW_WORKBENCH_MODEL"),
			"gateway":     os.Getenv("TGW_GATEWAY_BASE_URL"),
			"internalUrl": os.Getenv("TGW_WORKBENCH_INTERNAL_URL"),
			"stateDir":    os.Getenv("COWORKER_STATE_DIR"),
			"stateLock":   os.Getenv("COWORKER_STATE_LOCK"),
			"pid":         strconv.Itoa(os.Getpid()),
		})
		_ = os.WriteFile(out, raw, 0o600)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "desktop", "pid": os.Getpid()})
	})
	mux.HandleFunc("/internal/ready", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": adminFakeSidecarVersion, "protocol": 1, "pid": os.Getpid(),
		})
	})
	// 任务类接口转发（T721、T724）：记下方法、完整地址与正文并回显；带 ow-conflict 的任务返回 409。
	mux.HandleFunc("/internal/tgw/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-OpenWorker-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		logRequest := func() {
			if p := os.Getenv("TGW_ADMIN_TEST_REQUESTS_FILE"); p != "" {
				if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
					line, _ := json.Marshal(map[string]string{"method": r.Method, "uri": r.URL.RequestURI(), "body": string(body)})
					_, _ = f.Write(append(line, '\n'))
					_ = f.Close()
				}
			}
		}
		// T733：规范生成/修订由侧车建即时任务；返回 ow-spec-* 任务号，任务详情读状态文件。
		if r.Method == http.MethodPost && r.URL.Path == "/internal/tgw/plans" {
			var pb struct {
				Title     string `json:"title"`
				RequestID string `json:"requestId"`
			}
			_ = json.Unmarshal(body, &pb)
			if strings.HasPrefix(pb.Title, "生成规范：") || strings.HasPrefix(pb.Title, "修订规范：") {
				logRequest()
				taskID := "ow-spec-1"
				if strings.Contains(pb.RequestID, "-rev-") {
					taskID = "ow-spec-2"
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"planId": "plan-" + taskID, "taskId": taskID})
				return
			}
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/internal/tgw/tasks/ow-spec-") {
			if p := os.Getenv("TGW_ADMIN_TEST_SPEC_STATE_FILE"); p != "" {
				if raw, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					_, _ = w.Write(raw)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(`{"id":"ow-spec-1","state":"running"}`))
			return
		}
		// T734：草稿批量派发；默认按 drafts[].draftId 返回 ow-<draftId>，控制文件可注入失败状态。
		if r.Method == http.MethodPost && r.URL.Path == "/internal/tgw/drafts/dispatch" {
			logRequest()
			if p := os.Getenv("TGW_ADMIN_TEST_DISPATCH_FILE"); p != "" {
				if raw, err := os.ReadFile(p); err == nil {
					var ctl struct {
						Status int             `json:"status"`
						Body   json.RawMessage `json:"body"`
					}
					if json.Unmarshal(raw, &ctl) == nil && ctl.Status >= 400 {
						w.Header().Set("Content-Type", "application/json; charset=utf-8")
						w.WriteHeader(ctl.Status)
						if len(ctl.Body) > 0 {
							_, _ = w.Write(ctl.Body)
						} else {
							_, _ = w.Write([]byte(`{"error":{"code":"not_wired","message":"批量派发还没有接通"}}`))
						}
						return
					}
				}
			}
			var db struct {
				Drafts []struct {
					DraftID string `json:"draftId"`
				} `json:"drafts"`
			}
			_ = json.Unmarshal(body, &db)
			items := make([]map[string]string, 0, len(db.Drafts))
			for _, d := range db.Drafts {
				items = append(items, map[string]string{"draftId": d.DraftID, "taskId": "ow-" + d.DraftID})
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
			return
		}
		if strings.Contains(r.URL.Path, "ow-conflict") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"version_conflict","message":"假侧车：版本冲突"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"method": r.Method, "uri": r.URL.RequestURI(), "body": string(body)})
	})
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return 4
	}
	_ = http.Serve(ln, mux)
	return 0
}

// writeFakeWorkbenchPackage 造一个侧车包目录：可执行文件是 admin 测试程序自己的副本，manifest.json 记着它的摘要。
func writeFakeWorkbenchPackage(t *testing.T, dir, version string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := workbench.SidecarExe
	if runtime.GOOS != "windows" {
		name = "openworker-server"
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sum, err := copyFileSum(self, filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	mf := workbench.PackageManifest{Version: version, UpstreamCommit: "test-commit", SidecarVersion: adminFakeSidecarVersion,
		Sidecar: &workbench.Tree{Digest: "test", Files: map[string]string{name: sum}}}
	raw, err := json.Marshal(mf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, workbench.ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyFileSum(src, dst string) (string, error) {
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

type workbenchTestEnv struct {
	t        *testing.T
	api      *API
	st       *store.Store
	clock    *model.Fake
	pkgDir   string
	stateDir string
	groupID  int64 // 主组：对外模型名 gw-a、备注「主组」
	group2ID int64 // 备用组：对外模型名 gw-b、无备注
	m        *workbench.Manager
	envFile  string
}

func newWorkbenchTestEnv(t *testing.T) *workbenchTestEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	up, err := st.CreateUpstream(ctx, store.UpstreamInput{
		Name: "up", BaseURL: "http://127.0.0.1:1", Protocol: model.ProtocolOpenAI, Credential: "sk-up-test",
		HasCredential: true, Models: []string{"up-model-a", "up-model-b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	g1, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "gw-a", Note: "主组",
		Members: []model.GroupMember{{UpstreamID: up.ID, UpstreamModel: "up-model-a", Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	g2, err := st.CreateGroup(ctx, store.GroupInput{ModelName: "gw-b",
		Members: []model.GroupMember{{UpstreamID: up.ID, UpstreamModel: "up-model-b", Weight: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	e := &workbenchTestEnv{t: t, st: st, clock: clock, pkgDir: filepath.Join(t.TempDir(), "workbench"),
		stateDir: filepath.Join(dir, "state"), groupID: g1.ID, group2ID: g2.ID}
	writeFakeWorkbenchPackage(t, e.pkgDir, "0.4.0-test")
	holder := &model.Holder{}
	hm := health.New(clock, holder.Load, st)
	t.Cleanup(func() { hm.Drain(); hm.Close() })
	e.api = New(st, holder, hm, threshold.New(st, clock), clock)
	e.api.Version = "0.4.0-test"
	e.attach(filepath.Join(t.TempDir(), "sidecar-env.json"))
	return e
}

// attach 按 cmd/tgw 的装配方式建一个 Manager（Key 与 Models 回调读 TGW 库），挂到接口上并记下环境文件路径。
func (e *workbenchTestEnv) attach(envFile string) *workbench.Manager {
	e.t.Helper()
	ctx := context.Background()
	m := workbench.New(workbench.Options{
		Version:    "0.4.0-test",
		PackageDir: e.pkgDir,
		StateDir:   e.stateDir,
		BaseURL:    func() string { return "http://127.0.0.1:18787" },
		Key:        func() (string, error) { return e.st.WorkbenchKey(ctx) },
		Models: func() ([]string, string, error) {
			names, err := e.st.WorkbenchModelNames(ctx)
			if err != nil {
				return nil, "", err
			}
			if len(names) == 0 {
				return nil, "", nil
			}
			return names, names[0], nil
		},
		ReadyTimeout: 10 * time.Second,
		SidecarArgs: func(port int) []string {
			return []string{"-test.run=^TestHelperWorkbenchSidecar$", "--", "--host", "127.0.0.1", "--port", strconv.Itoa(port)}
		},
		ExtraEnv: []string{"TGW_ADMIN_TEST_SIDECAR=1", "TGW_ADMIN_TEST_ENV_FILE=" + envFile},
	})
	e.t.Cleanup(m.Stop)
	e.m, e.envFile = m, envFile
	e.api.Workbench = m
	return m
}

func (e *workbenchTestEnv) do(method, path, body string, session bool) *httptest.ResponseRecorder {
	var headers map[string]string
	if session {
		headers = map[string]string{"X-TGW-Session": e.api.guard.token}
	}
	return workbenchDo(e.api.Handler(), method, "http://127.0.0.1:8787"+path, body, headers)
}

func (e *workbenchTestEnv) enableBody(groupID int64) string {
	return fmt.Sprintf(`{"groupId":%d,"confirm":true}`, groupID)
}

// readEnv 读假侧车写下的环境快照。
func (e *workbenchTestEnv) readEnv(envFile string) map[string]string {
	e.t.Helper()
	raw, err := os.ReadFile(envFile)
	if err != nil {
		e.t.Fatalf("读不到假侧车写下的环境快照：%v", err)
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatalf("环境快照不是合法 JSON：%v", err)
	}
	return out
}

func decodeWorkbenchStatus(t *testing.T, rw *httptest.ResponseRecorder) workbenchStatusResponse {
	t.Helper()
	if rw.Code != http.StatusOK {
		t.Fatalf("GET /api/workbench 应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}
	var out workbenchStatusResponse
	if err := json.Unmarshal(rw.Body.Bytes(), &out); err != nil {
		t.Fatalf("状态应答不是合法 JSON：%v（%s）", err, rw.Body.String())
	}
	return out
}

// assertNoPlaintextInDB 确认专属 Key 的明文没有出现在 TGW 库的任何列里：issued_keys 只有指纹与掩码，
// workbench_state 只有掩码与密文；密文能用主密钥解回同一个明文。
func assertNoPlaintextInDB(t *testing.T, st *store.Store, plaintext string) {
	t.Helper()
	ctx := context.Background()
	rows, err := st.DB().QueryContext(ctx, `SELECT key_mask, hex(key_ct), hex(key_nonce) FROM workbench_state`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := 0
	for rows.Next() {
		var mask, ct, nonce string
		if err := rows.Scan(&mask, &ct, &nonce); err != nil {
			t.Fatal(err)
		}
		found++
		for _, col := range []string{mask, ct, nonce} {
			if strings.Contains(col, plaintext) {
				t.Fatalf("workbench_state 的某一列包含专属 Key 明文")
			}
		}
		if mask != crypto.Hint(plaintext) || mask == plaintext {
			t.Fatalf("workbench_state 的掩码不对：%q", mask)
		}
		if len(ct) == 0 || len(nonce) == 0 {
			t.Fatal("workbench_state 缺少密文或随机数")
		}
	}
	if err := rows.Err(); err != nil || found != 1 {
		t.Fatalf("workbench_state 应正好一行，实际 %d（%v）", found, err)
	}
	rows2, err := st.DB().QueryContext(ctx, `SELECT name, key_hint, hex(key_hash) FROM issued_keys`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows2.Close()
	keys := 0
	for rows2.Next() {
		var name, hint, hash string
		if err := rows2.Scan(&name, &hint, &hash); err != nil {
			t.Fatal(err)
		}
		keys++
		for _, col := range []string{name, hint, hash} {
			if strings.Contains(col, plaintext) {
				t.Fatalf("issued_keys 的某一列包含专属 Key 明文")
			}
		}
	}
	if err := rows2.Err(); err != nil || keys == 0 {
		t.Fatalf("issued_keys 应有工作台专属 Key，实际 %d（%v）", keys, err)
	}
	got, err := st.WorkbenchKey(ctx)
	if err != nil || got != plaintext {
		t.Fatalf("库里加密保存的专属 Key 应能解回同一个明文：err=%v 相等=%v", err, got == plaintext)
	}
}

func TestWorkbenchEnableDisableReenableAndModels(t *testing.T) {
	e := newWorkbenchTestEnv(t)
	ctx := context.Background()

	// 未启用：enabled=false，key 与 group 省略；models 的组列表为空数组。
	st0 := decodeWorkbenchStatus(t, e.do(http.MethodGet, "/api/workbench", "", false))
	if st0.Enabled || st0.Key != nil || st0.Group != nil || st0.State != "stopped" {
		t.Fatalf("未启用时状态不对：%+v", st0)
	}
	if strings.Contains(e.do(http.MethodGet, "/api/workbench", "", false).Body.String(), `"key"`) {
		t.Fatal("未启用时状态应答不应带 key 字段")
	}
	rw := e.do(http.MethodGet, "/api/workbench/models", "", false)
	var modelsResp struct {
		Groups []workbenchModelGroup `json:"groups"`
	}
	if rw.Code != http.StatusOK || json.Unmarshal(rw.Body.Bytes(), &modelsResp) != nil ||
		!strings.Contains(rw.Body.String(), `"groups":[]`) {
		t.Fatalf("未启用时 models 应是空数组：%d %s", rw.Code, rw.Body.String())
	}

	// 未确认 → 400 confirm_required。
	rw = e.do(http.MethodPost, "/api/workbench/enable", fmt.Sprintf(`{"groupId":%d}`, e.groupID), true)
	if rw.Code != http.StatusBadRequest || workbenchCode(t, rw) != "confirm_required" {
		t.Fatalf("未确认应 400 confirm_required，实际 %d：%s", rw.Code, rw.Body.String())
	}
	// 组不存在 → 404 not_found。
	rw = e.do(http.MethodPost, "/api/workbench/enable", `{"groupId":9999,"confirm":true}`, true)
	if rw.Code != http.StatusNotFound || workbenchCode(t, rw) != "not_found" {
		t.Fatalf("组不存在应 404 not_found，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if keys, _ := e.st.ListKeys(ctx); len(keys) != 0 {
		t.Fatalf("校验失败不应创建 Key，实际 %d 个", len(keys))
	}

	// 首次启用 → 201 {enabled:true}，拉起假侧车并注入专属 Key 与模型清单。
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.groupID), true)
	if rw.Code != http.StatusCreated || !strings.Contains(rw.Body.String(), `"enabled":true`) {
		t.Fatalf("首次启用应 201 {enabled:true}，实际 %d：%s", rw.Code, rw.Body.String())
	}
	st1 := decodeWorkbenchStatus(t, e.do(http.MethodGet, "/api/workbench", "", false))
	if !st1.Enabled || st1.State != "ready" || st1.Key == nil || st1.Key.ID == 0 || st1.Group == nil ||
		st1.Group.ID != e.groupID || st1.Group.Name != "gw-a" || !st1.Components.OK {
		t.Fatalf("启用后状态不对：%+v", st1)
	}
	plaintext, err := e.st.WorkbenchKey(ctx)
	if err != nil || plaintext == "" {
		t.Fatalf("启用后应能从库里解出专属 Key：%v", err)
	}
	if st1.Key.Mask != crypto.Hint(plaintext) {
		t.Fatalf("状态里的掩码应是 %q，实际 %q", crypto.Hint(plaintext), st1.Key.Mask)
	}
	k, err := e.st.GetKey(ctx, st1.Key.ID)
	if err != nil || k.Name != workbench.KeyName || len(k.GroupIDs) != 1 || k.GroupIDs[0] != e.groupID ||
		k.Status != model.KeyActive || k.KeyHint != crypto.Hint(plaintext) {
		t.Fatalf("专属对外 Key 不对：%+v（%v）", k, err)
	}
	if e.api.Snap.Load().Keys[k.ID] == nil {
		t.Fatal("创建专属 Key 后应刷新快照，让网关认识它")
	}
	assertNoPlaintextInDB(t, e.st, plaintext)
	env := e.readEnv(e.envFile)
	if env["key"] != plaintext || env["models"] != "gw-a" || env["model"] != "gw-a" ||
		env["gateway"] != "http://127.0.0.1:18787/v1" || env["internalUrl"] != "http://127.0.0.1:18787" ||
		env["stateLock"] != "strict" {
		t.Fatalf("注入侧车的环境不对：%+v", maskEnv(env))
	}

	// GET /api/workbench/models：专属 Key 所在授权组与对外模型名；组名取备注。
	rw = e.do(http.MethodGet, "/api/workbench/models", "", false)
	modelsResp = struct {
		Groups []workbenchModelGroup `json:"groups"`
	}{}
	if rw.Code != http.StatusOK || json.Unmarshal(rw.Body.Bytes(), &modelsResp) != nil || len(modelsResp.Groups) != 1 {
		t.Fatalf("models 应返回一个授权组：%d %s", rw.Code, rw.Body.String())
	}
	g := modelsResp.Groups[0]
	if g.ID != e.groupID || g.Name != "gw-a" || len(g.Models) != 1 || g.Models[0] != "gw-a" {
		t.Fatalf("models 的授权组不对：%+v", g)
	}
	// 组的对外模型名改了，下次读取即反映。
	g1, err := e.st.GetGroup(ctx, e.groupID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateGroup(ctx, e.groupID, store.GroupInput{ModelName: "gw-a2", Note: g1.Note,
		Members: g1.Members}); err != nil {
		t.Fatal(err)
	}
	rw = e.do(http.MethodGet, "/api/workbench/models", "", false)
	if !strings.Contains(rw.Body.String(), `"name":"gw-a2"`) || !strings.Contains(rw.Body.String(), `"models":["gw-a2"]`) {
		t.Fatalf("组或模型变化后 models 应即时反映：%s", rw.Body.String())
	}

	// T721/T724：任务类接口经 admin 路由转发到侧车 /internal/tgw/...，方法、查询串与正文原样；旧编号 404。
	planBody := `{"kind":"instant","instruction":"改一个文件","acceptance":"manual","confirm":true}`
	rw = e.do(http.MethodPost, "/api/workbench/plans", planBody, true)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"uri":"/internal/tgw/plans"`) ||
		!strings.Contains(rw.Body.String(), `"body":`+strconv.Quote(planBody)) {
		t.Fatalf("创建计划应原样转发到侧车：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodGet, "/api/workbench/tasks?state=queued&needsAction=1", "", false)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"uri":"/internal/tgw/tasks?state=queued&needsAction=1"`) {
		t.Fatalf("任务列表应带查询串原样转发：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodPost, "/api/workbench/tasks/ow-9/pause", `{}`, true)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"uri":"/internal/tgw/tasks/ow-9/pause"`) ||
		!strings.Contains(rw.Body.String(), `"body":"{}"`) {
		t.Fatalf("任务动作应原样转发：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodPost, "/api/workbench/tasks/ow-conflict/acceptance", `{"round":1,"action":"confirm","version":2}`, true)
	if rw.Code != http.StatusConflict || !strings.Contains(rw.Body.String(), `"code":"version_conflict"`) {
		t.Fatalf("侧车 409 错误体应原样带回：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodGet, "/api/workbench/tasks/42", "", false)
	if rw.Code != http.StatusNotFound || workbenchCode(t, rw) != "not_found" {
		t.Fatalf("旧数字编号应 404 not_found：%d %s", rw.Code, rw.Body.String())
	}

	// 重复启用同一组 → 200 幂等，不新建 Key，侧车仍是就绪。
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.groupID), true)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"enabled":true`) {
		t.Fatalf("重复启用同组应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if keys, _ := e.st.ListKeys(ctx); len(keys) != 1 {
		t.Fatalf("重复启用不应新建 Key，实际 %d 个", len(keys))
	}
	// 已启用时换组 → 409 group_conflict，不建第二个 Key。
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.group2ID), true)
	if rw.Code != http.StatusConflict || workbenchCode(t, rw) != "group_conflict" {
		t.Fatalf("换组应 409 group_conflict，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if keys, _ := e.st.ListKeys(ctx); len(keys) != 1 {
		t.Fatalf("换组被拒后不应新建 Key，实际 %d 个", len(keys))
	}

	// 停用 → 202 {enabled:false}；侧车停掉（代理回答 503 workbench_disabled）；Key 与状态保留。
	rw = e.do(http.MethodPost, "/api/workbench/disable", "", true)
	if rw.Code != http.StatusAccepted || !strings.Contains(rw.Body.String(), `"enabled":false`) {
		t.Fatalf("停用应 202 {enabled:false}，实际 %d：%s", rw.Code, rw.Body.String())
	}
	st2 := decodeWorkbenchStatus(t, e.do(http.MethodGet, "/api/workbench", "", false))
	if st2.Enabled || st2.State != "stopped" || st2.Key != nil || st2.Group != nil {
		t.Fatalf("停用后状态不对：%+v", st2)
	}
	entry := workbenchDo(e.api.WorkbenchHandler(), http.MethodGet, "http://127.0.0.1:8787/workbench/api/sessions", "",
		map[string]string{"X-TGW-Session": e.api.guard.token})
	if entry.Code != http.StatusServiceUnavailable || workbenchCode(t, entry) != "workbench_disabled" {
		t.Fatalf("停用后代理应 503 workbench_disabled，实际 %d：%s", entry.Code, entry.Body.String())
	}
	rw = e.do(http.MethodGet, "/api/workbench/models", "", false)
	if !strings.Contains(rw.Body.String(), `"groups":[]`) {
		t.Fatalf("停用后 models 应为空数组：%s", rw.Body.String())
	}
	if keys, _ := e.st.ListKeys(ctx); len(keys) != 1 {
		t.Fatalf("停用应保留专属 Key，实际 %d 个", len(keys))
	}

	// 停用后换组仍拒绝（已有专属 Key 与状态保留）。
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.group2ID), true)
	if rw.Code != http.StatusConflict || workbenchCode(t, rw) != "group_conflict" {
		t.Fatalf("停用后换组应 409 group_conflict，实际 %d：%s", rw.Code, rw.Body.String())
	}

	// 再启用同组 → 200（复用同一个 Key，不重复建 Key），侧车重新拉起并拿到同一个明文。
	env2 := filepath.Join(t.TempDir(), "sidecar-env-2.json")
	e.attach(env2)
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.groupID), true)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"enabled":true`) {
		t.Fatalf("停用后再启用同组应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}
	st3 := decodeWorkbenchStatus(t, e.do(http.MethodGet, "/api/workbench", "", false))
	if !st3.Enabled || st3.State != "ready" || st3.Key == nil || st3.Key.ID != k.ID {
		t.Fatalf("再启用后应复用原专属 Key：%+v", st3)
	}
	if keys, _ := e.st.ListKeys(ctx); len(keys) != 1 {
		t.Fatalf("再启用不应新建 Key，实际 %d 个", len(keys))
	}
	if env := e.readEnv(env2); env["key"] != plaintext || env["models"] != "gw-a2" || env["model"] != "gw-a2" {
		t.Fatalf("再启用注入侧车的环境不对（模型组已改名为 gw-a2）：%+v", maskEnv(env))
	}
	assertNoPlaintextInDB(t, e.st, plaintext)
}

// maskEnv 只保留环境快照里非秘密的字段用于失败信息，不把专属 Key 明文写进测试日志。
func maskEnv(env map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		if k == "key" {
			if v == "" {
				out[k] = "<空>"
			} else {
				out[k] = crypto.Hint(v)
			}
			continue
		}
		out[k] = v
	}
	return out
}

func TestWorkbenchEnableRejectsMissingComponentsAndEmptyGroup(t *testing.T) {
	e := newWorkbenchTestEnv(t)
	ctx := context.Background()
	empty, err := e.st.CreateGroup(ctx, store.GroupInput{ModelName: "gw-empty", Note: "空组"})
	if err != nil {
		t.Fatal(err)
	}
	// 空组（没有成员）→ 422 invalid_request。
	rw := e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(empty.ID), true)
	if rw.Code != http.StatusUnprocessableEntity || workbenchCode(t, rw) != "invalid_request" {
		t.Fatalf("空组应 422 invalid_request，实际 %d：%s", rw.Code, rw.Body.String())
	}
	// 组件缺失 → 409 component_missing（用组件核对的错误码），不创建 Key。
	e.pkgDir = filepath.Join(t.TempDir(), "missing")
	e.attach(filepath.Join(t.TempDir(), "sidecar-env.json"))
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.groupID), true)
	if rw.Code != http.StatusConflict || workbenchCode(t, rw) != "component_missing" {
		t.Fatalf("缺组件应 409 component_missing，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if keys, _ := e.st.ListKeys(ctx); len(keys) != 0 {
		t.Fatalf("缺组件不应创建 Key，实际 %d 个", len(keys))
	}
	if ws, _ := e.st.GetWorkbenchState(ctx); ws.Enabled || ws.KeyID != 0 {
		t.Fatalf("缺组件不应标记启用或记录 Key：%+v", ws)
	}
	// 版本不符 → 409 version_mismatch。
	e.pkgDir = filepath.Join(t.TempDir(), "wrong-version")
	writeFakeWorkbenchPackage(t, e.pkgDir, "0.0.1-old")
	e.attach(filepath.Join(t.TempDir(), "sidecar-env.json"))
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.groupID), true)
	if rw.Code != http.StatusConflict || workbenchCode(t, rw) != "version_mismatch" {
		t.Fatalf("版本不符应 409 version_mismatch，实际 %d：%s", rw.Code, rw.Body.String())
	}
}

func TestWorkbenchRetryAndRestartRecovery(t *testing.T) {
	e := newWorkbenchTestEnv(t)
	ctx := context.Background()
	// 未启用时重试 → 503 workbench_disabled。
	rw := e.do(http.MethodPost, "/api/workbench/retry", "", true)
	if rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Fatalf("未启用时重试应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}
	// 启用后就绪。
	rw = e.do(http.MethodPost, "/api/workbench/enable", e.enableBody(e.groupID), true)
	if rw.Code != http.StatusCreated {
		t.Fatalf("启用失败：%d %s", rw.Code, rw.Body.String())
	}
	plaintext, err := e.st.WorkbenchKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keyID := decodeWorkbenchStatus(t, e.do(http.MethodGet, "/api/workbench", "", false)).Key.ID

	// 侧车停止后重试：重新核对组件并拉起，返回与 GET /api/workbench 相同的状态对象。
	e.m.Stop()
	rw = e.do(http.MethodPost, "/api/workbench/retry", "", true)
	if rw.Code != http.StatusOK {
		t.Fatalf("重试应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}
	st := decodeWorkbenchStatus(t, rw)
	if st.State != "ready" || !st.Enabled || st.Key == nil || st.Key.ID != keyID {
		t.Fatalf("重试后状态不对：%+v", st)
	}

	// 组件缺失时重试 → 503 component_missing（沿用错误码与状态码映射）；恢复组件后再重试成功。
	manifest := filepath.Join(e.pkgDir, workbench.ManifestFile)
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	e.m.Stop()
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	rw = e.do(http.MethodPost, "/api/workbench/retry", "", true)
	if rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "component_missing" {
		t.Fatalf("组件缺失时重试应 503 component_missing，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if err := os.WriteFile(manifest, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	rw = e.do(http.MethodPost, "/api/workbench/retry", "", true)
	if rw.Code != http.StatusOK {
		t.Fatalf("恢复组件后重试应 200，实际 %d：%s", rw.Code, rw.Body.String())
	}

	// 启动恢复：模拟进程重启（新的 Manager 与 API 读同一个库与状态目录），已启用时自动拉起侧车，
	// 用库里保存的专属 Key 与授权组模型清单注入环境（cmd/tgw 在监听地址确定后调用同一个 Start）。
	e.m.Stop()
	env2 := filepath.Join(t.TempDir(), "sidecar-env-restart.json")
	e.attach(env2)
	ws, err := e.st.GetWorkbenchState(ctx)
	if err != nil || !ws.Enabled {
		t.Fatalf("重启前库里应保持已启用：%+v（%v）", ws, err)
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("启动恢复拉起侧车失败：%v", err)
	}
	st = decodeWorkbenchStatus(t, e.do(http.MethodGet, "/api/workbench", "", false))
	if st.State != "ready" || !st.Enabled || st.Key == nil || st.Key.ID != keyID || st.Group == nil || st.Group.ID != e.groupID {
		t.Fatalf("重启恢复后状态不对：%+v", st)
	}
	if env := e.readEnv(env2); env["key"] != plaintext || env["models"] != "gw-a" || env["model"] != "gw-a" {
		t.Fatalf("重启恢复注入侧车的环境不对：%+v", maskEnv(env))
	}

	// 停用后重试不再拉起（503 workbench_disabled）。
	rw = e.do(http.MethodPost, "/api/workbench/disable", "", true)
	if rw.Code != http.StatusAccepted {
		t.Fatalf("停用失败：%d %s", rw.Code, rw.Body.String())
	}
	rw = e.do(http.MethodPost, "/api/workbench/retry", "", true)
	if rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Fatalf("停用后重试应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}
}

// TestWorkbenchTaskRoutesBehindGuard 覆盖 T721/T724 的接口层接线：写操作套看板守卫、未启用 503、
// 非 ow- 任务号 404、正文上限 64 KiB。转发细节（路径、方法、正文原样与侧车错误透传）在 internal/workbench 的
// TestForwardRoutesAndRawBodies 与 TestForwardValidationAndErrors 用假侧车核对。
func TestWorkbenchTaskRoutesBehindGuard(t *testing.T) {
	a := &API{guard: newGuard()}
	session := map[string]string{"X-TGW-Session": a.guard.token}
	api := a.Handler()
	do := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		return workbenchDo(api, method, "http://127.0.0.1:8787"+path, body, headers)
	}
	// 未启用：任务读与写都是 503 workbench_disabled；数字编号的旧任务直接 404 not_found（不转发）。
	if rw := do(http.MethodGet, "/api/workbench/tasks?state=queued&needsAction=1", "", nil); rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Errorf("未启用时任务列表应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := do(http.MethodGet, "/api/workbench/tasks/42", "", nil); rw.Code != http.StatusNotFound || workbenchCode(t, rw) != "not_found" {
		t.Errorf("数字编号旧任务应 404 not_found，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := do(http.MethodGet, "/api/workbench/tasks/ow-1", "", nil); rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Errorf("未启用时 ow- 任务应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := do(http.MethodPost, "/api/workbench/tasks/42/pause", `{}`, session); rw.Code != http.StatusNotFound || workbenchCode(t, rw) != "not_found" {
		t.Errorf("数字编号旧任务动作应 404 not_found，实际 %d：%s", rw.Code, rw.Body.String())
	}
	if rw := do(http.MethodGet, "/api/workbench/models", "", nil); rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), `"groups":[]`) {
		t.Errorf("没有存储时 models 应 200 空列表，实际 %d：%s", rw.Code, rw.Body.String())
	}

	// 写操作套看板守卫：要会话凭证、拒绝跨站与不同源。
	writes := []struct{ method, path, body string }{
		{http.MethodPost, "/api/workbench/enable", `{"groupId":1,"confirm":true}`},
		{http.MethodPost, "/api/workbench/disable", ``},
		{http.MethodPost, "/api/workbench/retry", ``},
		{http.MethodPost, "/api/workbench/plans", `{"kind":"instant","confirm":true}`},
		{http.MethodPatch, "/api/workbench/plans/p-1", `{"enabled":false}`},
		{http.MethodDelete, "/api/workbench/plans/p-1", ``},
		{http.MethodPost, "/api/workbench/plans/p-1/run", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/decisions", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/acceptance", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/budget/append", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/rework", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/priority", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/pause", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/resume", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/cancel", `{}`},
		{http.MethodPost, "/api/workbench/tasks/ow-1/retry", `{}`},
		{http.MethodPost, "/api/workbench/drafts/dispatch", `{"draftIds":[1],"confirm":true}`},
	}
	for _, c := range writes {
		if rw := do(c.method, c.path, c.body, nil); rw.Code != http.StatusUnauthorized || workbenchCode(t, rw) != "missing_session" {
			t.Errorf("%s %s 没有会话凭证应 401 missing_session，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
		}
		cross := map[string]string{"X-TGW-Session": a.guard.token, "Sec-Fetch-Site": "cross-site"}
		if rw := do(c.method, c.path, c.body, cross); rw.Code != http.StatusForbidden || workbenchCode(t, rw) != "cross_site" {
			t.Errorf("%s %s 跨站应 403 cross_site，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
		}
		switch c.path {
		case "/api/workbench/enable": // 组件核对先于侧车启动：没有随包组件时 409 component_missing
			if rw := do(c.method, c.path, c.body, session); rw.Code != http.StatusConflict || workbenchCode(t, rw) != "component_missing" {
				t.Errorf("%s %s 无组件时应 409 component_missing，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
			}
		case "/api/workbench/disable": // 停用总是成功：没有运行中的侧车也返回 202
			if rw := do(c.method, c.path, c.body, session); rw.Code != http.StatusAccepted || !strings.Contains(rw.Body.String(), `"enabled":false`) {
				t.Errorf("%s %s 应 202 {enabled:false}，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
			}
		default:
			if rw := do(c.method, c.path, c.body, session); rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
				t.Errorf("%s %s 未启用应 503 workbench_disabled，实际 %d：%s", c.method, c.path, rw.Code, rw.Body.String())
			}
		}
	}
	// 创建计划缺确认：400 confirm_required（不必等侧车）；正文超过 64 KiB：400 invalid_request。
	if rw := do(http.MethodPost, "/api/workbench/plans", `{"kind":"instant"}`, session); rw.Code != http.StatusBadRequest || workbenchCode(t, rw) != "confirm_required" {
		t.Errorf("创建计划缺确认应 400 confirm_required，实际 %d：%s", rw.Code, rw.Body.String())
	}
	big := strings.Repeat("x", workbenchSettingsBodyLimit+1)
	if rw := do(http.MethodPost, "/api/workbench/plans", big, session); rw.Code != http.StatusBadRequest || workbenchCode(t, rw) != "invalid_request" {
		t.Errorf("正文过大应 400 invalid_request，实际 %d：%s", rw.Code, rw.Body.String())
	}
	// 读操作不需要会话凭证，未启用时是 503。
	if rw := do(http.MethodGet, "/api/workbench/tasks", "", nil); rw.Code != http.StatusServiceUnavailable || workbenchCode(t, rw) != "workbench_disabled" {
		t.Errorf("读任务列表未启用应 503 workbench_disabled，实际 %d：%s", rw.Code, rw.Body.String())
	}
}

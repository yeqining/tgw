package drill

// T510 的真实进程演练：真实 TGW 进程（独立数据目录与端口）、配套宿主与 runner、回环脚本假上游。
// 覆盖跨轮事件游标与六字段、返工轮次、会话保护/显式清除、临时目录清理独立性，以及命令行真实子进程的
// 受管预览、--require-file、待办提示与链接、--json 分流和断开后任务状态。

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tgw/internal/model"
)

func (w *managedWorld) scopeDir(id int64) string {
	return filepath.Join(w.g.dataDir, "agents", "openworker", strconv.FormatInt(w.agent, 10), "task-"+strconv.FormatInt(id, 10))
}

func (w *managedWorld) eventsPage(t *testing.T, id int64, query string) (int, []byte, model.ExecutionEventsPage) {
	t.Helper()
	var page model.ExecutionEventsPage
	r := w.g.api(http.MethodGet, fmt.Sprintf("/api/tasks/%d/execution/events%s", id, query), nil, &page)
	return r.status, r.body, page
}

func checkEventShape(t *testing.T, raw []byte, items []model.ExecutionEventItem) {
	t.Helper()
	if bytes.Contains(raw, []byte(`"refs"`)) {
		t.Fatalf("事件响应不应透传 refs：%s", raw)
	}
	for _, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if len(m) != 6 {
			t.Fatalf("事件应只有六个字段：%s", b)
		}
		for _, k := range []string{"seq", "round", "runId", "at", "kind", "summary"} {
			if _, ok := m[k]; !ok {
				t.Fatalf("事件缺字段 %s：%s", k, b)
			}
		}
	}
}

func shaHex(s string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	return shaHex(string(b))
}

func (w *managedWorld) clearSession(t *testing.T, id int64, req model.ExecutionSessionClear) (int, []byte, *model.ExecutionSnapshot) {
	t.Helper()
	var snap model.ExecutionSnapshot
	r := w.g.api(http.MethodDelete, fmt.Sprintf("/api/tasks/%d/execution/session", id), req, &snap)
	return r.status, r.body, &snap
}

// TestV4DrillManagedT510EventsAndSession：真实宿主跑完两轮（首轮 → 拒绝 → 返工），核对跨轮事件游标、
// 六字段、返工基线、写回执与验收历史；核对待验收/可返工/运行中的会话保护，以及完成后的显式清除、
// 重复请求、作用域外哨兵不变和临时目录清理的独立性。
func TestV4DrillManagedT510EventsAndSession(t *testing.T) {
	skipLegacyScheduler(t)
	const rel = "reports/r.md"
	const first = "T510-SYNTHETIC-PAYLOAD-ONE"
	const second = "T510-SYNTHETIC-PAYLOAD-TWO"
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "create-r", Name: "project__create", Args: map[string]any{"path": rel, "content": first}}}},
		2: {Kind: "text", Text: "首轮完成。"},
		3: {Kind: "tool", Calls: []scriptedCall{{ID: "patch-r", Name: "project__patch", Args: map[string]any{"path": rel, "baseDigest": shaHex(first), "oldText": first, "newText": second}}}},
		4: {Kind: "text", Text: "返工完成。"},
	})
	cwd := t.TempDir()
	roots := []string{"reports"}
	execution := map[string]any{
		"readRoots": roots, "writeRoots": roots, "createRoots": roots, "modifyRoots": roots,
		"requiredFiles": []model.RequiredFile{{Path: rel, Change: model.ChangeEither}},
	}
	id := w.submitPlan(t, cwd, 0, "写报告并核对返工", execution, reportReview())
	a1 := w.waitAcceptance(t, id, "reviewing")
	snap1 := w.snapshot(t, id)
	if snap1.Round != 1 || snap1.Session == nil || snap1.Session.State != model.SessionStateProtected || snap1.Session.CanClear || snap1.Session.Reason == "" || snap1.Session.ExpiresAt != nil {
		t.Fatalf("首轮待验收会感应受保护：%+v", snap1.Session)
	}
	// 待验收期间不能清除。
	code, body, _ := w.clearSession(t, id, model.ExecutionSessionClear{Round: snap1.Round, Version: snap1.Version, RequestID: "clear-reviewing", Confirm: true})
	if code != http.StatusConflict || drillErrCode(body) != "session_protected" {
		t.Fatalf("待验收应拒绝清除：%d %s", code, body)
	}

	// 跨轮事件：分页、六字段、不泄 refs、空页、越界、非法参数。
	status, raw, page := w.eventsPage(t, id, "?after=0&limit=2")
	if status != http.StatusOK || len(page.Items) != 2 || page.NextAfter != 2 || !page.HasMore {
		t.Fatalf("第一页事件不对：%d %s", status, raw)
	}
	if bytes.Contains(raw, []byte(first)) {
		t.Fatalf("事件不应包含文件正文：%s", raw)
	}
	checkEventShape(t, raw, page.Items)
	all := append([]model.ExecutionEventItem{}, page.Items...)
	for page.HasMore {
		status, raw, page = w.eventsPage(t, id, fmt.Sprintf("?after=%d&limit=2", page.NextAfter))
		if status != http.StatusOK || len(page.Items) == 0 {
			t.Fatalf("分页中途失败：%d %s", status, raw)
		}
		checkEventShape(t, raw, page.Items)
		prev := all[len(all)-1].Seq
		for _, it := range page.Items {
			if it.Seq != prev+1 {
				t.Fatalf("事件序号不连续：%d → %d", prev, it.Seq)
			}
			prev = it.Seq
		}
		all = append(all, page.Items...)
	}
	last1 := snap1.LastSeq
	if len(all) == 0 || all[len(all)-1].Seq != last1 || all[0].Seq != 1 {
		t.Fatalf("首轮事件序号范围不对：%d 条，%d..%d，快照 lastSeq=%d", len(all), all[0].Seq, all[len(all)-1].Seq, last1)
	}
	for _, it := range all {
		if it.Round != 1 {
			t.Fatalf("首轮事件轮次不对：%+v", it)
		}
	}
	if status, raw, page = w.eventsPage(t, id, fmt.Sprintf("?after=%d", last1)); status != http.StatusOK || len(page.Items) != 0 || page.NextAfter != last1 || page.HasMore || !bytes.Contains(raw, []byte(`"items":[]`)) {
		t.Fatalf("空页不对：%d %s", status, raw)
	}
	if status, raw, _ = w.eventsPage(t, id, fmt.Sprintf("?after=%d", last1+1)); status != http.StatusConflict || drillErrCode(raw) != "cursor_expired" {
		t.Fatalf("越界游标应 409 cursor_expired：%d %s", status, raw)
	}
	for _, q := range []string{"?after=-1", "?limit=0", "?limit=501", "?limit=x"} {
		if status, raw, _ = w.eventsPage(t, id, q); status != http.StatusUnprocessableEntity {
			t.Fatalf("%s 应 422：%d %s", q, status, raw)
		}
	}

	// 拒绝后可返工仍受保护；再清除仍被拒。
	w.acceptanceAction(t, id, a1, "reject", "t510-reject", 200)
	rejected := w.waitAcceptance(t, id, "rejected")
	snapRej := w.snapshot(t, id)
	if snapRej.Session == nil || snapRej.Session.State != model.SessionStateProtected || snapRej.Session.CanClear {
		t.Fatalf("可返工时会感应受保护：%+v", snapRej.Session)
	}
	if code, body, _ = w.clearSession(t, id, model.ExecutionSessionClear{Round: snapRej.Round, Version: snapRej.Version, RequestID: "clear-rejected", Confirm: true}); code != http.StatusConflict || drillErrCode(body) != "session_protected" {
		t.Fatalf("可返工应拒绝清除：%d %s", code, body)
	}

	// 返工：第 2 轮基线事件紧接首轮序号，runId 为 null；分页继续追平。
	w.acceptanceAction(t, id, rejected, "rework", "t510-rework", 200)
	a2 := w.waitAcceptance(t, id, "reviewing")
	snap2 := w.snapshot(t, id)
	if snap2.Round != 2 || snap2.LastSeq <= last1 || snap2.MinAfter != 0 {
		t.Fatalf("返工轮次或游标不对：round=%d lastSeq=%d→%d minAfter=%d", snap2.Round, last1, snap2.LastSeq, snap2.MinAfter)
	}
	if snap2.Session == nil || snap2.Session.State != model.SessionStateProtected || snap2.Session.CanClear {
		t.Fatalf("返工待验收会感应受保护：%+v", snap2.Session)
	}
	after := last1
	var added []model.ExecutionEventItem
	for {
		status, raw, page = w.eventsPage(t, id, fmt.Sprintf("?after=%d&limit=2", after))
		if status != http.StatusOK {
			t.Fatalf("续读事件失败：%d %s", status, raw)
		}
		checkEventShape(t, raw, page.Items)
		added = append(added, page.Items...)
		if !page.HasMore {
			after = page.NextAfter
			break
		}
		if page.NextAfter <= after {
			t.Fatalf("游标没有推进：%d → %d", after, page.NextAfter)
		}
		after = page.NextAfter
	}
	if len(added) == 0 || added[0].Seq != last1+1 || added[0].Round != 2 || added[0].Kind != model.WorkerEventBaseline || added[0].RunID != nil || !strings.Contains(added[0].Summary, "基线") {
		t.Fatalf("返工后的第一条事件应是第 2 轮基线（runId=null）：%+v", added[:min(1, len(added))])
	}
	for _, it := range added {
		if it.Round != 2 {
			t.Fatalf("第 2 轮事件轮次不对：%+v", it)
		}
	}
	if after != snap2.LastSeq {
		t.Fatalf("事件追平后应为快照高水位：%d vs %d", after, snap2.LastSeq)
	}
	sawRunID := false
	for _, it := range append(all, added...) {
		if it.RunID != nil {
			sawRunID = true
		}
	}
	if !sawRunID {
		t.Fatal("事件里应有带 runId 的运行事件")
	}
	// 写回执与验收历史不丢失；事件与快照都不含文件正文。
	receiptRounds := map[int]bool{}
	for _, r := range snap2.Receipts {
		receiptRounds[r.Round] = true
	}
	if !receiptRounds[1] || !receiptRounds[2] {
		t.Fatalf("跨轮回执应覆盖两轮：%+v", snap2.Receipts)
	}
	if len(snap2.Artifacts) != 1 || snap2.Artifacts[0].Path != rel || snap2.Artifacts[0].After != shaHex(second) || snap2.Artifacts[0].Status != "delivered" {
		t.Fatalf("返工后的必交物现状不对：%+v", snap2.Artifacts)
	}
	var detail struct {
		AcceptanceHistory []model.Acceptance `json:"acceptanceHistory"`
	}
	if r := w.g.api(http.MethodGet, fmt.Sprintf("/api/tasks/%d", id), nil, &detail); r.status != http.StatusOK {
		t.Fatalf("读取详情失败：%d %s", r.status, r.body)
	}
	detailRaw := rBody(t, w, id)
	if bytes.Contains(detailRaw, []byte(first)) || bytes.Contains(detailRaw, []byte(second)) {
		t.Fatal("任务详情不应包含文件正文")
	}
	histRounds := map[int]bool{}
	for _, h := range detail.AcceptanceHistory {
		histRounds[h.Round] = true
	}
	if !histRounds[1] || !histRounds[2] {
		t.Fatalf("两轮验收历史都应保留：%+v", detail.AcceptanceHistory)
	}
	t.Logf("跨轮事件：首轮 %d 条（1..%d），返工新增 %d 条（%d..%d），回执 %d 条，验收历史 %d 条",
		len(all), last1, len(added), added[0].Seq, added[len(added)-1].Seq, len(snap2.Receipts), len(detail.AcceptanceHistory))

	// 通过验收后会话转为可清除（保留期）。
	w.acceptanceAction(t, id, a2, "approve", "t510-approve", 200)
	w.waitAcceptance(t, id, "passed")
	if task, ok := w.waitTaskState(t, id, "done", 20*time.Second); !ok {
		t.Fatalf("验收通过后任务应完成：%s", task.State)
	}
	snapDone := w.snapshot(t, id)
	if snapDone.Session == nil || snapDone.Session.State != model.SessionStateRetained || !snapDone.Session.CanClear || snapDone.Session.ExpiresAt == nil || *snapDone.Session.ExpiresAt <= time.Now().UnixMilli() {
		t.Fatalf("完成后会话应 retained 且可清除：%+v", snapDone.Session)
	}
	if snapDone.PolicyDigest == "" || snapDone.PolicyVersion == 0 {
		t.Fatalf("完成后的策略快照不对：%+v", snapDone)
	}

	// 临时目录清理与会话清除相互独立：先清 .tmp，作用域内的会话目录仍在。
	var stor struct {
		TmpDir string `json:"tmpDir"`
	}
	if r := w.g.api(http.MethodGet, "/api/system/storage", nil, &stor); r.status != http.StatusOK || stor.TmpDir == "" {
		t.Fatalf("读取系统存储失败：%d %s", r.status, r.body)
	}
	probeDir := filepath.Join(stor.TmpDir, "_unassigned", "t510-probe")
	if err := os.MkdirAll(probeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(probeDir, "cache.bin")
	if err := os.WriteFile(probe, []byte("cache"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cleaned struct {
		DeletedFiles int `json:"deletedFiles"`
	}
	if r := w.g.api(http.MethodPost, "/api/system/cache/clean", map[string]any{"unassigned": true}, &cleaned); r.status != http.StatusOK || cleaned.DeletedFiles < 1 {
		t.Fatalf("清理临时目录失败：%d %s", r.status, r.body)
	}
	if _, err := os.Stat(probe); !os.IsNotExist(err) {
		t.Fatalf("临时目录里的文件应被清理：%v", err)
	}
	scopeDir := w.scopeDir(id)
	if _, err := os.Stat(scopeDir); err != nil {
		t.Fatalf("清理临时目录不应动到私有会话目录：%v", err)
	}
	if st := w.snapshot(t, id); st.Session == nil || st.Session.State != model.SessionStateRetained {
		t.Fatalf("清理临时目录后会话仍应 retained：%+v", st.Session)
	}

	// 作用域外哨兵：工作目录与 agent 目录各一个。
	sentinelAgent := filepath.Join(filepath.Dir(scopeDir), "t510-sentinel.txt")
	sentinelWork := filepath.Join(cwd, "t510-sentinel.txt")
	for _, p := range []string{sentinelAgent, sentinelWork} {
		if err := os.WriteFile(p, []byte("keep-"+filepath.Base(p)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	beforeAgent, beforeWork := fileSHA(t, sentinelAgent), fileSHA(t, sentinelWork)

	// 清除：缺确认 422、旧版本 409、确认后 202、目录删除、事件仍可读、同号重放不重复删、新号 409。
	if code, body, _ = w.clearSession(t, id, model.ExecutionSessionClear{Round: snapDone.Round, Version: snapDone.Version, RequestID: "t510-clear-no-confirm", Confirm: false}); code != http.StatusUnprocessableEntity {
		t.Fatalf("缺确认应 422：%d %s", code, body)
	}
	if code, body, _ = w.clearSession(t, id, model.ExecutionSessionClear{Round: snapDone.Round, Version: snapDone.Version - 1, RequestID: "t510-clear-stale", Confirm: true}); code != http.StatusConflict || drillErrCode(body) != "version_conflict" {
		t.Fatalf("旧版本应 409 version_conflict：%d %s", code, body)
	}
	clearReq := model.ExecutionSessionClear{Round: snapDone.Round, Version: snapDone.Version, RequestID: "t510-clear-1", Confirm: true}
	code, body, cleared := w.clearSession(t, id, clearReq)
	if code != http.StatusAccepted || cleared.Session == nil || cleared.Session.State != model.SessionStateCleared || cleared.Session.CanClear || cleared.Session.ExpiresAt != nil || cleared.Version <= snapDone.Version {
		t.Fatalf("显式清除应 202 并返回 cleared 快照：%d %s", code, body)
	}
	if bytes.Contains(body, []byte("t510-sentinel")) || bytes.Contains(body, []byte(first)) || bytes.Contains(body, []byte(second)) {
		t.Fatalf("清除的响应不应带文件正文或哨兵：%s", body)
	}
	// execution.session 只有契约字段，不含私有目录、会话正文或会话标识。
	var sessRaw map[string]any
	sr, _ := json.Marshal(cleared.Session)
	if err := json.Unmarshal(sr, &sessRaw); err != nil || len(sessRaw) != 4 {
		t.Fatalf("execution.session 字段不对：%s", sr)
	}
	if sid := w.workerFacts(t, id).sessionID; sid != "" && bytes.Contains(sr, []byte(sid)) {
		t.Fatalf("execution.session 不应带会话标识：%s", sr)
	}
	if _, err := os.Stat(scopeDir); !os.IsNotExist(err) {
		t.Fatalf("清除后会话目录应被删除：%v", err)
	}
	if fileSHA(t, sentinelAgent) != beforeAgent || fileSHA(t, sentinelWork) != beforeWork {
		t.Fatal("清除会话不应改动作用域外的哨兵文件")
	}
	// 清理后事件仍可读，且包含清除登记与完成两条会话事件。
	status, raw, page = w.eventsPage(t, id, fmt.Sprintf("?after=%d", snap2.LastSeq))
	if status != http.StatusOK || bytes.Contains(raw, []byte(`"refs"`)) {
		t.Fatalf("清除后事件仍应可读：%d %s", status, raw)
	}
	sawClearDone := false
	for _, it := range page.Items {
		checkEventShape(t, raw, page.Items)
		if it.Kind == model.WorkerEventSession && strings.Contains(it.Summary, "会话已清除") {
			sawClearDone = true
		}
	}
	if !sawClearDone {
		t.Fatalf("清除应写入会话事件：%+v", page.Items)
	}
	// 同号同内容重放 202，不重复删除、不推进版本；同号异内容 409；已清除后再清除 409。
	code, body, replay := w.clearSession(t, id, clearReq)
	if code != http.StatusAccepted || replay.Session == nil || replay.Session.State != model.SessionStateCleared || replay.Version != cleared.Version {
		t.Fatalf("同号重放应返回最新 cleared 快照：%d %s", code, body)
	}
	conflict := clearReq
	conflict.Round++
	if code, body, _ = w.clearSession(t, id, conflict); code != http.StatusConflict || drillErrCode(body) != "decision_conflict" {
		t.Fatalf("同号异内容应 409 decision_conflict：%d %s", code, body)
	}
	if code, body, _ = w.clearSession(t, id, model.ExecutionSessionClear{Round: cleared.Round, Version: cleared.Version, RequestID: "t510-clear-2", Confirm: true}); code != http.StatusConflict || drillErrCode(body) != "session_protected" {
		t.Fatalf("已清除后再次清除应 409 session_protected：%d %s", code, body)
	}
	// 清除后任务详情仍能读取，交付与回执不丢失。
	finalSnap := w.snapshot(t, id)
	if finalSnap.Session == nil || finalSnap.Session.State != model.SessionStateCleared || len(finalSnap.Receipts) == 0 || len(finalSnap.Artifacts) != 1 {
		t.Fatalf("清除后快照不应丢交付与回执：%+v", finalSnap)
	}
	t.Logf("会话清除：版本 %d→%d，作用域目录已删除，哨兵摘要不变（agent=%s work=%s），事件 %d 条",
		snapDone.Version, cleared.Version, beforeAgent[:12], beforeWork[:12], len(all)+len(added))
}

func rBody(t *testing.T, w *managedWorld, id int64) []byte {
	t.Helper()
	var raw json.RawMessage
	r := w.g.api(http.MethodGet, fmt.Sprintf("/api/tasks/%d", id), nil, &raw)
	if r.status != http.StatusOK {
		t.Fatalf("读取任务 %d 原始响应失败：%d %s", id, r.status, r.body)
	}
	return raw
}

// lockedBuffer 供异步 CLI 输出读取。
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type cliRun struct {
	cmd    *exec.Cmd
	out    *lockedBuffer
	errOut *lockedBuffer
	done   chan error
}

// startTGWCLI 以真实子进程启动命令行（对接演练实例的 TGW 服务）。
func startTGWCLI(t *testing.T, args ...string) *cliRun {
	t.Helper()
	cmd := exec.Command(tgwBin, args...)
	cmd.Env = os.Environ()
	out, errOut := &lockedBuffer{}, &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = out, errOut
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动命令行子进程失败：%v", err)
	}
	r := &cliRun{cmd: cmd, out: out, errOut: errOut, done: make(chan error, 1)}
	go func() { r.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
		}
	})
	return r
}

func (r *cliRun) wait(t *testing.T, timeout time.Duration) int {
	t.Helper()
	select {
	case err := <-r.done:
		if err == nil {
			return 0
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		t.Fatalf("等待命令行退出失败：%v", err)
	case <-time.After(timeout):
		_ = r.cmd.Process.Kill()
		t.Fatalf("等待命令行退出超时；stdout=%q stderr=%q", r.out.String(), r.errOut.String())
	}
	return -1
}

func waitOutput(t *testing.T, buf func() string, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		s := buf()
		if strings.Contains(s, want) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待输出 %q 超时，已有：%q", want, s)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// approvePending 通过公开接口批准任务当前的写入待办。
func (w *managedWorld) approvePending(t *testing.T, id int64, requestID string) {
	t.Helper()
	snap := w.snapshot(t, id)
	if snap.WaitReason != model.WaitApproval || len(snap.Pending) != 1 {
		t.Fatalf("任务 %d 应在等待批准：wait=%q pending=%+v", id, snap.WaitReason, snap.Pending)
	}
	p := snap.Pending[0]
	req := model.ExecutionDecision{Round: snap.Round, Version: snap.Version, RequestID: requestID,
		Action: model.DecisionApproveOnce, ExpectedDigest: p.ExpectedDigest}
	r := w.g.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/execution/interactions/%s", id, p.InteractionID), req, nil)
	if r.status != http.StatusAccepted {
		t.Fatalf("批准任务 %d 失败：%d %s", id, r.status, r.body)
	}
}

// TestV4DrillManagedT510CLI：真实命令行子进程对接演练 TGW 与真实宿主。核对受管提交的 stderr 预览
// 与摘要、stdout 两行输出与看板链接、--require-file 校验与回显、show/show --follow/submit --json --follow
// 的待办提示与链接、--json 分流，以及强制断开后任务状态不变。
func TestV4DrillManagedT510CLI(t *testing.T) {
	skipLegacyScheduler(t)
	w := newManagedWorld(t, map[int]scriptStep{
		1: {Kind: "tool", Calls: []scriptedCall{{ID: "create-a", Name: "project__create", Args: map[string]any{"path": "reports/a.md", "content": "cli-a"}}}},
		2: {Kind: "text", Text: "CLI-A 完成。"},
		3: {Kind: "tool", Calls: []scriptedCall{{ID: "create-b", Name: "project__create", Args: map[string]any{"path": "reports/b.md", "content": "cli-b"}}}},
		4: {Kind: "text", Text: "CLI-B 完成。"},
		5: {Kind: "tool", Calls: []scriptedCall{{ID: "create-c", Name: "project__create", Args: map[string]any{"path": "reports/c.md", "content": "cli-c"}}}},
		6: {Kind: "text", Text: "CLI-C 完成。"},
	})
	cwd := t.TempDir()
	base := w.g.base
	common := []string{"--cwd", cwd, "--agent", "ow", "--no-spec", "--acceptance", "manual", "--criteria", "核对报告", "--url", base}

	// 1. --require-file 校验收在提交前生效（退出码 2，不建任务）。
	code, _, errOut, _ := runTGWCLI(t.Context(), nil, append([]string{"task", "submit", "非法必交文件", "--require-file", "../outside.md"}, common...)...)
	if code != 2 || !strings.Contains(errOut, "父级目录穿越") {
		t.Fatalf("--require-file 父级穿越应退出 2：code=%d err=%q", code, errOut)
	}

	// 2. 正常提交：stderr 预览含最终范围、必交物、预算、验收与等待风险；stdout 两行含链接。
	code, out, errOut, elapsed := runTGWCLI(t.Context(), nil, append([]string{"task", "submit", "CLI 提交报告", "--require-file", "reports/a.md"}, common...)...)
	if code != 0 {
		t.Fatalf("受管提交应退出 0：code=%d out=%q err=%q", code, out, errOut)
	}
	id1 := extractTaskID(t, out)
	link1 := fmt.Sprintf("%s/tasks/%d", base, id1)
	if !strings.Contains(out, "查看详情："+link1) || strings.Contains(out, "#/tasks/") || strings.Contains(out, gToken(w)) {
		t.Fatalf("stdout 的两行输出或看板链接不对：%q", out)
	}
	for _, want := range []string{
		"受管执行预览（提交前核对）：",
		"最终 agent：",
		"读取范围：.；写入范围：.",
		"免批新建：无；免批修改：无",
		"必交文件：reports/a.md（either）",
		"调试检查：未授权（默认未选）",
		"预算：模型 32 / 工具 64 / 调试 3",
		"验收：方式 manual；人工标准 1 条",
		"等待风险：未预授权的写入会逐次暂停等待人工批准；已批准的调用才执行",
		"预览摘要：sha256:",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr 受管预览缺少 %q：%q", want, errOut)
		}
	}
	if strings.Contains(out, "受管执行预览") {
		t.Errorf("受管预览不应写到 stdout：%q", out)
	}
	t.Logf("CLI submit（受管）exit=%d elapsed=%s stdout=%q stderr=%q", code, elapsed, out, errOut)
	if task, ok := w.waitTaskState(t, id1, "paused", 40*time.Second); !ok {
		t.Fatalf("提交后应等待批准：%s", task.State)
	}
	if snap := w.snapshot(t, id1); snap.WaitReason != model.WaitApproval || len(snap.Pending) != 1 {
		t.Fatalf("等待原因应为 approval：%+v", snap.Pending)
	}

	// show 普通与 JSON：提示细因与链接；JSON 模式的提示只去 stderr，stdout 只有单个 JSON 对象。
	code, showOut, showErr, _ := runTGWCLI(t.Context(), nil, "task", "show", strconv.FormatInt(id1, 10), "--url", base)
	if code != 0 || !strings.Contains(showOut, "需要人工处理：待批准") || !strings.Contains(showOut, "请在看板处理："+link1) {
		t.Fatalf("show 应打印待办细因与链接：code=%d out=%q err=%q", code, showOut, showErr)
	}
	for _, line := range strings.Split(showOut, "\n") {
		if strings.Contains(line, "请在看板处理：") && (strings.Contains(line, "?") || strings.Contains(line, "#")) {
			t.Fatalf("看板链接不应带查询正文或 #：%q", line)
		}
	}
	code, showJSON, showJSONErr, _ := runTGWCLI(t.Context(), nil, "task", "show", strconv.FormatInt(id1, 10), "--json", "--url", base)
	if code != 0 || !json.Valid([]byte(strings.TrimSpace(showJSON))) || strings.Contains(showJSON, "需要人工处理") ||
		!strings.Contains(showJSONErr, "需要人工处理：待批准") || !strings.Contains(showJSONErr, "请在看板处理："+link1) {
		t.Fatalf("show --json 分流不对：code=%d out=%q err=%q", code, showJSON, showJSONErr)
	}

	// show --follow：等待期间提示一次，批准后继续到完成，退出 0。
	follow1 := startTGWCLI(t, "task", "show", strconv.FormatInt(id1, 10), "--follow", "--url", base)
	waitOutput(t, follow1.out.String, "需要人工处理：待批准", 20*time.Second)
	w.approvePending(t, id1, "t510-cli-approve-1")
	code = follow1.wait(t, 60*time.Second)
	follow1Out := follow1.out.String()
	if code != 0 || strings.Count(follow1Out, "需要人工处理：待批准") != 1 || !strings.Contains(follow1Out, "已完成") {
		t.Fatalf("show --follow 结果不对：code=%d out=%q err=%q", code, follow1Out, follow1.errOut.String())
	}
	t.Logf("CLI show --follow exit=%d 待办提示次数=%d", code, strings.Count(follow1Out, "需要人工处理：待批准"))

	// 3. 第二项任务：show --follow 等待期间强制断开子进程，任务仍保持暂停与待办。
	code, submit2Out, submit2Err, _ := runTGWCLI(t.Context(), nil, append([]string{"task", "submit", "断线报告", "--require-file", "reports/b.md"}, common...)...)
	if code != 0 {
		t.Fatalf("第二项提交失败：code=%d out=%q err=%q", code, submit2Out, submit2Err)
	}
	id2 := extractTaskID(t, submit2Out)
	if task, ok := w.waitTaskState(t, id2, "paused", 40*time.Second); !ok {
		t.Fatalf("第二项应等待批准：%s", task.State)
	}
	pendingBefore := w.snapshot(t, id2)
	follow2 := startTGWCLI(t, "task", "show", strconv.FormatInt(id2, 10), "--follow", "--url", base)
	waitOutput(t, follow2.out.String, "需要人工处理：待批准", 20*time.Second)
	if err := follow2.cmd.Process.Kill(); err != nil {
		t.Fatalf("断开命令行失败：%v", err)
	}
	killCode := follow2.wait(t, 15*time.Second)
	afterDisconnect := w.task(t, id2)
	afterSnap := w.snapshot(t, id2)
	if afterDisconnect.State != "paused" || afterSnap.WaitReason != model.WaitApproval || len(afterSnap.Pending) != 1 ||
		afterSnap.Pending[0].ExpectedDigest != pendingBefore.Pending[0].ExpectedDigest || afterSnap.Pending[0].InteractionID != pendingBefore.Pending[0].InteractionID {
		t.Fatalf("命令行断开后任务状态或待办变化：state=%s wait=%s pending=%+v", afterDisconnect.State, afterSnap.WaitReason, afterSnap.Pending)
	}
	t.Logf("CLI show --follow 强制断开 exit=%d（Windows 强制终止），任务 #%d 仍 paused，待办 %s 保留", killCode, id2, afterSnap.Pending[0].InteractionID)
	w.approvePending(t, id2, "t510-cli-approve-2")
	if task, ok := w.waitTaskState(t, id2, "done", 40*time.Second); !ok {
		t.Fatalf("批准后第二项应完成：%s", task.State)
	}

	// 4. submit --json --follow：预览与待办提示只在 stderr，stdout 只有一个结果对象。
	follow3 := startTGWCLI(t, append([]string{"task", "submit", "JSON 提示", "--require-file", "reports/c.md", "--json", "--follow"}, common...)...)
	waitOutput(t, follow3.errOut.String, "需要人工处理：待批准", 40*time.Second)
	var list struct {
		Items []struct {
			ID    int64  `json:"id"`
			State string `json:"state"`
		} `json:"items"`
	}
	id3 := int64(0)
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		list.Items = nil
		if r := w.g.api(http.MethodGet, "/api/tasks?state=paused&pageSize=50", nil, &list); r.status == http.StatusOK {
			for _, it := range list.Items {
				if it.ID > id2 && it.State == "paused" && (id3 == 0 || it.ID > id3) {
					id3 = it.ID
				}
			}
		}
		if id3 != 0 {
			break
		}
	}
	if id3 == 0 {
		t.Fatalf("找不到 --json 跟随提交的任务；stderr=%q", follow3.errOut.String())
	}
	w.approvePending(t, id3, "t510-cli-approve-3")
	code = follow3.wait(t, 60*time.Second)
	jsonOut := strings.TrimSpace(follow3.out.String())
	err3 := follow3.errOut.String()
	if code != 0 || strings.Contains(jsonOut, "\n") || !json.Valid([]byte(jsonOut)) {
		t.Fatalf("--json 跟随的 stdout 应是单个 JSON 对象：code=%d out=%q err=%q", code, jsonOut, err3)
	}
	var final struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &final); err != nil || final.ID != id3 || final.State != "done" {
		t.Fatalf("--json 结果对象不对：%+v %v", final, err)
	}
	link3 := fmt.Sprintf("%s/tasks/%d", base, id3)
	if !strings.Contains(err3, "受管执行预览（提交前核对）：") || !strings.Contains(err3, "需要人工处理：待批准") || !strings.Contains(err3, "请在看板处理："+link3) ||
		strings.Contains(jsonOut, "需要人工处理") || strings.Contains(jsonOut, "受管执行预览") {
		t.Fatalf("--json 的提示分流不对：out=%q err=%q", jsonOut, err3)
	}
	t.Logf("CLI submit --json --follow exit=%d stdout=%q stderr 含预览与待办提示及链接 %s", code, jsonOut, link3)
}

func gToken(w *managedWorld) string {
	return w.g.token
}

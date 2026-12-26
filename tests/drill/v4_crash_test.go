package drill

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

// 断点只编进临时二进制。锚点移动时构建演练直接失败，不能悄悄跳过某个窗口。
func buildCrashGateway(t *testing.T) string {
	t.Helper()
	root, dir := repoRoot(), t.TempDir()
	files := map[string]string{}
	write := func(name, src string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		files[filepath.Join(root, "internal", "scheduler", name)] = path
	}
	instrument := func(name string, edits map[string]string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, "internal", "scheduler", name))
		if err != nil {
			t.Fatal(err)
		}
		src := strings.ReplaceAll(string(raw), "\r\n", "\n")
		for anchor, replacement := range edits {
			if strings.Count(src, anchor) != 1 {
				t.Fatalf("%s 断点位置不唯一：%s", name, anchor)
			}
			src = strings.Replace(src, anchor, replacement, 1)
		}
		write(name, src)
	}
	apply := `out := eng.Apply(ctx, plan, func() bool { return m.stopReason() != "" })`
	finish := "return m.finishTool(s, f, b, ix, c, action, out)"
	instrument("managed_tools.go", map[string]string{
		apply + "\n\t" + finish: "drillCheckpoint(\"before_write\")\n" + apply + "\ndrillCheckpoint(\"after_write\")\n" + finish,
	})
	instrument("managed_serve.go", map[string]string{
		"m.end = &b":          "m.end = &b\ndrillCheckpoint(\"end\")",
		"m.persistRun(s, rt)": "m.persistRun(s, rt)\ndrillCheckpoint(\"reaped\")",
	})
	// 规范审阅已经随成功事务提交，但通知和进程内善后尚未开始。
	const afterCommit = "ex.pendingAcceptance = evidence != nil"
	instrument("finish.go", map[string]string{
		afterCommit: afterCommit + "\nif ex.managed != nil && t.TaskKind == model.TaskKindSpecGen && next == model.TaskDone { drillCheckpoint(\"spec_committed\") }",
	})
	write("zz_drill_checkpoint.go", `package scheduler
import ("os"; "time")
func drillCheckpoint(stage string) {
	if stage != os.Getenv("TGW_DRILL_WINDOW") { return }
	if err := os.WriteFile(os.Getenv("TGW_DRILL_MARKER"), []byte(stage), 0600); err != nil { panic(err) }
	time.Sleep(2*time.Minute)
}`)
	data, err := json.Marshal(map[string]any{"Replace": files})
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, filepath.Base(tgwBin))
	cmd := exec.Command("go", "build", "-overlay="+overlay, "-o", bin, "./cmd/tgw")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建断点版 TGW：%v %s", err, out)
	}
	return bin
}

func waitDrillCheckpoint(t *testing.T, marker, window string) {
	t.Helper()
	for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if data, err := os.ReadFile(marker); err == nil && string(data) == window {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("没有命中断点 %s", window)
		}
	}
}

// 使用正式构建重启，断点版和正常版共用同一份发行包与数据根。
func (w *managedWorld) standardBinary(t *testing.T) string {
	t.Helper()
	normal := filepath.Join(w.dist, "standard"+filepath.Ext(tgwBin))
	data, err := os.ReadFile(tgwBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(normal, data, 0755); err != nil {
		t.Fatal(err)
	}
	return normal
}

func (w *managedWorld) restartStandard(t *testing.T, normal string, afterStop func()) {
	t.Helper()
	port, dir := w.g.port, w.g.dataDir
	stopProcess(w.g.cmd)
	waitPortFreeDrill(port)
	if afterStop != nil {
		afterStop()
	}
	g, err := startGatewayExe(normal, dir, "127.0.0.1", port)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopProcess(g.cmd) })
	w.g = g
	w.exe = normal
}

// 提交只写 pending。成功一次才允许登记一次 checking 和一次 reviewing。
func (w *managedWorld) checkCrashSettlement(t *testing.T, id int64, paused, success int) {
	t.Helper()
	db := w.openDB(t)
	defer db.Close()
	want := "pending"
	if success == 1 {
		want = "reviewing"
	}
	a := w.waitAcceptance(t, id, want)
	w.checkReviewMemory(t, id, false)
	if a.Round != 1 || a.Version != int64(1+2*success) || success == 0 && (a.Digest != "" || a.RunID != "") || success == 1 && (a.Digest == "" || a.RunID == "" || a.ExecutionRound != 1 || a.DeliverySource != "engine") {
		t.Fatalf("重启后的验收状态不符 %+v", a)
	}
	var p, s, total, history int
	err := db.QueryRow(`SELECT count(*),count(CASE WHEN finished_at IS NOT NULL AND end_reason='paused' THEN 1 END),
		count(CASE WHEN finished_at IS NOT NULL AND end_reason='success' THEN 1 END),
		(SELECT count(*) FROM acceptance_history WHERE task_id=?) FROM task_runs WHERE task_id=?`, id, id).Scan(&total, &p, &s, &history)
	if err != nil || p != paused || s != success || total != paused+success || history != 1+2*success {
		t.Fatalf("执行 %d 暂停 %d 成功 %d 验收历史 %d，%v", total, p, s, history, err)
	}
}

// 重启只使用普通构建。第二次重启核实等待、执行次数和累计用量均稳定。
func TestV4DrillManagedCrashWindows(t *testing.T) {
	skipLegacyScheduler(t)
	requireManagedDist(t)
	bin := buildCrashGateway(t)
	for _, window := range []string{"before_write", "after_write", "end", "reaped"} {
		t.Run(window, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "stage")
			t.Setenv("TGW_DRILL_WINDOW", window)
			t.Setenv("TGW_DRILL_MARKER", marker)
			w := newManagedWorldWithBinary(t, map[int]scriptStep{
				1: {Kind: "tool", Calls: []scriptedCall{{ID: "write-1", Name: "project__create", Args: map[string]any{"path": "reports/a.txt", "content": "A"}}}},
				2: {Kind: "text", Text: "执行完成。"},
			}, bin)
			cwd := t.TempDir()
			id := w.submitPlan(t, cwd, 0, "写报告", map[string]any{
				"readRoots": []string{"reports"}, "writeRoots": []string{"reports"}, "createRoots": []string{"reports"},
				"requiredFiles": []map[string]any{{"path": "reports/a.txt", "change": "create"}},
			}, reportReview())
			waitDrillCheckpoint(t, marker, window)
			before := w.snapshot(t, id)
			facts := w.workerFacts(t, id)
			reaped := window == "reaped"
			confirmed := reaped || window == "end"
			initial, final, calls := "running", "unknown", 1
			if confirmed {
				initial, final, calls = "confirmed", "confirmed", 2
			}
			if w.task(t, id).State != "running" || len(facts.runs) != 1 || facts.runs[0].Received != reaped || len(facts.actions) != 1 || facts.actions[0] != "project__create:"+initial+":create" {
				t.Fatalf("断点事实不符 %+v %v", facts.runs, facts.actions)
			}
			var pid int
			db := w.openDB(t)
			if err := db.QueryRow("SELECT pid FROM worker_runs WHERE task_id=?", id).Scan(&pid); err != nil || pid <= 0 {
				t.Fatalf("宿主 PID %d，%v", pid, err)
			}
			db.Close()
			waitHost := watchDrillHost(t, pid)
			normal := w.standardBinary(t)
			for restart := 1; restart <= 2; restart++ {
				w.restartStandard(t, normal, waitHost)
				waitHost = nil
				next := w.snapshot(t, id)
				if state := w.task(t, id).State; state != "paused" || next.WaitReason != "reconcile" || len(next.Pending) != 1 || next.Version != before.Version+1 || next.Round != before.Round || (next.Pending[0].ActiveLowerBound == nil) != reaped {
					t.Fatalf("重启 %d 状态 %s 版本 %d→%d 等待 %q 待办 %+v", restart, state, before.Version, next.Version, next.WaitReason, next.Pending)
				}
				if status, _ := w.act(t, id, "resume"); status != 409 {
					t.Fatalf("普通继续绕过核对 %d", status)
				}
				w.checkCrashSettlement(t, id, 1, 0)
				result := w.workerFacts(t, id)
				if len(result.runs) != 1 || result.runs[0].RunID != facts.runs[0].RunID || result.runs[0].Settle != "reconcile" || len(result.actions) != 1 || result.actions[0] != "project__create:"+final+":create" || len(result.reservations) != calls+1 || len(w.up.calls()) != calls || next.Budget.Used != before.Budget.Used || next.Budget.Used != (model.BudgetVec{Model: calls, Tool: 1}) {
					t.Fatalf("重启 %d 代次、动作、计费不符 %+v %v %+v", restart, result.runs, result.actions, next.Budget)
				}
				db := w.openDB(t)
				var in, out, unverified int
				if err := db.QueryRow("SELECT input_tokens,output_tokens,usage_unverified FROM worker_bindings WHERE task_id=?", id).Scan(&in, &out, &unverified); err != nil {
					t.Fatal(err)
				}
				db.Close()
				if reaped && (in != 200 || out != 40 || unverified != 0) || !reaped && (in != 0 || out != 0 || unverified != 1) {
					t.Fatalf("用量不符 %d/%d 未核实 %d", in, out, unverified)
				}
				file, err := os.ReadFile(filepath.Join(cwd, "reports", "a.txt"))
				if window == "before_write" && !os.IsNotExist(err) || window != "before_write" && (err != nil || string(file) != "A") {
					t.Fatalf("落盘结果不符 %q %v", file, err)
				}
				t.Logf("窗口=%s 重启=%d 代次=%d 动作=%s 模型请求=%d 预扣=%d 用量=%d/%d 未核实=%d", window, restart, len(result.runs), final, calls, len(result.reservations), in, out, unverified)
			}
		})
	}
}

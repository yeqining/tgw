package drill

// T123：命令行端到端演练（contracts/cli.md；spec SC-105）。
// 以真实子进程运行编出来的 tgw.exe task submit/list/show/cancel，对接演练中运行的真实 TGW 服务。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// runTGWCLI 以子进程运行 tgwBin，返回退出码、stdout、stderr 与总耗时。
func runTGWCLI(ctx context.Context, envExtra []string, args ...string) (code int, stdout, stderr string, elapsed time.Duration) {
	cmd := exec.CommandContext(ctx, tgwBin, args...)
	cmd.Env = append(os.Environ(), envExtra...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	start := time.Now()
	err := cmd.Run()
	elapsed = time.Since(start)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	return code, outBuf.String(), errBuf.String(), elapsed
}

var taskIDRe = regexp.MustCompile(`#(\d+)`)

func extractTaskID(t *testing.T, out string) int64 {
	t.Helper()
	m := taskIDRe.FindStringSubmatch(out)
	if len(m) < 2 {
		t.Fatalf("输出里没有找到任务编号 #N：\n%s", out)
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || id <= 0 {
		t.Fatalf("解析任务编号失败：%q", m[1])
	}
	return id
}

// withSchedule 临时修改调度设置，测试结束后恢复原值。
func withSchedule(t *testing.T, fn func(s map[string]any)) {
	t.Helper()
	var cur struct {
		Schedule map[string]any `json:"schedule"`
	}
	if r := gw.api(http.MethodGet, "/api/settings", nil, &cur); r.status != http.StatusOK {
		t.Fatalf("读取调度设置失败：status=%d body=%s", r.status, r.body)
	}
	before := make(map[string]any, len(cur.Schedule))
	for k, v := range cur.Schedule {
		before[k] = v
	}
	fn(cur.Schedule)
	if r := gw.api(http.MethodPut, "/api/settings", map[string]any{"schedule": cur.Schedule}, nil); r.status != http.StatusOK {
		t.Fatalf("保存调度设置失败：status=%d body=%s", r.status, r.body)
	}
	t.Cleanup(func() {
		_ = gw.api(http.MethodPut, "/api/settings", map[string]any{"schedule": before}, nil)
	})
}

// TestV2DrillCLI 逐条核对 contracts/cli.md 的真实子进程行为。
func TestV2DrillCLI(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)
	ctx := context.Background()

	// 1. tgw --version → tgw 0.4.0
	code, out, errOut, _ := runTGWCLI(ctx, nil, "--version")
	if code != 0 || strings.TrimSpace(out) != "tgw 0.4.0" {
		t.Fatalf("tgw --version 应输出 tgw 0.4.0，得到 code=%d out=%q err=%q", code, out, errOut)
	}

	// 2. TGW 未运行时 → 退出码 3 且提示先启动
	code, _, errOut, _ = runTGWCLI(ctx, nil, "task", "list", "--url", deadBase)
	if code != 3 || !strings.Contains(errOut, "请先启动 TGW") {
		t.Errorf("TGW 未运行时应退出码 3 并提示先启动，得到 code=%d err=%q", code, errOut)
	}

	// 准备三个假 agent：快完成、必失败、长占位
	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-cli-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	okName := uniqueName("cli-ok")
	failName := uniqueName("cli-fail")
	slowName := uniqueName("cli-slow")
	okAgent, _ := createFakeAgent(t, okName, groupID, writeFakeScript(t,
		map[string]any{"print": "cli-ok-output"},
		map[string]any{"call": 1},
		map[string]any{"exit": 0},
	))
	failAgent, _ := createFakeAgent(t, failName, groupID, writeFakeScript(t,
		map[string]any{"print": "intentional-failure"},
		map[string]any{"report": "failed"},
		map[string]any{"exit": 1},
	))
	slowAgent, _ := createFakeAgent(t, slowName, groupID, writeFakeScript(t,
		map[string]any{"print": "slow-started"},
		map[string]any{"sleepMs": 30_000},
		map[string]any{"exit": 0},
	))
	t.Cleanup(func() {
		for _, aid := range []int64{okAgent, failAgent, slowAgent} {
			_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", aid), nil, nil)
		}
	})

	// 3. 缺规格文档且不带 --no-spec → 退出码 2 + spec kit 引导
	noSpecDir := t.TempDir()
	code, _, errOut, _ = runTGWCLI(ctx, nil, "task", "submit", "--acceptance", "manual", "--criteria", "核对任务执行结果", "缺规格的任务", "--cwd", noSpecDir, "--agent", okName, "--url", gw.base)
	if code != 2 || !strings.Contains(errOut, "/speckit.specify") || !strings.Contains(errOut, "--no-spec") {
		t.Errorf("缺规格文档应退出码 2 并给引导，得到 code=%d err=%q", code, errOut)
	}

	// 4. 正常提交并 --follow 到完成（退出码 0）
	cwd := makeSpecWorkdir(t)
	code, out, errOut, _ = runTGWCLI(ctx, nil, "task", "submit", "--acceptance", "manual", "--criteria", "核对任务执行结果", "命令行正常任务", "--cwd", cwd, "--agent", okName, "--priority", "high", "--url", gw.base)
	if code != 0 {
		t.Fatalf("正常提交应退出码 0，得到 code=%d out=%q err=%q", code, out, errOut)
	}
	okID := extractTaskID(t, out)
	waitTaskState(t, okID, "done", 15*time.Second)

	// show 正常查看输出末尾
	code, out, errOut, _ = runTGWCLI(ctx, nil, "task", "show", strconv.FormatInt(okID, 10), "--url", gw.base)
	if code != 0 || !strings.Contains(out, "已完成") || !strings.Contains(out, "cli-ok-output") {
		t.Errorf("show 应退出码 0 且含状态与输出，得到 code=%d out=%q err=%q", code, out, errOut)
	}
	// show 不存在的任务 → 退出码 4
	code, _, errOut, _ = runTGWCLI(ctx, nil, "task", "show", "999999", "--url", gw.base)
	if code != 4 || !strings.Contains(errOut, "没有任务 #999999") {
		t.Errorf("不存在的任务应退出码 4，得到 code=%d err=%q", code, errOut)
	}

	// 5. 提交必然失败的任务并 --follow → 以退出码 1 退出
	code, out, errOut, _ = runTGWCLI(ctx, nil, "task", "submit", "--acceptance", "manual", "--criteria", "核对任务执行结果", "必败任务", "--cwd", makeSpecWorkdir(t), "--agent", failName, "--follow", "--url", gw.base)
	if code != 1 {
		t.Errorf("必然失败的任务 --follow 应退出码 1，得到 code=%d out=%q err=%q", code, out, errOut)
	}

	// 6. 长任务：后台 --follow，另起子进程 cancel → cancel 退出 0，follow 退出 1；期间 list 含中文状态名
	slowDir := makeSpecWorkdir(t)
	code, out, errOut, _ = runTGWCLI(ctx, nil, "task", "submit", "--acceptance", "manual", "--criteria", "核对任务执行结果", "待取消任务", "--cwd", slowDir, "--agent", slowName, "--url", gw.base)
	if code != 0 {
		t.Fatalf("提交慢任务失败：code=%d err=%q", code, errOut)
	}
	slowID := extractTaskID(t, out)
	waitTaskState(t, slowID, "running", 15*time.Second)

	// 此时慢任务正在执行，tgw task list 应列出「执行中」
	code, listOut, errOut, _ := runTGWCLI(ctx, nil, "task", "list", "--url", gw.base)
	if code != 0 || !strings.Contains(listOut, "执行中") || !strings.Contains(listOut, "待取消任务") {
		t.Errorf("list 应包含中文状态名「执行中」与标题，得到 code=%d out=%q err=%q", code, listOut, errOut)
	}

	// 异步启动 show --follow，随后由命令行 cancel 它
	followDone := make(chan int, 1)
	go func() {
		fCode, _, _, _ := runTGWCLI(ctx, nil, "task", "show", strconv.FormatInt(slowID, 10), "--follow", "--url", gw.base)
		followDone <- fCode
	}()
	time.Sleep(300 * time.Millisecond)

	code, cancelOut, errOut, _ := runTGWCLI(ctx, nil, "task", "cancel", strconv.FormatInt(slowID, 10), "--url", gw.base)
	if code != 0 || !strings.Contains(cancelOut, "已取消") {
		t.Errorf("cancel 应退出码 0，得到 code=%d out=%q err=%q", code, cancelOut, errOut)
	}
	select {
	case fCode := <-followDone:
		if fCode != 1 {
			t.Errorf("任务被取消后 --follow 应以退出码 1 结束，得到 %d", fCode)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("等 --follow 退出超时")
	}

	// list --all 应列出终态任务（已完成、失败、已取消）
	code, allOut, errOut, _ := runTGWCLI(ctx, nil, "task", "list", "--all", "--url", gw.base)
	if code != 0 {
		t.Fatalf("list --all 失败：code=%d err=%q", code, errOut)
	}
	for _, st := range []string{"已完成", "失败", "已取消"} {
		if !strings.Contains(allOut, st) {
			t.Errorf("list --all 表格应包含状态名 %q：\n%s", st, allOut)
		}
	}
}

// TestV2DrillCLISubmitLatency 测量 SC-105（提交延迟）：
// 1) 空闲时连续提交 30 次，P95 ≤ 2 秒；
// 2) 队列先压 100 个任务且调度器并发占满执行位时再测 10 次，P95 ≤ 2 秒且不显著上升。
func TestV2DrillCLISubmitLatency(t *testing.T) {
	skipLegacyScheduler(t)
	reset(t)
	ctx := context.Background()

	groupID := mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("drill-cli-lat-model"),
		"members":   []map[string]any{{"upstreamId": upC, "upstreamModel": modelFake, "weight": 1}},
	})
	holdName := uniqueName("cli-lat-hold")
	holdAgent, _ := createFakeAgent(t, holdName, groupID, writeFakeScript(t,
		map[string]any{"sleepMs": 30_000},
		map[string]any{"exit": 0},
	))

	var createdIDs []int64
	t.Cleanup(func() {
		for _, id := range createdIDs {
			_ = gw.api(http.MethodPost, fmt.Sprintf("/api/tasks/%d/cancel", id), nil, nil)
		}
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", holdAgent), nil, nil)
	})

	// 先打开 pauseAll 测 30 次纯提交延迟（不让 30 个进程启动干扰），记录每个任务 ID 以便清理
	withSchedule(t, func(s map[string]any) {
		s["pauseAll"] = true
		s["maxConcurrent"] = 3
		s["workdirExclusive"] = false
	})

	cwd := makeSpecWorkdir(t)
	idleSamples := make([]time.Duration, 0, 30)
	for i := 0; i < 30; i++ {
		code, out, errOut, d := runTGWCLI(ctx, nil,
			"task", "submit", "--acceptance", "manual", "--criteria", "核对任务执行结果", fmt.Sprintf("延迟采样-%d", i+1),
			"--cwd", cwd, "--agent", holdName, "--json", "--url", gw.base,
		)
		if code != 0 {
			t.Fatalf("第 %d 次提交失败：code=%d err=%q", i+1, code, errOut)
		}
		var v struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil || v.ID == 0 {
			t.Fatalf("解析 --json 提交结果失败：%v out=%q", err, out)
		}
		createdIDs = append(createdIDs, v.ID)
		idleSamples = append(idleSamples, d)
	}
	idleP95 := percentile(idleSamples, 95)

	// 往队列压入 100 个任务并开启调度，让 3 个执行位全部打满、队列排着约 127 个任务
	for i := 0; i < 100; i++ {
		var v struct {
			ID int64 `json:"id"`
		}
		r := gw.api(http.MethodPost, "/api/tasks", map[string]any{
			"cwd":     cwd,
			"prompt":  fmt.Sprintf("压队列任务-%d", i+1),
			"agentId": holdAgent,
		}, &v)
		if r.status != http.StatusAccepted {
			t.Fatalf("预压第 %d 个任务失败：status=%d body=%s", i+1, r.status, r.body)
		}
		createdIDs = append(createdIDs, v.ID)
	}
	// 打开调度：让 3 个长任务进入 running 占满执行位
	var cur struct {
		Schedule map[string]any `json:"schedule"`
	}
	gw.api(http.MethodGet, "/api/settings", nil, &cur)
	cur.Schedule["pauseAll"] = false
	gw.api(http.MethodPut, "/api/settings", map[string]any{"schedule": cur.Schedule}, nil)
	waitTaskState(t, createdIDs[0], "running", 15*time.Second)

	// 调度器忙碌且队列 100+ 任务时，再测 10 次 CLI 提交延迟
	busySamples := make([]time.Duration, 0, 10)
	for i := 0; i < 10; i++ {
		code, out, errOut, d := runTGWCLI(ctx, nil,
			"task", "submit", "--acceptance", "manual", "--criteria", "核对任务执行结果", fmt.Sprintf("忙时采样-%d", i+1),
			"--cwd", cwd, "--agent", holdName, "--json", "--url", gw.base,
		)
		if code != 0 {
			t.Fatalf("忙时第 %d 次提交失败：code=%d err=%q", i+1, code, errOut)
		}
		var v struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil || v.ID == 0 {
			t.Fatalf("解析忙时提交结果失败：%v out=%q", err, out)
		}
		createdIDs = append(createdIDs, v.ID)
		busySamples = append(busySamples, d)
	}
	busyP95 := percentile(busySamples, 95)

	t.Logf("SC-105 实测：空闲 30 次提交 P95=%v（P50=%v），队列 100+ 且执行位占满时 10 次提交 P95=%v（P50=%v）",
		idleP95, percentile(idleSamples, 50), busyP95, percentile(busySamples, 50))

	if idleP95 > 2*time.Second {
		t.Errorf("SC-105 未达标：30 次提交 P95=%v 超过 2 秒", idleP95)
	}
	if busyP95 > 2*time.Second {
		t.Errorf("SC-105 忙时未达标：队列 100+ 时 10 次提交 P95=%v 超过 2 秒", busyP95)
	}
}

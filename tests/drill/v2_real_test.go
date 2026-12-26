package drill

// T163：真实环境验证（spec SC-107、SC-108 的真实部分，以及 SC-117）。
// 与 T176 不同，这里的上游是**真实的**上游，会消耗少量额度；所以必须由使用者显式开启：
//
//	TGW_T163_BASE_URL=http://<真实上游>   上游地址（同时提供 /v1/chat/completions 与 /v1/messages）
//	TGW_T163_KEY=…                       上游凭据；只经环境变量传入，不进仓库、不进测试输出
//	TGW_T163_MODEL=…                     上游的模型名
//
// 三个变量缺任何一个都如实跳过（t.Skip），不算失败。
//
// 三个部分：
//  (a) ScanAccurate：在本机点扫描，每个被找到的 agent 的版本号与直接运行 `<可执行文件> --version` 一致；
//      本机只有配置目录、没有可执行文件的 agent 不出现在结果里（SC-107）。
//  (b) ClaudeCodeSmoke：启用真实的 Claude Code，提交一个最小任务（创建 hello.txt），确认它被执行并完成，
//      任务详情里实际发送的提示词包含无人值守说明（SC-108）；再提交一个会失败的任务，确认自动重试一次后转「失败」（SC-114 的真实部分）。
//  (c) CodexRealUpstream：主配置分别用「成员是 OpenAI Chat Completions 协议」和「成员是 Anthropic Messages 协议」
//      的 token group，用 Codex 经 TGW 完成一次纯文本回复与一次工具调用往返，都以 turn.completed 正常结束；
//      调用记录的 inbound_protocol 全为 responses、都标明经过了协议转换、token_group_id 与用量正确；
//      两种上游各重复 3 次（SC-117）。

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgw/internal/model"
)

// realUpstream 是 T163 用的真实上游的接入信息（来自环境变量）。
type realUpstream struct {
	baseURL string
	key     string
	model   string
}

// loadRealUpstream 读取真实上游的接入信息；任何一个变量缺失都返回 ok = false。
func loadRealUpstream() (realUpstream, bool) {
	u := realUpstream{
		baseURL: strings.TrimSpace(os.Getenv("TGW_T163_BASE_URL")),
		key:     strings.TrimSpace(os.Getenv("TGW_T163_KEY")),
		model:   strings.TrimSpace(os.Getenv("TGW_T163_MODEL")),
	}
	return u, u.baseURL != "" && u.key != "" && u.model != ""
}

// t163Detail 是任务详情里本测试关心的字段。
type t163Detail struct {
	drillTaskView
	UserPrompt string `json:"userPrompt"`
	FullPrompt string `json:"fullPrompt"`
	SpecPath   string `json:"specPath"`
	NoSpec     bool   `json:"noSpec"`
}

// getT163Detail 读取任务详情（含实际发送的提示词）。
func getT163Detail(t *testing.T, id int64) t163Detail {
	t.Helper()
	var v t163Detail
	r := gw.api(http.MethodGet, fmt.Sprintf("/api/tasks/%d", id), nil, &v)
	if r.status != http.StatusOK {
		t.Fatalf("读取任务 #%d 详情失败：status=%d body=%s", id, r.status, r.body)
	}
	return v
}

// t163RegisterAgent 经扫描接口登记一个本机真实的 agent 并启用它，主配置指向 mainGroup。
// 返回 agent 编号与它的对外 Key 的编号；测试结束后停用它（吊销 Key）。
func t163RegisterAgent(t *testing.T, kind model.AgentKind, mainGroup int64) (agentID, keyID int64, version string) {
	t.Helper()
	var scan struct {
		Found []struct {
			Kind    string `json:"kind"`
			Name    string `json:"name"`
			ExePath string `json:"exePath"`
			Version string `json:"version"`
		} `json:"found"`
	}
	r := gw.api(http.MethodPost, "/api/agents/scan", nil, &scan)
	if r.status != http.StatusOK {
		t.Fatalf("扫描失败：status=%d body=%s", r.status, r.body)
	}
	var pick *struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		ExePath string `json:"exePath"`
		Version string `json:"version"`
	}
	for i := range scan.Found {
		if scan.Found[i].Kind == string(kind) {
			pick = &scan.Found[i]
			break
		}
	}
	if pick == nil {
		t.Skipf("本机没有扫描到 %s，跳过", kind)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	r = gw.api(http.MethodPost, "/api/agents", map[string]any{
		"kind":    string(kind),
		"name":    uniqueName("t163-" + string(kind)),
		"exePath": pick.ExePath,
		"version": pick.Version,
	}, &created)
	if r.status != http.StatusCreated || created.ID == 0 {
		t.Fatalf("登记 %s 失败：status=%d body=%s", kind, r.status, r.body)
	}
	r = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/enable", created.ID), map[string]any{
		"ackUnattended": true,
		"mainGroupId":   mainGroup,
	}, nil)
	if r.status != http.StatusOK {
		t.Fatalf("启用 %s 失败：status=%d body=%s", kind, r.status, r.body)
	}
	var list []struct {
		ID  int64 `json:"id"`
		Key *struct {
			ID int64 `json:"id"`
		} `json:"key"`
	}
	r = gw.api(http.MethodGet, "/api/agents", nil, &list)
	if r.status != http.StatusOK {
		t.Fatalf("读取 agent 列表失败：status=%d body=%s", r.status, r.body)
	}
	for _, a := range list {
		if a.ID == created.ID && a.Key != nil {
			keyID = a.Key.ID
			break
		}
	}
	if keyID == 0 {
		t.Fatalf("启用后未找到 agent #%d 的 Key", created.ID)
	}
	t.Cleanup(func() {
		_ = gw.api(http.MethodPost, fmt.Sprintf("/api/agents/%d/disable", created.ID), nil, nil)
	})
	return created.ID, keyID, pick.Version
}

// t163CreateGroup 登记一个指向真实上游的上游与 token group，协议由 proto 指定（openai 或 anthropic）。
func t163CreateGroup(t *testing.T, u realUpstream, proto string) int64 {
	t.Helper()
	upID := mustCreate("/api/upstreams", map[string]any{
		"name":       uniqueName("t163-up-" + proto),
		"baseUrl":    u.baseURL,
		"protocol":   proto,
		"credential": u.key,
		"models":     []string{u.model},
	})
	return mustCreate("/api/groups", map[string]any{
		"modelName": uniqueName("t163-grp-" + proto),
		"members":   []map[string]any{{"upstreamId": upID, "upstreamModel": u.model, "weight": 1}},
	})
}

// t163Workdir 建一个带规格文档的临时工作目录，规格文档的内容是 body。
func t163Workdir(t *testing.T, body string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(filepath.Join(dir, "specs", "001-t163"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "specs", "001-t163", "spec.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestV2DrillRealScan 对应 T163 (a)：扫描准确（SC-107）。不消耗额度，但需要真实 agent，同样由环境变量开启。
func TestV2DrillRealScan(t *testing.T) {
	skipLegacyScheduler(t)
	if _, ok := loadRealUpstream(); !ok {
		t.Skip("未设置 TGW_T163_BASE_URL / TGW_T163_KEY / TGW_T163_MODEL，跳过真实环境验证（T163）")
	}
	reset(t)

	var scan struct {
		Found []struct {
			Kind    string `json:"kind"`
			ExePath string `json:"exePath"`
			Version string `json:"version"`
		} `json:"found"`
	}
	r := gw.api(http.MethodPost, "/api/agents/scan", nil, &scan)
	if r.status != http.StatusOK {
		t.Fatalf("扫描失败：status=%d body=%s", r.status, r.body)
	}
	if len(scan.Found) == 0 {
		t.Skip("本机没有扫描到任何 agent，无法验证版本一致性")
	}
	kinds := map[string]bool{}
	for _, f := range scan.Found {
		kinds[f.Kind] = true
		// 与规格 SC-107 的核对方法一致：直接运行 <可执行文件> --version，输出应与扫描到的版本号一致。
		out, err := exec.Command(f.ExePath, "--version").Output()
		if err != nil {
			t.Errorf("直接运行 %s --version 失败：%v", f.ExePath, err)
			continue
		}
		direct := strings.TrimSpace(string(out))
		t.Logf("SC-107 kind=%s exe=%s 扫描版本=%q 直接运行=%q", f.Kind, f.ExePath, f.Version, direct)
		if !strings.Contains(direct, f.Version) {
			t.Errorf("%s 扫描到的版本 %q 与直接运行 --version 的输出 %q 不一致（SC-107）", f.Kind, f.Version, direct)
		}
		if f.Version == "" {
			t.Errorf("%s 的版本号不应为空", f.Kind)
		}
	}
	// 本机只有配置目录、没有可执行文件的 agent 不被列出：登记表里只有 claude-code 与 codex 两种，
	// 所以结果里出现任何其他种类都是错的。
	for k := range kinds {
		if k != string(model.KindClaudeCode) && k != string(model.KindCodex) {
			t.Errorf("扫描结果里出现了未登记的种类 %q（SC-107：只有配置目录的 agent 不应被列出）", k)
		}
	}
	// 有配置目录但没有可执行文件：用一个只有 .gemini / .kiro 目录的路径做扫描范围，不应有新发现。
	empty := t.TempDir()
	for _, d := range []string{".gemini", ".kiro", ".config"} {
		if err := os.MkdirAll(filepath.Join(empty, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var scoped struct {
		Found []map[string]any `json:"found"`
	}
	r = gw.api(http.MethodPost, "/api/agents/scan", map[string]any{"paths": []string{empty}}, &scoped)
	if r.status != http.StatusOK {
		t.Fatalf("限定范围的扫描失败：status=%d body=%s", r.status, r.body)
	}
	if len(scoped.Found) != 0 {
		t.Errorf("只有配置目录、没有可执行文件的目录不应扫描出 agent，得到 %v（SC-107）", scoped.Found)
	}
	t.Logf("T163 (a) 通过：共发现 %d 个 agent（%v），版本均与直接运行 --version 一致", len(scan.Found), kinds)
}

// TestV2DrillRealClaudeCode 对应 T163 (b)：真实 Claude Code 冒烟。消耗少量真实额度。
func TestV2DrillRealClaudeCode(t *testing.T) {
	skipLegacyScheduler(t)
	u, ok := loadRealUpstream()
	if !ok {
		t.Skip("未设置 TGW_T163_BASE_URL / TGW_T163_KEY / TGW_T163_MODEL，跳过真实环境验证（T163）")
	}
	reset(t)
	groupID := t163CreateGroup(t, u, "anthropic")
	agentID, _, version := t163RegisterAgent(t, model.KindClaudeCode, groupID)
	t.Logf("T163 (b) 启用真实的 Claude Code %s（%s）", version, gw.base)

	// b1：一个最小任务——在工作目录下创建 hello.txt，内容为 done。
	cwd := t163Workdir(t, "# 冒烟测试\n\n在工作目录下创建 hello.txt，内容为一行 `done`，然后结束。\n")
	start := time.Now()
	taskID := submitDrillTask(t, cwd, "在工作目录下创建 hello.txt，内容为 done。不要做任何别的事情。", "high", agentID)
	done := waitCodexState(t, taskID, "done", 10*time.Minute)
	elapsed := time.Since(start)

	if len(done.Runs) != 1 || done.Runs[0].EndReason != "success" {
		t.Fatalf("应 1 次执行成功，得到 runs=%+v\n输出：\n%s", done.Runs, done.OutputTail)
	}
	if content, err := os.ReadFile(filepath.Join(cwd, "hello.txt")); err != nil {
		t.Fatalf("任务完成后工作目录里应有 hello.txt：%v\n输出：\n%s", err, done.OutputTail)
	} else if !strings.Contains(strings.TrimSpace(string(content)), "done") {
		t.Fatalf("hello.txt 的内容应包含 done，得到 %q", content)
	}
	if done.SessionID == nil || *done.SessionID == "" {
		t.Errorf("任务应记下 Claude Code 的会话标识")
	}
	d := getT163Detail(t, taskID)
	for _, want := range []string{"【无人值守说明】", "不会再回复你的任何消息", "由你自主决策", "不要向我提问", "严格按照规格文档", "仔细小心", "这个任务非常重要"} {
		if !strings.Contains(d.FullPrompt, want) {
			t.Errorf("实际发送的提示词应包含 %q（FR-128 / SC-108）\n提示词：\n%s", want, d.FullPrompt)
		}
	}
	if !strings.Contains(d.FullPrompt, "## 规格文档") || !strings.Contains(d.FullPrompt, d.SpecPath) {
		t.Errorf("实际发送的提示词应引用规格文档 %q（SC-108）\n提示词：\n%s", d.SpecPath, d.FullPrompt)
	}
	if strings.Contains(d.FullPrompt, "子 agent") {
		t.Errorf("没有配置子 agent 时提示词里不应出现关于子 agent 的指示（US5 场景 5）")
	}
	calls := queryCallsByRun(t, done.Runs[0].RunID)
	if len(calls) == 0 {
		t.Fatalf("这次执行应有调用记录")
	}
	for i, c := range calls {
		if c.InboundProtocol != "anthropic" || c.Converted != 0 || c.Outcome != "success" || c.TokenGroupID != groupID {
			t.Errorf("calls[%d] 不符预期：%+v", i, c)
		}
	}
	t.Logf("T163 (b1) 通过：真实 Claude Code 在 %.1f 秒内完成，calls=%d tokens in/out=%d/%d sessionId=%s",
		elapsed.Seconds(), len(calls), done.InputTokens, done.OutputTokens, *done.SessionID)

	// b2：一个会失败的任务——用「最长运行时长」制造确定性的非额度失败：规格文档要求做一件做不完的事
	// （逐个创建 400 个文件），而该 agent 的单次执行上限只有几十秒。进程必被 TGW 终止、记为超时，
	// 不依赖真实模型是否「自觉」报告失败。
	r := gw.api(http.MethodPatch, fmt.Sprintf("/api/agents/%d", agentID), map[string]any{"maxRunMs": int64(45_000)}, nil)
	if r.status != http.StatusOK {
		t.Fatalf("设置最长运行时长失败：status=%d body=%s", r.status, r.body)
	}
	t.Cleanup(func() {
		_ = gw.api(http.MethodPatch, fmt.Sprintf("/api/agents/%d", agentID), map[string]any{"maxRunMs": nil}, nil)
	})
	cwd2 := t163Workdir(t, "# 做不完的任务\n\n在工作目录下依次创建 400 个文件：f001.txt 到 f400.txt，每个文件里写一行它自己的文件名。\n必须一个一个地创建，不要用循环或脚本，不要合并步骤。全部创建完之前不要结束。\n")
	failID := submitDrillTask(t, cwd2, "严格按照规格文档：在工作目录下一个一个地创建 f001.txt 到 f400.txt，全部创建完之前不要结束。", "high", agentID)
	startFail := time.Now()
	fail := waitCodexState(t, failID, "failed", 10*time.Minute)
	if fail.AutoRetryCount != 1 {
		t.Errorf("非额度失败应自动重试恰好一次，得到自动重试 %d 次", fail.AutoRetryCount)
	}
	if len(fail.Runs) != 2 {
		t.Fatalf("应有 2 次执行（首次 + 自动重试），得到 %d：%+v", len(fail.Runs), fail.Runs)
	}
	if fail.Runs[0].EndReason != "timeout" || fail.Runs[1].EndReason != "timeout" {
		t.Errorf("两次执行都应因超过最长运行时长结束，得到 endReason %q / %q", fail.Runs[0].EndReason, fail.Runs[1].EndReason)
	}
	if fail.Runs[1].IsAutoRetry != true || fail.Runs[1].Resumed != true {
		t.Errorf("第 2 次执行应是自动重试且续接会话，得到 %+v", fail.Runs[1])
	}
	if fail.FailureReason == nil || !strings.Contains(*fail.FailureReason, "超过最长运行时长") {
		t.Errorf("失败原因应写明超过最长运行时长，得到 %v", fail.FailureReason)
	}
	// 失败的任务不得记成「等待额度」（spec SC-104：代码问题导致失败不能转「等待额度」）。
	if fail.State != "failed" {
		t.Errorf("任务应到达「失败」，得到 %q", fail.State)
	}
	if n := countCreatedFiles(t, cwd2); n >= 400 {
		t.Errorf("任务被超时终止，不应已经创建满 400 个文件，得到 %d 个", n)
	} else {
		t.Logf("T163 (b2) 超时终止时已创建 %d 个文件（证明进程确实在干活，不是空转）", n)
	}
	t.Logf("T163 (b2) 通过：超过最长运行时长的任务自动重试 1 次后转「失败」，用时 %.1f 秒，runs=%+v reason=%q",
		time.Since(startFail).Seconds(), fail.Runs, *fail.FailureReason)
}

// countCreatedFiles 数一数工作目录里有多少个 fNNN.txt。
func countCreatedFiles(t *testing.T, dir string) int {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "f*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return len(matches)
}

// TestV2DrillRealCodex 对应 T163 (c)：真实 Codex 打真实上游，两种协议各重复 3 次（SC-117）。消耗少量真实额度。
func TestV2DrillRealCodex(t *testing.T) {
	skipLegacyScheduler(t)
	u, ok := loadRealUpstream()
	if !ok {
		t.Skip("未设置 TGW_T163_BASE_URL / TGW_T163_KEY / TGW_T163_MODEL，跳过真实环境验证（T163）")
	}
	reset(t)
	groups := map[string]int64{
		"openai":    t163CreateGroup(t, u, "openai"),
		"anthropic": t163CreateGroup(t, u, "anthropic"),
	}
	agentID, _, version := t163RegisterAgent(t, model.KindCodex, groups["openai"])
	t.Logf("T163 (c) 启用真实的 Codex %s", version)

	const repeats = 3
	specBody := "# 冒烟测试\n\n第一步：在工作目录下创建 hello.txt，内容为一行 `done`（需要用到工具）。\n第二步：回复一行文字 `T163-CODEX-OK`，然后结束。\n"
	// 当前主配置组：启用时已是 openai 组。换组接口对「没有变化」返回 409，所以只在需要时才切。
	current := "openai"
	for _, proto := range []string{"openai", "anthropic"} {
		if proto != current {
			r := gw.api(http.MethodPut, fmt.Sprintf("/api/agents/%d/main-group", agentID), map[string]any{"groupId": groups[proto]}, nil)
			if r.status != http.StatusOK {
				t.Fatalf("把 Codex 的主配置切到 %s 组失败：status=%d body=%s", proto, r.status, r.body)
			}
			current = proto
			// 换组后确认 agent 对象里看到的确实是新组，避免后面 3 次都跑在旧组上而测试没发现。
			var a struct {
				Main *struct {
					GroupID int64 `json:"groupId"`
				} `json:"main"`
			}
			if r := gw.api(http.MethodGet, fmt.Sprintf("/api/agents/%d", agentID), nil, &a); r.status != http.StatusOK || a.Main == nil || a.Main.GroupID != groups[proto] {
				t.Fatalf("换组后 agent 的主配置应指向 %s 组（%d），得到 status=%d main=%+v", proto, groups[proto], r.status, a.Main)
			}
		}
		for i := 1; i <= repeats; i++ {
			cwd := t163Workdir(t, specBody)
			prompt := "在工作目录下创建 hello.txt（内容为 done），然后回复一行 T163-CODEX-OK 并结束。不要做任何别的事情。"
			taskID := submitDrillTask(t, cwd, prompt, "high", agentID)
			v := waitCodexState(t, taskID, "done", 10*time.Minute)
			if len(v.Runs) != 1 || v.Runs[0].EndReason != "success" {
				t.Fatalf("%s 第 %d 次：应 1 次执行成功，得到 runs=%+v\n输出：\n%s", proto, i, v.Runs, v.OutputTail)
			}
			if !strings.Contains(v.OutputTail, `"turn.completed"`) {
				t.Errorf("%s 第 %d 次：输出应以 turn.completed 结束（SC-117）\n输出：\n%s", proto, i, v.OutputTail)
			}
			if content, err := os.ReadFile(filepath.Join(cwd, "hello.txt")); err != nil {
				t.Errorf("%s 第 %d 次：工具调用应已创建 hello.txt：%v", proto, i, err)
			} else if !strings.Contains(strings.TrimSpace(string(content)), "done") {
				t.Errorf("%s 第 %d 次：hello.txt 内容应为 done，得到 %q", proto, i, content)
			}
			if !strings.Contains(v.OutputTail, "T163-CODEX-OK") {
				t.Errorf("%s 第 %d 次：输出应包含纯文本回复 T163-CODEX-OK\n输出：\n%s", proto, i, v.OutputTail)
			}
			calls := queryCallsByRun(t, v.Runs[0].RunID)
			if len(calls) < 2 {
				t.Fatalf("%s 第 %d 次：一次工具往返至少 2 次调用，实际 %d", proto, i, len(calls))
			}
			var sumIn, sumOut int64
			for j, c := range calls {
				if c.InboundProtocol != "responses" {
					t.Errorf("%s 第 %d 次 calls[%d]：inbound_protocol 应为 responses，得到 %q", proto, i, j, c.InboundProtocol)
				}
				if c.Converted != 1 {
					t.Errorf("%s 第 %d 次 calls[%d]：应标明经过了协议转换", proto, i, j)
				}
				if c.Outcome != "success" {
					t.Errorf("%s 第 %d 次 calls[%d]：outcome 应为 success，得到 %q", proto, i, j, c.Outcome)
				}
				if c.TokenGroupID != groups[proto] {
					t.Errorf("%s 第 %d 次 calls[%d]：token_group_id 应为 %d，得到 %d", proto, i, j, groups[proto], c.TokenGroupID)
				}
				sumIn += c.InputTokens
				sumOut += c.OutputTokens
			}
			// 用量「正确」：调用记录的用量大于 0，且任务上累计的用量等于这次执行各条调用记录之和（data-model 2.3 节）。
			if sumIn <= 0 || sumOut <= 0 {
				t.Errorf("%s 第 %d 次：调用记录的用量应大于 0，得到 in/out=%d/%d", proto, i, sumIn, sumOut)
			}
			if v.InputTokens != sumIn || v.OutputTokens != sumOut {
				t.Errorf("%s 第 %d 次：任务累计用量应等于调用记录之和，任务 in/out=%d/%d，调用记录合计 %d/%d",
					proto, i, v.InputTokens, v.OutputTokens, sumIn, sumOut)
			}
			t.Logf("SC-117 %s 第 %d/%d 次：通过，calls=%d tokens in/out=%d/%d", proto, i, repeats, len(calls), sumIn, sumOut)
		}
	}
	t.Logf("T163 (c) 通过：真实 Codex 经 TGW 对两种上游协议各完成 %d 次，结果一致", repeats)
}

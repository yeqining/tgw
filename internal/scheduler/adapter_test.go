package scheduler

// Options.AdapterFor 的单元测试：它让集成测试与演练给 kind = claude-code 的 agent 换上假 agent 的适配器，
// 而不必把假 agent 登记成第三种种类（规格 data-model 2.2 节的 kind 只有 claude-code 与 codex）。
// 三种情形：不设钩子走登记表；钩子命中用钩子的；钩子不命中回落到登记表。

import (
	"testing"

	"tgw/internal/agent"
	"tgw/internal/model"
)

// countingAdapter 包一层适配器，记下 Build 被调用了几次。
type countingAdapter struct {
	agent.Adapter
	built int
}

func (c *countingAdapter) Build(run agent.Run) ([]string, []string, string) {
	c.built++
	return c.Adapter.Build(run)
}

// TestAdapterForUnsetUsesRegistry：不设钩子时与改动前完全一样，按种类查登记表。
func TestAdapterForUnsetUsesRegistry(t *testing.T) {
	ts := newTestSched(t)
	if ad, ok := ts.sched.pickAdapter(model.KindClaudeCode); !ok || ad == nil {
		t.Fatal("不设钩子时应能从登记表取到 claude-code 的适配器")
	}
	// 夹具没有为 codex 登记 agent，但登记表本身有这一行
	if _, ok := ts.sched.pickAdapter(model.KindCodex); !ok {
		t.Error("登记表里应有 codex")
	}
	if _, ok := ts.sched.pickAdapter(model.AgentKind("no-such-kind")); ok {
		t.Error("未登记的种类不应取到适配器")
	}
}

// TestAdapterForOverrideUsed：钩子命中时，启动进程用的是钩子给的适配器拼出来的参数。
func TestAdapterForOverrideUsed(t *testing.T) {
	ts := newTestSched(t)
	fake := &countingAdapter{Adapter: agent.Fake{}}
	ts.sched.adapterFn = func(kind model.AgentKind) (agent.Adapter, bool) {
		if kind == model.KindClaudeCode {
			return fake, true
		}
		return nil, false
	}
	ts.Start()
	ts.submit("a", model.TaskMedium)
	ts.Drain()

	if fake.built != 1 {
		t.Fatalf("启动执行应经钩子给的适配器 Build 一次，得到 %d", fake.built)
	}
	// 假 agent 的参数是 --script <json> --kind claude-code，不含真实 Claude Code 的 -p
	args := ts.log.args(0)
	if !hasArgPair(args, "--kind", "claude-code") || !hasArg(args, "--script") {
		t.Errorf("应按假 agent 的方式拼参数，得到 %v", args)
	}
	if hasArg(args, "-p") {
		t.Errorf("不应再带真实 Claude Code 的 -p：%v", args)
	}
}

// TestAdapterForOverrideMissFallsBack：钩子设了但对这个种类不认，回落到登记表。
func TestAdapterForOverrideMissFallsBack(t *testing.T) {
	ts := newTestSched(t)
	ts.sched.adapterFn = func(model.AgentKind) (agent.Adapter, bool) { return nil, false }
	ts.Start()
	ts.submit("a", model.TaskMedium)
	ts.Drain()

	args := ts.log.args(0)
	if !hasArgPair(args, "--output-format", "stream-json") {
		t.Errorf("钩子不命中时应回落到登记表（真实 Claude Code 的参数），得到 %v", args)
	}
}

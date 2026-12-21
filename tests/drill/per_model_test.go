package drill

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// sleepUntil 真实时钟睡到指定的 Unix 毫秒时刻。
func sleepUntil(atMS int64) {
	if d := time.Until(time.UnixMilli(atMS)); d > 0 {
		time.Sleep(d)
	}
}

// TestS2QuotaResetsWithoutTraffic 对应规格 FR-020、FR-049（2026-12-21 修订）：配额耗尽下架到上游给的重置时间；
// 重置时间之前每满一个试探间隔（演练设置里是 8 秒）放行一次调用作为试探；到期后不发任何请求，
// 状态由进程里每秒一次的主动推进上架，看板在 5 秒内自己变回「在架」（SC-006）。
func TestS2QuotaResetsWithoutTraffic(t *testing.T) {
	reset(t)
	fakeA.set("quota_exhausted", map[string]any{"resetIn": 1})
	b := newKey(t, "s2q", upA)

	// 配额耗尽：组里只有这一个成员，没有可改投的，调用失败，这个模型下架。
	if r := b.chat(false); r.status != http.StatusBadGateway {
		t.Fatalf("配额耗尽时调用应失败：status=%d body=%s", r.status, r.body)
	}
	if !waitState(upA, "ejected", 5*time.Second) {
		t.Fatal("配额耗尽后 A 应下架")
	}
	u := gw.upstream(upA)
	if u.Runtime.Reason != "quota_exhausted" || u.Runtime.RecoverAt == nil || u.Runtime.Since == nil || len(u.Runtime.Models) != 1 ||
		u.Runtime.Models[0].Model != modelFake || u.Runtime.Models[0].EffectiveState != "ejected" ||
		u.Runtime.Models[0].Reason != "quota_exhausted" || u.Runtime.Models[0].NextTrialAt == nil {
		t.Fatalf("看板应显示下架原因、重置时间与逐个模型的状态：%+v", u.Runtime)
	}
	since, trialAt := *u.Runtime.Since, *u.Runtime.Models[0].NextTrialAt
	if d := trialAt - since; d != 8000 {
		t.Errorf("下一次试探应在一个试探间隔（演练设置 8 秒）之后：得到 %d 毫秒", d)
	}

	// 重置时间之前：到了试探时刻，调用作为试探发出；上游仍配额耗尽，保持下架并把下一次试探推后。
	hits := fakeA.requests()
	sleepUntil(trialAt + 300) // 毫秒
	if r := b.chat(false); r.status != http.StatusBadGateway {
		t.Fatalf("试探应被上游以配额耗尽拒绝：status=%d body=%s", r.status, r.body)
	}
	if got := fakeA.requests(); got != hits+1 {
		t.Errorf("试探应恰好向上游发一次请求：之前 %d 次，之后 %d 次", hits, got)
	}
	u = gw.upstream(upA)
	if u.Runtime.EffectiveState != "ejected" || u.Runtime.Since == nil || *u.Runtime.Since != since ||
		u.Runtime.Models[0].NextTrialAt == nil || *u.Runtime.Models[0].NextTrialAt <= trialAt {
		t.Errorf("试探失败后应保持下架、开始时间不变、下一次试探推后：%+v", u.Runtime)
	}
	// 上游给的重置时间从这次试探起重新计算。
	resetAt := *u.Runtime.RecoverAt
	hits = fakeA.requests()

	// 之后不再发任何请求，也不读上游的状态——读取上游状态的接口自己会推进到期的迁移，读了就测不出定时推进。
	// 只轮询事件列表（它不碰健康状态）：到期上架会记一条「窗口已重置」的事件，看它距重置时间多久出现。
	sleepUntil(resetAt)
	var relistedAt int64
	var seen int
	deadline := time.Now().Add(10 * time.Second)
	path := fmt.Sprintf("/api/events?objectType=upstream&objectId=%d&type=upstream_relisted", upA)
	for {
		var relisted struct {
			Items []struct {
				Reason string `json:"reason"`
				Detail string `json:"detail"`
			} `json:"items"`
		}
		if r := gw.api("GET", path, nil, &relisted); r.status == http.StatusOK && len(relisted.Items) > 0 {
			relistedAt, seen = time.Now().UnixMilli(), len(relisted.Items)
			if seen != 1 || relisted.Items[0].Reason != "窗口已重置" ||
				!strings.Contains(relisted.Items[0].Detail, `"model":"`+modelFake+`"`) {
				t.Errorf("到期上架应记一条「窗口已重置」的事件并写明模型：%+v", relisted.Items)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("重置时间已过 10 秒，没有任何请求，仍未出现到期上架的事件")
		}
		time.Sleep(100 * time.Millisecond)
	}
	lag := relistedAt - resetAt
	t.Logf("SC-006：上游给的重置时间过后 %d 毫秒，没有任何请求，进程里的定时推进让 A 重新上架并记了事件", lag)
	if lag > 5000 {
		t.Errorf("重置时间过后应在 5 秒内变回在架（规格 FR-049、SC-006），实际用了 %d 毫秒", lag)
	}
	if u := gw.upstream(upA); u.Runtime.EffectiveState != "serving" || len(u.Runtime.Models) != 1 ||
		u.Runtime.Models[0].EffectiveState != "serving" {
		t.Errorf("到期后看板应显示 A 在架：%+v", u.Runtime)
	}
	if got := fakeA.requests(); got != hits {
		t.Errorf("等待期间不应再有请求发往上游：之前 %d 次，之后 %d 次", hits, got)
	}
}

// TestS8ProbeCoversEveryModel 对应规格 FR-025（2026-12-21 修订）：立即检测对上游的每个模型各发一次请求，
// 结果逐个模型给出，调用日志里每个模型各有一条探测记录。
func TestS8ProbeCoversEveryModel(t *testing.T) {
	reset(t)
	const second = modelFake + "-second"
	id := mustCreate("/api/upstreams", map[string]any{"name": "Multi", "baseUrl": fakeB.base, "protocol": "openai",
		"credential": "sk-drill-multi", "models": []string{modelFake, second}})
	t.Cleanup(func() { _ = gw.api("DELETE", fmt.Sprintf("/api/upstreams/%d?confirm=true", id), nil, nil) })

	hits := fakeB.requests()
	var probe struct {
		OK      bool `json:"ok"`
		Status  int  `json:"status"`
		Results []struct {
			Model       string `json:"model"`
			OK          bool   `json:"ok"`
			Status      int    `json:"status"`
			InputTokens *int64 `json:"inputTokens"`
		} `json:"results"`
	}
	if r := gw.api("POST", fmt.Sprintf("/api/upstreams/%d/probe", id), nil, &probe); r.status != http.StatusOK || !probe.OK || probe.Status != http.StatusOK {
		t.Fatalf("立即检测应成功：status=%d body=%s", r.status, r.body)
	}
	if len(probe.Results) != 2 || probe.Results[0].Model != modelFake || probe.Results[1].Model != second {
		t.Fatalf("应按模型列表的顺序逐个模型给出结果：%+v", probe.Results)
	}
	for i, res := range probe.Results {
		if !res.OK || res.Status != http.StatusOK || res.InputTokens == nil || *res.InputTokens == 0 {
			t.Errorf("第 %d 个模型的检测应成功并带用量：%+v", i+1, res)
		}
	}
	if got := fakeB.requests(); got != hits+2 {
		t.Errorf("每个模型应各发一次请求：之前 %d 次，之后 %d 次", hits, got)
	}
	var probes int
	for _, c := range gw.calls("probe=1") {
		if c.ModelName == "(探测) Multi/"+modelFake || c.ModelName == "(探测) Multi/"+second {
			probes++
		}
	}
	if probes != 2 {
		t.Errorf("调用日志里每个模型应各有一条探测记录，得到 %d 条", probes)
	}
	// 两个模型都在架，上游是在架。
	if u := gw.upstream(id); u.Runtime.EffectiveState != "serving" || len(u.Runtime.Models) != 2 {
		t.Errorf("模型全部在架时上游应是在架：%+v", u.Runtime)
	}
}

package routing

import (
	"math/rand"
	"testing"

	"tgw/internal/model"
)

func TestPickExcludesFailedMembers(t *testing.T) {
	cands := []Candidate{{UpstreamID: 1}, {UpstreamID: 2}, {UpstreamID: 3}}
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 50; i++ {
		got, ok := Pick(cands, model.ProtocolOpenAI, map[int64]bool{2: true}, r)
		if !ok || got.UpstreamID == 2 {
			t.Fatalf("已失败的成员不应再被选中：ok=%v id=%d", ok, got.UpstreamID)
		}
	}
	if _, ok := Pick(cands, model.ProtocolOpenAI, map[int64]bool{1: true, 2: true, 3: true}, ok3()); ok {
		t.Fatal("全部排除后应当没有候选")
	}
	if _, ok := Pick(nil, model.ProtocolOpenAI, nil, r); ok {
		t.Fatal("没有候选时应当返回 false")
	}
}

func ok3() *rand.Rand { return rand.New(rand.NewSource(1)) }

// TestPickDedupesMembers 对应规格 FR-002：同一个上游可以有多条成员（各用一个模型），它们是不同的候选；
// 同一个成员在候选里出现两次时只参与一次，权重不被重复计算。
func TestPickDedupesMembers(t *testing.T) {
	// 同一上游的两个模型：两条不同的成员，都可以被选到。
	two := []Candidate{
		{UpstreamID: 1, UpstreamModel: "m1", Weight: 1},
		{UpstreamID: 1, UpstreamModel: "m2", Weight: 1},
	}
	r := rand.New(rand.NewSource(3))
	seen := map[string]int{}
	for i := 0; i < 2000; i++ {
		got, ok := Pick(two, model.ProtocolOpenAI, nil, r)
		if !ok {
			t.Fatal("同上游的两个模型都应可选")
		}
		seen[got.UpstreamModel]++
	}
	if len(seen) != 2 {
		t.Fatalf("两个成员都应被选到过：%v", seen)
	}
	// 候选里同一个成员出现两次：只算一次。否则它的权重会被重复计算（这里会是 3:1 而不是 2:1）。
	dup := []Candidate{
		{UpstreamID: 1, UpstreamModel: "m1", Weight: 1},
		{UpstreamID: 1, UpstreamModel: "m1", Weight: 1},
		{UpstreamID: 2, UpstreamModel: "m1", Weight: 1},
	}
	r = rand.New(rand.NewSource(42))
	count := map[int64]int{}
	for i := 0; i < 20000; i++ {
		got, _ := Pick(dup, model.ProtocolOpenAI, nil, r)
		count[got.UpstreamID]++
	}
	if ratio := float64(count[1]) / 20000; ratio < 0.47 || ratio > 0.53 {
		t.Errorf("重复出现的成员只应算一次，分配比例应约为 0.5，得到 %.3f", ratio)
	}
	if c := (Candidate{UpstreamID: 7, UpstreamModel: "x"}); c.Key() == (Candidate{UpstreamID: 7, UpstreamModel: "y"}).Key() {
		t.Error("同上游不同模型的成员应有不同的键")
	}
}

func TestPickPrefersSameProtocol(t *testing.T) {
	cands := []Candidate{
		{UpstreamID: 1, Protocol: model.ProtocolAnthropic, Weight: 1},
		{UpstreamID: 2, Protocol: model.ProtocolOpenAI, Weight: 100},
	}
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 50; i++ {
		got, _ := Pick(cands, model.ProtocolAnthropic, nil, r)
		if got.UpstreamID != 1 {
			t.Fatalf("有同协议成员时必须选同协议的，得到 %d", got.UpstreamID)
		}
	}
	// 同协议的成员都已被排除时，才轮到需要转换的成员。
	got, ok := Pick(cands, model.ProtocolAnthropic, map[int64]bool{1: true}, r)
	if !ok || got.UpstreamID != 2 {
		t.Fatalf("没有同协议成员时应回退到其他协议：ok=%v id=%d", ok, got.UpstreamID)
	}
}

func TestPickWeightedAndShare(t *testing.T) {
	heavy := []Candidate{{UpstreamID: 1, Weight: 3}, {UpstreamID: 2, Weight: 1}}
	r := rand.New(rand.NewSource(42))
	count := map[int64]int{}
	for i := 0; i < 20000; i++ {
		got, _ := Pick(heavy, model.ProtocolOpenAI, nil, r)
		count[got.UpstreamID]++
	}
	if ratio := float64(count[1]) / 20000; ratio < 0.72 || ratio > 0.78 {
		t.Errorf("权重 3:1 的分配比例约为 0.75，得到 %.3f", ratio)
	}
	// 恢复期的份额 0.2 与权重相乘。
	r = rand.New(rand.NewSource(42))
	count = map[int64]int{}
	recovery := []Candidate{{UpstreamID: 1, Weight: 1, Share: 0.2}, {UpstreamID: 2, Weight: 1}}
	for i := 0; i < 20000; i++ {
		got, _ := Pick(recovery, model.ProtocolOpenAI, nil, r)
		count[got.UpstreamID]++
	}
	if ratio := float64(count[1]) / 20000; ratio < 0.13 || ratio > 0.19 {
		t.Errorf("份额 0.2 的成员应约占 1/6，得到 %.3f", ratio)
	}
	// 没有设置权重与份额的候选按常规值参与。
	seen := map[int64]bool{}
	for i := 0; i < 500; i++ {
		got, ok := Pick([]Candidate{{UpstreamID: 1}, {UpstreamID: 2}}, model.ProtocolOpenAI, nil, r)
		if !ok {
			t.Fatal("默认权重与份额的候选应可被选中")
		}
		seen[got.UpstreamID] = true
	}
	if !seen[1] || !seen[2] {
		t.Error("两个默认候选都应被选到过")
	}
}

func TestPickAffinity(t *testing.T) {
	cands := []Candidate{
		{UpstreamID: 1, Weight: 1, Affinity: true},
		{UpstreamID: 2, Weight: 100},
	}
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 20; i++ {
		got, _ := Pick(cands, model.ProtocolOpenAI, nil, r)
		if got.UpstreamID != 1 {
			t.Fatalf("会话粘滞命中的成员应优先，得到 %d", got.UpstreamID)
		}
	}
	// 粘滞的成员已不可选（被排除）时照常选别的。
	if got, _ := Pick(cands, model.ProtocolOpenAI, map[int64]bool{1: true}, r); got.UpstreamID != 2 {
		t.Error("粘滞成员被排除后应选其他成员")
	}
	// 同协议优先级高于粘滞。
	mixed := []Candidate{
		{UpstreamID: 1, Weight: 1, Affinity: true, Protocol: model.ProtocolOpenAI},
		{UpstreamID: 2, Weight: 1, Protocol: model.ProtocolAnthropic},
	}
	if got, _ := Pick(mixed, model.ProtocolAnthropic, nil, r); got.UpstreamID != 2 {
		t.Error("同协议成员应优先于粘滞到其他协议的成员")
	}
}

// Package routing 负责选路：在 token group 的可选成员里挑出一个（规格 FR-003、FR-004）。
// 它是纯函数，不依赖存储与健康状态；调用方先把不可选的成员过滤掉。
package routing

import (
	"math/rand"
	"strconv"

	"tgw/internal/model"
)

// Candidate 是一个可选的成员。
type Candidate struct {
	UpstreamID    int64
	UpstreamModel string
	Weight        int64
	Protocol      model.Protocol
	// Share 是流量份额：常规为 1，恢复期为降低的份额（规格 FR-018）。
	Share float64
	// Affinity 为真表示会话粘滞命中的成员，仍然可选时优先选它（规格 User Story 9）。
	Affinity bool
}

// Key 是成员的标识：上游 + 上游模型。同一个上游可以有多条成员，所以只凭 UpstreamID 区分不了成员。
func (c Candidate) Key() string {
	return strconv.FormatInt(c.UpstreamID, 10) + "\x00" + c.UpstreamModel
}

// Pick 选出一个候选。规则依次是：
//  1. 排除本次调用里已经失败的成员；
//  2. 同一个成员（上游 + 上游模型）只参与一次——同一个上游可以有多条成员（规格 FR-002），
//     但同一条成员在候选里出现两次没有意义，会让它的权重被重复计算；
//  3. 同协议成员优先——有与入站协议相同的成员时，需要转换的成员不参与；
//  4. 会话粘滞命中的成员优先；
//  5. 在余下的候选里按「权重 × 份额」加权随机。
func Pick(cands []Candidate, inbound model.Protocol, exclude map[int64]bool, r *rand.Rand) (Candidate, bool) {
	pool := make([]Candidate, 0, len(cands))
	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		if exclude[c.UpstreamID] {
			continue
		}
		key := c.Key()
		if seen[key] {
			continue
		}
		seen[key] = true
		pool = append(pool, c)
	}
	if len(pool) == 0 {
		return Candidate{}, false
	}
	same := filter(pool, func(c Candidate) bool { return c.Protocol == inbound })
	if len(same) > 0 {
		pool = same
	}
	sticky := filter(pool, func(c Candidate) bool { return c.Affinity })
	if len(sticky) > 0 {
		pool = sticky
	}
	// 权重与份额没有设置（≤ 0）时都按常规值 1 处理。
	total := 0.0
	for _, c := range pool {
		total += mass(c)
	}
	x := r.Float64() * total
	for _, c := range pool {
		x -= mass(c)
		if x < 0 {
			return c, true
		}
	}
	return pool[len(pool)-1], true
}

func filter(in []Candidate, keep func(Candidate) bool) []Candidate {
	out := make([]Candidate, 0, len(in))
	for _, c := range in {
		if keep(c) {
			out = append(out, c)
		}
	}
	return out
}

// mass 是「权重 × 份额」；权重缺省为 1，份额缺省为常规份额。
func mass(c Candidate) float64 {
	w := c.Weight
	if w <= 0 {
		w = 1
	}
	share := c.Share
	if share <= 0 {
		share = 1
	}
	return float64(w) * share
}

package gateway

import (
	"bytes"
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	mathrand "math/rand"
	"sync"
	"sync/atomic"
	"time"

	"tgw/internal/model"
	"tgw/internal/routing"
)

const routeCapacity = 50000

// 会话、项目和公共前缀使用不同的键空间，共用有界 LRU。只保留摘要和成员身份。
type routeEntry struct {
	key      string
	member   string
	upstream int64
	expires  int64
	seq      uint64
	sent     []string
}

type routeIndex struct {
	mu      sync.Mutex
	secret  [32]byte
	seq     atomic.Uint64
	entries map[string]*list.Element
	recent  list.List
}

func newRouteIndex() *routeIndex {
	x := &routeIndex{entries: make(map[string]*list.Element)}
	rand.Read(x.secret[:])
	return x
}

func (x *routeIndex) digest(scope string, b []byte) string {
	mac := hmac.New(sha256.New, x.secret[:])
	mac.Write([]byte(scope))
	mac.Write([]byte{0})
	mac.Write(b)
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func (x *routeIndex) remove(e *list.Element) {
	delete(x.entries, e.Value.(routeEntry).key)
	x.recent.Remove(e)
}

func (x *routeIndex) get(key string, now int64) routeEntry {
	x.mu.Lock()
	defer x.mu.Unlock()
	if e := x.entries[key]; e != nil {
		v := e.Value.(routeEntry)
		if v.expires > now {
			x.recent.MoveToFront(e)
			return v
		}
		x.remove(e)
	}
	return routeEntry{}
}

func (x *routeIndex) save(v routeEntry) {
	if v.key == "" {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if old := x.entries[v.key]; old != nil {
		if old.Value.(routeEntry).seq > v.seq {
			return
		}
		x.remove(old)
	}
	x.entries[v.key] = x.recent.PushFront(v)
	if x.recent.Len() > routeCapacity {
		x.remove(x.recent.Back())
	}
}

// 指纹仅使用提示内容。排除每轮变化的请求参数，保留工具、系统及历史消息的顺序。
// 按字节近似分层，避免引入模型专用 tokenizer。短请求不建立公共前缀索引。
func (x *routeIndex) prefixes(scope string, body []byte) []string {
	var p struct{ Tools, System, Instructions, Messages, Input json.RawMessage }
	if json.Unmarshal(body, &p) != nil {
		return nil
	}
	var b bytes.Buffer
	for _, part := range []json.RawMessage{p.Tools, p.System, p.Instructions, p.Messages, p.Input} {
		b.Write(part[:min(len(part), (512<<10)-b.Len())])
		b.WriteByte(0)
		if b.Len() >= 512<<10 {
			break
		}
	}
	mac := hmac.New(sha256.New, x.secret[:])
	mac.Write([]byte(scope))
	prev := 0
	var keys []string
	for _, n := range []int{16 << 10, 64 << 10, 256 << 10, 512 << 10} {
		if b.Len() < n {
			break
		}
		mac.Write(b.Bytes()[prev:n])
		keys = append(keys, hex.EncodeToString(mac.Sum(nil)[:16]))
		prev = n
	}
	return keys
}

type routePlan struct {
	strategy, session, project, scope string
	seq                               uint64
	previous                          routeEntry
	prefixes                          []string
	body                              []byte
	meta                              meta
}

func (h *Handler) routePlan(ctx context.Context, g *model.TokenGroup, call *model.Call, inbound model.Protocol, m meta, body []byte) *routePlan {
	var key int64
	if call.KeyID != nil {
		key = *call.KeyID
	}
	p := &routePlan{strategy: g.RoutingStrategy, seq: h.routes.seq.Add(1), meta: m, body: body,
		scope: fmt.Sprintf("%d/%d/%s/%s", key, g.ID, inbound, g.RoutingStrategy)}
	call.RoutingStrategy, call.SessionSource = p.strategy, m.Source
	if m.Session != "" {
		call.SessionHash = h.routes.digest(p.scope+"/session/"+m.Source, []byte(m.Session))
		if p.strategy != model.RouteRandom && p.strategy != model.RoutePrimary && (m.Source != "user" || p.strategy == model.RouteLegacy) {
			p.session = "s/" + call.SessionHash
			p.previous = h.routes.get(p.session, h.now())
		}
	}
	if p.strategy == model.RouteCache && len(body) >= 16<<10 {
		p.prefixes = h.routes.prefixes(p.scope+"/in", body)
	}
	if p.strategy == model.RouteCache {
		if key != 0 && m.TaskRunID != "" {
			if id, err := h.Store.RunProject(ctx, m.TaskRunID, key); err == nil && id > 0 {
				p.project = fmt.Sprintf("p/%s/%d", p.scope, id)
			}
		}
	}
	return p
}

func (p *routePlan) success(x *routeIndex, call *model.Call, c routing.Candidate, sent []byte, now int64) {
	v := routeEntry{key: p.session, member: c.Key(), upstream: c.UpstreamID, seq: p.seq, expires: now + time.Hour.Milliseconds()}
	if p.previous.member != "" {
		call.AffinityHit = p.previous.member == v.member
		call.AffinityChanged = !call.AffinityHit
		if call.AffinityChanged && call.SwitchReason == "" {
			call.SwitchReason = "member_changed"
		}
	}
	x.save(v)
	if p.strategy != model.RouteCache {
		return
	}
	v.expires = now + 5*time.Minute.Milliseconds()
	v.key = p.project
	x.save(v)
	if len(p.prefixes) == 0 {
		return
	}
	v.sent = x.prefixes(p.scope+"/out/"+string(c.Protocol), sent)
	if len(v.sent) == 0 {
		return
	}
	for _, k := range p.prefixes {
		v.key = "f/" + k
		x.save(v)
	}
}

// 先查入站摘要缩小候选，再核对转换后的实际前缀，避免为组内全部模型重复转换。
func (h *Handler) cacheMember(p *routePlan, snap *model.Snapshot, inbound model.Protocol, pool []routing.Candidate) (string, string) {
	checked := map[string]bool{}
	best, match := 0, ""
	for i := len(p.prefixes) - 1; i >= 0; i-- {
		v := h.routes.get("f/"+p.prefixes[i], h.now())
		if v.member == "" || checked[v.member] {
			continue
		}
		checked[v.member] = true
		for _, c := range pool {
			if c.Key() != v.member || c.Share < 1 {
				continue
			}
			body, _, err := h.prepareRequest(inbound, snap.Upstreams[c.UpstreamID], c.UpstreamModel, p.meta, p.body)
			if err != nil {
				continue
			}
			keys := h.routes.prefixes(p.scope+"/out/"+string(c.Protocol), body)
			for j := 0; j < min(len(keys), len(v.sent)) && keys[j] == v.sent[j]; j++ {
				if j+1 > best {
					best, match = j+1, c.Key()
				}
			}
		}
	}
	if best > 0 {
		return match, "prefix"
	}
	if p.project != "" {
		return h.routes.get(p.project, h.now()).member, "project"
	}
	return "", ""
}

func (h *Handler) memberReason(c routing.Candidate) string {
	st := h.Health.MemberStatus(c.UpstreamID, c.UpstreamModel)
	if st == nil {
		return "removed"
	}
	if st.State == model.StatePinnedOff {
		return "pinned_off"
	}
	if st.Reason != "" {
		return string(st.Reason)
	}
	if st.BackoffUntil != nil {
		return "rate_limited"
	}
	return "unavailable"
}

func (h *Handler) pick(snap *model.Snapshot, g *model.TokenGroup, inbound model.Protocol, exclude map[string]bool, p *routePlan, call *model.Call) (routing.Candidate, bool) {
	var pool, same []routing.Candidate
	prior := p.previous
	unavailable := "removed"
	for _, m := range g.Members {
		u := snap.Upstreams[m.UpstreamID]
		if u == nil {
			continue
		}
		c := routing.Candidate{UpstreamID: u.ID, UpstreamModel: m.UpstreamModel, Protocol: u.Protocol, Weight: m.Weight}
		if exclude[c.Key()] {
			continue
		}
		ok, share, _ := h.Health.Selectable(u.ID, m.UpstreamModel)
		if prior.member == c.Key() && call.SwitchReason == "" {
			switch {
			case !ok:
				unavailable = h.memberReason(c)
			case share < 1:
				unavailable = "recovery"
			default:
				unavailable = "protocol"
			}
		}
		if !ok {
			continue
		}
		c.Share = share
		pool = append(pool, c)
		if c.Protocol == inbound {
			same = append(same, c)
		}
	}
	if len(same) > 0 {
		pool = same
	}
	reason := "weighted"
	found := false
	for i, c := range pool {
		if c.Share < 1 {
			continue
		}
		match := prior.member == c.Key()
		if p.strategy == model.RouteLegacy {
			match = prior.upstream == c.UpstreamID
		}
		if match {
			pool[i].Affinity = true
			found = true
			reason = "session"
			if p.strategy == model.RouteLegacy {
				reason = "upstream"
			}
		}
	}
	if prior.member != "" && !found && call.SwitchReason == "" {
		call.SwitchReason = unavailable
	}
	if !found && p.strategy == model.RouteCache {
		target, why := h.cacheMember(p, snap, inbound, pool)
		for i, c := range pool {
			if c.Share >= 1 && c.Key() == target {
				pool[i].Affinity = true
				reason = why
			}
		}
	}
	if p.strategy == model.RoutePrimary {
		best := -1
		for i, c := range pool {
			if c.Share >= 1 && (best < 0 || c.Weight > pool[best].Weight) {
				best = i
			}
		}
		if best >= 0 {
			pool[best].Affinity = true
			reason = "primary"
		}
	}
	call.RoutingReason = reason
	// 同一会话的并发首轮使用相同随机种子，成功前不写绑定。
	if p.session != "" && prior.member == "" && p.strategy != model.RouteLegacy {
		seedBytes, _ := hex.DecodeString(call.SessionHash)
		seed := binary.BigEndian.Uint64(seedBytes)
		return routing.Pick(pool, inbound, nil, mathrand.New(mathrand.NewSource(int64(seed))))
	}
	h.randMu.Lock()
	defer h.randMu.Unlock()
	return routing.Pick(pool, inbound, nil, h.rnd)
}

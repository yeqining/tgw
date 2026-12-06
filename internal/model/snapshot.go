package model

import (
	"crypto/rand"
	"encoding/hex"
	"sync/atomic"
)

// OwnerKey 唯一标识阈值的挂靠对象。
type OwnerKey struct {
	Type OwnerType
	ID   int64
}

// Snapshot 是某一时刻的全部配置，只读。写事务提交后整体替换（research.md D-9）。
type Snapshot struct {
	Version    uint64
	Upstreams  map[int64]*Upstream
	Groups     map[int64]*TokenGroup
	Keys       map[int64]*IssuedKey
	KeyByHash  map[string]*IssuedKey
	Thresholds map[OwnerKey][]*Threshold
	Settings   Settings
	byModel    map[string]int64
}

// NewSnapshot 构造快照并建立索引。
func NewSnapshot(version uint64, ups []*Upstream, groups []*TokenGroup, keys []*IssuedKey,
	ths []*Threshold, settings Settings) *Snapshot {
	s := &Snapshot{
		Version:    version,
		Upstreams:  make(map[int64]*Upstream, len(ups)),
		Groups:     make(map[int64]*TokenGroup, len(groups)),
		Keys:       make(map[int64]*IssuedKey, len(keys)),
		KeyByHash:  make(map[string]*IssuedKey, len(keys)),
		Thresholds: make(map[OwnerKey][]*Threshold),
		Settings:   settings,
		byModel:    make(map[string]int64, len(groups)),
	}
	for _, u := range ups {
		s.Upstreams[u.ID] = u
	}
	for _, g := range groups {
		s.Groups[g.ID] = g
		s.byModel[g.ModelName] = g.ID
	}
	for _, k := range keys {
		s.Keys[k.ID] = k
		s.KeyByHash[hex.EncodeToString(k.KeyHash)] = k
	}
	for _, t := range ths {
		key := OwnerKey{Type: t.OwnerType, ID: t.OwnerID}
		s.Thresholds[key] = append(s.Thresholds[key], t)
	}
	return s
}

// ThresholdsFor 返回挂在某个对象上的全部阈值。
func (s *Snapshot) ThresholdsFor(t OwnerType, id int64) []*Threshold {
	return s.Thresholds[OwnerKey{Type: t, ID: id}]
}

// GroupByModel 按模型名查找 token group。
func (s *Snapshot) GroupByModel(name string) *TokenGroup {
	id, ok := s.byModel[name]
	if !ok {
		return nil
	}
	return s.Groups[id]
}

// KeyAllowsGroup 报告 Key 是否绑定了某个 token group。
func (s *Snapshot) KeyAllowsGroup(k *IssuedKey, groupID int64) bool {
	for _, id := range k.GroupIDs {
		if id == groupID {
			return true
		}
	}
	return false
}

// Holder 以原子方式保存当前快照。
type Holder struct {
	v atomic.Pointer[Snapshot]
}

// Load 返回当前快照；尚未初始化时返回一个空快照。
func (h *Holder) Load() *Snapshot {
	if s := h.v.Load(); s != nil {
		return s
	}
	return NewSnapshot(0, nil, nil, nil, nil, DefaultSettings())
}

// Store 替换当前快照。
func (h *Holder) Store(s *Snapshot) { h.v.Store(s) }

const idAlphabet = "0123456789abcdefghijklmnopqrstuv"

// NewRequestID 生成 26 位的随机请求标识（128 位随机数的 base32 小写编码）。
func NewRequestID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic("crypto/rand 不可用：" + err.Error())
	}
	out := make([]byte, 0, 26)
	var acc uint64
	var bits uint
	for _, b := range buf {
		acc = acc<<8 | uint64(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out = append(out, idAlphabet[(acc>>bits)&31])
		}
	}
	if bits > 0 {
		out = append(out, idAlphabet[(acc<<(5-bits))&31])
	}
	return string(out)
}

// RandomHex 返回 n 字节随机数的十六进制表示。
func RandomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand 不可用：" + err.Error())
	}
	return hex.EncodeToString(buf)
}

// NewKeyPlaintext 生成对外 Key 的明文：sk-tgw- 加 40 位十六进制随机串。
func NewKeyPlaintext() string { return "sk-tgw-" + RandomHex(20) }

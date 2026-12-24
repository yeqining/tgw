package workertools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"tgw/internal/acceptance"
	"tgw/internal/model"
)

// 策略的规范化、校验与判定（契约第 5、10.4、10.7 节）。

// Decision 是一次调用的策略判定。
type Decision int

const (
	// Auto：授权内直接执行（approve_once）。
	Auto Decision = iota
	// Human：等人决定（suspend）。
	Human
	// Hard：硬拒绝（deny）。
	Hard
)

func (d Decision) String() string {
	switch d {
	case Auto:
		return "授权内"
	case Human:
		return "等人决定"
	default:
		return "硬拒绝"
	}
}

// DefaultPolicy 是没有提交 execution 时的策略（契约 10.7）：工作根内可读、可写，每次写入都等人批准。
func DefaultPolicy() model.ExecutionPolicy {
	return model.ExecutionPolicy{
		ReadRoots: []string{rootSelf}, WriteRoots: []string{rootSelf},
		CreateRoots: []string{}, ModifyRoots: []string{}, RequiredFiles: []model.RequiredFile{}, DebugCheckIDs: []int64{},
	}
}

// NormalizePolicy 校验并规范化一项策略：缺省补齐、目录数组排序去重。失败时返回给使用者看的原因。
// in 为 nil 时是默认策略。
func NormalizePolicy(in *model.ExecutionPolicy) (model.ExecutionPolicy, error) {
	p := DefaultPolicy()
	if in == nil {
		return p, nil
	}
	var err error
	read, explicitRead := in.ReadRoots, in.ReadRoots != nil
	write, explicitWrite := in.WriteRoots, in.WriteRoots != nil
	if explicitRead {
		if p.ReadRoots, err = normalizeRoots(read, "可读范围"); err != nil {
			return p, err
		}
	}
	if explicitWrite {
		if p.WriteRoots, err = normalizeRoots(write, "可写范围"); err != nil {
			return p, err
		}
	}
	if p.CreateRoots, err = normalizePreAuth(in.CreateRoots, p.WriteRoots, "预授权新建目录"); err != nil {
		return p, err
	}
	if p.ModifyRoots, err = normalizePreAuth(in.ModifyRoots, p.WriteRoots, "预授权修改目录"); err != nil {
		return p, err
	}
	files, err := normalizeRequiredFiles(in.RequiredFiles, p.ReadRoots, p.WriteRoots)
	if err != nil {
		return p, err
	}
	p.RequiredFiles = files
	if len(in.DebugCheckIDs) > 0 {
		return p, errors.New("调试检查在后续任务开放，本次提交不能带 debugCheckIds")
	}
	p.DebugCheckIDs = []int64{}
	return p, nil
}

// normalizeRoots 校验一组目录（可以是工作根 `.`），返回排序去重后的写法。
func normalizeRoots(roots []string, what string) ([]string, error) {
	out := make([]string, 0, len(roots))
	seen := map[string]bool{}
	for _, r := range roots {
		v, reason := ValidateRelPath(r, true)
		if reason != "" {
			return nil, fmt.Errorf("%s「%s」不是合法的相对路径：%s", what, r, reason)
		}
		if PathExcluded("", v, true, nil) {
			return nil, fmt.Errorf("%s「%s」在排除项里（版本控制、运行数据、缓存与敏感文件）", what, r)
		}
		if k := strings.ToLower(v); !seen[k] {
			seen[k] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out, nil
}

// normalizePreAuth 校验免批目录：每一项都是工作根的真子目录（不能是 `.`），且被写根覆盖。
func normalizePreAuth(roots, writeRoots []string, what string) ([]string, error) {
	out, err := normalizeRoots(roots, what)
	if err != nil {
		return nil, err
	}
	for _, r := range out {
		if r == rootSelf {
			return nil, fmt.Errorf("%s不能是工作根本身：免批目录必须是它的子目录", what)
		}
		if !InRoots(writeRoots, r) {
			return nil, fmt.Errorf("%s「%s」不在可写范围内", what, r)
		}
	}
	return out, nil
}

// normalizeRequiredFiles 校验必交物：路径唯一、可读可写、不在排除项里，change 取 create / modify / either。
func normalizeRequiredFiles(files []model.RequiredFile, readRoots, writeRoots []string) ([]model.RequiredFile, error) {
	out := make([]model.RequiredFile, 0, len(files))
	seen := map[string]bool{}
	for _, f := range files {
		v, reason := ValidateRelPath(f.Path, false)
		if reason != "" {
			return nil, fmt.Errorf("必交文件「%s」不是合法的相对路径：%s", f.Path, reason)
		}
		if PathExcluded("", v, false, nil) {
			return nil, fmt.Errorf("必交文件「%s」在排除项里", f.Path)
		}
		if excludedInDelivery(v) {
			return nil, fmt.Errorf("必交文件「%s」落在验收的排除项里（004）", f.Path)
		}
		switch f.Change {
		case model.ChangeCreate, model.ChangeModify, model.ChangeEither:
		default:
			return nil, fmt.Errorf("必交文件「%s」的 change 只能是 create、modify 或 either，实际是 %q", f.Path, f.Change)
		}
		if !InRoots(writeRoots, v) || !InRoots(readRoots, v) {
			return nil, fmt.Errorf("必交文件「%s」必须同时在可读与可写范围内", f.Path)
		}
		if k := strings.ToLower(v); seen[k] {
			return nil, fmt.Errorf("必交文件「%s」重复", f.Path)
		} else {
			seen[k] = true
		}
		out = append(out, model.RequiredFile{Path: v, Change: f.Change})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// excludedInDelivery 用 004 的排除表检查一条文件路径（各目录段按目录、文件本身按文件）。
func excludedInDelivery(rel string) bool {
	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		if acceptance.Excluded(seg, i < len(segs)-1) {
			return true
		}
	}
	return false
}

// canonicalPolicy 是规范 JSON 的形状：字段顺序固定，数组不为 nil（空数组写成 []）。
type canonicalPolicy struct {
	V             int                  `json:"v"`
	ReadRoots     []string             `json:"readRoots"`
	WriteRoots    []string             `json:"writeRoots"`
	CreateRoots   []string             `json:"createRoots"`
	ModifyRoots   []string             `json:"modifyRoots"`
	RequiredFiles []model.RequiredFile `json:"requiredFiles"`
	DebugCheckIDs []int64              `json:"debugCheckIds"`
}

// CanonicalJSON 返回规范 JSON 文本与摘要（`sha256:` 加 64 位小写十六进制）。
func CanonicalJSON(p model.ExecutionPolicy) (string, string) {
	c := canonicalPolicy{
		V: 1, ReadRoots: nonNil(p.ReadRoots), WriteRoots: nonNil(p.WriteRoots), CreateRoots: nonNil(p.CreateRoots),
		ModifyRoots: nonNil(p.ModifyRoots), RequiredFiles: nonNil(p.RequiredFiles), DebugCheckIDs: nonNil(p.DebugCheckIDs),
	}
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return string(b), "sha256:" + hex.EncodeToString(sum[:])
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// ParsePolicy 解析冻结在绑定里的策略文本（空串按默认策略），并重新规范化——库里的文本写坏了会被发现。
func ParsePolicy(text string) (model.ExecutionPolicy, error) {
	if text == "" {
		return DefaultPolicy(), nil
	}
	var p model.ExecutionPolicy
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		return DefaultPolicy(), fmt.Errorf("冻结的策略不是合法 JSON：%w", err)
	}
	return NormalizePolicy(&p)
}

// Classify 按冻结的策略判定一次调用（契约 10.4 的表）。不碰文件系统。
// kind 是 list / search / read / create / patch，target 是已校验的相对路径（`.` 是根），
// change 取 "" / create / modify。返回判定与原因（Auto 时为空串）。
func Classify(p model.ExecutionPolicy, kind, target, change string) (Decision, string) {
	switch change {
	case model.ChangeCreate:
		if !InRoots(p.WriteRoots, target) {
			return Hard, "目标不在可写范围内"
		}
		if InRoots(p.CreateRoots, target) {
			return Auto, ""
		}
		return Human, "新建未预授权：需要逐次批准"
	case model.ChangeModify:
		if !InRoots(p.WriteRoots, target) {
			return Hard, "目标不在可写范围内"
		}
		if !InRoots(p.ReadRoots, target) {
			return Hard, "修改的目标必须同时可读"
		}
		if InRoots(p.ModifyRoots, target) {
			return Auto, ""
		}
		return Human, "修改未预授权：需要逐次批准"
	default:
		if InRoots(p.ReadRoots, target) {
			return Auto, ""
		}
		return Hard, "目标不在可读范围内"
	}
}

package workertools

// 预授权调试检查（契约第 11 节）：冻结清单、提交时的调试资格、启动前核对、在独立副本上运行与结果映射。
// 这里只返回结果与证据，不写任务状态；已确认的写回执由调度器传进来（DebugContext）。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"tgw/internal/acceptance"
	"tgw/internal/model"
)

// CheckPath 是冻结清单里的一个固定文件：工作根内的规范路径与内容摘要。
type CheckPath struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// CheckSpec 是提交时冻结的一项调试检查（契约 11.2）。
type CheckSpec struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Args   []string `json:"args"`
	Report string   `json:"report"`
	// Definition 是提交时的预设定义原文；DefinitionDigest 是它的 SHA-256（与 acceptance.Run 记的版本同一算法）。
	Definition       json.RawMessage `json:"definition"`
	DefinitionDigest string          `json:"definitionDigest"`
	// Program 是解析后的唯一绝对路径；ProgramDigest 是程序文件的 SHA-256。
	Program       string      `json:"program"`
	ProgramDigest string      `json:"programDigest"`
	TimeoutSec    int         `json:"timeoutSec"`
	Protected     []CheckPath `json:"protected"`
	Mutable       []string    `json:"mutable"`
}

// DefaultCheckTimeoutSec 是预设不写超时时实际生效的秒数，与正式验收（acceptance 的 execute）一致。
const DefaultCheckTimeoutSec = 300

// DebugManifest 是冻结在绑定上的调试清单：按 id 排序的检查与全量快照清单（`[路径, 摘要]`）。
type DebugManifest struct {
	V        int         `json:"v"`
	Checks   []CheckSpec `json:"checks"`
	Snapshot [][2]string `json:"snapshot"`
}

// Find 按 id 找一项冻结的检查。
func (m *DebugManifest) Find(id string) *CheckSpec {
	if m == nil {
		return nil
	}
	for i := range m.Checks {
		if m.Checks[i].ID == id {
			return &m.Checks[i]
		}
	}
	return nil
}

// ParseDebugManifest 解析冻结的调试清单；空串表示没有调试授权（返回 nil, nil）。
func ParseDebugManifest(text string) (*DebugManifest, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var m DebugManifest
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return nil, fmt.Errorf("冻结的调试清单不是合法 JSON：%w", err)
	}
	if m.V != 1 {
		return nil, fmt.Errorf("冻结的调试清单版本 %d 不认识", m.V)
	}
	return &m, nil
}

// DefinitionDigest 是预设定义的摘要：与 acceptance.Run 记的版本同一算法（定义 JSON 的 SHA-256）。
func DefinitionDigest(p model.CheckPreset) string {
	definition, _ := json.Marshal(p)
	return digestBytes(definition)
}

// DebugContext 是调试检查在执行前需要的外部事实（契约 11.3）。
type DebugContext struct {
	// Manifest 是这一轮冻结的调试清单；nil 表示没有调试授权。
	Manifest *DebugManifest
	// Receipts 是本轮已确认的写回执：规范目标（小写）→ 写后摘要。
	Receipts map[string]string
}

// SetDebugContext 给这一次打开的引擎配上调试检查要的事实（引擎按调用打开，用完即关）。
func (e *Engine) SetDebugContext(dc DebugContext) { e.debug = dc }

// normalizeDebugPaths 校验并规范化一项预设的调试字段（契约 11.1）。返回排序去重后的两组路径。
func normalizeDebugPaths(p model.CheckPreset) (protected, mutable []string, err error) {
	fix := func(name string, in []string) ([]string, error) {
		out := make([]string, 0, len(in))
		for _, raw := range in {
			if strings.ContainsAny(raw, "*?[") {
				return nil, fmt.Errorf("%s 不能用通配符：%q", name, raw)
			}
			path, reason := ValidateRelPath(raw, false)
			if reason != "" {
				return nil, fmt.Errorf("%s 里的 %q 不合法：%s", name, raw, reason)
			}
			for _, seg := range strings.Split(path, "/") {
				if acceptance.Excluded(seg, true) || acceptance.Excluded(seg, false) {
					return nil, fmt.Errorf("%s 里的 %q 落在交付快照的排除项里", name, raw)
				}
			}
			out = append(out, path)
		}
		sort.Strings(out)
		return uniqStrings(out), nil
	}
	if protected, err = fix("protectedPaths", p.ProtectedPaths); err != nil {
		return nil, nil, err
	}
	if mutable, err = fix("mutablePaths", p.MutablePaths); err != nil {
		return nil, nil, err
	}
	all := append(append([]string{}, protected...), mutable...)
	for i := range all {
		for j := range all {
			if i != j && IsSubRoot(all[i], all[j]) {
				return nil, nil, fmt.Errorf("protectedPaths 与 mutablePaths 不得重叠：%q 与 %q", all[i], all[j])
			}
		}
	}
	return protected, mutable, nil
}

func uniqStrings(v []string) []string {
	out := v[:0]
	for i, s := range v {
		if i == 0 || s != v[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// programCandidates 在受控 PATH 下列出一个程序名的全部候选（不看当前目录）。
func programCandidates(program string) []string {
	if filepath.IsAbs(program) {
		return []string{filepath.Clean(program)}
	}
	if strings.ContainsAny(program, `/\:`) || program == "." {
		return nil
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		if filepath.Ext(program) != "" {
			exts = []string{""}
		} else {
			exts = []string{}
			for _, ext := range filepath.SplitList(os.Getenv("PATHEXT")) {
				if ext != "" {
					exts = append(exts, ext)
				}
			}
			if len(exts) == 0 {
				exts = []string{".com", ".exe", ".bat", ".cmd"}
			}
		}
	}
	var out []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, program+ext)
			if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
				out = append(out, filepath.Clean(cand))
			}
		}
	}
	return out
}

// resolveProgram 把预设的程序固定成唯一的绝对路径并记下它的摘要（契约 11.1）。
func resolveProgram(program string) (abs, digest string, err error) {
	candidates := programCandidates(program)
	seen := map[string]bool{}
	uniq := make([]string, 0, len(candidates))
	for _, c := range candidates {
		key := strings.ToLower(c)
		if !seen[key] {
			seen[key] = true
			uniq = append(uniq, c)
		}
	}
	switch len(uniq) {
	case 0:
		return "", "", fmt.Errorf("无法把检查程序 %q 固定成唯一的绝对路径", program)
	case 1:
	default:
		return "", "", fmt.Errorf("检查程序 %q 在 PATH 里有 %d 个候选，无法唯一确定", program, len(uniq))
	}
	if err := verifyProgramFile(uniq[0]); err != nil {
		return "", "", err
	}
	sum, err := digestOfFile(uniq[0])
	if err != nil {
		return "", "", err
	}
	return uniq[0], sum, nil
}

// verifyProgramFile 核对一个路径是普通文件、不是链接或重解析点。
func verifyProgramFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("检查程序不可用：%v", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("检查程序不是普通文件")
	}
	if _, _, reparse, err := statIdentity(path); err != nil || reparse {
		return errors.New("检查程序是链接或重解析点")
	}
	return nil
}

func digestOfFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// digestManaged 读工作根里的一个普通文件并算内容摘要（链接、非常规文件、超过单文件上限都是失败）。
func (e *Engine) digestManaged(rel string) (string, *Failure) {
	if reason := e.linksOnPath(rel); reason != "" {
		return "", fail(CodeDenied, reason)
	}
	info, err := e.root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return "", fail(CodeMissing, "文件不存在")
	}
	if err != nil {
		return "", fail(CodeIO, "无法访问文件："+shortErr(err))
	}
	if !info.Mode().IsRegular() {
		return "", fail(CodeInvalid, "目标不是普通文件")
	}
	if _, links, reparse, err := statIdentity(filepath.Join(e.rootPath, filepath.FromSlash(rel))); err == nil && (reparse || links > 1) {
		return "", fail(CodeDenied, "目标是链接、重解析点或有多个硬链接")
	}
	if info.Size() > MaxFileBytes {
		return "", fail(CodeTooLarge, "文件超过 4 MiB")
	}
	b, err := e.root.ReadFile(rel)
	if err != nil {
		return "", fail(CodeIO, "读取失败："+shortErr(err))
	}
	return digestBytes(b), nil
}

// BuildDebugManifest 校验调试资格并冻结调试清单（契约 11.1、11.2）。root 是工作根；presets 是提交时的全部
// 预设；ids 是策略里的 debugCheckIds（已排序去重）。失败时返回给使用者看的原因。
func BuildDebugManifest(ctx context.Context, root string, presets []model.CheckPreset, ids []string) (*DebugManifest, error) {
	eng, err := Open(root, nil)
	if err != nil {
		return nil, err
	}
	defer eng.Close()
	byID := map[string]model.CheckPreset{}
	for _, p := range presets {
		byID[p.ID] = p
	}
	m := &DebugManifest{V: 1, Checks: []CheckSpec{}, Snapshot: [][2]string{}}
	for _, id := range ids {
		p, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("没有编号为 %q 的检查预设", id)
		}
		if p.Disabled {
			return nil, fmt.Errorf("检查预设 %q 已停用", id)
		}
		if err := acceptance.Validate(p); err != nil {
			return nil, fmt.Errorf("检查预设 %q：%w", id, err)
		}
		protected, mutable, err := normalizeDebugPaths(p)
		if err != nil {
			return nil, fmt.Errorf("检查预设 %q：%w", id, err)
		}
		if len(protected) == 0 {
			return nil, fmt.Errorf("检查预设 %q 没有声明固定文件（protectedPaths），不开放调试", id)
		}
		program, digest, err := resolveProgram(p.Program)
		if err != nil {
			return nil, fmt.Errorf("检查预设 %q：%w", id, err)
		}
		definition, _ := json.Marshal(p)
		spec := CheckSpec{
			ID: p.ID, Name: p.Name, Args: append([]string{}, p.Args...), Report: p.Report,
			Definition:       definition,
			DefinitionDigest: digestBytes(definition),
			Program:          program,
			ProgramDigest:    digest,
			TimeoutSec:       p.TimeoutSec,
			Protected:        make([]CheckPath, 0, len(protected)),
			Mutable:          mutable,
		}
		for _, path := range protected {
			sum, f := eng.digestManaged(path)
			if f != nil {
				return nil, fmt.Errorf("检查预设 %q 的固定文件 %s：%s", id, path, f.Summary)
			}
			spec.Protected = append(spec.Protected, CheckPath{Path: path, Digest: sum})
		}
		m.Checks = append(m.Checks, spec)
	}
	entries, err := acceptance.List(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("无法冻结检查快照：%w", err)
	}
	for _, e := range entries {
		m.Snapshot = append(m.Snapshot, [2]string{e.Path, e.Digest})
	}
	return m, nil
}

// LockCheck 锁定一项正式检查预设（004 检查边界第 5 点、006 契约 11.5）：程序固定成唯一的绝对路径并记摘要，
// 声明的固定文件逐个记摘要；没有声明固定文件时只锁程序。锁定的程序路径就是正式验收要运行的那个。
func LockCheck(root string, p model.CheckPreset) (*model.CheckLock, error) {
	eng, err := Open(root, nil)
	if err != nil {
		return nil, err
	}
	defer eng.Close()
	protected, _, err := normalizeDebugPaths(p)
	if err != nil {
		return nil, err
	}
	program, digest, err := resolveProgram(p.Program)
	if err != nil {
		return nil, err
	}
	lock := &model.CheckLock{ID: p.ID, Program: program, ProgramDigest: digest}
	for _, path := range protected {
		sum, f := eng.digestManaged(path)
		if f != nil {
			return nil, fmt.Errorf("固定文件 %s：%s", path, f.Summary)
		}
		lock.Protected = append(lock.Protected, model.LockedFile{Path: path, Digest: sum})
	}
	return lock, nil
}

// VerifyCheckLock 核对提交时锁定的事实是否仍然成立；返回空串表示成立，否则是给使用者看的原因。
func VerifyCheckLock(root string, lock model.CheckLock) string {
	if err := verifyProgramFile(lock.Program); err != nil {
		return "检查程序已替换或不可用：" + err.Error()
	}
	if sum, err := digestOfFile(lock.Program); err != nil || sum != lock.ProgramDigest {
		return "检查程序已被替换"
	}
	if len(lock.Protected) == 0 {
		return ""
	}
	eng, err := Open(root, nil)
	if err != nil {
		return "工作根不可用：" + err.Error()
	}
	defer eng.Close()
	for _, p := range lock.Protected {
		cur, f := eng.digestManaged(p.Path)
		if f != nil {
			return "固定文件缺失或不可读：" + p.Path + "（" + f.Summary + "）"
		}
		if cur != p.Digest {
			return "固定文件已变化：" + p.Path
		}
	}
	return ""
}

// prepareCheck 是调试检查的启动前核对（契约 11.3）：程序身份、固定文件、变更范围，然后算交付摘要。
func (e *Engine) prepareCheck(plan *Plan) *Failure {
	dc := e.debug
	if dc.Manifest == nil {
		return fail(CodeDenied, "没有调试授权")
	}
	spec := dc.Manifest.Find(plan.Target)
	if spec == nil {
		return fail(CodeDenied, "检查预设没有预授权："+plan.Target)
	}
	// 2. 程序身份。
	if err := verifyProgramFile(spec.Program); err != nil {
		return fail(CodeDenied, "检查程序已替换或不可用："+err.Error())
	}
	sum, err := digestOfFile(spec.Program)
	if err != nil || sum != spec.ProgramDigest {
		return fail(CodeDenied, "检查程序已被替换，拒绝启动")
	}
	// 3. 固定文件。
	for _, p := range spec.Protected {
		cur, f := e.digestManaged(p.Path)
		if f != nil {
			return fail(CodeDenied, "固定文件缺失或不可读："+p.Path+"（"+f.Summary+"）")
		}
		if cur != p.Digest {
			return fail(CodeDenied, "固定文件已变化："+p.Path)
		}
	}
	// 4. 变更范围：与提交时冻结的快照比较，变化只能落在可变路径下，并能归属到本轮已确认的写回执。
	entries, err := acceptance.List(context.Background(), e.rootPath)
	if err != nil {
		return fail(CodeIO, "无法核对检查输入："+err.Error())
	}
	frozen := make(map[string]string, len(dc.Manifest.Snapshot))
	for _, pair := range dc.Manifest.Snapshot {
		frozen[strings.ToLower(pair[0])] = pair[1]
	}
	cur := make(map[string]string, len(entries))
	for _, entry := range entries {
		cur[strings.ToLower(entry.Path)] = entry.Digest
	}
	for _, entry := range entries {
		before, existed := frozen[strings.ToLower(entry.Path)]
		if existed && before == entry.Digest {
			continue
		}
		if !InRoots(spec.Mutable, entry.Path) {
			return fail(CodeDenied, "检查输入在允许变化的范围之外发生了变化："+entry.Path)
		}
		if dc.Receipts[strings.ToLower(entry.Path)] != entry.Digest {
			return fail(CodeDenied, "变化无法归属到本轮的写入回执："+entry.Path)
		}
	}
	for _, pair := range dc.Manifest.Snapshot {
		if _, ok := cur[strings.ToLower(pair[0])]; !ok {
			return fail(CodeDenied, "检查输入被删除："+pair[0])
		}
	}
	fingerprint, err := acceptance.Fingerprint(context.Background(), e.rootPath)
	if err != nil {
		return fail(CodeIO, "无法固定检查输入："+err.Error())
	}
	// 定义原文里的程序换成已固定的绝对路径：运行的只能是冻结时确认过的那个程序。
	var preset model.CheckPreset
	if err := json.Unmarshal(spec.Definition, &preset); err != nil {
		return fail(CodeIO, "冻结的检查定义无法解析")
	}
	preset.Program = spec.Program
	plan.Check = &CheckRun{Spec: *spec, Fingerprint: fingerprint, Preset: preset}
	return nil
}

// CheckRun 是一次通过启动前核对的调试检查的计划。
type CheckRun struct {
	Spec        CheckSpec
	Fingerprint string
	Preset      model.CheckPreset
}

// applyCheck 在独立副本上运行调试检查并映射结果（契约 11.3）：通过 → ok；未通过 → check_failed（声明的失败）；
// 异常 → io。执行后再核对一次程序身份与工作根，不一致则结果无效。
func (e *Engine) applyCheck(ctx context.Context, plan *Plan, stop func() bool) Outcome {
	run := plan.Check
	if stop != nil && stop() {
		return failedOutcome(CodeInterrupted, "执行已要求停止")
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if stop != nil {
		done := make(chan struct{})
		defer close(done)
		go func() {
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					if stop() {
						cancel()
						return
					}
				}
			}
		}()
	}
	results, _ := acceptance.Run(runCtx, e.rootPath, run.Fingerprint, []model.CheckPreset{run.Preset})
	if stop != nil && stop() {
		return Outcome{Result: Result{OK: false, Code: CodeInterrupted, Summary: "执行已要求停止", Version: run.Spec.DefinitionDigest},
			Status: model.ActionFailed, Diff: checkDiff(run.Spec, "interrupted", -1, 0)}
	}
	if err := e.CheckIdentity(e.identity); err != nil {
		return failedOutcome(CodeIO, "检查执行后工作根身份变化，结果无效")
	}
	if err := verifyProgramFile(run.Spec.Program); err != nil {
		return failedOutcome(CodeIO, "检查执行后程序身份变化，结果无效")
	}
	if sum, err := digestOfFile(run.Spec.Program); err != nil || sum != run.Spec.ProgramDigest {
		return failedOutcome(CodeIO, "检查执行后程序身份变化，结果无效")
	}
	exit := -1
	var r model.CheckResult
	if len(results) == 1 {
		r = results[0]
		if r.ExitCode != nil {
			exit = *r.ExitCode
		}
	} else {
		r = model.CheckResult{ID: run.Spec.ID, Name: run.Spec.Name, Status: "error", Summary: "检查没有返回结果"}
	}
	diff := checkDiff(run.Spec, r.Status, exit, r.DurationMS)
	data := map[string]any{"id": run.Spec.ID, "status": r.Status, "exitCode": exit, "durationMs": r.DurationMS,
		"presetDigest": run.Spec.DefinitionDigest, "debug": true}
	switch {
	case r.Status == "passed":
		return Outcome{Result: Result{OK: true, Code: CodeOK,
			Summary: fmt.Sprintf("调试检查通过：%s（退出码 0，用时 %d 毫秒）", r.Name, r.DurationMS), Version: run.Spec.DefinitionDigest, Data: data},
			Status: model.ActionConfirmed, Diff: diff}
	case r.Status == "failed":
		return Outcome{Result: Result{OK: false, Code: CodeCheckFailed,
			Summary: fmt.Sprintf("调试检查未通过：%s（退出码 %d，用时 %d 毫秒）", r.Name, exit, r.DurationMS), Version: run.Spec.DefinitionDigest, Data: data},
			Status: model.ActionConfirmed, Diff: diff}
	default:
		return Outcome{Result: Result{OK: false, Code: CodeIO,
			Summary: "调试检查未能完成：" + r.Summary, Version: run.Spec.DefinitionDigest, Data: data},
			Status: model.ActionFailed, Diff: diff}
	}
}

// checkDiff 是调试检查的脱敏证据（契约 11.3）：不存进程输出与报告正文。
func checkDiff(spec CheckSpec, status string, exitCode int, durationMS int64) string {
	b, _ := json.Marshal(map[string]any{"kind": "check", "preset": spec.DefinitionDigest, "status": status,
		"exitCode": exitCode, "durationMs": durationMS})
	return string(b)
}

// CheckEvidence 是调试检查动作行 `diff` 里的证据。
type CheckEvidence struct {
	Kind       string `json:"kind"`
	Preset     string `json:"preset"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exitCode"`
	DurationMS int64  `json:"durationMs"`
}

// ParseCheckEvidence 解析调试检查的证据；不是调试检查的 diff 时返回 nil。
func ParseCheckEvidence(diff string) *CheckEvidence {
	var ev CheckEvidence
	if err := json.Unmarshal([]byte(diff), &ev); err != nil || ev.Kind != "check" {
		return nil
	}
	return &ev
}

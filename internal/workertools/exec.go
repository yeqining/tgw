package workertools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"tgw/internal/model"
)

// 执行前的核对与写意图（Prepare）、实际的文件操作（Apply）。契约第 10.8 节。

// 测试钩子：生产路径是根句柄上的操作；测试注入「改名前的并发修改」与「写时磁盘满」。
var (
	writeNewFile  = defaultWriteNew
	writeTempFile = defaultWriteTemp
	renameFile    = atomicReplace
)

// Result 是回给宿主的工具结果（plan 第 4 节的共用输出形状）。
type Result struct {
	OK         bool   `json:"ok"`
	Code       string `json:"code"`
	Summary    string `json:"summary"`
	Version    string `json:"version,omitempty"`
	Data       any    `json:"data,omitempty"`
	NextOffset *int   `json:"nextOffset,omitempty"`
}

// Outcome 是一次执行的结果与收尾状态（写进 worker_actions）。
type Outcome struct {
	Result      Result
	Status      string // confirmed / failed / unknown
	AfterDigest string
	Diff        string
}

// Plan 是一次通过核对的调用的执行计划。读类在 Prepare 里已经把结果算好；写类带着新内容与写前事实。
type Plan struct {
	Verdict
	Call           *Call
	Content        []byte
	BeforeIdentity string
	BeforeDigest   string
	Parents        []string
	Read           *Result
	// Check 只在 kind 为 check 时非空：一次通过启动前核对的调试检查（契约第 11.3 节）。
	Check *CheckRun
}

// Prepare 在执行之前重新核对一遍（契约 10.5、10.8 第 1、2 步）：参数、排除项、链接、策略、写前事实。
// 失败时是声明的失败（模型看到原因、本轮继续），不是关联失败。
func (e *Engine) Prepare(p model.ExecutionPolicy, alias string, args []byte) (*Plan, *Failure) {
	return e.PrepareWithApproval(p, alias, args, nil)
}

// PrepareWithApproval 由调度器先核对会话、代次、策略版本与一次性授权号。
// 逐次批准只允许执行审阅过的那次写入，不能越过硬拒绝、链接与文件版本核对。
func (e *Engine) PrepareWithApproval(p model.ExecutionPolicy, alias string, args []byte, ix *model.WorkerInteraction) (*Plan, *Failure) {
	c, f := ParseArgs(alias, args)
	if f != nil {
		return nil, f
	}
	plan := &Plan{Verdict: Verdict{Tool: alias, Kind: c.Kind, Target: c.Target, Change: c.Change, ArgsDigest: c.Digest}, Call: c}
	if c.Kind == "check" {
		// 调试检查：编号不是路径，先按策略核授权，再做启动前核对（程序、固定文件、变更范围）。
		if d, reason := Classify(p, c.Kind, c.Target, ""); d != Auto {
			return nil, fail(CodeDenied, "授权不成立："+reason)
		}
		if f := e.prepareCheck(plan); f != nil {
			return nil, f
		}
		return plan, nil
	}
	isDir := c.Kind == "list" || c.Kind == "search"
	if PathExcluded(e.rootPath, c.Target, isDir, e.excludeAbs) {
		return nil, fail(CodeDenied, "目标在排除项里（版本控制、运行数据、缓存、敏感文件或 TGW 自己的数据目录）")
	}
	if reason := e.linksOnPath(c.Target); reason != "" {
		return nil, fail(CodeDenied, reason)
	}
	if why := e.writeBlocked(c.Change, c.Target); why != "" {
		return nil, fail(CodeDenied, why)
	}
	d, reason := Classify(p, c.Kind, c.Target, c.Change)
	if d == Human {
		if ix == nil || ix.Decision != model.InteractApproveOnce || !ix.Delivered || ix.AuthorizationID == "" || ix.ExpireReason != "" ||
			ix.Consumed || ix.Tool != alias || ix.Target != c.Target || ix.ArgsDigest != c.Digest || c.Change == "" || ix.AfterDigest == "" {
			return nil, fail(CodeDenied, "未取得与该写入匹配的一次性授权")
		}
	} else if d != Auto {
		return nil, fail(CodeDenied, "授权不成立："+reason)
	}
	switch c.Kind {
	case "list", "search":
		if f := e.checkDir(c.Target); f != nil {
			return nil, f
		}
	case "read":
		r, f := e.prepareRead(c)
		if f != nil {
			return nil, f
		}
		plan.Read = r
	case "create":
		if f := e.prepareCreate(c, plan); f != nil {
			return nil, f
		}
	case "patch":
		if f := e.preparePatch(c, plan); f != nil {
			return nil, f
		}
	}
	if d == Human && (plan.BeforeDigest != ix.BeforeDigest || plan.AfterDigest != ix.AfterDigest) {
		return nil, fail(CodeConflict, "写入版本与审批时不一致")
	}
	return plan, nil
}

// checkDir 核对列举与查询的目标是一个存在的目录。
func (e *Engine) checkDir(rel string) *Failure {
	info, err := e.root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return fail(CodeMissing, "目录不存在")
	}
	if err != nil {
		return fail(CodeIO, "无法访问目录："+shortErr(err))
	}
	if !info.IsDir() {
		return fail(CodeInvalid, "目标不是目录")
	}
	return nil
}

// prepareRead 读出请求的那一段（按完整 UTF-8 字符截断）并算出整文件摘要。
func (e *Engine) prepareRead(c *Call) (*Result, *Failure) {
	data, f := e.readText(c.Target)
	if f != nil {
		return nil, f
	}
	digest := digestBytes(data)
	if c.Offset > len(data) {
		return nil, fail(CodeInvalid, fmt.Sprintf("offset %d 超出文件长度 %d", c.Offset, len(data)))
	}
	if c.Offset > 0 && c.Version != digest {
		return nil, fail(CodeConflict, "文件自上一段读取后已变化，请从头重新读取")
	}
	end := min(c.Offset+c.Length, len(data))
	seg := data[c.Offset:end]
	for len(seg) > 0 && !utf8.Valid(seg) {
		seg = seg[:len(seg)-1] // 至多退三个字节就回到完整字符的边界
	}
	r := &Result{OK: true, Code: CodeOK, Summary: fmt.Sprintf("已读取 %d 字节", len(seg)), Version: digest,
		Data: map[string]any{"content": string(seg)}}
	if next := c.Offset + len(seg); next < len(data) {
		r.NextOffset = &next
	}
	return r, nil
}

// prepareCreate 核对新建的目标不存在，列出要新建的父目录，并记下预期摘要。
func (e *Engine) prepareCreate(c *Call, plan *Plan) *Failure {
	if _, err := e.root.Lstat(c.Target); err == nil {
		return fail(CodeConflict, "目标已存在，不能新建")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail(CodeIO, "无法访问目标："+shortErr(err))
	}
	segs := strings.Split(c.Target, "/")
	var missing []string
	for i := 1; i < len(segs); i++ {
		part := strings.Join(segs[:i], "/")
		info, err := e.root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, part)
			continue
		}
		if err != nil {
			return fail(CodeIO, "无法访问父目录："+shortErr(err))
		}
		if !info.IsDir() {
			return fail(CodeConflict, "父路径「"+part+"」不是目录")
		}
	}
	plan.Parents = missing // 由浅到深（外层先建）
	plan.Content = []byte(c.Content)
	plan.BeforeIdentity, plan.BeforeDigest = "absent", "absent"
	plan.AfterDigest = digestBytes(plan.Content)
	plan.Preview = diffSummary(model.ChangeCreate, nil, plan.Content, "", plan.AfterDigest)
	return nil
}

// preparePatch 核对 baseDigest、oldText 的唯一匹配与结果，算出预期摘要（还没写入）。
func (e *Engine) preparePatch(c *Call, plan *Plan) *Failure {
	original, f := e.readText(c.Target)
	if f != nil {
		return f
	}
	before := digestBytes(original)
	if before != c.Base {
		return fail(CodeConflict, "文件已不是 baseDigest 那一版，请重新读取")
	}
	next, f := applyPatch(original, c)
	if f != nil {
		return f
	}
	plan.Content = next
	plan.BeforeIdentity, plan.BeforeDigest = e.fileIdentity(c.Target), before
	plan.AfterDigest = digestBytes(next)
	plan.Preview = diffSummary(model.ChangeModify, original, next, before, plan.AfterDigest)
	return nil
}

// Apply 执行一次已核对的调用。stop 返回真表示调度器已要求停止：写类停在动手之前（契约 10.8 第 2 步）。
func (e *Engine) Apply(ctx context.Context, plan *Plan, stop func() bool) Outcome {
	stopping := func() bool { return stop != nil && stop() }
	if stopping() {
		return failedOutcome(CodeInterrupted, "执行已要求停止")
	}
	if why := e.writeBlocked(plan.Change, plan.Target); why != "" {
		return failedOutcome(CodeDenied, why)
	}
	switch plan.Kind {
	case "read":
		return Outcome{Result: *plan.Read, Status: model.ActionConfirmed}
	case "list":
		return e.applyList(ctx, plan)
	case "search":
		return e.applySearch(ctx, plan)
	case "create":
		return e.applyCreate(plan, stopping)
	case "check":
		return e.applyCheck(ctx, plan, stop)
	default:
		return e.applyPatch(plan, stopping)
	}
}

// applyCreate 排他创建目标文件：写完冲洗、回读核对。写失败时只删掉本次创建的这个文件。
func (e *Engine) applyCreate(plan *Plan, stopping func() bool) Outcome {
	for _, dir := range plan.Parents {
		if stopping() {
			return failedOutcome(CodeInterrupted, "执行已要求停止")
		}
		if err := e.root.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return failedOutcome(CodeIO, "无法创建父目录："+shortErr(err))
		}
	}
	if stopping() {
		return failedOutcome(CodeInterrupted, "执行已要求停止")
	}
	err := writeNewFile(e.root, plan.Target, plan.Content)
	if errors.Is(err, fs.ErrExist) {
		return failedOutcome(CodeConflict, "目标已存在，不能新建")
	}
	if err != nil {
		// 写到一半失败（如磁盘满）：只删掉本次排他创建的这个文件。删不掉就是结果不明，要核对。
		if rmErr := e.root.Remove(plan.Target); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return unknownOutcome("新建没有完成，残留的文件未能清除：" + writeErrText(err))
		}
		return failedOutcome(CodeIO, writeErrText(err))
	}
	return e.readback(plan)
}

// defaultWriteNew 排他创建目标并写入、冲洗、关闭。
func defaultWriteNew(root *os.Root, name string, content []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(content)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// applyPatch 同目录写临时文件 → 改名前再核对一次身份与摘要 → 改名覆盖 → 回读核对。
func (e *Engine) applyPatch(plan *Plan, stopping func() bool) Outcome {
	if f := e.verifyTarget(plan); f != nil {
		return failedOutcome(f.Code, f.Summary)
	}
	if stopping() {
		return failedOutcome(CodeInterrupted, "执行已要求停止")
	}
	tmp, f := e.writeTemp(parentOf(plan.Target), plan.Content)
	if f != nil {
		return failedOutcome(f.Code, f.Summary)
	}
	if f := e.verifyTarget(plan); f != nil {
		_ = e.root.Remove(tmp)
		return failedOutcome(f.Code, f.Summary)
	}
	if err := renameFile(e.root, tmp, plan.Target); err != nil {
		_ = e.root.Remove(tmp)
		return failedOutcome(CodeIO, "无法替换目标："+shortErr(err))
	}
	return e.readback(plan)
}

// verifyTarget 写前核对目标身份与摘要仍是 Prepare 时的样子。
func (e *Engine) verifyTarget(plan *Plan) *Failure {
	if id := e.fileIdentity(plan.Target); id == "" || id != plan.BeforeIdentity {
		return fail(CodeConflict, "目标在写入前被替换或删除")
	}
	cur, f := e.readText(plan.Target)
	if f != nil {
		return fail(CodeConflict, "目标在写入前已变化："+f.Summary)
	}
	if digestBytes(cur) != plan.BeforeDigest {
		return fail(CodeConflict, "目标在写入前被修改")
	}
	return nil
}

// writeTemp 在 dir 下写一个随机名字的临时文件（排他创建），返回它的相对路径。
func (e *Engine) writeTemp(dir string, content []byte) (string, *Failure) {
	for i := 0; i < 3; i++ {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", fail(CodeIO, "无法生成临时文件名")
		}
		tmp := ".tgw-" + hex.EncodeToString(raw[:]) + ".tmp"
		if dir != rootSelf {
			tmp = dir + "/" + tmp
		}
		err := writeTempFile(e.root, tmp, content)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fail(CodeIO, writeErrText(err))
		}
		return tmp, nil
	}
	return "", fail(CodeIO, "无法创建临时文件")
}

// defaultWriteTemp 排他创建临时文件、写入、冲洗、关闭。
func defaultWriteTemp(root *os.Root, name string, content []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// readback 写后回读：摘要与预期一致才算成功；不一致或读不到是结果不明（契约 10.8 第 3、5 步）。
func (e *Engine) readback(plan *Plan) Outcome {
	data, err := e.root.ReadFile(plan.Target)
	if err != nil || digestBytes(data) != plan.AfterDigest {
		return unknownOutcome("写后回读到的内容与预期不一致，停止并等待核对")
	}
	return Outcome{
		Result: Result{OK: true, Code: CodeOK, Summary: okSummary(plan), Version: plan.AfterDigest,
			Data: map[string]any{"path": plan.Target, "change": plan.Change, "digest": plan.AfterDigest}},
		Status: model.ActionConfirmed, AfterDigest: plan.AfterDigest, Diff: plan.Preview,
	}
}

func okSummary(plan *Plan) string {
	switch plan.Change {
	case model.ChangeCreate:
		return "已新建 " + plan.Target
	default:
		return "已修改 " + plan.Target
	}
}

func failedOutcome(code, summary string) Outcome {
	return Outcome{Result: Result{OK: false, Code: code, Summary: clipSummary(summary)}, Status: model.ActionFailed}
}

func unknownOutcome(summary string) Outcome {
	return Outcome{Result: Result{OK: false, Code: CodeIO, Summary: clipSummary(summary)}, Status: model.ActionUnknown}
}

// writeErrText 把写失败翻成一句话：磁盘满要明说（契约 10.8 第 3 步）。
func writeErrText(err error) string {
	if isDiskFull(err) {
		return "磁盘空间不足，写入没有完成：" + shortErr(err)
	}
	return "写入失败：" + shortErr(err)
}

func parentOf(rel string) string {
	i := strings.LastIndexByte(rel, '/')
	if i < 0 {
		return rootSelf
	}
	return rel[:i]
}

// clipSummary 把给模型看的说明截到 500 字节以内（契约 10.3）。
func clipSummary(s string) string {
	const max = 500
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.Valid([]byte(s[:cut])) {
		cut--
	}
	return s[:cut]
}

// scanTimeout 报告扫描超时（由 Apply 转成 too_large）。
func scanTimeout(err error) bool {
	return errors.Is(err, errScanTimeout) || errors.Is(err, context.DeadlineExceeded)
}

// nowAfter 报告是否已过截止时刻。
func nowAfter(deadline time.Time) bool { return time.Now().After(deadline) }

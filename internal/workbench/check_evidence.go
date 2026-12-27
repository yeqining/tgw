package workbench

// 冻结检查证据（kind:"check"，008 T735；contracts/workbench-api.md 第 3 节「evidence · check」）。
//
// TGW 只读：解析项目与选定预设（项目验收配置），核对目录摘要是否漂移，用 internal/acceptance 锁定检查事实
// （程序绝对路径与摘要、固定文件摘要），在独立冻结副本上运行选定预设，返回脱敏证据（定义摘要、锁、通过/失败/异常分列、
// 退出码与耗时）。不保存检查进程输出与报告正文，不启动模型，不写任务状态，也不记得这次请求。
// 摘要漂移返回 409 digest_mismatch；缺少授权/项目/预设返回 not_found、forbidden 与 invalid_request。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"tgw/internal/acceptance"
	"tgw/internal/model"
	"tgw/internal/store"
)

// CheckService 是冻结检查证据需要的只读依赖，由 cmd/tgw 装配（T735）。函数为 nil 时相应能力回答 501 not_wired。
type CheckService struct {
	// Project 按项目编号读项目（工作目录与 UUID 以库里的记录为准）。
	Project func(ctx context.Context, id int64) (*model.Project, error)
	// ProjectByCwd 按工作目录找项目（请求只给 cwd 时用来确认目录归属）。
	ProjectByCwd func(ctx context.Context, cwd string) (*model.Project, error)
	// AcceptanceConfig 读项目的验收配置（预设清单与默认方案）。
	AcceptanceConfig func(ctx context.Context, projectID int64) (model.AcceptanceConfig, error)
	// TaskProject 按任务号查所属项目（请求只给 taskId / 执行标识时用来确定项目，并核对跨项目请求）。
	TaskProject func(ctx context.Context, taskID string) (int64, *Error)
}

// CheckEvidenceItem 是一项选定预设的冻结检查证据：只有结论、摘要与锁，没有进程输出与报告正文。
type CheckEvidenceItem struct {
	PresetID         string           `json:"presetId"`
	Name             string           `json:"name"`
	DefinitionDigest string           `json:"definitionDigest"`
	Status           string           `json:"status"` // passed（检查通过）、failed（检查未通过）、error（检查异常：无法锁定/启动、超时、锁定变化等）
	ExitCode         *int             `json:"exitCode,omitempty"`
	DurationMS       int64            `json:"durationMs"`
	StartedAt        int64            `json:"startedAt"`
	Summary          string           `json:"summary"`
	Lock             *model.CheckLock `json:"lock,omitempty"`
}

// CheckEvidenceResult 是 kind:"check" 的脱敏结果。检查异常（Errors）与未通过（Failed）分列计数。
type CheckEvidenceResult struct {
	Kind           string              `json:"kind"`
	Action         string              `json:"action"`
	ProjectID      int64               `json:"projectId"`
	TaskID         string              `json:"taskId,omitempty"`
	ExpectedDigest string              `json:"expectedDigest"`
	Digest         string              `json:"digest"`
	Rerun          bool                `json:"rerun"`
	Passed         int                 `json:"passed"`
	Failed         int                 `json:"failed"`
	Errors         int                 `json:"errors"`
	ModelCalls     int                 `json:"modelCalls"` // 只重检不启动模型，恒为 0
	Checks         []CheckEvidenceItem `json:"checks"`
}

// owTaskID 是工作台任务号的形态（data-model.md 第 3 节：带 ow- 前缀）。
var owTaskID = regexp.MustCompile(`^ow-[A-Za-z0-9_.-]{1,120}$`)

// TaskProject 向侧车查询任务所属项目号（GET /internal/tgw/tasks/{taskId}，只读）：用于请求只带任务执行标识、
// 或同时带项目与任务时核对任务归属（T735/T736）。sidecarInternal 带本次启动的内部令牌。
func (m *Manager) TaskProject(ctx context.Context, taskID string) (int64, *Error) {
	if !owTaskID.MatchString(taskID) {
		return 0, coded(CodeNotFound, "任务不存在：任务号需要 ow- 前缀")
	}
	status, body, err := m.sidecarInternal(ctx, http.MethodGet, "/internal/tgw/tasks/"+taskID, nil)
	if err != nil {
		return 0, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return 0, coded(CodeNotFound, "任务不存在：%s", taskID)
	default:
		return 0, coded(CodeUpstream, "侧车查询任务归属失败（%d）", status)
	}
	var detail struct {
		ProjectID evidenceInt64 `json:"projectId"`
		Project   *struct {
			ID evidenceInt64 `json:"id"`
		} `json:"project,omitempty"`
	}
	if json.Unmarshal(body, &detail) != nil {
		return 0, coded(CodeUpstream, "侧车任务详情的应答不是合法的 JSON")
	}
	id := int64(detail.ProjectID)
	if id == 0 && detail.Project != nil {
		id = int64(detail.Project.ID)
	}
	if id <= 0 {
		return 0, coded(CodeNotFound, "任务 %s 没有所属项目", taskID)
	}
	return id, nil
}

// evidenceInt64 兼容 JSON 数字与数字字符串（侧车的项目编号可能是数字或字符串）。
type evidenceInt64 int64

func (v *evidenceInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*v = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*v = evidenceInt64(n)
	return nil
}

// taskIDOfExecution 从执行标识 ow-<任务号>/<轮次> 里取出任务号（没有轮次后缀时原样返回）。
func taskIDOfExecution(exec string) string {
	if i := strings.LastIndexByte(exec, '/'); i > 0 {
		return exec[:i]
	}
	return exec
}

// sameWorkdir 比较两个目录是不是同一个（绝对路径、解开符号链接；Windows 上忽略大小写）。
func sameWorkdir(a, b string) bool {
	clean := func(p string) string {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = filepath.Clean(p)
		}
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			abs = real
		}
		return filepath.Clean(abs)
	}
	ca, cb := clean(a), clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// isHexDigest 报告摘要是否是 64 位小写十六进制（sha256）。
func isHexDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// redactLock 复制锁定事实并把文本字段过一遍脱敏（程序路径可能被塞进凭据样式内容时也不外泄）。
func redactLock(lock *model.CheckLock) *model.CheckLock {
	if lock == nil {
		return nil
	}
	out := &model.CheckLock{ID: lock.ID, Program: redactEvidenceText(lock.Program), ProgramDigest: lock.ProgramDigest}
	for _, p := range lock.Protected {
		out.Protected = append(out.Protected, model.LockedFile{Path: redactEvidenceText(p.Path), Digest: p.Digest})
	}
	return out
}

// checkEvidence 处理 kind:"check"：请求 {kind:"check", action, projectId?, taskId?, execution?, presetIds?, cwd?,
// expectedDigest?, rerun?}。只读，不启动模型，不写任务状态。
func checkEvidence(ctx context.Context, svc *CheckService, req *EvidenceRequest) (*CheckEvidenceResult, *Error) {
	// 1. 任务号与项目归属。
	taskID := strings.TrimSpace(req.TaskID)
	if taskID != "" && !owTaskID.MatchString(taskID) {
		return nil, coded(CodeNotFound, "任务不存在：任务号需要 ow- 前缀")
	}
	if req.Execution != "" {
		if !executionID.MatchString(req.Execution) {
			return nil, coded(CodeNotFound, "执行标识不是本工作台的：%q", req.Execution)
		}
		if id := taskIDOfExecution(req.Execution); taskID == "" {
			taskID = id
		} else if id != taskID {
			return nil, coded(CodeInvalidRequest, "taskId 与执行标识不一致")
		}
	}
	var project *model.Project
	if req.ProjectID != nil {
		if *req.ProjectID <= 0 {
			return nil, coded(CodeInvalidRequest, "projectId 无效")
		}
		if svc.Project == nil {
			return nil, coded(CodeNotWired, "项目读取还没有接通")
		}
		p, err := svc.Project(ctx, *req.ProjectID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && p == nil) {
			return nil, coded(CodeNotFound, "项目不存在：%d", *req.ProjectID)
		}
		if err != nil {
			return nil, coded(CodeInternal, "读取项目失败")
		}
		project = p
	} else if strings.TrimSpace(req.Cwd) != "" {
		if svc.ProjectByCwd == nil {
			return nil, coded(CodeNotWired, "按目录查找项目还没有接通")
		}
		p, err := svc.ProjectByCwd(ctx, req.Cwd)
		if errors.Is(err, store.ErrNotFound) || (err == nil && p == nil) {
			return nil, coded(CodeNotFound, "没有与目录对应的项目：%s", req.Cwd)
		}
		if err != nil {
			return nil, coded(CodeInternal, "读取项目失败")
		}
		project = p
	} else if taskID != "" {
		if svc.TaskProject == nil {
			return nil, coded(CodeNotWired, "按任务查找项目还没有接通：请随请求带 projectId 或 cwd")
		}
		id, reason := svc.TaskProject(ctx, taskID)
		if reason != nil {
			return nil, reason
		}
		if svc.Project == nil {
			return nil, coded(CodeNotWired, "项目读取还没有接通")
		}
		p, err := svc.Project(ctx, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && p == nil) {
			return nil, coded(CodeNotFound, "项目不存在：%d", id)
		}
		if err != nil {
			return nil, coded(CodeInternal, "读取项目失败")
		}
		project = p
	} else {
		return nil, coded(CodeInvalidRequest, "需要项目：projectId、cwd 或 taskId")
	}
	// 同时给了任务与项目时核对归属，不跨项目。
	if taskID != "" && svc.TaskProject != nil {
		id, reason := svc.TaskProject(ctx, taskID)
		if reason != nil {
			return nil, reason
		}
		if id != project.ID {
			return nil, coded(CodeForbidden, "任务 %s 不属于项目 %s", taskID, project.Name)
		}
	}
	cwd := strings.TrimSpace(req.Cwd)
	if cwd != "" {
		if !sameWorkdir(cwd, project.Cwd) {
			return nil, coded(CodeForbidden, "检查目录不属于项目 %s", project.Name)
		}
	} else {
		cwd = project.Cwd
	}
	if strings.TrimSpace(cwd) == "" {
		return nil, coded(CodeInvalidRequest, "项目没有可用的工作目录")
	}

	// 2. 选定预设（默认方案优先，其次全部未停用的预设）。
	if svc.AcceptanceConfig == nil {
		return nil, coded(CodeNotWired, "项目验收配置还没有接通")
	}
	cfg, err := svc.AcceptanceConfig(ctx, project.ID)
	if err != nil {
		return nil, coded(CodeInternal, "读取项目验收配置失败")
	}
	byID := make(map[string]model.CheckPreset, len(cfg.Presets))
	for _, p := range cfg.Presets {
		byID[p.ID] = p
	}
	ids := req.PresetIDs
	if len(ids) == 0 {
		if cfg.DefaultPlan != nil && len(cfg.DefaultPlan.CheckIDs) > 0 {
			ids = cfg.DefaultPlan.CheckIDs
		} else {
			for _, p := range cfg.Presets {
				if !p.Disabled {
					ids = append(ids, p.ID)
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil, coded(CodeInvalidRequest, "项目没有可执行的检查预设")
	}
	seen := map[string]bool{}
	presets := make([]model.CheckPreset, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			return nil, coded(CodeInvalidRequest, "检查预设重复：%s", id)
		}
		seen[id] = true
		p, ok := byID[id]
		if !ok {
			return nil, coded(CodeNotFound, "检查预设不存在：%s", id)
		}
		if p.Disabled {
			return nil, coded(CodeInvalidRequest, "检查预设已停用：%s", id)
		}
		if err := acceptance.Validate(p); err != nil {
			return nil, coded(CodeInvalidRequest, "检查预设 %s 不合法：%v", id, err)
		}
		presets = append(presets, p)
	}

	// 3. 固定当前目录摘要；给了 expectedDigest 就核对交付版本是否漂移。
	current, err := acceptance.Fingerprint(ctx, cwd)
	if err != nil {
		if ctx.Err() != nil {
			return nil, coded(CodeInternal, "检查已被取消")
		}
		return nil, coded(CodeInvalidRequest, "无法固定检查目录：%v", err)
	}
	expected := strings.TrimSpace(req.ExpectedDigest)
	if expected != "" {
		if !isHexDigest(expected) {
			return nil, coded(CodeInvalidRequest, "expectedDigest 需要 64 位十六进制摘要")
		}
		if expected != current {
			return nil, coded(CodeDigestMismatch, "工作目录摘要与预期不符：交付版本已变化")
		}
	} else {
		expected = current
	}

	// 4. 锁定每个选定预设的程序与固定文件；锁定失败的记为检查异常，其余照常在冻结副本上运行。
	locks := make(map[string]*model.CheckLock, len(presets))
	lockErrs := make(map[string]string, len(presets))
	runnable := make([]model.CheckPreset, 0, len(presets))
	for _, p := range presets {
		lock, err := acceptance.LockCheck(cwd, p)
		if err != nil {
			lockErrs[p.ID] = err.Error()
			continue
		}
		if reason := acceptance.VerifyCheckLock(cwd, *lock); reason != "" {
			lockErrs[p.ID] = reason
			continue
		}
		locks[p.ID] = lock
		runnable = append(runnable, p)
	}

	// 5. 在独立冻结副本上运行（acceptance.Run 自己校验副本与 expected 一致、运行前后目录未变）。
	resultsByID := make(map[string]model.CheckResult, len(runnable))
	var runErr error
	if len(runnable) > 0 {
		results, err := acceptance.Run(ctx, cwd, expected, runnable)
		runErr = err
		if err != nil && acceptance.IsDigestMismatch(err) {
			return nil, coded(CodeDigestMismatch, "交付文件在检查期间发生变化，请重新交付后再验收")
		}
		if err != nil && ctx.Err() != nil {
			return nil, coded(CodeInternal, "检查已被取消")
		}
		if err != nil && len(results) == 0 {
			return nil, coded(CodeInternal, "检查没有完成：%s", err.Error())
		}
		for _, r := range results {
			resultsByID[r.ID] = r
		}
	}

	// 6. 映射结果：passed / failed / error 分列；执行后再核对锁定事实。
	out := &CheckEvidenceResult{Kind: "check", Action: req.Action, ProjectID: project.ID, TaskID: taskID,
		ExpectedDigest: expected, Digest: current, Rerun: req.Rerun, ModelCalls: 0,
		Checks: make([]CheckEvidenceItem, 0, len(presets))}
	for _, p := range presets {
		item := CheckEvidenceItem{PresetID: p.ID, Name: redactEvidenceText(p.Name),
			DefinitionDigest: acceptance.DefinitionDigest(p), StartedAt: time.Now().UnixMilli(), Status: "error"}
		lock := locks[p.ID]
		if lock == nil {
			item.Summary = redactEvidenceText("无法锁定检查预设：" + lockErrs[p.ID])
		} else {
			item.Lock = redactLock(lock)
			if r, ok := resultsByID[p.ID]; ok {
				item.Status = r.Status
				item.ExitCode = r.ExitCode
				item.DurationMS = r.DurationMS
				item.StartedAt = r.StartedAt
				item.Summary = redactEvidenceText(r.Summary)
				if r.Version != "" {
					item.DefinitionDigest = r.Version
				}
			} else if runErr != nil {
				item.Summary = redactEvidenceText("检查未完成：" + runErr.Error())
			} else {
				item.Summary = "检查没有返回结果"
			}
			if item.Status == "passed" || item.Status == "failed" {
				if reason := acceptance.VerifyCheckLock(cwd, *lock); reason != "" {
					item.Status = "error"
					item.Summary = redactEvidenceText("检查执行后锁定事实变化：" + reason)
				}
			}
		}
		switch item.Status {
		case "passed":
			out.Passed++
		case "failed":
			out.Failed++
		default:
			item.Status = "error"
			out.Errors++
		}
		out.Checks = append(out.Checks, item)
	}

	// 批次结束后工作目录不能发生变化。
	after, err := acceptance.Fingerprint(ctx, cwd)
	if err != nil || after != expected {
		return nil, coded(CodeDigestMismatch, "检查结束后工作目录发生变化，结果无效")
	}
	return out, nil
}

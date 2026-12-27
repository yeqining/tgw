package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// 任务类接口的转发（008 T721/T724；contracts/workbench-api.md 第 2 节）。
//
// TGW 只做路径形态、方法与正文基本要求的校验，随后把正文原样交给侧车的 /internal/tgw/...；
// 任务、计划、收件箱与决定都由侧车唯一保存，TGW 不落库、不重排字段、不写任务状态。
// 侧车的状态码与 {error:{code,message}} 原样带回；未启用、启动中、组件缺失与连不上沿用 503 错误码映射。

// taskActionPaths 是 POST /api/workbench/tasks/{taskId}/<动作> 允许的固定子路径（与接口契约第 2 节一致）。
var taskActionPaths = map[string]bool{
	"decisions":     true,
	"acceptance":    true,
	"budget/append": true,
	"rework":        true,
	"priority":      true,
	"pause":         true,
	"resume":        true,
	"cancel":        true,
	"retry":         true,
}

// Forward 处理 /api/workbench 下的任务类请求：sub 是去掉 /api/workbench/ 前缀后的逻辑路径与查询串
// （例如 "plans"、"plans/p-1/run"、"tasks?state=queued"、"tasks/ow-1/decisions"、"drafts/dispatch"）。
// 先核对路径与方法是否是契约允许的形态、任务号是否带 ow- 前缀（旧数字编号与非 ow- 编号直接 404，不转发）、
// 写操作正文是否是 JSON 对象（创建计划与批量派发还要求 confirm: true），通过后原样转给侧车 /internal/tgw/<同子路径>。
func (m *Manager) Forward(ctx context.Context, method, sub string, raw []byte) (int, []byte, *Error) {
	path, query, hasQuery := strings.Cut(sub, "?")
	parts := strings.Split(path, "/")
	body := raw
	switch {
	case len(parts) == 1 && parts[0] == "plans" && method == http.MethodGet:
		// 计划列表（T733 扩展面板）：只读，无正文；查询串原样转给侧车 GET /internal/tgw/plans。
		body = nil
	case len(parts) == 1 && parts[0] == "plans" && method == http.MethodPost:
		// 创建计划（含即时任务）：{projectId?, kind, cron?/tz?/onceAt?, instruction, priority?, acceptance, budget?, confirm:true}。
		if reason := requireConfirm(raw); reason != nil {
			return 0, nil, reason
		}
	case len(parts) == 2 && parts[0] == "plans" && (method == http.MethodPatch || method == http.MethodDelete):
		if !validPlanID(parts[1]) {
			return 0, nil, coded(CodeNotFound, "计划不存在")
		}
		if method == http.MethodDelete {
			body = nil // 删除只停未来调度，不带正文
		} else if reason := requireObjectAllowEmpty(raw); reason != nil {
			return 0, nil, reason
		}
	case len(parts) == 3 && parts[0] == "plans" && parts[2] == "run" && method == http.MethodPost:
		// 立即运行：{requestId, version}；字段由侧车核对。
		if !validPlanID(parts[1]) {
			return 0, nil, coded(CodeNotFound, "计划不存在")
		}
		if reason := requireObjectAllowEmpty(raw); reason != nil {
			return 0, nil, reason
		}
	case len(parts) == 1 && parts[0] == "tasks" && method == http.MethodGet:
		// 任务视图分页：state、projectId、after、needsAction 等查询参数原样带给侧车。
		body = nil
	case len(parts) == 2 && parts[0] == "tasks" && method == http.MethodGet:
		if !validTaskID(parts[1]) {
			return 0, nil, coded(CodeNotFound, "任务不存在：任务号需要 ow- 前缀")
		}
		body = nil
	case len(parts) >= 3 && parts[0] == "tasks" && method == http.MethodPost:
		if !validTaskID(parts[1]) {
			return 0, nil, coded(CodeNotFound, "任务不存在：任务号需要 ow- 前缀")
		}
		action := strings.Join(parts[2:], "/")
		if !taskActionPaths[action] {
			return 0, nil, coded(CodeNotFound, "没有这个任务操作")
		}
		if reason := requireObjectAllowEmpty(raw); reason != nil {
			return 0, nil, reason
		}
	case len(parts) == 2 && parts[0] == "drafts" && parts[1] == "dispatch" && method == http.MethodPost:
		// 批量派发草稿：{draftIds, confirm:true}；前置、版本与权限由侧车核对（失效整批 409）。
		if reason := requireConfirm(raw); reason != nil {
			return 0, nil, reason
		}
	default:
		return 0, nil, coded(CodeNotFound, "没有这个工作台接口")
	}
	target := "/internal/tgw/" + path
	if hasQuery {
		target += "?" + query
	}
	var payload []byte
	if method != http.MethodGet && method != http.MethodDelete && len(body) > 0 {
		payload = body
	}
	status, resp, err := m.sidecarInternal(ctx, method, target, payload)
	if err != nil {
		return 0, nil, err
	}
	if status == http.StatusUnauthorized {
		return 0, nil, coded(CodeUpstream, "工作台进程不接受内部令牌")
	}
	return status, resp, nil
}

// validSegment 报告一个路径段是否只含安全字符（字母、数字、下划线、连字符、点），防止把路径或查询拼进侧车地址。
func validSegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, ".") {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-', c == '.':
		default:
			return false
		}
	}
	return true
}

func validPlanID(id string) bool { return validSegment(id) }

// validTaskID 只接受 ow- 前缀的新任务号；旧数字编号、旧任务号与其他形态一律不转发（404 not_found）。
func validTaskID(id string) bool {
	return strings.HasPrefix(id, "ow-") && len(id) > 3 && validSegment(id)
}

// decodeObject 把正文解析成 JSON 对象，并确认正文之后没有多余内容。
func decodeObject(raw []byte) (map[string]any, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("正文之后还有多余的内容")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("正文不是 JSON 对象")
	}
	return obj, nil
}

// requireConfirm 核对创建计划、批量派发之类写操作的正文：JSON 对象且 confirm 为 true（未确认 400 confirm_required）。
func requireConfirm(raw []byte) *Error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return coded(CodeConfirmRequired, "这个操作需要 confirm: true 确认")
	}
	obj, err := decodeObject(raw)
	if err != nil {
		return coded(CodeInvalidRequest, "请求体不是合法的 JSON 对象")
	}
	if confirm, _ := obj["confirm"].(bool); !confirm {
		return coded(CodeConfirmRequired, "这个操作需要 confirm: true 确认")
	}
	return nil
}

// requireObjectAllowEmpty 核对普通写操作的正文：空正文放行，否则必须是 JSON 对象；字段由侧车细校验。
func requireObjectAllowEmpty(raw []byte) *Error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if _, err := decodeObject(raw); err != nil {
		return coded(CodeInvalidRequest, "请求体不是合法的 JSON 对象")
	}
	return nil
}

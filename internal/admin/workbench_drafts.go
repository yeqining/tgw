package admin

// v0.5（008 T734）：草稿批量派发。POST /api/workbench/drafts/dispatch 在 admin 接管，
// 不再直接透传给侧车：先校验 confirm、草稿存在且属于工作台项目、项目一致、版本/前置/附件授权一致，
// 任一失效整批 409 且本地零改写；通过后把冻结草稿引用 POST 给侧车 /internal/tgw/drafts/dispatch
// （经 Manager.Forward，confirm:true）；侧车成功后才在一个 TGW 事务里把整批草稿标 dispatched 并写
// workbench_task_ref（不写旧 task_id 列/旧附件 task_id），同一 requestId 幂等。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workbench"
)

type wbDispatchDraftRef struct {
	DraftID json.RawMessage `json:"draftId"`
	Version int             `json:"version"`
}

type wbDispatchRequest struct {
	Confirm   bool                 `json:"confirm"`
	RequestID string               `json:"requestId"`
	DraftIDs  []json.RawMessage    `json:"draftIds"`
	Versions  map[string]int       `json:"versions"`
	DraftRefs []wbDispatchDraftRef `json:"drafts"`
}

// workbenchDraftsDispatch 处理 POST /api/workbench/drafts/dispatch（T734）。
func (a *API) workbenchDraftsDispatch(w http.ResponseWriter, r *http.Request) {
	raw, ok := readWorkbenchBody(w, r)
	if !ok {
		return
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求体必须是 JSON 对象")
		return
	}
	var req wbDispatchRequest
	if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求体不是合法的 JSON")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirm_required", "批量派发需要 confirm: true 确认")
		return
	}
	a.dispatchDraftsCore(w, r, &req, nil, false, http.StatusCreated)
}

// dispatchProjectDraftsWorkbench 处理旧项目页的 POST /api/projects/{id}/drafts/dispatch 在 v0.5 下的语义：
// 转成工作台批量派发；旧页面调用视为已确认，派发范围限定在该项目的草稿。
func (a *API) dispatchProjectDraftsWorkbench(w http.ResponseWriter, r *http.Request, projectID int64) {
	raw, ok := readWorkbenchBody(w, r)
	if !ok {
		return
	}
	var old dispatchDraftsReq
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &old); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "请求体不是合法的 JSON")
			return
		}
	}
	req := &wbDispatchRequest{Confirm: true, RequestID: strings.TrimSpace(r.Header.Get("X-Request-Id"))}
	for _, id := range old.DraftIDs {
		req.DraftIDs = append(req.DraftIDs, json.RawMessage(strconv.FormatInt(id, 10)))
	}
	a.dispatchDraftsCore(w, r, req, &projectID, true, http.StatusAccepted)
}

// wbDraftEntry 是一条参与派发校验的草稿及其扩展列、所属项目与冻结结果。
type wbDraftEntry struct {
	draft  *model.TaskDraft
	meta   *store.WorkbenchDraftMeta
	proj   *model.Project
	frozen wbFrozenDraft
}

// dispatchDraftsCore 是工作台草稿批量派发的公共实现。
// projectFilter 非空时限定该项目的草稿；deriveAll 为真且没有给 draftIds 时取该项目全部 draft 草稿。
func (a *API) dispatchDraftsCore(w http.ResponseWriter, r *http.Request, req *wbDispatchRequest, projectFilter *int64, deriveAll bool, successStatus int) {
	ctx := r.Context()
	// 工作台未启用、启动中或不可用时明确回答 503，不伪装成校验失败。
	if a.Store == nil || a.Workbench == nil {
		writeWorkbenchError(w, &workbench.Error{Code: workbench.CodeDisabled, Message: "工作台未启用"})
		return
	}
	if st := a.workbench().Status(); st.State != workbench.StateReady {
		code, msg := workbench.CodeDisabled, "工作台未启用"
		switch st.State {
		case workbench.StateStarting:
			code, msg = workbench.CodeNotReady, "工作台正在启动，请稍后重试"
		case workbench.StateError:
			code, msg = st.Code, st.Message
			if code == "" {
				code = workbench.CodeUpstream
			}
			if msg == "" {
				msg = "工作台不可用"
			}
		}
		writeWorkbenchError(w, &workbench.Error{Code: code, Message: msg})
		return
	}

	// 1. 解析 draftIds（接受数字或数字字符串）并去重、保持顺序。
	ids, err := parseDraftIDList(req.DraftIDs)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(ids) == 0 && deriveAll && projectFilter != nil {
		all, lerr := a.Store.ListDrafts(ctx, *projectFilter)
		if lerr != nil {
			fail(w, lerr)
			return
		}
		for _, d := range all {
			if d.Status == model.DraftStatusDraft {
				ids = append(ids, d.ID)
			}
		}
		if len(ids) == 0 {
			writeError(w, http.StatusUnprocessableEntity, "no_drafts", "没有可派发的待调度草稿")
			return
		}
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "请提供需要派发的草稿 draftIds")
		return
	}
	seenID := map[int64]bool{}
	uniqueIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seenID[id] {
			seenID[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	ids = uniqueIDs

	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		requestID = fmt.Sprintf("tgw-dispatch-%d", time.Now().UnixNano())
	}

	// 版本约束：versions 映射与 drafts[{draftId,version}] 合并；同一草稿给出不同版本视为请求不合法。
	versions := map[int64]int{}
	for k, v := range req.Versions {
		id, perr := strconv.ParseInt(strings.TrimSpace(k), 10, 64)
		if perr != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_request", "versions 的草稿编号无效")
			return
		}
		if v > 0 {
			versions[id] = v
		}
	}
	for _, ref := range req.DraftRefs {
		id, perr := parseDraftIDRaw(ref.DraftID)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", perr.Error())
			return
		}
		if ref.Version > 0 {
			if prev, ok := versions[id]; ok && prev != ref.Version {
				writeError(w, http.StatusBadRequest, "invalid_request", "同一草稿给出了不同的版本")
				return
			}
			versions[id] = ref.Version
		}
	}

	// 请求指纹：项目范围 + 排序后的草稿编号 + 版本约束；同一 requestId 按它判断幂等/冲突。
	hashInput := map[string]any{"draftIds": append([]int64(nil), ids...), "versions": versions}
	sort.Slice(hashInput["draftIds"].([]int64), func(i, j int) bool {
		s := hashInput["draftIds"].([]int64)
		return s[i] < s[j]
	})
	if projectFilter != nil {
		hashInput["projectId"] = *projectFilter
	}
	hashBytes, _ := json.Marshal(hashInput)
	sum := sha256.Sum256(hashBytes)
	requestHash := hex.EncodeToString(sum[:])

	// 已成功派发过的请求号：同内容返回原结果，异内容 409。
	if rec, gerr := a.Store.GetWorkbenchDispatch(ctx, requestID); gerr == nil {
		if rec.RequestHash != requestHash {
			writeError(w, http.StatusConflict, "request_conflict", "同一 requestId 的派发内容不同")
			return
		}
		writeRawJSON(w, http.StatusOK, rec.Response)
		return
	} else if !errors.Is(gerr, store.ErrNotFound) {
		fail(w, gerr)
		return
	}

	// 2. 校验全部草稿：存在、属于工作台项目、同一项目、未转正、版本一致。
	entries := make([]*wbDraftEntry, 0, len(ids))
	var batchProjectID int64
	projectIDs := map[int64]*model.Project{}
	for _, id := range ids {
		d, derr := a.Store.GetDraft(ctx, id)
		if derr != nil {
			if errors.Is(derr, store.ErrNotFound) {
				writeError(w, http.StatusConflict, "draft_missing", fmt.Sprintf("草稿 %d 不存在，整批未派发", id))
				return
			}
			fail(w, derr)
			return
		}
		if d.Status != model.DraftStatusDraft {
			writeError(w, http.StatusConflict, "already_dispatched", fmt.Sprintf("草稿 %d 已经派发过，整批未派发", id))
			return
		}
		space, serr := a.Store.ProjectSpaceOf(ctx, d.ProjectID)
		if serr != nil || space != store.ProjectSpaceWorkbench {
			writeError(w, http.StatusConflict, "not_workbench_project", fmt.Sprintf("草稿 %d 不属于工作台项目，整批未派发", id))
			return
		}
		proj, ok := projectIDs[d.ProjectID]
		if !ok {
			p, perr := a.Store.GetProject(ctx, d.ProjectID)
			if perr != nil {
				writeError(w, http.StatusConflict, "not_workbench_project", fmt.Sprintf("草稿 %d 所属项目不存在，整批未派发", id))
				return
			}
			proj = p
			projectIDs[d.ProjectID] = proj
		}
		if projectFilter != nil && d.ProjectID != *projectFilter {
			writeError(w, http.StatusConflict, "not_in_project", fmt.Sprintf("草稿 %d 不属于该项目，整批未派发", id))
			return
		}
		if batchProjectID == 0 {
			batchProjectID = d.ProjectID
		} else if batchProjectID != d.ProjectID {
			writeError(w, http.StatusConflict, "mixed_projects", "同一批次只能派发同一工作台项目的草稿，整批未派发")
			return
		}
		meta, merr := a.Store.GetDraftWorkbenchMeta(ctx, id)
		if merr != nil {
			fail(w, merr)
			return
		}
		if want, ok := versions[id]; ok && want != meta.Version {
			writeError(w, http.StatusConflict, "version_conflict", fmt.Sprintf("草稿 %d 的版本已变化（当前 %d，请求 %d），整批未派发", id, meta.Version, want))
			return
		}
		entries = append(entries, &wbDraftEntry{draft: d, meta: meta, proj: proj})
	}

	// 3. 依赖校验：同批次/已有草稿；拒绝自依赖、缺项、跨项目、部分选链与循环。
	if code, msg := a.validateDispatchDeps(ctx, entries, batchProjectID); code != "" {
		writeError(w, http.StatusConflict, code, msg)
		return
	}

	// 4. 附件授权校验并冻结引用（只带元数据，不带磁盘路径）。
	// 草稿未单独指定验收方式时沿用项目默认方案（004 FR-301、008 FR-715）；两者都没有时传 null，
	// 侧车按人工验收处理。
	cfg, cerr := a.Store.AcceptanceConfig(ctx, batchProjectID)
	if cerr != nil {
		fail(w, cerr)
		return
	}
	defaultPlan := cfg.DefaultPlan
	for _, e := range entries {
		atts, code, msg := a.freezeDraftAttachments(ctx, e.draft)
		if code != "" {
			writeError(w, http.StatusConflict, code, msg)
			return
		}
		depIDs := make([]string, 0, len(e.draft.DependsOn))
		for _, dep := range e.draft.DependsOn {
			depIDs = append(depIDs, strconv.FormatInt(dep, 10))
		}
		plan := e.draft.Acceptance
		if plan == nil {
			plan = defaultPlan
		}
		acceptance := json.RawMessage("null")
		if plan != nil {
			if b, err := json.Marshal(plan); err == nil {
				acceptance = b
			}
		}
		budget := json.RawMessage("null")
		if e.meta != nil && len(e.meta.Budget) > 0 {
			budget = e.meta.Budget
		}
		e.frozen = wbFrozenDraft{
			DraftID:     strconv.FormatInt(e.draft.ID, 10),
			Version:     e.meta.Version,
			Title:       e.draft.Title,
			Prompt:      e.draft.UserPrompt,
			Priority:    string(e.draft.Priority),
			DependsOn:   depIDs,
			Acceptance:  acceptance,
			Budget:      budget,
			ProjectID:   e.draft.ProjectID,
			ProjectUUID: e.proj.UUID,
			Attachments: atts,
		}
	}

	// 5. 冻结草稿引用交给侧车（经 Manager.Forward；侧车 501 not_wired 等原样返回，本地零改写）。
	frozen := make([]wbFrozenDraft, 0, len(entries))
	updates := make([]store.DraftDispatchUpdate, 0, len(entries))
	for _, e := range entries {
		frozen = append(frozen, e.frozen)
		updates = append(updates, store.DraftDispatchUpdate{DraftID: e.draft.ID, ExpectedVersion: e.meta.Version})
	}
	payload := map[string]any{
		"confirm":   true,
		"requestId": requestID,
		"draftIds":  ids,
		"projectId": batchProjectID,
		"drafts":    frozen,
	}
	// 项目目录绑定（008 T755）：派发出的任务以所属项目的工作目录执行，不再落到空的临时任务目录。
	if proj := projectIDs[batchProjectID]; proj != nil {
		if cwd := strings.TrimSpace(proj.Cwd); cwd != "" {
			payload["cwd"] = cwd
		}
	}
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		fail(w, err)
		return
	}
	status, body, werr := a.workbench().Forward(ctx, http.MethodPost, "drafts/dispatch", payloadRaw)
	if werr != nil {
		writeWorkbenchError(w, werr)
		return
	}
	if status < 200 || status >= 300 {
		if len(body) > 0 {
			writeRawJSON(w, status, body)
		} else {
			writeError(w, status, "upstream_unavailable", "工作台没有受理草稿派发")
		}
		return
	}

	// 6. 解析侧车返回的草稿→任务号对应关系，准备本地结果。
	refs := parseDispatchRefs(body, ids)
	type resultItem struct {
		DraftID          int64  `json:"draftId"`
		Status           string `json:"status"`
		WorkbenchTaskRef string `json:"workbenchTaskRef,omitempty"`
		Version          int    `json:"version"`
	}
	items := make([]resultItem, 0, len(ids))
	for i := range updates {
		updates[i].WorkbenchTaskRef = refs[updates[i].DraftID]
		e := entries[i]
		items = append(items, resultItem{
			DraftID: e.draft.ID, Status: "dispatched", WorkbenchTaskRef: updates[i].WorkbenchTaskRef, Version: e.meta.Version,
		})
	}
	local := map[string]any{
		"requestId": requestID,
		"projectId": batchProjectID,
		"items":     items,
	}
	if json.Valid(body) && len(strings.TrimSpace(string(body))) > 0 {
		local["sidecar"] = json.RawMessage(body)
	}
	resultBytes, err := json.Marshal(local)
	if err != nil {
		fail(w, err)
		return
	}

	// 7. 侧车成功后才在一个事务里把整批草稿标 dispatched 并写 workbench_task_ref。
	if err := a.Store.CommitWorkbenchDraftDispatch(ctx, requestID, requestHash, updates, resultBytes); err != nil {
		switch {
		case errors.Is(err, store.ErrWorkbenchDraftChanged):
			writeError(w, http.StatusConflict, "version_conflict", "草稿在派发期间已被修改或转正，整批未记录")
		case errors.Is(err, store.ErrWorkbenchDispatchConflict):
			writeError(w, http.StatusConflict, "request_conflict", "同一 requestId 的派发内容不同")
		default:
			fail(w, err)
		}
		return
	}
	a.NotifyProjects()
	writeRawJSON(w, successStatus, resultBytes)
}

// wbFrozenDraft 是冻结后交给侧车的草稿引用（draftId 为字符串；不含旧 task_id）。
type wbFrozenDraft struct {
	DraftID     string               `json:"draftId"`
	Version     int                  `json:"version"`
	Title       string               `json:"title"`
	Prompt      string               `json:"prompt"`
	Priority    string               `json:"priority"`
	DependsOn   []string             `json:"dependsOn"`
	Acceptance  json.RawMessage      `json:"acceptance"`
	Budget      json.RawMessage      `json:"budget"`
	ProjectID   int64                `json:"projectId"`
	ProjectUUID string               `json:"projectUuid,omitempty"`
	Attachments []wbFrozenAttachment `json:"attachments"`
}

type wbFrozenAttachment struct {
	ID        int64  `json:"id"`
	FileName  string `json:"fileName"`
	MimeType  string `json:"mimeType"`
	SizeBytes int64  `json:"sizeBytes"`
}

func parseDraftIDRaw(raw json.RawMessage) (int64, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, fmt.Errorf("草稿编号不能为空")
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return 0, fmt.Errorf("草稿编号格式无效")
		}
		s = strings.TrimSpace(str)
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("无效的草稿编号「%s」", s)
	}
	return id, nil
}

func parseDraftIDList(raws []json.RawMessage) ([]int64, error) {
	out := make([]int64, 0, len(raws))
	for _, raw := range raws {
		id, err := parseDraftIDRaw(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// validateDispatchDeps 校验整批草稿的依赖图。返回非空 code 时整批拒绝（409）。
func (a *API) validateDispatchDeps(ctx context.Context, entries []*wbDraftEntry, projectID int64) (string, string) {
	batch := map[int64]*wbDraftEntry{}
	for _, e := range entries {
		batch[e.draft.ID] = e
	}
	graph := map[int64][]int64{}
	loaded := map[int64]*model.TaskDraft{}
	for _, e := range entries {
		loaded[e.draft.ID] = e.draft
		graph[e.draft.ID] = e.draft.DependsOn
	}
	ensure := func(id, wantProject int64) (string, string) {
		d, ok := loaded[id]
		if !ok {
			dd, err := a.Store.GetDraft(ctx, id)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return "dependency_missing", fmt.Sprintf("前置草稿 %d 不存在，整批未派发", id)
				}
				return "internal_error", err.Error()
			}
			d = dd
			loaded[id] = d
			graph[id] = d.DependsOn
		}
		if d.ProjectID != wantProject {
			return "cross_project_dependency", fmt.Sprintf("前置草稿 %d 不属于同一项目，整批未派发", id)
		}
		return "", ""
	}
	checkExternal := func(dep int64, wantProject int64) (string, string) {
		if code, msg := ensure(dep, wantProject); code != "" {
			return code, msg
		}
		if loaded[dep].Status == model.DraftStatusDraft {
			if _, inBatch := batch[dep]; !inBatch {
				return "dependency_not_in_batch", fmt.Sprintf("前置草稿 %d 尚未派发，需与它同批次派发，整批未派发", dep)
			}
		}
		return "", ""
	}
	for _, e := range entries {
		for _, dep := range e.draft.DependsOn {
			if dep == e.draft.ID {
				return "self_dependency", fmt.Sprintf("草稿 %d 不能依赖自己，整批未派发", e.draft.ID)
			}
			if _, inBatch := batch[dep]; inBatch {
				if code, msg := ensure(dep, e.draft.ProjectID); code != "" {
					return code, msg
				}
				continue
			}
			if code, msg := checkExternal(dep, e.draft.ProjectID); code != "" {
				return code, msg
			}
		}
	}
	state := map[int64]int{}
	var visit func(id int64) (string, string)
	visit = func(id int64) (string, string) {
		switch state[id] {
		case 1:
			return "dependency_cycle", fmt.Sprintf("草稿 %d 存在循环依赖，整批未派发", id)
		case 2:
			return "", ""
		}
		state[id] = 1
		for _, dep := range graph[id] {
			if _, ok := loaded[dep]; !ok {
				if code, msg := checkExternal(dep, loaded[id].ProjectID); code != "" {
					return code, msg
				}
			}
			if code, msg := visit(dep); code != "" {
				return code, msg
			}
		}
		state[id] = 2
		return "", ""
	}
	for _, e := range entries {
		if code, msg := visit(e.draft.ID); code != "" {
			return code, msg
		}
	}
	_ = projectID
	return "", ""
}

// freezeDraftAttachments 核对草稿的附件都登记在同一项目且未分配给任务，并冻结脱敏的元数据引用。
func (a *API) freezeDraftAttachments(ctx context.Context, d *model.TaskDraft) ([]wbFrozenAttachment, string, string) {
	idSet := map[int64]bool{}
	if d.AttachmentIDs != nil {
		// 显式选择（含 [] 表示明确不带附件）只按选择冻结。
		for _, id := range d.AttachmentIDs {
			idSet[id] = true
		}
	} else {
		// 尚未显式选择：沿用挂在这条草稿上的附件。
		draftID := d.ID
		bound, err := a.Store.ListAttachments(ctx, store.AttachmentFilter{DraftID: &draftID})
		if err != nil {
			return nil, "internal_error", err.Error()
		}
		for _, att := range bound {
			idSet[att.ID] = true
		}
	}
	ids := make([]int64, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]wbFrozenAttachment, 0, len(ids))
	for _, id := range ids {
		att, gerr := a.Store.GetAttachment(ctx, id)
		if gerr != nil {
			if errors.Is(gerr, store.ErrNotFound) {
				return nil, "attachment_conflict", fmt.Sprintf("附件 %d 不存在，整批未派发", id)
			}
			return nil, "internal_error", gerr.Error()
		}
		if att.ProjectID == nil || *att.ProjectID != d.ProjectID {
			return nil, "attachment_conflict", fmt.Sprintf("附件 %d 不属于草稿所在项目，整批未派发", id)
		}
		if att.TaskID != nil {
			return nil, "attachment_conflict", fmt.Sprintf("附件 %d 已分配给任务，整批未派发", id)
		}
		if att.DraftID != nil && *att.DraftID != d.ID {
			return nil, "attachment_conflict", fmt.Sprintf("附件 %d 已属于其他草稿，整批未派发", id)
		}
		out = append(out, wbFrozenAttachment{ID: att.ID, FileName: att.FileName, MimeType: att.MimeType, SizeBytes: att.SizeBytes})
	}
	return out, "", ""
}

// parseDispatchRefs 从侧车的派发响应里解析草稿编号到工作台任务号的对应关系。
// 兼容 {items:[{draftId, taskId}]}、{tasks:[{draftId, taskId}]}、{results:[...]}、位置数组与 taskIds。
func parseDispatchRefs(body []byte, ids []int64) map[int64]string {
	out := map[int64]string{}
	trim := strings.TrimSpace(string(body))
	if trim == "" || !strings.HasPrefix(trim, "{") {
		return out
	}
	var root map[string]json.RawMessage
	if json.Unmarshal([]byte(trim), &root) != nil {
		return out
	}
	idSet := map[int64]bool{}
	for _, id := range ids {
		idSet[id] = true
	}
	for _, key := range []string{"items", "tasks", "results", "drafts", "refs"} {
		raw, ok := root[key]
		if !ok {
			continue
		}
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) != nil {
			continue
		}
		for i, item := range arr {
			s := strings.TrimSpace(string(item))
			if s == "" {
				continue
			}
			if s[0] == '"' || (s[0] >= '0' && s[0] <= '9') {
				var ref string
				if json.Unmarshal(item, &ref) == nil && ref != "" && i < len(ids) {
					if _, exists := out[ids[i]]; !exists {
						out[ids[i]] = ref
					}
				}
				continue
			}
			var obj map[string]json.RawMessage
			if json.Unmarshal(item, &obj) != nil {
				continue
			}
			var did int64
			for _, dk := range []string{"draftId", "draft_id", "draftID", "draft"} {
				if r, ok := obj[dk]; ok {
					if v, err := parseDraftIDRaw(r); err == nil {
						did = v
						break
					}
				}
			}
			if did == 0 && i < len(ids) {
				did = ids[i]
			}
			ref := ""
			for _, tk := range []string{"taskId", "task_id", "workbenchTaskRef", "workbench_task_ref", "ref"} {
				if r, ok := obj[tk]; ok {
					_ = json.Unmarshal(r, &ref)
					if ref != "" {
						break
					}
				}
			}
			if ref == "" {
				if r, ok := obj["task"]; ok {
					var t struct {
						ID     string `json:"id"`
						TaskID string `json:"taskId"`
					}
					if json.Unmarshal(r, &t) == nil {
						ref = t.ID
						if ref == "" {
							ref = t.TaskID
						}
					}
				}
			}
			if idSet[did] && ref != "" {
				out[did] = ref
			}
		}
	}
	if len(out) == 0 {
		for _, key := range []string{"taskIds", "task_ids", "tasks"} {
			raw, ok := root[key]
			if !ok {
				continue
			}
			var arr []string
			if json.Unmarshal(raw, &arr) == nil && len(arr) > 0 {
				for i, ref := range arr {
					if i < len(ids) && ref != "" {
						out[ids[i]] = ref
					}
				}
				break
			}
		}
	}
	if len(out) == 0 && len(ids) == 1 {
		for _, key := range []string{"taskId", "task_id"} {
			if r, ok := root[key]; ok {
				var ref string
				if json.Unmarshal(r, &ref) == nil && ref != "" {
					out[ids[0]] = ref
				}
			}
		}
	}
	return out
}

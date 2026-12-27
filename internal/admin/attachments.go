package admin

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workertools"
	"tgw/internal/workspace"
)

// 本文件是任务附件接口（contracts/dashboard-api.md 第 4 节；FR-232；tasks.md T217）。
// 附件落盘到 .tmp/<项目UUID>/attachments/，不进 .tgw/memory，清理 .tmp 可释放大文件空间。

type attachmentView struct {
	*model.TaskAttachment
	ExistsOnDisk bool   `json:"existsOnDisk"`
	AbsPath      string `json:"absPath"`
	// Available 与 UnavailableReason 是作为受管资料附件可选项的文件级判断（T511 第 2.1 节）：
	// 存在、普通文本、不含禁止外发内容、不超过 4 MiB。绑定归属由 draftId/taskId 另行判断。
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailableReason,omitempty"`
}

func (a *API) toAttachmentView(att *model.TaskAttachment) *attachmentView {
	v := &attachmentView{TaskAttachment: att}
	if a.Layout != nil {
		if abs, err := workspace.AttachmentAbsPath(a.Layout, att.RelPath); err == nil {
			v.AbsPath = abs
			v.ExistsOnDisk = workspace.AttachmentExists(a.Layout, att.RelPath)
		}
		if root, err := filepath.Abs(a.Layout.CurrentTmpDir()); err == nil {
			_, _, _, code, reason := workertools.SnapshotAttachment(root, att.RelPath)
			if code == "" {
				v.Available = true
			} else if code == workertools.CodeMissing {
				v.UnavailableReason = "附件文件已被清理或不存在，请重新上传"
			} else {
				v.UnavailableReason = reason
			}
		}
	}
	return v
}

// listProjectAttachments 处理 GET /api/projects/{id}/attachments（支持 ?draftId=、?taskId=）。
func (a *API) listProjectAttachments(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.getVisibleProject(ctx, projectID); err != nil {
		fail(w, err)
		return
	}
	f := store.AttachmentFilter{ProjectID: &projectID}
	if raw := strings.TrimSpace(r.URL.Query().Get("draftId")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			f.DraftID = &v
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("taskId")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			f.TaskID = &v
		}
	}
	atts, err := a.Store.ListAttachments(ctx, f)
	if err != nil {
		fail(w, err)
		return
	}
	items := make([]*attachmentView, 0, len(atts))
	for _, att := range atts {
		items = append(items, a.toAttachmentView(att))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// uploadProjectAttachment 处理 POST /api/projects/{id}/attachments（multipart 字段 file，上限 50MB）。
func (a *API) uploadProjectAttachment(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化，无法上传附件")
		return
	}
	ctx := r.Context()
	proj, err := a.getVisibleProject(ctx, projectID)
	if err != nil {
		fail(w, err)
		return
	}
	// 放宽 2MB 给 multipart 边界与表单字段；文件本体大小仍严格以 MaxAttachmentBytes 截断
	r.Body = http.MaxBytesReader(w, r.Body, workspace.MaxAttachmentBytes+(2<<20))
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "附件超过 50MB 上限")
			return
		}
		writeError(w, http.StatusBadRequest, "bad_multipart", "请使用 multipart/form-data 上传文件（字段名为 file）")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing_file", "缺少上传文件字段 file")
		return
	}
	defer file.Close()

	var draftID, taskID *int64
	if raw := strings.TrimSpace(r.FormValue("draftId")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "draftId 无效")
			return
		}
		d, err := a.Store.GetDraft(ctx, v)
		if err != nil {
			fail(w, err)
			return
		}
		if d.ProjectID != proj.ID {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "指定的草稿不属于该项目")
			return
		}
		draftID = &v
	}
	if raw := strings.TrimSpace(r.FormValue("taskId")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "taskId 无效")
			return
		}
		tk, err := a.Store.GetTask(ctx, v)
		if err != nil {
			fail(w, err)
			return
		}
		if tk.ProjectID == nil || *tk.ProjectID != proj.ID {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "指定的任务不属于该项目")
			return
		}
		taskID = &v
	}

	fileName := filepath.Base(header.Filename)
	relPath, size, err := workspace.SaveAttachment(a.Layout, proj.UUID, fileName, file)
	if err != nil {
		if errors.Is(err, workspace.ErrTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "附件超过 50MB 上限")
			return
		}
		fail(w, err)
		return
	}
	mimeType := strings.TrimSpace(header.Header.Get("Content-Type"))
	if mimeType == "" || mimeType == "application/octet-stream" {
		if byExt := mime.TypeByExtension(filepath.Ext(fileName)); byExt != "" {
			mimeType = byExt
		} else {
			mimeType = "application/octet-stream"
		}
	}
	pid := proj.ID
	att, err := a.Store.AddAttachment(ctx, store.AttachmentInput{
		ProjectID: &pid,
		DraftID:   draftID,
		TaskID:    taskID,
		FileName:  fileName,
		RelPath:   relPath,
		MimeType:  mimeType,
		SizeBytes: size,
	})
	if err != nil {
		_ = workspace.DeleteAttachmentFile(a.Layout, relPath)
		fail(w, err)
		return
	}
	a.NotifyProjects()
	a.NotifySystem()
	writeJSON(w, http.StatusCreated, a.toAttachmentView(att))
}

// deleteProjectAttachment 处理 DELETE /api/projects/{id}/attachments/{attId}。
func (a *API) deleteProjectAttachment(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseID(w, r, "id")
	if !ok {
		return
	}
	attID, ok := parseID(w, r, "attId")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := a.getVisibleProject(ctx, projectID); err != nil {
		fail(w, err)
		return
	}
	att, err := a.Store.GetAttachment(ctx, attID)
	if err != nil {
		fail(w, err)
		return
	}
	if att.ProjectID == nil || *att.ProjectID != projectID {
		writeError(w, http.StatusNotFound, "not_found", "附件不存在")
		return
	}
	if err := a.Store.DeleteAttachmentIfUnused(ctx, attID); err != nil {
		if errors.Is(err, store.ErrAttachmentInUse) {
			writeError(w, http.StatusConflict, "attachment_in_use", "附件仍被受管任务使用（执行中、待验收或可返工），暂时不能删除")
			return
		}
		fail(w, err)
		return
	}
	if a.Layout != nil {
		_ = workspace.DeleteAttachmentFile(a.Layout, att.RelPath)
	}
	a.NotifyProjects()
	a.NotifySystem()
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// protectedAttachmentPaths 返回仍受受管任务保护（不能清理或删除）的附件文件绝对路径（T511 第 4.4 节）。
func (a *API) protectedAttachmentPaths(ctx context.Context) []string {
	rows, err := a.Store.ListProtectedContextAttachments(ctx)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(rows))
	if a.Layout == nil {
		return out
	}
	// 读取与清理都针对「当前缓存根」下的登记路径（与资料工具的读取位置一致）。
	for _, p := range rows {
		abs, err := workspace.AttachmentAbsPath(a.Layout, p.RelPath)
		if err != nil {
			continue
		}
		out = append(out, abs)
	}
	return out
}

package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"tgw/internal/model"
	"tgw/internal/store"
	"tgw/internal/workspace"
)

// 本文件是本地知识库 RAG 与 FTS5 全文检索接口（contracts/dashboard-api.md 第 6 节；FR-233 到 FR-235；tasks.md T217）。

type ragDocView struct {
	*model.RAGDocument
	Scope       string `json:"scope"`
	ProjectName string `json:"projectName"`
	Preview     string `json:"preview"`
}

type ragDocDetailView struct {
	*ragDocView
	Content string `json:"content"`
}

type ragSearchHitView struct {
	Doc         *ragDocView `json:"doc"`
	Snippet     string      `json:"snippet"`
	Rank        int         `json:"rank"`
	ProjectName string      `json:"projectName"`
}

type createRAGReq struct {
	ProjectID *int64 `json:"projectId"`
	Title     string `json:"title"`
	FileName  string `json:"fileName"`
	Content   string `json:"content"`
}

func (a *API) projectNameMap(ctx context.Context) map[int64]string {
	out := map[int64]string{}
	if list, err := a.listVisibleProjects(ctx); err == nil {
		for _, p := range list {
			out[p.ID] = p.Name
		}
	}
	return out
}

func (a *API) toRAGDocView(ctx context.Context, d *model.RAGDocument, names map[int64]string, preview string, embedConfigured bool) *ragDocView {
	scope := "global"
	projName := ""
	if d.ProjectID != nil {
		scope = "project"
		projName = names[*d.ProjectID]
		if projName == "" {
			if p, err := a.getVisibleProject(ctx, *d.ProjectID); err == nil {
				projName = p.Name
			}
		}
	}
	docCopy := *d
	// 契约 6.1：未配置嵌入模型时 indexStatus 恒为 skipped，不误导用户以为文档处于失败或待索引。
	if !embedConfigured {
		docCopy.IndexStatus = model.RAGIndexSkipped
		docCopy.IndexError = ""
	}
	return &ragDocView{
		RAGDocument: &docCopy,
		Scope:       scope,
		ProjectName: projName,
		Preview:     preview,
	}
}

func (a *API) isEmbeddingConfigured(ctx context.Context) bool {
	if a.Store == nil {
		return false
	}
	view, err := a.Store.GetRAGModelConfigView(ctx, model.RAGModelEmbedding)
	return err == nil && view.Configured
}

func ragPreview(content string) string {
	s := strings.TrimSpace(content)
	r := []rune(s)
	if len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

// listRAGDocuments 处理 GET /api/rag/documents（?projectId=&scope=global|all）。
func (a *API) listRAGDocuments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	rawPID := strings.TrimSpace(q.Get("projectId"))

	var docs []*model.RAGDocument
	var err error
	switch {
	case rawPID != "":
		pid, pErr := strconv.ParseInt(rawPID, 10, 64)
		if pErr != nil || pid <= 0 {
			writeError(w, http.StatusBadRequest, "bad_id", "projectId 无效")
			return
		}
		if _, vErr := a.getVisibleProject(ctx, pid); vErr != nil {
			if errors.Is(vErr, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "not_found", "项目不存在")
				return
			}
			fail(w, vErr)
			return
		}
		docs, err = a.Store.ListRAGDocuments(ctx, &pid)
	case scope == "global":
		docs, err = a.Store.ListRAGDocuments(ctx, nil)
	default:
		docs, err = a.Store.ListAllRAGDocuments(ctx)
		if err == nil && a.workbenchProjectsOnly() {
			visible := a.visibleProjectIDs(ctx)
			filtered := docs[:0]
			for _, d := range docs {
				if d.ProjectID == nil || visible[*d.ProjectID] {
					filtered = append(filtered, d)
				}
			}
			docs = filtered
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	names := a.projectNameMap(ctx)
	embedCfg := a.isEmbeddingConfigured(ctx)
	items := make([]*ragDocView, 0, len(docs))
	for _, d := range docs {
		preview := ""
		if full, err := a.Store.GetRAGDocument(ctx, d.ID); err == nil {
			preview = ragPreview(full.Content)
		}
		items = append(items, a.toRAGDocView(ctx, d, names, preview, embedCfg))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// createRAGDocument 处理 POST /api/rag/documents（支持 JSON 与 multipart/form-data，上限 5MB UTF-8）。
func (a *API) createRAGDocument(w http.ResponseWriter, r *http.Request) {
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "layout_unavailable", "工作区目录尚未初始化，无法保存知识库文档")
		return
	}
	var req createRAGReq
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, workspace.MaxRAGFileBytes+(1<<20))
		if err := r.ParseMultipartForm(2 << 20); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "知识库文档超过 5MB 上限")
				return
			}
			writeError(w, http.StatusBadRequest, "bad_multipart", "解析上传表单失败")
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing_file", "缺少上传文件字段 file")
			return
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, workspace.MaxRAGFileBytes+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "read_failed", "读取上传文件失败")
			return
		}
		if int64(len(raw)) > workspace.MaxRAGFileBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "知识库文档超过 5MB 上限")
			return
		}
		if !utf8.Valid(raw) {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "知识库仅支持 UTF-8 编码的文本或 Markdown 文件")
			return
		}
		req.FileName = filepath.Base(header.Filename)
		req.Title = strings.TrimSpace(r.FormValue("title"))
		if req.Title == "" {
			req.Title = strings.TrimSuffix(req.FileName, filepath.Ext(req.FileName))
		}
		req.Content = string(raw)
		if rawPID := strings.TrimSpace(r.FormValue("projectId")); rawPID != "" {
			v, err := strconv.ParseInt(rawPID, 10, 64)
			if err != nil || v <= 0 {
				writeError(w, http.StatusUnprocessableEntity, "invalid", "projectId 无效")
				return
			}
			req.ProjectID = &v
		}
	} else {
		var ok bool
		req, ok = decode[createRAGReq](w, r)
		if !ok {
			return
		}
		if int64(len(req.Content)) > workspace.MaxRAGFileBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "知识库文档超过 5MB 上限")
			return
		}
		if !utf8.ValidString(req.Content) {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "知识库内容必须是合法的 UTF-8 文本")
			return
		}
	}

	ctx := r.Context()
	if req.ProjectID != nil && *req.ProjectID <= 0 {
		req.ProjectID = nil
	}
	uuid := workspace.GlobalRAG
	if req.ProjectID != nil {
		p, err := a.getVisibleProject(ctx, *req.ProjectID)
		if err != nil {
			fail(w, err)
			return
		}
		uuid = p.UUID
	}
	fileName := strings.TrimSpace(req.FileName)
	if fileName == "" {
		base := sanitizeRAGFileName(req.Title)
		if base == "" {
			writeError(w, http.StatusUnprocessableEntity, "invalid", "请提供文档标题或文件名")
			return
		}
		fileName = base + ".md"
	}
	// 落盘前做 Key 脱敏，遵守宪章原则 I（FR-235）
	content := model.MaskKeyInText(req.Content)
	// 检查同作用域是否已有同名文档（Windows 下文件名大小写不敏感）：存在则原地覆盖更新，避免两条记录共用一份磁盘文件
	var existing *model.RAGDocument
	if docs, listErr := a.Store.ListRAGDocuments(ctx, req.ProjectID); listErr == nil {
		for _, d := range docs {
			if strings.EqualFold(d.FileName, fileName) {
				existing = d
				break
			}
		}
	}
	// 如果已存在同名文档，沿用原文件名写盘以保持大小写与 relPath 一致；并先读出原内容，
	// 若后续嵌入或写库失败，把磁盘文件回滚到旧版本（FR-242 原子性）。
	diskName := fileName
	var oldContent string
	hasOld := false
	if existing != nil {
		if existing.FileName != "" {
			diskName = existing.FileName
		}
		if oldFull, gErr := a.Store.GetRAGDocument(ctx, existing.ID); gErr == nil {
			oldContent = oldFull.Content
			hasOld = true
		}
	}
	if _, err := workspace.SaveRAGFile(a.Layout, uuid, diskName, content); err != nil {
		if errors.Is(err, workspace.ErrTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "知识库文档超过 5MB 上限")
			return
		}
		fail(w, err)
		return
	}
	ragSvc := a.ragService()
	var doc *model.RAGDocument
	var err error
	if existing != nil {
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = existing.Title
		}
		updated := *existing
		updated.Title = title
		updated.Content = content
		if err = ragSvc.UpdateDocument(ctx, &updated); err != nil {
			if hasOld {
				_, _ = workspace.SaveRAGFile(a.Layout, uuid, diskName, oldContent)
			}
			failRAGWrite(w, err)
			return
		}
		doc = &updated
	} else {
		relPath := filepath.ToSlash(filepath.Join(uuid, diskName))
		doc, err = ragSvc.AddDocument(ctx, store.RAGInput{
			ProjectID: req.ProjectID,
			Title:     req.Title,
			FileName:  diskName,
			RelPath:   relPath,
			Content:   content,
		})
		if err != nil {
			_ = workspace.DeleteRAGFile(a.Layout, uuid, diskName)
			failRAGWrite(w, err)
			return
		}
	}
	a.NotifyProjects()
	a.NotifyRAG()
	if req.ProjectID == nil {
		a.NotifySystem()
	}
	v := a.toRAGDocView(ctx, doc, a.projectNameMap(ctx), ragPreview(doc.Content), a.isEmbeddingConfigured(ctx))
	writeJSON(w, http.StatusCreated, &ragDocDetailView{ragDocView: v, Content: doc.Content})
}

// getRAGDocument 处理 GET /api/rag/documents/{docId}。
func (a *API) getRAGDocument(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "docId")
	if !ok {
		return
	}
	ctx := r.Context()
	doc, err := a.Store.GetRAGDocument(ctx, id)
	if err != nil {
		fail(w, err)
		return
	}
	if doc.ProjectID != nil && a.workbenchProjectsOnly() {
		if _, err := a.getVisibleProject(ctx, *doc.ProjectID); err != nil {
			writeError(w, http.StatusNotFound, "not_found", "知识库文档不存在")
			return
		}
	}
	v := a.toRAGDocView(ctx, doc, a.projectNameMap(ctx), ragPreview(doc.Content), a.isEmbeddingConfigured(ctx))
	writeJSON(w, http.StatusOK, &ragDocDetailView{ragDocView: v, Content: doc.Content})
}

// deleteRAGDocument 处理 DELETE /api/rag/documents/{docId}。
func (a *API) deleteRAGDocument(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r, "docId")
	if !ok {
		return
	}
	ctx := r.Context()
	doc, err := a.Store.GetRAGDocument(ctx, id)
	if err != nil {
		fail(w, err)
		return
	}
	if doc.ProjectID != nil && a.workbenchProjectsOnly() {
		if _, err := a.getVisibleProject(ctx, *doc.ProjectID); err != nil {
			writeError(w, http.StatusNotFound, "not_found", "知识库文档不存在")
			return
		}
	}
	uuid := ragFileScope(doc, func(pid int64) (string, bool) {
		p, err := a.getVisibleProject(ctx, pid)
		if err != nil {
			return "", false
		}
		return p.UUID, true
	})
	if err := a.ragService().DeleteDocument(ctx, id); err != nil {
		fail(w, err)
		return
	}
	if a.Layout != nil && uuid != "" && doc.FileName != "" {
		_ = workspace.DeleteRAGFile(a.Layout, uuid, doc.FileName)
	}
	a.NotifyProjects()
	a.NotifyRAG()
	if doc.ProjectID == nil {
		a.NotifySystem()
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// searchRAG 处理 GET /api/rag/search（?q=&projectId=&includeGlobal=1&limit=）。
// 未配置嵌入模型时退回 FR-234 纯关键词检索；已配置时走混合检索与可选重排（FR-241、FR-247、FR-248）。
func (a *API) searchRAG(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	query := store.RAGQuery{Q: strings.TrimSpace(q.Get("q"))}
	if rawPID := strings.TrimSpace(q.Get("projectId")); rawPID != "" {
		pid, err := strconv.ParseInt(rawPID, 10, 64)
		if err != nil || pid <= 0 {
			writeError(w, http.StatusBadRequest, "bad_id", "projectId 无效")
			return
		}
		if _, vErr := a.getVisibleProject(ctx, pid); vErr != nil {
			if errors.Is(vErr, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "not_found", "项目不存在")
				return
			}
			fail(w, vErr)
			return
		}
		query.ProjectID = &pid
		if inc := strings.TrimSpace(q.Get("includeGlobal")); inc != "" && !isTrue(inc) {
			query.ExcludeGlobal = true
		}
	}
	if rawLim := strings.TrimSpace(q.Get("limit")); rawLim != "" {
		if n, err := strconv.Atoi(rawLim); err == nil && n > 0 {
			query.Limit = n
		}
	}
	resp, err := a.ragService().Search(ctx, query, a.projectNameMap(ctx))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// failRAGWrite 把知识库文档入库/更新阶段的错误映射为清晰的接口响应：
// 外部嵌入服务错误返回 502 embedding_failed，向看板给出明确原因（FR-242）。
func failRAGWrite(w http.ResponseWriter, err error) {
	if isEmbeddingClientError(err) {
		writeError(w, http.StatusBadGateway, "embedding_failed", "嵌入向量服务调用失败，文档未写入："+err.Error())
		return
	}
	fail(w, err)
}

func sanitizeRAGFileName(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range title {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r == 0 {
			b.WriteByte('-')
			continue
		}
		b.WriteRune(r)
	}
	return strings.Trim(b.String(), ". -")
}

// ragFileScope 解析知识库文档对应的磁盘目录段（global 或项目 UUID）。
// 文档属于项目但项目记录查不到时，仅从 relPath 首段兜底提取，绝不回落到 global，避免误删全局同名文件。
func ragFileScope(doc *model.RAGDocument, lookupProjectUUID func(int64) (string, bool)) string {
	if doc == nil {
		return ""
	}
	if doc.ProjectID == nil {
		return workspace.GlobalRAG
	}
	if lookupProjectUUID != nil {
		if u, ok := lookupProjectUUID(*doc.ProjectID); ok && u != "" {
			return u
		}
	}
	if seg, _, ok := strings.Cut(filepath.ToSlash(strings.TrimSpace(doc.RelPath)), "/"); ok && seg != "" && seg != workspace.GlobalRAG {
		return seg
	}
	return ""
}

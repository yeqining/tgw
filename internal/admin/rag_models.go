package admin

import (
	"net/http"
	"strings"

	"tgw/internal/model"
)

// 本文件处理知识库嵌入/重排模型配置、连接测试、索引状态与重新索引接口
// （contracts/dashboard-api.md 6.1 节；FR-238、FR-243、FR-244、FR-246）。

func parseRAGModelKind(w http.ResponseWriter, r *http.Request) (model.RAGModelKind, bool) {
	raw := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	kind := model.RAGModelKind(raw)
	if !kind.Valid() {
		writeError(w, http.StatusNotFound, "not_found", "不支持的知识库模型类型，只支持 embedding 或 rerank")
		return "", false
	}
	return kind, true
}

// getRAGModel 处理 GET /api/rag/models/{kind}（绝不返回明文 Key）。
func (a *API) getRAGModel(w http.ResponseWriter, r *http.Request) {
	kind, ok := parseRAGModelKind(w, r)
	if !ok {
		return
	}
	view, err := a.Store.GetRAGModelConfigView(r.Context(), kind)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// putRAGModel 处理 PUT /api/rag/models/{kind}。
func (a *API) putRAGModel(w http.ResponseWriter, r *http.Request) {
	kind, ok := parseRAGModelKind(w, r)
	if !ok {
		return
	}
	req, ok := decode[model.RAGModelConfigInput](w, r)
	if !ok {
		return
	}
	view, invalidated, err := a.ragService().SaveModelConfig(r.Context(), kind, req)
	if err != nil {
		fail(w, err)
		return
	}
	action := "updated"
	if req.Clear {
		action = "cleared"
	}
	configEvent(r.Context(), a.Store, a.Clock.Now(), action, "rag_model_"+string(kind), 0, view.Model)
	a.NotifyRAG()
	a.NotifySystem()
	writeJSON(w, http.StatusOK, map[string]any{
		"baseUrl":            view.BaseURL,
		"model":              view.Model,
		"keySet":             view.KeySet,
		"keyHint":            view.KeyHint,
		"configured":         view.Configured,
		"vectorsInvalidated": invalidated,
	})
}

// testRAGModel 处理 POST /api/rag/models/{kind}/test（永远返回 HTTP 200，成败由 ok 字段表达；校验不通过返回 422）。
func (a *API) testRAGModel(w http.ResponseWriter, r *http.Request) {
	kind, ok := parseRAGModelKind(w, r)
	if !ok {
		return
	}
	req, ok := decode[model.RAGModelConfigInput](w, r)
	if !ok {
		return
	}
	res, err := a.ragService().TestModelConfig(r.Context(), kind, req)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getRAGIndexState 处理 GET /api/rag/index-state。
func (a *API) getRAGIndexState(w http.ResponseWriter, r *http.Request) {
	ov, err := a.ragService().IndexOverview(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

type reindexRAGReq struct {
	DocID *int64 `json:"docId"`
}

// reindexRAG 处理 POST /api/rag/reindex（支持全量或指定 docId 同步重建）。
func (a *API) reindexRAG(w http.ResponseWriter, r *http.Request) {
	var req reindexRAGReq
	if r.ContentLength != 0 {
		var ok bool
		req, ok = decode[reindexRAGReq](w, r)
		if !ok {
			return
		}
	}
	if req.DocID != nil && *req.DocID <= 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "docId 无效")
		return
	}
	res, err := a.ragService().Reindex(r.Context(), req.DocID)
	if err != nil {
		fail(w, err)
		return
	}
	a.NotifyRAG()
	a.NotifyProjects()
	a.NotifySystem()
	writeJSON(w, http.StatusOK, res)
}

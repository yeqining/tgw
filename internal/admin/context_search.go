package admin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"tgw/internal/model"
	"tgw/internal/ragvec"
	"tgw/internal/store"
	"tgw/internal/workertools"
)

// T511 受管资料工具 context.search 的检索实现（specs/006-openworker-execution/contracts/t511.md 第 3.2 节）。
// 只服务已冻结的资料授权：项目与全局两个范围由服务端绑定，不接受调用方指定范围、路径或服务。
// 与看板检索（Search）的区别：
//   - 不自动重建索引、不借用别的项目、不使用授权之后才新增或替换的服务；
//   - 每一处降级都带明确的原因（unconfigured / config_changed / index_unavailable / embedding_failed / rerank_failed）；
//   - 失败（io / denied / interrupted）与零命中分开；
//   - 对外发出前检查查询与候选，返回前复核来源仍在范围内并取命中时刻的正文版本。

const (
	contextReasonUnconfigured     = "unconfigured"
	contextReasonConfigChanged    = "config_changed"
	contextReasonIndexUnavailable = "index_unavailable"
	contextReasonEmbeddingFailed  = "embedding_failed"
	contextReasonRerankFailed     = "rerank_failed"
)

// ContextSearch 按冻结的资料授权执行一次检索。
func (s *RAGService) ContextSearch(ctx context.Context, req model.ContextSearchRequest) (model.ContextSearchResult, error) {
	fail := func(code string) (model.ContextSearchResult, error) {
		return model.ContextSearchResult{Mode: "keyword", Failure: code}, nil
	}
	query := strings.TrimSpace(req.Query)
	if s == nil || s.store == nil || query == "" || req.ProjectID <= 0 {
		return fail(workertools.CodeDenied)
	}
	if err := ctx.Err(); err != nil {
		return fail(workertools.CodeInterrupted)
	}
	// 范围由服务端绑定：项目必须存在（无法确认范围按 denied，不当作零命中）。
	proj, err := s.store.GetProject(ctx, req.ProjectID)
	if err != nil || proj == nil {
		if ctx.Err() != nil {
			return fail(workertools.CodeInterrupted)
		}
		return fail(workertools.CodeDenied)
	}
	pid := proj.ID
	limit := req.Limit
	if limit < 1 {
		limit = 1
	}
	if limit > 10 {
		limit = 10
	}
	candLimit := defaultCandidatePool
	if limit*2 > candLimit {
		candLimit = limit * 2
	}
	if candLimit > 50 {
		candLimit = 50
	}

	embedCfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil {
		return fail(contextFailureCode(ctx, err))
	}
	rerankCfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelRerank)
	if err != nil {
		return fail(contextFailureCode(ctx, err))
	}
	curEmbed, curRerank := "", ""
	if embedCfg.Configured() {
		curEmbed = model.ContextServiceFingerprint(embedCfg.BaseURL, embedCfg.Model)
	}
	if rerankCfg.Configured() {
		curRerank = model.ContextServiceFingerprint(rerankCfg.BaseURL, rerankCfg.Model)
	}

	// 关键词召回（始终限定项目与全局；短查询由库内回退到 LIKE）。
	kwHits, err := s.store.SearchRAG(ctx, store.RAGQuery{ProjectID: &pid, Q: query, Limit: candLimit})
	if err != nil {
		return fail(contextFailureCode(ctx, err))
	}
	keywordOnly := func(reason string) (model.ContextSearchResult, error) {
		hits := kwHits
		if len(hits) > limit {
			hits = hits[:limit]
		}
		res := model.ContextSearchResult{Mode: "keyword", Reranked: false, Degraded: true, Reason: reason, Results: []model.ContextSearchHit{}}
		for _, h := range hits {
			hit, ok := s.contextHit(ctx, &pid, h.Doc, h.Snippet, []string{"keyword"}, 0, 0)
			if !ok {
				if ctx.Err() != nil {
					return fail(workertools.CodeInterrupted)
				}
				continue
			}
			res.Results = append(res.Results, hit)
		}
		return res, nil
	}

	// 冻结时未配置嵌入：只做本地关键词。之后才新增的嵌入服务不使用（config_changed）。
	if req.EmbeddingFP == "" && curEmbed == "" {
		return keywordOnly(contextReasonUnconfigured)
	}
	if req.EmbeddingFP != curEmbed || req.RerankFP != curRerank {
		return keywordOnly(contextReasonConfigChanged)
	}

	// 索引不可用：向量文件缺失、维度或模型对不上、元数据不一致——不自动重建、不借用别的项目。
	vf := s.vectorFile()
	if vf == nil {
		return keywordOnly(contextReasonIndexUnavailable)
	}
	st, err := s.store.GetRAGIndexState(ctx)
	if err != nil {
		return fail(contextFailureCode(ctx, err))
	}
	consistent, err := s.store.CheckRAGVectorConsistency(ctx)
	if err != nil {
		return fail(contextFailureCode(ctx, err))
	}
	if _, fileOK := vf.FileInfo(st.Dim, st.SlotCount); !fileOK || !consistent || st.Dim <= 0 || st.Model != embedCfg.Model {
		return keywordOnly(contextReasonIndexUnavailable)
	}
	validSlots, slotToChunk, err := s.store.ListValidRAGVectorSlots(ctx, &pid, false)
	if err != nil {
		return fail(contextFailureCode(ctx, err))
	}
	if len(validSlots) == 0 {
		return keywordOnly(contextReasonIndexUnavailable)
	}

	// 对外发出前检查查询。
	if workertools.ContainsForbiddenExfil(query) {
		return fail(workertools.CodeDenied)
	}
	qVecs, qDim, err := s.client.Embed(ctx, ragvec.Endpoint{BaseURL: embedCfg.BaseURL, Model: embedCfg.Model, APIKey: embedCfg.APIKey}, []string{query})
	if err != nil {
		if ctx.Err() != nil {
			return fail(workertools.CodeInterrupted)
		}
		return keywordOnly(contextReasonEmbeddingFailed)
	}
	if len(qVecs) == 0 || qDim != st.Dim {
		return keywordOnly(contextReasonIndexUnavailable)
	}
	scored, err := vf.SearchTopK(st.Dim, st.SlotCount, qVecs[0], validSlots, candLimit)
	if err != nil {
		return keywordOnly(contextReasonIndexUnavailable)
	}
	chunkIDs := make([]int64, 0, len(scored))
	for _, sc := range scored {
		if cid, ok := slotToChunk[sc.Slot]; ok {
			chunkIDs = append(chunkIDs, cid)
		}
	}
	details, err := s.store.GetRAGChunkDetails(ctx, chunkIDs)
	if err != nil {
		return fail(contextFailureCode(ctx, err))
	}

	// 合并候选：再按范围与敏感内容过滤一次，未授权候选绝不进入重排输入。
	cands := s.mergeCandidates(ctx, query, kwHits, scored, slotToChunk, details)
	scoped := make([]*mergedCandidate, 0, len(cands))
	for _, c := range cands {
		if !contextInScope(c.doc, &pid) {
			continue
		}
		if workertools.ContainsForbiddenExfil(c.snippet) || (c.child != nil && workertools.ContainsForbiddenExfil(c.child.Content)) {
			continue
		}
		scoped = append(scoped, c)
		if len(scoped) >= candLimit {
			break
		}
	}
	cands = scoped

	res := model.ContextSearchResult{Mode: "hybrid", Reranked: false, Degraded: false, Reason: "", Results: []model.ContextSearchHit{}}
	if req.RerankFP != "" && rerankCfg.Configured() && len(cands) > 0 {
		texts := make([]string, len(cands))
		for i, c := range cands {
			if c.child != nil {
				texts[i] = c.child.Content
			} else {
				texts[i] = c.snippet
			}
		}
		scores, rErr := s.client.Rerank(ctx, ragvec.Endpoint{BaseURL: rerankCfg.BaseURL, Model: rerankCfg.Model, APIKey: rerankCfg.APIKey}, query, texts, len(cands))
		switch {
		case rErr != nil && ctx.Err() != nil:
			return fail(workertools.CodeInterrupted)
		case rErr != nil:
			res.Degraded, res.Reason = true, contextReasonRerankFailed
		default:
			reordered := make([]*mergedCandidate, 0, len(scores))
			for _, sc := range scores {
				if sc.Index < 0 || sc.Index >= len(cands) {
					continue
				}
				c := cands[sc.Index]
				c.score = normalizeRerankScore(sc.Score)
				reordered = append(reordered, c)
			}
			if len(reordered) > 0 {
				cands = reordered
				res.Mode, res.Reranked = "hybrid+rerank", true
			} else {
				res.Degraded, res.Reason = true, contextReasonRerankFailed
			}
		}
	}

	// 映射回父块去重，返回前复核来源仍有效并取此刻的正文版本。
	type parentKey struct{ docID, parentID int64 }
	seen := map[parentKey]bool{}
	for _, c := range cands {
		pk := parentKey{docID: c.doc.ID}
		if c.parent != nil {
			pk.parentID = c.parent.ID
		}
		if seen[pk] {
			continue
		}
		seen[pk] = true
		snippet := c.snippet
		if snippet == "" && c.child != nil {
			if store.ContainsKeywordFold(c.child.Content, query) {
				snippet = store.HighlightSnippet(c.child.Content, query)
			} else {
				snippet = ragPreview(c.child.Content)
			}
		}
		var parentID, chunkID int64
		if c.child != nil {
			chunkID = c.child.ID
		}
		if c.parent != nil {
			parentID = c.parent.ID
		}
		hit, ok := s.contextHit(ctx, &pid, c.doc, snippet, c.sources(), parentID, chunkID)
		if !ok {
			if ctx.Err() != nil {
				return fail(workertools.CodeInterrupted)
			}
			continue
		}
		res.Results = append(res.Results, hit)
		if len(res.Results) >= limit {
			break
		}
	}
	return res, nil
}

// contextHit 复核一条命中此刻仍在授权范围内，并取命中时刻的完整正文版本；标题与片段按不可信纯文本处理。
func (s *RAGService) contextHit(ctx context.Context, pid *int64, doc *model.RAGDocument, snippet string, sources []string, parentID, chunkID int64) (model.ContextSearchHit, bool) {
	if doc == nil || !contextInScope(doc, pid) {
		return model.ContextSearchHit{}, false
	}
	fresh, err := s.store.GetRAGDocument(ctx, doc.ID)
	if err != nil || fresh == nil || !contextInScope(fresh, pid) {
		return model.ContextSearchHit{}, false
	}
	title := model.MaskKeyInText(fresh.Title)
	text := model.MaskKeyInText(snippet)
	if workertools.ContainsForbiddenExfil(fresh.Title) || workertools.ContainsForbiddenExfil(snippet) {
		return model.ContextSearchHit{}, false
	}
	sum := sha256.Sum256([]byte(fresh.Content))
	scope := "global"
	if fresh.ProjectID != nil {
		scope = "project"
	}
	if sources == nil {
		sources = []string{}
	}
	return model.ContextSearchHit{
		Scope: scope, DocID: fresh.ID, Title: title, Version: hex.EncodeToString(sum[:]),
		Snippet: text, Sources: sources, ParentID: parentID, ChunkID: chunkID,
	}, true
}

// contextInScope 报告文档是否在本项目或全局范围内（别的项目一律排除）。
func contextInScope(doc *model.RAGDocument, pid *int64) bool {
	if doc == nil || pid == nil {
		return false
	}
	return doc.ProjectID == nil || *doc.ProjectID == *pid
}

// contextFailureCode 把内部错误归成工具失败码：取消优先，其余按 io。
func contextFailureCode(ctx context.Context, err error) string {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return workertools.CodeInterrupted
	}
	return workertools.CodeIO
}

package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"tgw/internal/model"
	"tgw/internal/ragvec"
	"tgw/internal/store"
)

// 本文件实现知识库语义索引服务与混合检索闭环（FR-238 ~ FR-248、data-model.md 2.5.1、contracts/dashboard-api.md 6.1）。
// 职责：
//   - 管理 .tgw/rag/vectors.bin 的只读映射与写入生命周期（单进程内串行写、并发读）；
//   - 编排文档入库/更新/删除时的「分块 → 嵌入 → 写向量文件 → 事务提交 SQLite」原子流程；
//   - 启动时与检索前校验向量文件健康，不符时自动重建，空洞时紧凑回收空间；
//   - 执行「关键词召回 + 语义召回 → 合并去重 → 可选重排（作用在子块） → 映射回父块」完整闭环。

const (
	defaultHybridFinalLimit = 10
	defaultRerankFinalLimit = 5
	defaultCandidatePool    = 20
)

// RAGService 封装知识库语义索引、向量文件与混合检索逻辑。
type RAGService struct {
	store  *store.Store
	client *ragvec.Client
	ragDir func() string

	// mu 串行化会修改向量文件或索引状态的操作（入库、更新、删除、重索引、配置变更、重建）。
	mu sync.Mutex

	vfMu   sync.Mutex
	vfPath string
	vf     *ragvec.VectorFile

	building atomic.Bool
}

// NewRAGService 创建语义索引服务。client 为 nil 时使用默认 HTTP 客户端。
func NewRAGService(st *store.Store, client *ragvec.Client, ragDir func() string) *RAGService {
	if client == nil {
		client = ragvec.NewClient()
	}
	return &RAGService{store: st, client: client, ragDir: ragDir}
}

// Close 释放已打开的向量文件映射句柄（进程退出与测试清理时调用）。
func (s *RAGService) Close() error {
	s.vfMu.Lock()
	defer s.vfMu.Unlock()
	if s.vf == nil {
		return nil
	}
	err := s.vf.Close()
	s.vf = nil
	s.vfPath = ""
	return err
}

func (s *RAGService) vectorFile() *ragvec.VectorFile {
	if s == nil || s.ragDir == nil {
		return nil
	}
	dir := strings.TrimSpace(s.ragDir())
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, "vectors.bin")
	s.vfMu.Lock()
	defer s.vfMu.Unlock()
	if s.vf != nil && s.vfPath == path {
		return s.vf
	}
	if s.vf != nil {
		_ = s.vf.Close()
	}
	s.vf = ragvec.OpenVectorFile(path, 0, 0)
	s.vfPath = path
	return s.vf
}

// Startup 在服务启动时校验向量文件健康：
//   - 若健康且存在已删除槽位留下的空洞，趁尚未映射前做一次紧凑整理回收空间；
//   - 若缺失、长度不符或元数据不一致，丢弃损坏文件并尝试自动重建（外部服务不可达时不阻塞启动）。
func (s *RAGService) Startup(ctx context.Context) {
	if s == nil {
		return
	}
	vf := s.vectorFile()
	if vf == nil {
		return
	}
	cfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil || !cfg.Configured() {
		return
	}
	s.mu.Lock()
	st, err := s.store.GetRAGIndexState(ctx)
	if err != nil {
		s.mu.Unlock()
		return
	}
	consistent, err := s.store.CheckRAGVectorConsistency(ctx)
	if err != nil {
		s.mu.Unlock()
		return
	}
	_, fileOK := vf.FileInfo(st.Dim, st.SlotCount)
	if consistent && fileOK && st.Model == cfg.Model {
		if compacted, cErr := s.store.CompactRAGVectors(ctx, vf); cErr != nil {
			slog.Warn("启动整理知识库向量文件失败", "err", cErr)
		} else if compacted {
			slog.Info("已紧凑整理知识库向量文件，回收失效槽位空间")
		}
		s.mu.Unlock()
		return
	}
	// 文件缺失、长度不符或元数据不一致：丢弃派生文件并触发全量重建。
	slog.Warn("检测到知识库向量文件与元数据不一致，准备自动重建",
		"fileOk", fileOK, "consistent", consistent, "stateModel", st.Model, "cfgModel", cfg.Model)
	_ = vf.Reset()
	s.mu.Unlock()

	stats, err := s.store.GetRAGDocStats(ctx)
	if err != nil || stats.Documents == 0 {
		return
	}
	res, err := s.Reindex(ctx, nil)
	if err != nil {
		slog.Warn("启动自动重建知识库向量索引失败，将在下次检索或手动重索引时重试", "err", err)
		return
	}
	slog.Info("启动自动重建知识库向量索引完成", "indexed", res.Indexed, "failed", res.Failed)
}

// SaveModelConfig 保存或清除嵌入/重排模型配置；嵌入模型变更作废旧向量时同步移除磁盘向量文件。
func (s *RAGService) SaveModelConfig(ctx context.Context, kind model.RAGModelKind, in model.RAGModelConfigInput) (model.RAGModelConfigView, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	view, invalidated, err := s.store.SaveRAGModelConfig(ctx, kind, in)
	if err != nil {
		return view, false, err
	}
	if invalidated {
		if vf := s.vectorFile(); vf != nil {
			if rErr := vf.Reset(); rErr != nil {
				slog.Warn("清理作废的向量文件失败", "err", rErr)
			}
		}
	}
	return view, invalidated, nil
}

// TestModelResult 是连接测试接口的响应结构（contracts/dashboard-api.md 6.1 节）。
type TestModelResult struct {
	OK        bool   `json:"ok"`
	Dim       int    `json:"dim,omitempty"`
	LatencyMS int64  `json:"latencyMs,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
}

// TestModelConfig 实际发送一次极短请求测试嵌入或重排服务（支持测试尚未保存的输入）。
// 请求里 apiKey 为空且已保存过密钥时自动复用已保存的加密密钥。
func (s *RAGService) TestModelConfig(ctx context.Context, kind model.RAGModelKind, in model.RAGModelConfigInput) (TestModelResult, error) {
	if !kind.Valid() {
		return TestModelResult{}, model.Invalid("不支持的模型类型「%s」", kind)
	}
	saved, _, err := s.store.GetRAGModelConfig(ctx, kind)
	if err != nil {
		return TestModelResult{}, err
	}
	baseURL := strings.TrimSpace(in.BaseURL)
	modelName := strings.TrimSpace(in.Model)
	apiKey := in.APIKey
	if baseURL == "" {
		baseURL = saved.BaseURL
	}
	if modelName == "" {
		modelName = saved.Model
	}
	if apiKey == "" {
		apiKey = saved.APIKey
	}
	normBase, normModel, err := model.ValidateRAGModelConfig(kind, baseURL, modelName)
	if err != nil {
		return TestModelResult{}, err
	}
	ep := ragvec.Endpoint{BaseURL: normBase, Model: normModel, APIKey: apiKey}
	if kind == model.RAGModelEmbedding {
		dim, ms, err := s.client.TestEmbed(ctx, ep)
		if err != nil {
			return TestModelResult{
				OK:        false,
				LatencyMS: ms,
				Reason:    string(ragvec.ReasonOf(err)),
				Message:   err.Error(),
			}, nil
		}
		return TestModelResult{OK: true, Dim: dim, LatencyMS: ms}, nil
	}
	ms, err := s.client.TestRerank(ctx, ep)
	if err != nil {
		return TestModelResult{
			OK:        false,
			LatencyMS: ms,
			Reason:    string(ragvec.ReasonOf(err)),
			Message:   err.Error(),
		}, nil
	}
	return TestModelResult{OK: true, LatencyMS: ms}, nil
}

// IndexOverview 返回全局向量索引健康状态（GET /api/rag/index-state）。
func (s *RAGService) IndexOverview(ctx context.Context) (model.RAGIndexOverview, error) {
	cfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil {
		return model.RAGIndexOverview{}, err
	}
	st, err := s.store.GetRAGIndexState(ctx)
	if err != nil {
		return model.RAGIndexOverview{}, err
	}
	stats, err := s.store.GetRAGDocStats(ctx)
	if err != nil {
		return model.RAGIndexOverview{}, err
	}
	consistent, err := s.store.CheckRAGVectorConsistency(ctx)
	if err != nil {
		return model.RAGIndexOverview{}, err
	}

	var fileBytes int64
	fileOK := true
	if vf := s.vectorFile(); vf != nil {
		fileBytes, fileOK = vf.FileInfo(st.Dim, st.SlotCount)
	}

	out := model.RAGIndexOverview{
		Model:      cfg.Model,
		Dim:        st.Dim,
		Documents:  stats.Documents,
		Indexed:    stats.Indexed,
		Failed:     stats.Failed,
		Pending:    stats.Pending,
		Chunks:     stats.ValidChunks,
		VectorFile: model.RAGVectorFileStatus{Bytes: fileBytes, OK: fileOK},
	}

	switch {
	case !cfg.Configured():
		out.State = "unconfigured"
		out.Model = ""
		out.Indexed = 0
		out.Failed = 0
		out.Pending = 0
		out.Chunks = 0
	case s.building.Load():
		out.State = "building"
	case !fileOK || !consistent:
		out.State = "stale"
	case stats.Documents > 0 && (st.Model != cfg.Model || stats.Pending > 0 || stats.Failed > 0):
		out.State = "stale"
	default:
		out.State = "ready"
	}
	return out, nil
}

// RAGReindexError 记录重新索引失败的单篇文档与原因。
type RAGReindexError struct {
	DocID   int64  `json:"docId"`
	Message string `json:"message"`
}

// RAGReindexResult 是 POST /api/rag/reindex 的响应。
type RAGReindexResult struct {
	Indexed int               `json:"indexed"`
	Failed  int               `json:"failed"`
	Errors  []RAGReindexError `json:"errors"`
}

// PrepareEmbedding 在写入文档前执行父子分块与外部嵌入调用（FR-242：写入前完成，失败不留任何记录）。
// 未配置嵌入模型时返回 configured = false，调用方退回纯文本入库。
type preparedDocIndex struct {
	configured bool
	modelName  string
	dim        int
	parents    []ragvec.ParentChunk
	vecs       [][]float32
}

func (s *RAGService) prepareDocIndex(ctx context.Context, content string) (preparedDocIndex, error) {
	if s == nil || s.vectorFile() == nil {
		return preparedDocIndex{}, nil
	}
	cfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil {
		return preparedDocIndex{}, err
	}
	if !cfg.Configured() {
		return preparedDocIndex{}, nil
	}
	opt := s.splitOptions(ctx)
	parents, err := ragvec.Split(content, opt)
	if err != nil {
		return preparedDocIndex{}, err
	}
	texts := collectChildTexts(parents)
	var vecs [][]float32
	var dim int
	if len(texts) > 0 {
		ep := ragvec.Endpoint{BaseURL: cfg.BaseURL, Model: cfg.Model, APIKey: cfg.APIKey}
		vecs, dim, err = s.client.Embed(ctx, ep, texts)
		if err != nil {
			return preparedDocIndex{}, err
		}
	}
	return preparedDocIndex{
		configured: true,
		modelName:  cfg.Model,
		dim:        dim,
		parents:    parents,
		vecs:       vecs,
	}, nil
}

func (s *RAGService) splitOptions(ctx context.Context) ragvec.SplitOptions {
	st, err := s.store.GetRAGIndexState(ctx)
	if err != nil || st.ParentSize <= 0 || st.ChunkSize <= 0 || st.Overlap < 0 || st.Overlap >= st.ChunkSize {
		return ragvec.DefaultSplitOptions()
	}
	return ragvec.SplitOptions{ParentSize: st.ParentSize, ChildSize: st.ChunkSize, Overlap: st.Overlap}
}

func collectChildTexts(parents []ragvec.ParentChunk) []string {
	var out []string
	for _, p := range parents {
		for _, c := range p.Children {
			out = append(out, c.Content)
		}
	}
	return out
}

// AddDocument 写入新知识库文档；若已配置嵌入模型，先完成分块与嵌入再原子写盘写库（FR-242）。
func (s *RAGService) AddDocument(ctx context.Context, in store.RAGInput) (*model.RAGDocument, error) {
	prep, err := s.prepareDocIndex(ctx, in.Content)
	if err != nil {
		return nil, err
	}
	if !prep.configured {
		return s.store.AddRAGDocument(ctx, in)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	vf := s.vectorFile()
	if vf == nil {
		return s.store.AddRAGDocument(ctx, in)
	}
	if err := s.ensureIndexCompatibleLocked(ctx, vf, prep.modelName, prep.dim); err != nil {
		return nil, err
	}
	slots, newTotal, err := s.store.PlanRAGSlots(ctx, len(prep.vecs))
	if err != nil {
		return nil, err
	}
	if len(prep.vecs) > 0 {
		if err := vf.WriteSlots(prep.dim, slots, prep.vecs, newTotal); err != nil {
			return nil, fmt.Errorf("写入向量文件失败：%w", err)
		}
	}
	doc, err := s.store.AddRAGDocumentWithIndex(ctx, in, prep.parents, prep.modelName, prep.dim, slots, newTotal)
	if err != nil {
		if len(prep.vecs) > 0 {
			_ = vf.ZeroSlots(prep.dim, slots)
		}
		return nil, err
	}
	return doc, nil
}

// UpdateDocument 覆盖更新已有文档；若已配置嵌入模型，先完成分块与嵌入再原子替换，失败保留原文档与旧索引（FR-242）。
func (s *RAGService) UpdateDocument(ctx context.Context, doc *model.RAGDocument) error {
	prep, err := s.prepareDocIndex(ctx, doc.Content)
	if err != nil {
		return err
	}
	if !prep.configured {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.store.UpdateRAGDocument(ctx, doc)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	vf := s.vectorFile()
	if vf == nil {
		return s.store.UpdateRAGDocument(ctx, doc)
	}
	if err := s.ensureIndexCompatibleLocked(ctx, vf, prep.modelName, prep.dim); err != nil {
		return err
	}
	slots, newTotal, err := s.store.PlanRAGSlots(ctx, len(prep.vecs))
	if err != nil {
		return err
	}
	if len(prep.vecs) > 0 {
		if err := vf.WriteSlots(prep.dim, slots, prep.vecs, newTotal); err != nil {
			return fmt.Errorf("写入向量文件失败：%w", err)
		}
	}
	freed, err := s.store.UpdateRAGDocumentWithIndex(ctx, doc, prep.parents, prep.modelName, prep.dim, slots, newTotal)
	if err != nil {
		if len(prep.vecs) > 0 {
			_ = vf.ZeroSlots(prep.dim, slots)
		}
		return err
	}
	if len(freed) > 0 && prep.dim > 0 {
		_ = vf.ZeroSlots(prep.dim, freed)
	}
	return nil
}

// DeleteDocument 删除文档并原地清零已释放的向量槽位（Windows 下不截断文件）。
func (s *RAGService) DeleteDocument(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	freed, dim, err := s.store.DeleteRAGDocumentWithSlots(ctx, id)
	if err != nil {
		return err
	}
	if len(freed) > 0 && dim > 0 {
		if vf := s.vectorFile(); vf != nil {
			_ = vf.ZeroSlots(dim, freed)
		}
	}
	return nil
}

// ZeroSlots 原地清零指定槽位（供删除项目后回收该项目文档占用的槽位）。
func (s *RAGService) ZeroSlots(dim int, slots []int) {
	if len(slots) == 0 || dim <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if vf := s.vectorFile(); vf != nil {
		_ = vf.ZeroSlots(dim, slots)
	}
}

// ensureIndexCompatibleLocked 检查新写入向量的模型与维度是否与当前索引兼容；
// 若模型名不同、维度不同或现有向量文件已损坏，则先清空旧向量并重置向量文件（绝不混用不同模型/维度，FR-243）。
func (s *RAGService) ensureIndexCompatibleLocked(ctx context.Context, vf *ragvec.VectorFile, modelName string, dim int) error {
	st, err := s.store.GetRAGIndexState(ctx)
	if err != nil {
		return err
	}
	_, fileOK := vf.FileInfo(st.Dim, st.SlotCount)
	consistent, err := s.store.CheckRAGVectorConsistency(ctx)
	if err != nil {
		return err
	}
	mismatch := !fileOK || !consistent ||
		(st.Model != "" && st.Model != modelName) ||
		(dim > 0 && st.Dim > 0 && st.Dim != dim)
	if !mismatch {
		return nil
	}
	if _, err := s.store.InvalidateAllRAGVectors(ctx, modelName); err != nil {
		return err
	}
	return vf.Reset()
}

// Reindex 同步执行单篇或全量重新索引（POST /api/rag/reindex，FR-243）。
func (s *RAGService) Reindex(ctx context.Context, docID *int64) (RAGReindexResult, error) {
	res := RAGReindexResult{Errors: []RAGReindexError{}}
	vf := s.vectorFile()
	if vf == nil {
		return res, model.Invalid("工作区目录尚未初始化，无法构建向量索引")
	}
	cfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil {
		return res, err
	}
	if !cfg.Configured() {
		return res, model.Invalid("尚未配置嵌入模型，请先在「系统设置」配置并保存嵌入模型")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.building.Store(true)
	defer s.building.Store(false)

	var docs []*model.RAGDocument
	if docID != nil {
		d, err := s.store.GetRAGDocument(ctx, *docID)
		if err != nil {
			return res, err
		}
		docs = []*model.RAGDocument{d}
	} else {
		// 全量重建：先作废全部旧向量并重置 vectors.bin，从零槽位紧凑写入。
		if _, err := s.store.InvalidateAllRAGVectors(ctx, cfg.Model); err != nil {
			return res, err
		}
		if err := vf.Reset(); err != nil {
			return res, err
		}
		list, err := s.store.ListAllRAGDocuments(ctx)
		if err != nil {
			return res, err
		}
		for _, meta := range list {
			full, err := s.store.GetRAGDocument(ctx, meta.ID)
			if err != nil {
				res.Failed++
				res.Errors = append(res.Errors, RAGReindexError{DocID: meta.ID, Message: err.Error()})
				continue
			}
			docs = append(docs, full)
		}
	}

	opt := s.splitOptions(ctx)
	ep := ragvec.Endpoint{BaseURL: cfg.BaseURL, Model: cfg.Model, APIKey: cfg.APIKey}

	for _, doc := range docs {
		parents, err := ragvec.Split(doc.Content, opt)
		if err != nil {
			s.markFailedLocked(ctx, vf, doc.ID, err.Error())
			res.Failed++
			res.Errors = append(res.Errors, RAGReindexError{DocID: doc.ID, Message: err.Error()})
			continue
		}
		texts := collectChildTexts(parents)
		var vecs [][]float32
		var dim int
		if len(texts) > 0 {
			vecs, dim, err = s.client.Embed(ctx, ep, texts)
			if err != nil {
				s.markFailedLocked(ctx, vf, doc.ID, err.Error())
				res.Failed++
				res.Errors = append(res.Errors, RAGReindexError{DocID: doc.ID, Message: err.Error()})
				continue
			}
		}
		if err := s.ensureIndexCompatibleLocked(ctx, vf, cfg.Model, dim); err != nil {
			s.markFailedLocked(ctx, vf, doc.ID, err.Error())
			res.Failed++
			res.Errors = append(res.Errors, RAGReindexError{DocID: doc.ID, Message: err.Error()})
			continue
		}
		slots, newTotal, err := s.store.PlanRAGSlots(ctx, len(vecs))
		if err != nil {
			s.markFailedLocked(ctx, vf, doc.ID, err.Error())
			res.Failed++
			res.Errors = append(res.Errors, RAGReindexError{DocID: doc.ID, Message: err.Error()})
			continue
		}
		if len(vecs) > 0 {
			if err := vf.WriteSlots(dim, slots, vecs, newTotal); err != nil {
				s.markFailedLocked(ctx, vf, doc.ID, err.Error())
				res.Failed++
				res.Errors = append(res.Errors, RAGReindexError{DocID: doc.ID, Message: err.Error()})
				continue
			}
		}
		freed, err := s.store.ReplaceDocIndex(ctx, doc.ID, parents, cfg.Model, dim, slots, newTotal)
		if err != nil {
			if len(vecs) > 0 {
				_ = vf.ZeroSlots(dim, slots)
			}
			s.markFailedLocked(ctx, vf, doc.ID, err.Error())
			res.Failed++
			res.Errors = append(res.Errors, RAGReindexError{DocID: doc.ID, Message: err.Error()})
			continue
		}
		if len(freed) > 0 && dim > 0 {
			_ = vf.ZeroSlots(dim, freed)
		}
		res.Indexed++
	}
	return res, nil
}

func (s *RAGService) markFailedLocked(ctx context.Context, vf *ragvec.VectorFile, docID int64, msg string) {
	st, _ := s.store.GetRAGIndexState(ctx)
	freed, err := s.store.MarkRAGDocIndexFailed(ctx, docID, msg)
	if err == nil && len(freed) > 0 && st.Dim > 0 && vf != nil {
		_ = vf.ZeroSlots(st.Dim, freed)
	}
}

// --- 混合检索 + 重排闭环（FR-241、FR-247、FR-248、contracts/dashboard-api.md 6.1）---

// RAGSearchChunkView 是检索结果里命中的子块摘要。
type RAGSearchChunkView struct {
	Content   string `json:"content"`
	StartRune int    `json:"startRune"`
	EndRune   int    `json:"endRune"`
}

// RAGSearchParentView 是检索结果里所属父块的完整原文（存小查大）。
type RAGSearchParentView struct {
	Content   string `json:"content"`
	Seq       int    `json:"seq"`
	StartRune int    `json:"startRune"`
	EndRune   int    `json:"endRune"`
}

// RAGSearchResultView 是 contracts/dashboard-api.md 6.1 规定的单条检索结果。
type RAGSearchResultView struct {
	DocID       int64                `json:"docId"`
	Title       string               `json:"title"`
	FileName    string               `json:"fileName"`
	ProjectID   *int64               `json:"projectId"`
	ProjectName string               `json:"projectName"`
	Scope       string               `json:"scope"`
	Score       float64              `json:"score"`
	Sources     []string             `json:"sources"`
	Chunk       *RAGSearchChunkView  `json:"chunk,omitempty"`
	Parent      *RAGSearchParentView `json:"parent,omitempty"`
	Snippet     string               `json:"snippet"`
}

// RAGSearchResponse 同时兼容 v0.3 的 items 与 v0.3+ 语义检索的 query/mode/reranked/results。
type RAGSearchResponse struct {
	Query            string                 `json:"query"`
	Mode             string                 `json:"mode"` // keyword | hybrid | hybrid+rerank
	Reranked         bool                   `json:"reranked"`
	RerankConfigured bool                   `json:"rerankConfigured"`
	Results          []*RAGSearchResultView `json:"results"`
	Items            []*ragSearchHitView    `json:"items"`
}

// Search 执行完整检索闭环：
//   - 未配置嵌入模型或查询词为空：退回 FR-234 纯关键词检索（与 v0.3 行为完全一致）。
//   - 已配置嵌入模型：先校验向量文件（不符自动重建）；并行/先后做关键词与语义召回，合并去重后
//     若已配置重排则对子块重排（失败自动回退并标记 reranked=false），最终映射回父块去重返回。
func (s *RAGService) Search(ctx context.Context, q store.RAGQuery, names map[int64]string) (RAGSearchResponse, error) {
	kw := strings.TrimSpace(q.Q)
	resp := RAGSearchResponse{
		Query:   kw,
		Mode:    "keyword",
		Results: []*RAGSearchResultView{},
		Items:   []*ragSearchHitView{},
	}
	if kw == "" {
		return resp, nil
	}

	embedCfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil {
		return resp, err
	}
	rerankCfg, _, err := s.store.GetRAGModelConfig(ctx, model.RAGModelRerank)
	if err != nil {
		return resp, err
	}
	resp.RerankConfigured = rerankCfg.Configured()

	// 未配置嵌入模型或没有向量文件目录：零回归走原 FTS5/LIKE 逻辑（FR-241、SC-212）。
	vf := s.vectorFile()
	if !embedCfg.Configured() || vf == nil {
		hits, err := s.store.SearchRAG(ctx, q)
		if err != nil {
			return resp, err
		}
		return buildKeywordOnlyResponse(kw, hits, names, resp.RerankConfigured), nil
	}

	// 检索前校验向量文件健康：文件缺失/长度不符/元数据不一致时自动重建（data-model 2.5.1、FR-240）。
	s.ensureVectorFileHealthyBeforeSearch(ctx, vf, embedCfg)

	// 计算最终返回数与候选池上限（FR-247：配置重排时默认取 20 条候选，返回前 5 条）。
	finalLimit := q.Limit
	if finalLimit <= 0 {
		if rerankCfg.Configured() {
			finalLimit = defaultRerankFinalLimit
		} else {
			finalLimit = defaultHybridFinalLimit
		}
	}
	if finalLimit > 50 {
		finalLimit = 50
	}
	candLimit := max(defaultCandidatePool, finalLimit*2)
	if candLimit > 50 {
		candLimit = 50
	}

	// 1. 关键词召回（FTS5 / 短词 LIKE）。
	kwQuery := q
	kwQuery.Limit = candLimit
	kwHits, err := s.store.SearchRAG(ctx, kwQuery)
	if err != nil {
		return resp, err
	}

	// 2. 语义召回：若向量库为空或嵌入服务不可用，平滑降级为关键词结果（绝不让检索失败，FR-241）。
	st, err := s.store.GetRAGIndexState(ctx)
	if err != nil {
		return resp, err
	}
	validSlots, slotToChunk, err := s.store.ListValidRAGVectorSlots(ctx, q.ProjectID, q.ExcludeGlobal)
	if err != nil {
		return resp, err
	}

	var semHits []ragvec.ScoredSlot
	var chunkDetails map[int64]*store.RAGChunkHitDetail
	semanticOK := false

	if len(validSlots) > 0 && st.Dim > 0 && st.Model == embedCfg.Model {
		ep := ragvec.Endpoint{BaseURL: embedCfg.BaseURL, Model: embedCfg.Model, APIKey: embedCfg.APIKey}
		qVecs, qDim, embedErr := s.client.Embed(ctx, ep, []string{kw})
		switch {
		case embedErr != nil:
			slog.Warn("查询嵌入调用失败，已自动降级为关键词检索", "err", embedErr)
		case len(qVecs) == 0 || qDim != st.Dim:
			slog.Warn("查询向量维度与索引不符，已自动降级为关键词检索", "queryDim", qDim, "indexDim", st.Dim)
		default:
			scored, sErr := vf.SearchTopK(st.Dim, st.SlotCount, qVecs[0], validSlots, candLimit)
			if sErr != nil {
				slog.Warn("向量文件检索失败，已自动降级为关键词检索", "err", sErr)
			} else {
				semHits = scored
				chunkIDs := make([]int64, 0, len(semHits))
				for _, sc := range semHits {
					if cid, ok := slotToChunk[sc.Slot]; ok {
						chunkIDs = append(chunkIDs, cid)
					}
				}
				det, dErr := s.store.GetRAGChunkDetails(ctx, chunkIDs)
				if dErr != nil {
					slog.Warn("读取命中子块详情失败，已自动降级为关键词检索", "err", dErr)
				} else {
					chunkDetails = det
					semanticOK = true
				}
			}
		}
	}

	if !semanticOK {
		// 嵌入调用失败或尚无可用向量索引：只返回关键词结果并截断到 finalLimit。
		if len(kwHits) > finalLimit {
			kwHits = kwHits[:finalLimit]
		}
		return buildKeywordOnlyResponse(kw, kwHits, names, resp.RerankConfigured), nil
	}

	// 3. 合并去重（按子块粒度合并关键词与语义候选）。
	cands := s.mergeCandidates(ctx, kw, kwHits, semHits, slotToChunk, chunkDetails)
	if len(cands) > candLimit {
		cands = cands[:candLimit]
	}

	// 4. 可选重排（FR-247）：作用在子块原文上；失败或超时回退到融合排序并标记 reranked = false。
	resp.Mode = "hybrid"
	if rerankCfg.Configured() && len(cands) > 0 {
		rerankTexts := make([]string, len(cands))
		for i, c := range cands {
			if c.child != nil {
				rerankTexts[i] = c.child.Content
			} else {
				rerankTexts[i] = c.snippet
			}
		}
		ep := ragvec.Endpoint{BaseURL: rerankCfg.BaseURL, Model: rerankCfg.Model, APIKey: rerankCfg.APIKey}
		scores, rErr := s.client.Rerank(ctx, ep, kw, rerankTexts, len(cands))
		if rErr != nil {
			slog.Warn("重排服务调用失败，已回退到融合排序", "err", rErr)
			resp.Reranked = false
		} else {
			reordered := make([]*mergedCandidate, 0, len(scores))
			for _, sc := range scores {
				cand := cands[sc.Index]
				cand.score = normalizeRerankScore(sc.Score)
				reordered = append(reordered, cand)
			}
			cands = reordered
			resp.Mode = "hybrid+rerank"
			resp.Reranked = true
		}
	}

	// 5. 映射回父块并按父块去重（存小查大，同一父块只保留排名最靠前的子块命中），截断到 finalLimit。
	type parentKey struct {
		docID    int64
		parentID int64
	}
	seenParent := make(map[parentKey]bool, len(cands))
	for _, c := range cands {
		var pk parentKey
		if c.parent != nil {
			pk = parentKey{docID: c.doc.ID, parentID: c.parent.ID}
		} else {
			pk = parentKey{docID: c.doc.ID, parentID: 0}
		}
		if seenParent[pk] {
			continue
		}
		seenParent[pk] = true

		projName := ""
		scope := "global"
		if c.doc.ProjectID != nil {
			scope = "project"
			projName = names[*c.doc.ProjectID]
		}
		snippet := c.snippet
		if snippet == "" && c.child != nil {
			if store.ContainsKeywordFold(c.child.Content, kw) {
				snippet = store.HighlightSnippet(c.child.Content, kw)
			} else {
				snippet = ragPreview(c.child.Content)
			}
		}

		rv := &RAGSearchResultView{
			DocID:       c.doc.ID,
			Title:       c.doc.Title,
			FileName:    c.doc.FileName,
			ProjectID:   c.doc.ProjectID,
			ProjectName: projName,
			Scope:       scope,
			Score:       roundScore(c.score),
			Sources:     c.sources(),
			Snippet:     snippet,
		}
		if c.child != nil {
			rv.Chunk = &RAGSearchChunkView{
				Content:   c.child.Content,
				StartRune: c.child.StartRune,
				EndRune:   c.child.EndRune,
			}
		}
		if c.parent != nil {
			rv.Parent = &RAGSearchParentView{
				Content:   c.parent.Content,
				Seq:       c.parent.Seq,
				StartRune: c.parent.StartRune,
				EndRune:   c.parent.EndRune,
			}
		}
		resp.Results = append(resp.Results, rv)

		docCopy := *c.doc
		resp.Items = append(resp.Items, &ragSearchHitView{
			Doc: &ragDocView{
				RAGDocument: &docCopy,
				Scope:       scope,
				ProjectName: projName,
				Preview:     snippet,
			},
			Snippet:     snippet,
			Rank:        len(resp.Items) + 1,
			ProjectName: projName,
		})
		if len(resp.Results) >= finalLimit {
			break
		}
	}
	return resp, nil
}

func (s *RAGService) ensureVectorFileHealthyBeforeSearch(ctx context.Context, vf *ragvec.VectorFile, embedCfg model.RAGModelConfig) {
	st, err := s.store.GetRAGIndexState(ctx)
	if err != nil {
		return
	}
	consistent, err := s.store.CheckRAGVectorConsistency(ctx)
	if err != nil {
		return
	}
	_, fileOK := vf.FileInfo(st.Dim, st.SlotCount)
	if consistent && fileOK && (st.Model == "" || st.Model == embedCfg.Model) {
		return
	}
	stats, err := s.store.GetRAGDocStats(ctx)
	if err != nil || stats.Documents == 0 {
		return
	}
	// 仅在磁盘文件损坏/缺失导致已索引文档失效，或元数据不一致时自动重建；
	// 如果用户刚切换模型（validChunks=0 且文件正常空态），等待用户手动点「重新索引」避免在一次搜索里意外耗时重跑全库？
	// 注意 data-model 2.5.1 明确要求：文件长度不符或元数据不一致时 MUST 丢弃文件并自动重建！
	if !fileOK || !consistent {
		slog.Warn("检索前发现向量文件与元数据不符，自动丢弃并重建索引", "fileOk", fileOK, "consistent", consistent)
		if _, rErr := s.Reindex(ctx, nil); rErr != nil {
			slog.Warn("检索前自动重建索引失败，将退回关键词检索", "err", rErr)
		}
	}
}

type mergedCandidate struct {
	doc        *model.RAGDocument
	child      *model.RAGChunk
	parent     *model.RAGChunk
	snippet    string
	hasSem     bool
	hasKW      bool
	semScore   float64
	kwScore    float64
	score      float64
	firstOrder int
}

func (c *mergedCandidate) sources() []string {
	var out []string
	if c.hasSem {
		out = append(out, "semantic")
	}
	if c.hasKW {
		out = append(out, "keyword")
	}
	return out
}

// mergeCandidates 把语义召回（子块粒度）与关键词召回（文档粒度）合并去重并按融合分降序排列。
func (s *RAGService) mergeCandidates(
	ctx context.Context,
	kw string,
	kwHits []*model.RAGSearchHit,
	semHits []ragvec.ScoredSlot,
	slotToChunk map[int]int64,
	chunkDetails map[int64]*store.RAGChunkHitDetail,
) []*mergedCandidate {
	byChunk := make(map[int64]*mergedCandidate, len(semHits)+len(kwHits))
	byDocBestChunk := make(map[int64]*mergedCandidate, len(semHits))
	var list []*mergedCandidate
	order := 0

	// 先纳入语义召回的子块。
	for _, sh := range semHits {
		cid, ok := slotToChunk[sh.Slot]
		if !ok {
			continue
		}
		det := chunkDetails[cid]
		if det == nil {
			continue
		}
		semNorm := clamp01(float64(sh.Score))
		cand := &mergedCandidate{
			doc:        det.Doc,
			child:      det.Child,
			parent:     det.Parent,
			hasSem:     true,
			semScore:   semNorm,
			firstOrder: order,
		}
		order++
		byChunk[cid] = cand
		if _, exists := byDocBestChunk[det.Doc.ID]; !exists {
			byDocBestChunk[det.Doc.ID] = cand
		}
		list = append(list, cand)
	}

	// 再融合关键词召回。
	for _, kh := range kwHits {
		kwNorm := 1.0 / (1.0 + 0.25*float64(kh.Rank-1))
		// 先尝试定位包含关键字的具体子块；若文档已分块且该子块已在语义召回中则直接融合。
		det, _ := s.store.FindBestChunkForKeyword(ctx, kh.Doc.ID, kw)
		if det != nil {
			if existing, ok := byChunk[det.Child.ID]; ok {
				existing.hasKW = true
				if kwNorm > existing.kwScore {
					existing.kwScore = kwNorm
				}
				existing.snippet = kh.Snippet
				continue
			}
			// 如果同文档已有语义命中子块，且该子块自身也含关键词，直接合并到该子块避免重复；否则新增该子块候选。
			if best, ok := byDocBestChunk[kh.Doc.ID]; ok && best.child != nil && store.ContainsKeywordFold(best.child.Content, kw) {
				best.hasKW = true
				if kwNorm > best.kwScore {
					best.kwScore = kwNorm
				}
				best.snippet = kh.Snippet
				continue
			}
			cand := &mergedCandidate{
				doc:        det.Doc,
				child:      det.Child,
				parent:     det.Parent,
				snippet:    kh.Snippet,
				hasKW:      true,
				kwScore:    kwNorm,
				firstOrder: order,
			}
			order++
			byChunk[det.Child.ID] = cand
			list = append(list, cand)
			continue
		}
		// 未分块的文档（如 pending/failed）：作为纯关键词候选保留。
		if best, ok := byDocBestChunk[kh.Doc.ID]; ok {
			best.hasKW = true
			if kwNorm > best.kwScore {
				best.kwScore = kwNorm
			}
			best.snippet = kh.Snippet
			continue
		}
		cand := &mergedCandidate{
			doc:        kh.Doc,
			snippet:    kh.Snippet,
			hasKW:      true,
			kwScore:    kwNorm,
			firstOrder: order,
		}
		order++
		list = append(list, cand)
	}

	// 计算融合分（0~1）：同时被语义与关键词命中的候选得分更高。
	for _, c := range list {
		switch {
		case c.hasSem && c.hasKW:
			c.score = clamp01(0.70*c.semScore + 0.30*c.kwScore + 0.10)
		case c.hasSem:
			c.score = clamp01(0.75 * c.semScore)
		default:
			c.score = clamp01(0.60 * c.kwScore)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].firstOrder < list[j].firstOrder
	})
	return list
}

func buildKeywordOnlyResponse(kw string, hits []*model.RAGSearchHit, names map[int64]string, rerankConfigured bool) RAGSearchResponse {
	resp := RAGSearchResponse{
		Query:            kw,
		Mode:             "keyword",
		Reranked:         false,
		RerankConfigured: rerankConfigured,
		Results:          make([]*RAGSearchResultView, 0, len(hits)),
		Items:            make([]*ragSearchHitView, 0, len(hits)),
	}
	for _, h := range hits {
		scope := "global"
		projName := ""
		if h.Doc.ProjectID != nil {
			scope = "project"
			projName = names[*h.Doc.ProjectID]
		}
		score := roundScore(1.0 / (1.0 + 0.25*float64(h.Rank-1)))
		resp.Results = append(resp.Results, &RAGSearchResultView{
			DocID:       h.Doc.ID,
			Title:       h.Doc.Title,
			FileName:    h.Doc.FileName,
			ProjectID:   h.Doc.ProjectID,
			ProjectName: projName,
			Scope:       scope,
			Score:       score,
			Sources:     []string{"keyword"},
			Snippet:     h.Snippet,
		})
		docCopy := *h.Doc
		resp.Items = append(resp.Items, &ragSearchHitView{
			Doc: &ragDocView{
				RAGDocument: &docCopy,
				Scope:       scope,
				ProjectName: projName,
				Preview:     h.Snippet,
			},
			Snippet:     h.Snippet,
			Rank:        h.Rank,
			ProjectName: projName,
		})
	}
	return resp
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func normalizeRerankScore(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v >= 0 && v <= 1 {
		return v
	}
	// 部分重排模型（如原生 bge-reranker logits）输出任意实数，经 sigmoid 映射到 (0, 1)。
	return 1.0 / (1.0 + math.Exp(-v))
}

func roundScore(v float64) float64 {
	return math.Round(clamp01(v)*10000) / 10000
}

// isEmbeddingClientError 报告 err 是否来自外部嵌入服务调用失败。
func isEmbeddingClientError(err error) bool {
	var ce *ragvec.ClientError
	return errors.As(err, &ce)
}

package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strings"
)

// T511 资料授权与回执（specs/006-openworker-execution/contracts/t511.md、data-model.md 第 5 节）。

// 资料授权摘要的格式版本。
const ContextPolicyVersion = 1

// ContextAttachment 是一项已授权附件的冻结版本。version 是完整原始字节的 SHA-256 小写十六进制。
type ContextAttachment struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Version string `json:"version"`
}

// ContextKnowledge 是知识库授权的冻结范围与服务配置指纹。指纹覆盖规范化目标地址与模型，不含凭据。
type ContextKnowledge struct {
	Enabled   bool     `json:"enabled"`
	Scopes    []string `json:"scopes"`
	Embedding string   `json:"embedding"`
	Rerank    string   `json:"rerank"`
}

// ContextPolicy 是一轮冻结的资料授权（worker_bindings.context_policy 的规范 JSON）。
// 三种组合：只有附件、只有知识库、两者兼有。V 为格式版本。
type ContextPolicy struct {
	V           int                 `json:"v"`
	ProjectID   int64               `json:"projectId"`
	ProjectUUID string              `json:"projectUuid"`
	Attachments []ContextAttachment `json:"attachments"`
	Knowledge   ContextKnowledge    `json:"knowledge"`
}

// 知识库范围固定为项目与全局（t511 第 2.4 节）。
var ContextScopes = []string{"project", "global"}

// Enabled 报告这项授权是否开启了任何资料能力。
func (p ContextPolicy) Enabled() bool {
	return len(p.Attachments) > 0 || p.Knowledge.Enabled
}

// ContextAttachmentBinding 是落盘 worker_context_attachments 所需的冻结事实（不进摘要）。
type ContextAttachmentBinding struct {
	ID           int64
	Name         string
	Size         int64
	Version      string
	CacheRoot    string
	RelPath      string
	FileIdentity string
}

// Normalize 规范化资料授权：附件按编号升序去重，范围固定顺序；关闭知识库时范围为空。
func (p ContextPolicy) Normalize() ContextPolicy {
	out := p
	out.V = ContextPolicyVersion
	if p.Attachments != nil {
		items := append([]ContextAttachment(nil), p.Attachments...)
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
		uniq := items[:0]
		for i, it := range items {
			if i > 0 && it.ID == items[i-1].ID {
				continue
			}
			uniq = append(uniq, it)
		}
		out.Attachments = uniq
	} else {
		out.Attachments = []ContextAttachment{}
	}
	if out.Knowledge.Enabled {
		out.Knowledge.Scopes = append([]string(nil), ContextScopes...)
	} else {
		out.Knowledge.Scopes = []string{}
		out.Knowledge.Embedding, out.Knowledge.Rerank = "", ""
	}
	return out
}

// CanonicalJSON 返回规范 JSON 与摘要（`sha256:` 加 64 位小写十六进制）。
// 授权关闭时返回空串与空摘要，历史 v1 策略的摘要保持不变。
func (p ContextPolicy) CanonicalJSON() (string, string) {
	if !p.Enabled() {
		return "", ""
	}
	n := p.Normalize()
	b, _ := json.Marshal(n)
	sum := sha256.Sum256(b)
	return string(b), DigestPrefix + hex.EncodeToString(sum[:])
}

// StoredJSON 是落进 worker_bindings.context_policy 的规范 JSON 与摘要：即使附件与知识库都已撤空，
// 也保留已收紧的版本（t511 数据模型第 5 节），与「从未有过资料授权」（空串）区分。
func (p ContextPolicy) StoredJSON() (string, string) {
	n := p.Normalize()
	b, _ := json.Marshal(n)
	sum := sha256.Sum256(b)
	return string(b), DigestPrefix + hex.EncodeToString(sum[:])
}

// ParseContextPolicy 解析冻结的资料授权文本（空串表示没有资料授权）。
func ParseContextPolicy(text string) (*ContextPolicy, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var p ContextPolicy
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		return nil, errors.New("冻结的资料授权不是合法 JSON")
	}
	if p.V != ContextPolicyVersion {
		return nil, errors.New("资料授权的格式版本不受支持")
	}
	n := p.Normalize()
	return &n, nil
}

// ContextAttachmentIDs 返回授权里的附件编号（升序）。
func (p ContextPolicy) ContextAttachmentIDs() []int64 {
	out := make([]int64, 0, len(p.Attachments))
	for _, a := range p.Attachments {
		out = append(out, a.ID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ContextSubmitDigest 是提交与预览共用的策略摘要：没有资料授权时就是策略摘要本身；
// 有资料授权时再绑定资料授权的摘要（t511 第 2.5 节）。
func ContextSubmitDigest(policyDigest, contextDigest string) string {
	if contextDigest == "" {
		return policyDigest
	}
	sum := sha256.Sum256([]byte(policyDigest + "\n" + contextDigest))
	return DigestPrefix + hex.EncodeToString(sum[:])
}

// ContextServiceFingerprint 是检索服务配置的指纹：规范化目标地址与模型，不含凭据。
// 未配置时返回空串。目标地址不合法时返回空串（调用方先校验）。
func ContextServiceFingerprint(baseURL, modelName string) string {
	base := strings.TrimSpace(baseURL)
	name := strings.TrimSpace(modelName)
	if base == "" || name == "" {
		return ""
	}
	norm, err := NormalizeBaseURL(base)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(norm + "\n" + name))
	return hex.EncodeToString(sum[:])
}

// ContextServiceOrigin 是预览里展示的脱敏服务地址：scheme://host[:port]，不含路径、凭据与查询。
func ContextServiceOrigin(baseURL string) string {
	base := strings.TrimSpace(baseURL)
	if base == "" {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + u.Host
}

// ContextPreview 是预览与详情里的资料范围（t511 第 2.4、4.1 节）。
type ContextPreview struct {
	Attachments []ContextPreviewAttachment `json:"attachments"`
	Knowledge   ContextPreviewKnowledge    `json:"knowledge"`
}

// ContextPreviewAttachment 是预览里的一项附件。
type ContextPreviewAttachment struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Version string `json:"version"`
}

// ContextPreviewKnowledge 是预览里的知识库范围；关闭时范围为空，服务均为 null。
type ContextPreviewKnowledge struct {
	Enabled   bool            `json:"enabled"`
	Scopes    []string        `json:"scopes"`
	Embedding *ContextService `json:"embedding"`
	Rerank    *ContextService `json:"rerank"`
}

// ContextService 是脱敏的服务标识（不含凭据、路径与模型以外的配置）。
type ContextService struct {
	Origin string `json:"origin"`
	Model  string `json:"model"`
}

// EmptyContextPreview 是没有任何资料授权时的预览。
func EmptyContextPreview() ContextPreview {
	return ContextPreview{Attachments: []ContextPreviewAttachment{}, Knowledge: ContextPreviewKnowledge{
		Enabled: false, Scopes: []string{}, Embedding: nil, Rerank: nil,
	}}
}

// Preview 从冻结的资料授权与当前服务配置生成预览。服务只有在当前指纹与冻结指纹一致时才展示。
func (p ContextPolicy) Preview(embeddingOrigin, embeddingModel, embeddingFP, rerankOrigin, rerankModel, rerankFP string) ContextPreview {
	out := EmptyContextPreview()
	if !p.Enabled() {
		return out
	}
	for _, a := range p.Attachments {
		out.Attachments = append(out.Attachments, ContextPreviewAttachment{ID: a.ID, Name: a.Name, Size: a.Size, Version: a.Version})
	}
	out.Knowledge.Enabled = p.Knowledge.Enabled
	if p.Knowledge.Enabled {
		out.Knowledge.Scopes = append([]string(nil), ContextScopes...)
		if p.Knowledge.Embedding != "" && p.Knowledge.Embedding == embeddingFP && embeddingOrigin != "" {
			out.Knowledge.Embedding = &ContextService{Origin: embeddingOrigin, Model: embeddingModel}
		}
		if p.Knowledge.Rerank != "" && p.Knowledge.Rerank == rerankFP && rerankOrigin != "" {
			out.Knowledge.Rerank = &ContextService{Origin: rerankOrigin, Model: rerankModel}
		}
	}
	return out
}

// 资料工具（模型侧别名）与结果种类（t511 第 3 节）。
const (
	ToolContextAttachment = "context__attachment"
	ToolContextSearch     = "context__search"
)

// 回执里的来源可用性（t511 第 4.1 节）。
const (
	SourceAvailable = "available"
	SourceChanged   = "changed"
	SourceMissing   = "missing"
	SourceRevoked   = "revoked"
	SourceUnknown   = "unknown"
)

// ContextSource 是跨轮回执里的一项来源。附件来源用 ID、Name、Version、Offset、Bytes；
// 检索来源用 Scope、DocID、Title、Version、Sources（可选 ParentID、ChunkID）。
type ContextSource struct {
	// 附件来源
	ID     int64  `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
	// 检索来源
	Scope    string   `json:"scope,omitempty"`
	DocID    int64    `json:"docId,omitempty"`
	Title    string   `json:"title,omitempty"`
	Sources  []string `json:"sources,omitempty"`
	ParentID int64    `json:"parentId,omitempty"`
	ChunkID  int64    `json:"chunkId,omitempty"`
	// 通用
	Version      string `json:"version,omitempty"`
	Availability string `json:"availability,omitempty"`
}

// ContextReceipt 是详情 execution.contextReceipts[] 的一条（跨轮、按动作登记顺序）。
type ContextReceipt struct {
	Round      int             `json:"round"`
	RunID      string          `json:"runId"`
	Tool       string          `json:"tool"`
	Status     string          `json:"status"`
	ResultCode string          `json:"resultCode"`
	Summary    string          `json:"summary"`
	Sources    []ContextSource `json:"sources"`
	Mode       string          `json:"mode,omitempty"`
	Reranked   bool            `json:"reranked,omitempty"`
	Degraded   bool            `json:"degraded,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	Truncated  bool            `json:"truncated,omitempty"`
}

// ContextReceiptStored 是 worker_actions.context_receipt 列的 JSON 形状（无正文、无查询词、无路径）。
type ContextReceiptStored struct {
	PolicyDigest string          `json:"policyDigest,omitempty"`
	Sources      []ContextSource `json:"sources,omitempty"`
	Mode         string          `json:"mode,omitempty"`
	Reranked     bool            `json:"reranked,omitempty"`
	Degraded     bool            `json:"degraded,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	Truncated    bool            `json:"truncated,omitempty"`
	// Version 是附件授权冻结的版本（失败回执也有，用于消解规则比较「同版本」）。
	Version string `json:"version,omitempty"`
	// Request 记录失败与成功都需要的定位信息（附件编号、请求的偏移与长度；不含正文与查询词）。
	Request *ContextReceiptRequest `json:"request,omitempty"`
}

// ContextReceiptRequest 是一次资料工具调用请求的定位信息（不含查询词）。
type ContextReceiptRequest struct {
	AttachmentID int64 `json:"attachmentId,omitempty"`
	Offset       int   `json:"offset,omitempty"`
	Length       int   `json:"length,omitempty"`
	Limit        int   `json:"limit,omitempty"`
}

// ParseContextReceiptStored 解析动作行里的回执文本（损坏或为空返回 nil）。
func ParseContextReceiptStored(text string) *ContextReceiptStored {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var r ContextReceiptStored
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		return nil
	}
	return &r
}

// ContextReceiptJSON 把回执编成动作行的文本。
func ContextReceiptJSON(r ContextReceiptStored) string {
	b, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return string(b)
}

// ---- 检索接口的中立类型（t511 第 3.2 节） ----
//
// 调度器只依赖 ContextRetriever；具体检索由 cmd/tgw 注入（admin.RAGService 实现），
// 接口不暴露数据库、凭据或未授权范围。

// ContextSearchRequest 是一次受管任务的知识库检索请求：项目与全局两个范围由服务端绑定。
type ContextSearchRequest struct {
	ProjectID   int64    `json:"projectId"`
	ProjectUUID string   `json:"projectUuid"`
	Query       string   `json:"query"`
	Limit       int      `json:"limit"`
	Scopes      []string `json:"scopes"`
	EmbeddingFP string   `json:"embeddingFingerprint"`
	RerankFP    string   `json:"rerankFingerprint"`
}

// ContextSearchHit 是检索结果的一条（来源标识与片段，不含完整正文）。
type ContextSearchHit struct {
	Scope    string   `json:"scope"`
	DocID    int64    `json:"docId"`
	Title    string   `json:"title"`
	Version  string   `json:"version"`
	Snippet  string   `json:"snippet"`
	Sources  []string `json:"sources"`
	ParentID int64    `json:"parentId,omitempty"`
	ChunkID  int64    `json:"chunkId,omitempty"`
}

// ContextSearchResult 是检索的结果：模式、降级事实与命中列表。Failure 非空表示彻底失败
// （io / denied / interrupted），不能当成零命中。
type ContextSearchResult struct {
	Mode      string             `json:"mode"`
	Reranked  bool               `json:"reranked"`
	Degraded  bool               `json:"degraded"`
	Reason    string             `json:"reason"`
	Truncated bool               `json:"truncated"`
	Results   []ContextSearchHit `json:"results"`
	Failure   string             `json:"failure,omitempty"`
}

// ContextRetriever 是注入调度器的检索接口。
type ContextRetriever interface {
	ContextSearch(ctx context.Context, req ContextSearchRequest) (ContextSearchResult, error)
}

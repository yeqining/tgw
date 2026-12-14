package model

import (
	"strings"
	"unicode"
)

// 本文件是知识库父子分块、向量索引与嵌入/重排模型配置的领域模型与校验
// （specs/003-project-workspace/data-model.md 2.5.1 节、contracts/dashboard-api.md 6.1 节、FR-238 ~ FR-248）。

// 父子分块的默认参数（按 Unicode 字符数计数，FR-239）。
const (
	DefaultRAGParentRunes  = 2000
	DefaultRAGChildRunes   = 300
	DefaultRAGOverlapRunes = 50
)

// RAGModelKind 区分知识库使用的外部模型类别：嵌入模型与重排模型。
type RAGModelKind string

const (
	RAGModelEmbedding RAGModelKind = "embedding"
	RAGModelRerank    RAGModelKind = "rerank"
)

// Valid 报告 k 是否为支持的知识库模型类别。
func (k RAGModelKind) Valid() bool {
	return k == RAGModelEmbedding || k == RAGModelRerank
}

// RAGModelConfig 是服务端内部使用的外部模型配置（含明文 APIKey，绝不直接序列化返回给客户端）。
type RAGModelConfig struct {
	BaseURL string
	Model   string
	APIKey  string
}

// Configured 报告配置是否具备可调用所需的地址与模型名（部分本机服务如 Ollama 允许空 Key）。
func (c RAGModelConfig) Configured() bool {
	return strings.TrimSpace(c.BaseURL) != "" && strings.TrimSpace(c.Model) != ""
}

// RAGModelConfigView 是读接口返回的脱敏模型配置（不含明文 Key，FR-238 / FR-246）。
type RAGModelConfigView struct {
	BaseURL    string `json:"baseUrl"`
	Model      string `json:"model"`
	KeySet     bool   `json:"keySet"`
	KeyHint    string `json:"keyHint"`
	Configured bool   `json:"configured"`
}

// RAGModelConfigInput 是保存或测试模型配置接口的请求体。
type RAGModelConfigInput struct {
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	APIKey  string `json:"apiKey"`
	Clear   bool   `json:"clear,omitempty"`
}

// RAGChunkKind 区分父块与子块（data-model.md 2.5.1 节）。
type RAGChunkKind string

const (
	RAGChunkParent RAGChunkKind = "parent"
	RAGChunkChild  RAGChunkKind = "child"
)

// Valid 报告 k 是否为合法的分块类别。
func (k RAGChunkKind) Valid() bool {
	return k == RAGChunkParent || k == RAGChunkChild
}

// RAGChunk 是一篇文档切分出的一个父块或子块。
type RAGChunk struct {
	ID        int64        `json:"id"`
	DocID     int64        `json:"docId"`
	Kind      RAGChunkKind `json:"kind"`
	ParentID  *int64       `json:"parentId,omitempty"`
	Seq       int          `json:"seq"`
	StartRune int          `json:"startRune"`
	EndRune   int          `json:"endRune"`
	Content   string       `json:"content"`
	CreatedAt int64        `json:"createdAt"`
}

// RAGVector 记录单个子块在向量文件 vectors.bin 中的槽位映射。
type RAGVector struct {
	ChunkID int64  `json:"chunkId"`
	Model   string `json:"model"`
	Dim     int    `json:"dim"`
	Slot    int    `json:"slot"`
	Valid   bool   `json:"valid"`
}

// RAGIndexStatus 是单篇文档的语义索引状态（contracts/dashboard-api.md 6.1 节）。
type RAGIndexStatus string

const (
	RAGIndexPending RAGIndexStatus = "pending"
	RAGIndexIndexed RAGIndexStatus = "indexed"
	RAGIndexFailed  RAGIndexStatus = "failed"
	RAGIndexSkipped RAGIndexStatus = "skipped"
)

// Valid 报告 s 是否是合法的文档索引状态。
func (s RAGIndexStatus) Valid() bool {
	switch s {
	case RAGIndexPending, RAGIndexIndexed, RAGIndexFailed, RAGIndexSkipped:
		return true
	default:
		return false
	}
}

// RAGIndexState 对应数据库 rag_index_state 单行表的持久化状态。
type RAGIndexState struct {
	Model      string `json:"model"`
	Dim        int    `json:"dim"`
	ParentSize int    `json:"parentSize"`
	ChunkSize  int    `json:"chunkSize"`
	Overlap    int    `json:"overlap"`
	SlotCount  int    `json:"slotCount"`
	BuiltAt    int64  `json:"builtAt"`
}

// RAGVectorFileStatus 描述磁盘向量文件 vectors.bin 的健康情况。
type RAGVectorFileStatus struct {
	Bytes int64 `json:"bytes"`
	OK    bool  `json:"ok"`
}

// RAGIndexOverview 是 GET /api/rag/index-state 返回的全局向量索引概况。
type RAGIndexOverview struct {
	State      string              `json:"state"` // unconfigured | ready | stale | building
	Model      string              `json:"model"`
	Dim        int                 `json:"dim"`
	Documents  int                 `json:"documents"`
	Indexed    int                 `json:"indexed"`
	Failed     int                 `json:"failed"`
	Pending    int                 `json:"pending"`
	Chunks     int                 `json:"chunks"`
	VectorFile RAGVectorFileStatus `json:"vectorFile"`
}

// ValidateRAGModelConfig 校验并规范化外部嵌入/重排模型的地址与模型名。
// 外部服务（如 OpenAI、硅基流动、Ollama、vLLM）的模型名可能含冒号或斜杠（如 nomic-embed-text:latest、BAAI/bge-m3），
// 因此允许可见非空白字符，只拒绝空串、过长以及空白/控制字符。
func ValidateRAGModelConfig(kind RAGModelKind, baseURL, modelName string) (normBaseURL, normModel string, err error) {
	if !kind.Valid() {
		return "", "", Invalid("不支持的模型类型「%s」：只支持 embedding 或 rerank", kind)
	}
	normBaseURL, err = NormalizeBaseURL(baseURL)
	if err != nil {
		return "", "", err
	}
	normModel = strings.TrimSpace(modelName)
	if normModel == "" {
		return "", "", Invalid("模型名称不能为空")
	}
	if len([]rune(normModel)) > 128 {
		return "", "", Invalid("模型名称最长 128 个字符")
	}
	for _, r := range normModel {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", "", Invalid("模型名称「%s」不能包含空白或控制字符", normModel)
		}
	}
	return normBaseURL, normModel, nil
}

// ValidateRAGChunkParams 校验父子分块的长度与重叠参数。
func ValidateRAGChunkParams(parentSize, chunkSize, overlap int) error {
	if parentSize <= 0 {
		return Invalid("父块长度必须大于 0")
	}
	if chunkSize <= 0 {
		return Invalid("子块长度必须大于 0")
	}
	if chunkSize > parentSize {
		return Invalid("子块长度（%d）不能大于父块长度（%d）", chunkSize, parentSize)
	}
	if overlap < 0 {
		return Invalid("子块重叠长度不能为负数")
	}
	if overlap >= chunkSize {
		return Invalid("子块重叠长度（%d）必须小于子块长度（%d）", overlap, chunkSize)
	}
	return nil
}

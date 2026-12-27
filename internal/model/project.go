package model

import (
	"os"
	"strings"

	"github.com/google/uuid"
)

// 本文件是 v0.3 项目工作区的领域模型，实体与字段逐个来自
// specs/003-project-workspace/data-model.md 第 2 节；校验规则见 spec.md 的 FR-201 起各组。

// TaskKind 是任务的种类（data-model.md 2.6 节）。v0.2 的任务迁移后都是 normal，行为不变。
type TaskKind string

const (
	// TaskKindNormal 是普通的开发任务。
	TaskKindNormal TaskKind = "normal"
	// TaskKindSpecGen 是为规范会话生成规范的任务。
	TaskKindSpecGen TaskKind = "spec_gen"
	// TaskKindSpecRevise 是按修订意见修改规范的任务。
	TaskKindSpecRevise TaskKind = "spec_revise"
)

// Valid 报告 k 是否是合法的任务种类。
func (k TaskKind) Valid() bool {
	return k == TaskKindNormal || k == TaskKindSpecGen || k == TaskKindSpecRevise
}

// SpecStatus 是规范会话所处的阶段（data-model.md 2.2 节）。
type SpecStatus string

const (
	SpecGenerating SpecStatus = "generating"
	SpecReviewing  SpecStatus = "reviewing"
	SpecRevising   SpecStatus = "revising"
	SpecConfirmed  SpecStatus = "confirmed"
	SpecFailed     SpecStatus = "failed"
)

// AllSpecStatuses 是全部规范会话状态。
var AllSpecStatuses = []SpecStatus{SpecGenerating, SpecReviewing, SpecRevising, SpecConfirmed, SpecFailed}

// Valid 报告 s 是否是五个状态之一。
func (s SpecStatus) Valid() bool {
	for _, v := range AllSpecStatuses {
		if v == s {
			return true
		}
	}
	return false
}

// Busy 报告该状态下是否有 agent 正在写规范文件。
func (s SpecStatus) Busy() bool { return s == SpecGenerating || s == SpecRevising }

// DraftStatus 是草稿的状态（data-model.md 2.3 节）。
type DraftStatus string

const (
	DraftStatusDraft      DraftStatus = "draft"
	DraftStatusDispatched DraftStatus = "dispatched"
)

// Valid 报告 s 是否是合法的草稿状态。
func (s DraftStatus) Valid() bool { return s == DraftStatusDraft || s == DraftStatusDispatched }

// Project 是一个本地工程目录在 TGW 里的登记（data-model.md 2.1 节）。
type Project struct {
	ID              int64        `json:"id"`
	UUID            string       `json:"uuid"`
	Name            string       `json:"name"`
	Cwd             string       `json:"cwd"`
	Description     string       `json:"description"`
	DefaultAgentID  *int64       `json:"defaultAgentId"`
	DefaultPriority TaskPriority `json:"defaultPriority"`
	// MaxConcurrent 是同一项目同时执行的任务数上限，默认 1（同项目串行）。
	MaxConcurrent int    `json:"maxConcurrent"`
	DefaultPrompt string `json:"defaultPrompt"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// ProjectSpec 是一次规范工作流会话（data-model.md 2.2 节）：生成规范、审阅、修订、确认。
type ProjectSpec struct {
	ID            int64      `json:"id"`
	ProjectID     int64      `json:"projectId"`
	Title         string     `json:"title"`
	Requirement   string     `json:"requirement"`
	SpecDir       string     `json:"specDir"`
	SpecPath      string     `json:"specPath"`
	Status        SpecStatus `json:"status"`
	SessionID     *string    `json:"sessionId"`
	GenTaskID     *int64     `json:"genTaskId"`
	ConfirmedAt   *int64     `json:"confirmedAt"`
	SpecMtimeNS   *int64     `json:"-"`
	FailureReason *string    `json:"failureReason"`
	CreatedAt     int64      `json:"createdAt"`
	UpdatedAt     int64      `json:"updatedAt"`
}

// TaskDraft 是规范确认后生成的一条待调度草稿（data-model.md 2.3 节）。
type TaskDraft struct {
	Execution     *ExecutionPolicy `json:"execution,omitempty"`
	SpecGenTaskID *int64           `json:"specGenTaskId,omitempty"`
	Acceptance    *AcceptancePlan  `json:"acceptance,omitempty"`
	DependsOn     []int64          `json:"dependsOn,omitempty"`
	// AttachmentIDs 是草稿明确选择的资料附件编号（T511）。nil（JSON null）表示尚未显式选择；
	// 空数组表示显式无附件；其他值为排序后的唯一正整数数组。
	AttachmentIDs []int64      `json:"attachmentIds"`
	ID            int64        `json:"id"`
	ProjectID     int64        `json:"projectId"`
	SpecSessionID *int64       `json:"specSessionId"`
	SortOrder     int          `json:"sortOrder"`
	Title         string       `json:"title"`
	UserPrompt    string       `json:"userPrompt"`
	Priority      TaskPriority `json:"priority"`
	AgentID       *int64       `json:"agentId"`
	SpecPath      *string      `json:"specPath"`
	NoSpec        bool         `json:"noSpec"`
	Status        DraftStatus  `json:"status"`
	TaskID        *int64       `json:"taskId"`
	CreatedAt     int64        `json:"createdAt"`
	UpdatedAt     int64        `json:"updatedAt"`
}

// TaskAttachment 是任务带的大文件附件（data-model.md 2.4 节）。文件本体在 .tmp 下，这里只存元数据。
type TaskAttachment struct {
	ID        int64  `json:"id"`
	ProjectID *int64 `json:"projectId"`
	DraftID   *int64 `json:"draftId"`
	TaskID    *int64 `json:"taskId"`
	FileName  string `json:"fileName"`
	RelPath   string `json:"-"`
	MimeType  string `json:"mimeType"`
	SizeBytes int64  `json:"sizeBytes"`
	CreatedAt int64  `json:"createdAt"`
}

// RAGDocument 是知识库里的一篇文档（data-model.md 2.5 / 2.5.1 节）。Content 不参与列表 JSON，按需读取。
type RAGDocument struct {
	ID          int64          `json:"id"`
	ProjectID   *int64         `json:"projectId"`
	Title       string         `json:"title"`
	FileName    string         `json:"fileName"`
	RelPath     string         `json:"-"`
	Content     string         `json:"-"`
	SizeBytes   int64          `json:"sizeBytes"`
	IndexStatus RAGIndexStatus `json:"indexStatus,omitempty"`
	IndexError  string         `json:"indexError,omitempty"`
	ChunkCount  int            `json:"chunkCount"`
	CreatedAt   int64          `json:"createdAt"`
	UpdatedAt   int64          `json:"updatedAt"`
}

// RAGSearchHit 是一条检索结果。
type RAGSearchHit struct {
	Doc     *RAGDocument `json:"doc"`
	Snippet string       `json:"snippet"`
	Rank    int          `json:"rank"`
}

// StorageStatus 是「系统配置」页展示的目录概况（contracts/dashboard-api.md 第 7 节）。
type StorageStatus struct {
	DataRoot       string   `json:"dataRoot"`
	TmpRoot        string   `json:"tmpRoot"`
	DBDir          string   `json:"dbDir"`
	LogsDir        string   `json:"logsDir"`
	MemoryDir      string   `json:"memoryDir"`
	RAGDir         string   `json:"ragDir"`
	ExeDir         string   `json:"exeDir"`
	Overridden     bool     `json:"overridden"`
	DataRootHidden bool     `json:"dataRootHidden"`
	TmpRootHidden  bool     `json:"tmpRootHidden"`
	TmpBytes       int64    `json:"tmpBytes"`
	TmpFiles       int64    `json:"tmpFiles"`
	MigratedFrom   string   `json:"migratedFrom"`
	NeedsRestart   bool     `json:"needsRestart"`
	RestartReasons []string `json:"restartReasons"`
}

// MaxProjectConcurrentUpper 是单个项目并发上限的取值上限（防止误填出过大的数）。
const MaxProjectConcurrentUpper = 16

// ValidateProject 检查项目登记的输入（spec.md FR-202）。cwd 是本机已存在的目录，名称最长 64 个字符。
// 规范化后的 cwd 由调用方保存；重复的 cwd 与名称由数据库的唯一约束兜底（ErrConflict）。
func ValidateProject(name, cwd, description string, maxConcurrent int, priority TaskPriority) error {
	if err := ValidateName("项目名称", name); err != nil {
		return err
	}
	abs, err := NormalizeCwd(cwd)
	if err != nil {
		return err
	}
	fi, err := os.Stat(abs)
	if err != nil || !fi.IsDir() {
		return Invalid("项目目录「%s」不存在或不是目录", cwd)
	}
	if len([]rune(description)) > 500 {
		return Invalid("项目说明最长 500 个字符")
	}
	if maxConcurrent < 1 || maxConcurrent > MaxProjectConcurrentUpper {
		return Invalid("项目并发上限必须在 1 到 %d 之间", MaxProjectConcurrentUpper)
	}
	if priority != "" && !priority.Valid() {
		return Invalid("优先级「%s」无效：只支持 high、medium、low", priority)
	}
	return nil
}

// ValidateSpecRequirement 检查新建规范会话的输入（spec.md FR-207）。
func ValidateSpecRequirement(title, requirement string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return Invalid("功能标题不能为空")
	}
	if len([]rune(title)) > 120 {
		return Invalid("功能标题最长 120 个字符")
	}
	if strings.TrimSpace(requirement) == "" {
		return Invalid("需求描述不能为空")
	}
	return nil
}

// NewProjectUUID 生成项目的目录标识：RFC 4122 UUIDv4。
func NewProjectUUID() string {
	return uuid.NewString()
}

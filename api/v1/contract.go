// Package v1 定义宿主与审核服务之间的 HTTP 契约，仅依赖标准库。
package v1

import (
	"encoding/json"
	"io"
	"regexp"
)

const (
	MaxPriorBytes           = 32 << 20
	ProfilePath             = "/v1/profile"
	PreparePath             = "/v1/prepare"
	HistoryPath             = "/v1/directory-history"
	StreamType              = "application/x-ndjson"
	ReadyPath               = "/readyz"
	AuditPath               = "/v1/audits"
	Comprehensive           = "comprehensive"
	MaxAttachments          = 32
	MaxBytes                = 80 << 20
	MaxDocumentBytes        = 20 << 20
	MaxPlatformPackageBytes = 200 << 20
	MaxManifestBytes        = 256 << 10
)

// Manifest 中的历史结论由宿主原样透传，服务端按完整发布类型严格解码。
type Manifest[C any] struct {
	VisualRecheck   *VisualRecheckTarget       `json:"visualRecheck,omitempty"`
	ResumeKey       string                     `json:"resumeKey,omitempty"`
	Level           int                        `json:"level"`
	ReviewProfile   string                     `json:"reviewProfile,omitempty"`
	AuthorizeText   bool                       `json:"authorizeText"`
	AuthorizeImages bool                       `json:"authorizeImages"`
	Unit            *Unit                      `json:"unit,omitempty"`
	Directory       map[string]DirectoryRecord `json:"directory,omitempty"`
	Previous        []C                        `json:"previous,omitzero"`
	Attachments     []Attachment               `json:"attachments"`
}

// VisualRecheckTarget 按原附件、文档范围和图像位置选取唯一的待核证据。
type VisualRecheckTarget struct {
	AttachmentID string `json:"attachmentId"`
	FileName     string `json:"fileName,omitempty"`
	ScopeID      string `json:"scopeId,omitempty"`
	Location     string `json:"location"`
}

type Request = Manifest[json.RawMessage]

var resumeKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

// ValidResumeKey 用途 统一校验宿主生成的同案同版续审标识，省略时不申请复用。
// 参数 key 为宿主为该版材料生成的独立随机标识。
// 返回值 为空或符合长度与字符约束时为真。
func ValidResumeKey(key string) bool {
	return key == "" || resumeKeyPattern.MatchString(key)
}

// Attachment 用宿主唯一 ID 关联文件。文件名和原件流只进入对应 multipart 文件段。
type Attachment struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Filename string    `json:"-"`
	Body     io.Reader `json:"-"`
}

type Unit struct {
	Name, Code, District          string
	DirectoryUnbound              bool   `json:"directoryUnbound,omitempty"`
	DirectoryAuthorityFingerprint string `json:"directoryAuthorityFingerprint,omitempty"`
}

type DirectoryRecord struct {
	Name, District, Affiliation, SuperiorDepartment string
	ApprovedObjects                                 []string
	HistoryComplete                                 bool
}

// Snapshot 是宿主查询常用字段的视图。持久化和转交组件请用 RawJSON 保留扩展字段。
type Snapshot struct {
	TimedOut         bool                 `json:"timedOut,omitempty"`
	SavedProgress    bool                 `json:"savedProgress,omitempty"`
	Retryable        bool                 `json:"retryable,omitempty"`
	VisualResolved   bool                 `json:"visualResolved,omitempty"`
	VisualCompared   bool                 `json:"visualCompared,omitempty"`
	CatalogFailures  []CatalogFailure     `json:"catalogFailures,omitempty"`
	IndustryType     string               `json:"industryType,omitempty"`
	Usage            []json.RawMessage    `json:"usage,omitempty"`
	Mode             string               `json:"mode"`
	Calls            int64                `json:"calls"`
	PromptTokens     int64                `json:"promptTokens"`
	CompletionTokens int64                `json:"completionTokens"`
	Coverage         Coverage             `json:"coverage"`
	Checks           []json.RawMessage    `json:"checks"`
	Issues           []json.RawMessage    `json:"issues"`
	Comprehensive    *ComprehensiveReview `json:"comprehensive,omitempty"`
	RawJSON          json.RawMessage      `json:"-"`
}

// CatalogFailure 保存推理发出前的模型目录查询故障，不属于推理调用计量。
type CatalogFailure struct {
	HTTPStatus int    `json:"httpStatus,omitempty"`
	Reason     string `json:"reason"`
	Message    string `json:"message"`
	Attempts   int    `json:"attempts"`
	DurationMS int64  `json:"durationMs"`
}

// QualityRange 保存本次未审完的原件定位及是否可重试。
type QualityRange struct {
	ObjectID     string `json:"objectId,omitempty"`
	AttachmentID string `json:"attachmentId,omitempty"`
	FileName     string `json:"fileName"`
	ScopeID      string `json:"scopeId,omitempty"`
	Start        string `json:"start"`
	End          string `json:"end,omitempty"`
	Reason       string `json:"reason"`
	Retryable    bool   `json:"retryable,omitempty"`
}

// QualityReview 公开文字审核状态和未完成范围，窗口检查点仅留在服务端。
type QualityReview struct {
	Status           string         `json:"status"`
	UnfinishedRanges []QualityRange `json:"unfinishedRanges,omitempty"`
}

type Coverage struct {
	Quality          *QualityReview       `json:"quality,omitempty"`
	Comprehensive    *ComprehensiveReview `json:"comprehensive,omitempty"`
	Status           string               `json:"status"`
	Gaps             []json.RawMessage    `json:"gaps"`
	Conclusions      []Conclusion         `json:"conclusions"`
	ExecutiveSummary *ExecutiveSummary    `json:"executiveSummary,omitempty"`
	FixedConclusions []Conclusion         `json:"fixedConclusions"`
	ConclusionDiff   json.RawMessage      `json:"conclusionDiff"`
	VisionSkipReason string               `json:"visionSkipReason"`
}

// ExecutiveSummary 汇总当前终审结论及覆盖限制，不代表人工审批结果。
type ExecutiveSummary struct {
	RiskLevel          string             `json:"riskLevel"`
	Headline           string             `json:"headline"`
	TopFocus           []SummaryFocusItem `json:"topFocus"`
	RoutineManualCount int                `json:"routineManualCount"`
}

// SummaryFocusItem 通过终审结论标识和可选原件出处定位需要优先核对的问题。
type SummaryFocusItem struct {
	Title        string    `json:"title"`
	Description  string    `json:"description"`
	ConclusionID string    `json:"conclusionId"`
	EvidenceRef  *Evidence `json:"evidenceRef,omitempty"`
}

// CitationPreview 仅保留卡片展示所需的代表性出处，完整证据仍由结论提供。
type CitationPreview struct {
	Evidence        []Evidence       `json:"evidence,omitempty"`
	ReviewLocations []ReviewLocation `json:"reviewLocations,omitempty"`
}

// ReviewLocation 标明需要人工核对的原件范围。
type ReviewLocation struct {
	Evidence
	Label string `json:"label"`
}

type Conclusion struct {
	ReviewKind      string           `json:"reviewKind,omitempty"`
	ReviewCategory  string           `json:"reviewCategory,omitempty"`
	CitationPreview *CitationPreview `json:"citationPreview,omitempty"`
	ReviewLocations []ReviewLocation `json:"reviewLocations,omitempty"`
	ID              string           `json:"id"`
	Title           string           `json:"title"`
	CheckKey        string           `json:"checkKey"`
	RuleIDs         []string         `json:"ruleIds"`
	Conclusion      string           `json:"conclusion"`
	Reason          string           `json:"reason"`
	Change          string           `json:"change"`
	Evidence        []Evidence       `json:"evidence"`
}

type Evidence struct {
	AttachmentID     string `json:"attachmentId"`
	FileName         string `json:"fileName"`
	ScopeID          string `json:"scopeId"`
	Location         string `json:"location"`
	Quote            string `json:"quote"`
	HighlightSnippet string `json:"highlightSnippet"`
	AnchorRole       string `json:"anchorRole"`
	VisualRegionID   string `json:"visualRegionId"`
	WordAnchor       struct {
		Paragraph, Table, Row, Column, TableIndex, RawRow, RawCol int
	} `json:"wordAnchor"`
	PDFAnchor json.RawMessage `json:"pdfAnchor"`
}

type ComprehensiveReview struct {
	RelationRetryable bool     `json:"relationRetryable,omitempty"`
	RelationTotal     int      `json:"relationTotal,omitempty"`
	RelationChecked   int      `json:"relationChecked,omitempty"`
	RelationPending   int      `json:"relationPending,omitempty"`
	Published         bool     `json:"published,omitempty"`
	Status            string   `json:"status"`
	Reviewed          int      `json:"reviewed"`
	Unresolved        int      `json:"unresolved"`
	SecondaryCalls    int64    `json:"secondaryCalls"`
	Limitations       []string `json:"limitations"`
	Items             []struct {
		ObjectID, Domain, Key, Subject, Status, Message string
		Evidence                                        []Evidence
	} `json:"items"`
}

// Previous 用途 读取服务器返回的完整终审条目供同案下一版本对比，保留未投影的字段。
// 参数 无，接收者为客户端已验证快照。
// 返回值 上版结论数组，没有问题时返回显式空数组。
func (s *Snapshot) Previous() []json.RawMessage {
	var original struct {
		Coverage struct{ Conclusions []json.RawMessage }
	}
	if json.Unmarshal(s.RawJSON, &original) != nil {
		return nil
	}
	if original.Coverage.Conclusions == nil {
		return []json.RawMessage{}
	}
	return original.Coverage.Conclusions
}

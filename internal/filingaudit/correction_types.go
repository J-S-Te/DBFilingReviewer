package filingaudit

type CorrectionQuote struct {
	AttachmentID string `json:"attachmentId"`
	FileName     string `json:"fileName"`
	Location     string `json:"location"`
	Quote        string `json:"quote"`
}

type CorrectionRow struct {
	Kind   string           `json:"kind"`
	Change string           `json:"change"`
	Label  string           `json:"label"`
	Before *CorrectionQuote `json:"before,omitempty"`
	After  *CorrectionQuote `json:"after,omitempty"`
}

type CorrectionItem struct {
	// PriorPending 区分历史待核与已确认缺陷，避免将历史缺口计作未解决问题。
	PriorPending bool `json:"priorPending,omitempty"`
	// GroupedWith 从 1 起，指向同一回执中较早的主结论，保留原题、顺序和双侧证据。
	GroupedWith int               `json:"groupedWith,omitempty"`
	ReviewKind  string            `json:"reviewKind,omitempty"`
	Source      string            `json:"source"`
	Title       string            `json:"title"`
	Status      string            `json:"status"`
	Reason      string            `json:"reason"`
	Before      []CorrectionQuote `json:"before,omitempty"`
	After       []CorrectionQuote `json:"after,omitempty"`
}

type CorrectionRequirement struct {
	Target      string `json:"target"`
	Requirement string `json:"requirement"`
}

// CorrectionRequest 以冻结的两轮附件集合约束正式退回意见和历史问题。
type CorrectionRequest struct {
	BeforeIDs        []string                `json:"beforeIds"`
	AfterIDs         []string                `json:"afterIds"`
	Requirements     []CorrectionRequirement `json:"requirements"`
	PriorIssues      []Issue                 `json:"priorIssues,omitempty"`
	PreviousReviewed bool                    `json:"previousReviewed,omitempty"`
}

// CorrectionReport 只发布原文核对结果和汇总用量，模型草稿与内部提示词不返回。
type CorrectionReport struct {
	Calls    int64            `json:"calls"`
	Tokens   int64            `json:"tokens"`
	Mode     string           `json:"mode"`
	Warnings []string         `json:"warnings,omitempty"`
	Items    []CorrectionItem `json:"items"`
	Changes  []CorrectionRow  `json:"changes"`
}

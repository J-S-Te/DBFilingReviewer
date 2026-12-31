package dbfpclient

// Document 单件文档，适用于契约 1.0.0 至 1.2.0。
type Document struct {
	Contract    string   `json:"contract"`
	Version     string   `json:"version"`
	Producer    string   `json:"producer"`
	Source      Source   `json:"source"`
	Coverage    string   `json:"coverage"`
	NotObserved []string `json:"notObserved"`
	Pages       []Page   `json:"pages"`
	Scopes      []Scope  `json:"scopes"`
	Blocks      []Block  `json:"blocks"`
	Records     []Record `json:"records"`
	Tasks       []Task   `json:"tasks"`
	Gaps        []Gap    `json:"gaps"`
}

// Source 标识同一份原件或成员。
type Source struct {
	AttachmentID string  `json:"attachmentId"`
	MemberID     *string `json:"memberId"`
	SHA256       string  `json:"sha256"`
	PageCount    int     `json:"pageCount"`
}

// Page 记录物理页及原文块次序。
type Page struct {
	Page     int      `json:"page"`
	Coverage string   `json:"coverage"`
	Blocks   []string `json:"blocks"`
}

// Scope 区分重复章节与对象。
type Scope struct {
	ID          string   `json:"id"`
	Code        string   `json:"code"`
	ObjectID    *string  `json:"objectId"`
	Binding     []string `json:"binding"`
	Coverage    string   `json:"coverage"`
	NotObserved []string `json:"notObserved"`
}

// Cell 保留原表格位和底纹。
type Cell struct {
	Table          string   `json:"table"`
	Row            int      `json:"row"`
	Column         int      `json:"column"`
	RowSpan        int      `json:"rowSpan"`
	ColumnSpan     int      `json:"columnSpan"`
	Headers        []string `json:"headers"`
	Role           string   `json:"role"`
	ContinuationOf string   `json:"continuationOf,omitempty"`
	Fill           *Reading `json:"fill,omitempty"`
}

// Image 关联整页图与题注。
type Image struct {
	Kind           string   `json:"kind"`
	AssetSHA256    string   `json:"assetSha256"`
	CaptionBlocks  []string `json:"captionBlocks"`
	Slot           string   `json:"slot,omitempty"`
	Representation string   `json:"representation"`
}

// Block 承载原文、表格或图像。
type Block struct {
	ID          string             `json:"id"`
	Scope       string             `json:"scope"`
	Type        string             `json:"type"`
	Use         string             `json:"use"`
	Text        string             `json:"text"`
	Transcripts *map[string]string `json:"transcripts,omitempty"`
	Level       int                `json:"level,omitempty"`
	Cell        *Cell              `json:"cell,omitempty"`
	Image       *Image             `json:"image,omitempty"`
	Parent      string             `json:"parent,omitempty"`
}

// Anchor 将读数定位到原件块和任务。
type Anchor struct {
	Block  string `json:"block"`
	Origin string `json:"origin"`
	Quote  string `json:"quote"`
	Task   string `json:"task,omitempty"`
}

// Candidate 保留竞争字串及其独立证据。
type Candidate struct {
	Raw      string   `json:"raw"`
	Evidence []Anchor `json:"evidence"`
}

// Reading 表达字段四态，Raw 为 nil 时没有确定字面。
type Reading struct {
	State       string      `json:"state"`
	Raw         *string     `json:"raw,omitempty"`
	Evidence    []Anchor    `json:"evidence"`
	Candidates  []Candidate `json:"candidates,omitempty"`
	Placeholder bool        `json:"placeholder,omitempty"`
}

// Option 保留复选状态和标签。
type Option struct {
	Label      string  `json:"label"`
	Number     *string `json:"number,omitempty"`
	Selected   string  `json:"selected"`
	Supplement *string `json:"supplement,omitempty"`
}

// Field 保留可重复字段、编号槽位和关联。
type Field struct {
	Key     string  `json:"key"`
	Reading Reading `json:"reading"`
	Option  *Option `json:"option,omitempty"`
	Slot    int     `json:"slot,omitempty"`
	Link    string  `json:"link,omitempty"`
}

// Record 在具体范围中组织业务字段。
type Record struct {
	ID     string  `json:"id"`
	Scope  string  `json:"scope"`
	Group  string  `json:"group"`
	Parent string  `json:"parent,omitempty"`
	Figure string  `json:"figure,omitempty"`
	Fields []Field `json:"fields"`
}

// Task 记录执行状态与核证范围。
type Task struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	State         string   `json:"state"`
	Pages         []int    `json:"pages"`
	Targets       []string `json:"targets"`
	Revision      string   `json:"revision"`
	RequestSHA256 string   `json:"requestSha256,omitempty"`
}

// Gap 记录审核证据缺口。
type Gap struct {
	Target string `json:"target"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
	Task   string `json:"task,omitempty"`
}

// PagesByBlock 用途 从已校验的单件文档建立物理页索引。
// 参数 无。
// 返回值 本件块 ID 到物理页码的映射，不可跨文档复用。
func (d *Document) PagesByBlock() map[string]int {
	out := make(map[string]int, len(d.Blocks))
	for _, page := range d.Pages {
		for _, block := range page.Blocks {
			out[block] = page.Page
		}
	}
	return out
}

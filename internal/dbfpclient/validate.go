package dbfpclient

import (
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// 字段组清单来自解析接口契约，升级版本时与检查点映射一起核对。
//
//go:embed fields.csv
var fieldsCSV string

var (
	knownGroups   = sync.OnceValues(loadGroups)
	digestPattern = regexp.MustCompile("^[a-f0-9]{64}$")
	scopePattern  = regexp.MustCompile("^(F[0-6]|P0|R0[0-9]|R1[0-4]|UNKNOWN)$")
)

// 用途 读取契约唯一字段组清单，建立字段组到所属章节的映射。
// 参数 无。
// 返回值 只读字段组索引，文件缺失列、组名异常或冲突时返回错误。
func loadGroups() (map[string]string, error) {
	rows, err := csv.NewReader(strings.NewReader(fieldsCSV)).ReadAll()
	if err != nil || len(rows) < 2 || rows[0][0] != "group" {
		return nil, errors.New("DBFP 字段组清单不可读")
	}
	groups := make(map[string]string, len(rows)-1)
	for _, row := range rows[1:] {
		code, suffix, _ := strings.Cut(row[0], ".")
		if !scopePattern.MatchString(code) || suffix == "" || groups[row[0]] != "" {
			return nil, errors.New("DBFP 字段组清单无效")
		}
		groups[row[0]] = code
	}
	return groups, nil
}

// references 只在本件校验期间使用，引用不得跨成员解析。
type references struct {
	blocks  map[string]Block
	pages   map[string]int
	tasks   map[string]taskScope
	groups  map[string]string
	records map[string]Record
	scopes  map[string]Scope
}

// 用途 校验单件文档的覆盖状态、唯一身份、页序和交叉引用。
// 参数 in 是本次解析请求的来源和通道授权。
// 返回值 所有记录、任务和缺口都能安全用于后续取证时为真。
func (d *Document) validEnvelope(in Input) bool {
	if strings.TrimSpace(d.Producer) == "" || !coverage(d.Coverage) ||
		len(d.Pages) != d.Source.PageCount || uniqueSet(d.NotObserved) == nil {
		return false
	}
	groups, err := knownGroups()
	if err != nil {
		return false
	}
	refs := references{
		blocks:  make(map[string]Block, len(d.Blocks)),
		pages:   d.PagesByBlock(),
		tasks:   make(map[string]taskScope, len(d.Tasks)),
		groups:  groups,
		records: make(map[string]Record, len(d.Records)),
		scopes:  make(map[string]Scope, len(d.Scopes)),
	}
	if !refs.index(d, in) {
		return false
	}
	for _, scope := range d.Scopes {
		if !scopePattern.MatchString(scope.Code) || !coverage(scope.Coverage) ||
			scope.ObjectID != nil && *scope.ObjectID == "" ||
			uniqueSet(scope.NotObserved) == nil || !refs.validBlocks(scope.Binding) {
			return false
		}
	}
	for _, block := range d.Blocks {
		if !refs.validBlock(block, in) {
			return false
		}
	}
	for _, r := range d.Records {
		if !refs.validRecord(r) {
			return false
		}
	}
	for _, gap := range d.Gaps {
		if !refs.validGap(gap) {
			return false
		}
	}
	return true
}

// 用途 建立同一命名空间的索引，拒绝同名对象、缺页、重排块及越界任务。
// 参数 d 为单件文档，in 为请求授权。
// 返回值 索引完整且任务仅覆盖本件有效页面时为真。
func (refs references) index(d *Document, in Input) bool {
	seen := make(map[string]bool)
	add := func(id string) bool {
		if strings.TrimSpace(id) == "" || seen[id] {
			return false
		}
		seen[id] = true
		return true
	}
	for _, scope := range d.Scopes {
		if !add(scope.ID) {
			return false
		}
		refs.scopes[scope.ID] = scope
	}
	for i, page := range d.Pages {
		if page.Page != i+1 || !coverage(page.Coverage) {
			return false
		}
		for _, id := range page.Blocks {
			n := len(refs.blocks)
			if n >= len(d.Blocks) || d.Blocks[n].ID != id || !add(id) {
				return false
			}
			refs.blocks[id] = d.Blocks[n]
		}
	}
	for _, task := range d.Tasks {
		scope, ok := task.index(in, len(d.Pages))
		if !add(task.ID) || !ok {
			return false
		}
		for _, id := range task.Targets {
			if !scope.pages[refs.pages[id]] {
				return false
			}
		}
		refs.tasks[task.ID] = scope
	}
	for _, r := range d.Records {
		if !add(r.ID) {
			return false
		}
		refs.records[r.ID] = r
	}
	return len(refs.blocks) == len(d.Blocks)
}

// 每个任务只建立一次页码和目标索引，避免逐个证据反复扫描整份 PDF 的任务范围。
type taskScope struct {
	kind, state string
	pages       map[int]bool
	targets     map[string]bool
}

// 用途 核实任务通道、执行状态、摘要及物理页范围。
// 参数 in 为本次通道授权，pageCount 是原件物理页总数。
// 返回值 任务核证范围及有效标志，未执行任务可以保留未授权缺口。
func (t Task) index(in Input, pageCount int) (taskScope, bool) {
	pages, targets := uniqueSet(t.Pages), uniqueSet(t.Targets)
	if t.ID == "" || t.Revision == "" || len(pages) == 0 || targets == nil ||
		(t.Kind != "OCR" && t.Kind != "VLM") ||
		!slices.Contains([]string{"SUCCEEDED", "FAILED", "NOT_RUN"}, t.State) {
		return taskScope{}, false
	}
	if t.State != "NOT_RUN" && (t.Kind == "OCR" && !in.AllowOCR ||
		t.Kind == "VLM" && !(in.AllowVisual && in.AllowText)) {
		return taskScope{}, false
	}
	if (t.State == "SUCCEEDED" || t.RequestSHA256 != "") && !digestPattern.MatchString(t.RequestSHA256) {
		return taskScope{}, false
	}
	for _, page := range t.Pages {
		if page < 1 || page > pageCount {
			return taskScope{}, false
		}
	}
	return taskScope{t.Kind, t.State, pages, targets}, true
}

// 用途 拒绝未绑定的原文块及图像、表格、层级属性与块类型错配。
// 参数 b 是原件块，in 是本次任务授权。
// 返回值 块属性、转录来源和引用均有效时为真。
func (refs references) validBlock(b Block, in Input) bool {
	types := []string{
		"TITLE", "HEADING", "TEXT", "CELL", "IMAGE", "CAPTION", "NOTE", "PAGE_MARK", "UNKNOWN",
	}
	uses := []string{"CONTENT", "TOC", "INSTRUCTIONS", "EXAMPLE", "TEMPLATE", "UNKNOWN"}
	if refs.scopes[b.Scope].ID == "" || !slices.Contains(types, b.Type) ||
		!slices.Contains(uses, b.Use) || (b.Type == "CELL") != (b.Cell != nil) ||
		(b.Type == "IMAGE") != (b.Image != nil) || (b.Type == "HEADING") != (b.Level > 0) ||
		b.Level < 0 || b.Parent != "" && (b.Parent == b.ID || refs.blocks[b.Parent].ID == "") {
		return false
	}
	if b.Transcripts != nil {
		for key := range *b.Transcripts {
			if key != "PDF_TEXT" && !(key == "OCR" && in.AllowOCR) {
				return false
			}
		}
	}
	if img := b.Image; img != nil {
		kinds := []string{"TOPOLOGY", "CERTIFICATE", "SEAL", "OTHER"}
		return slices.Contains(kinds, img.Kind) && digestPattern.MatchString(img.AssetSHA256) &&
			(img.Representation == "EMBEDDED_ORIGINAL" || img.Representation == "FULL_PAGE") &&
			refs.validBlocks(img.CaptionBlocks) &&
			(img.Slot == "" || img.Slot != b.ID && refs.blocks[img.Slot].ID != "")
	}
	return b.Cell == nil || refs.validCell(b)
}

// 用途 验证表格行列、跨度和同表引用，底纹读数复用字段证据校验。
// 参数 b 是带有单元格数据的原件块。
// 返回值 表格位置和取证信息均有效时为真。
func (refs references) validCell(b Block) bool {
	cell := b.Cell
	roles := []string{"HEADER", "LABEL", "VALUE", "REPEATED_HEADER", "OTHER"}
	if cell.Table == "" || cell.Row < 1 || cell.Column < 1 || cell.RowSpan < 1 ||
		cell.ColumnSpan < 1 || !slices.Contains(roles, cell.Role) || uniqueSet(cell.Headers) == nil {
		return false
	}
	sameTable := func(id string) bool {
		other := refs.blocks[id].Cell
		return id != b.ID && other != nil && cell.Table == other.Table
	}
	for _, id := range cell.Headers {
		if !sameTable(id) {
			return false
		}
	}
	return (cell.ContinuationOf == "" || sameTable(cell.ContinuationOf)) &&
		(cell.Fill == nil || refs.validReading(*cell.Fill, b.Scope))
}

// 用途 核对记录归属、父项、图实例、字段引用及复选状态，不合并同名字段。
// 参数 r 是当前业务记录。
// 返回值 记录和所有字段引用有效时为真。
func (refs references) validRecord(r Record) bool {
	scope := refs.scopes[r.Scope]
	if scope.ID == "" || refs.groups[r.Group] != scope.Code || len(r.Fields) == 0 ||
		r.Parent != "" && (r.Parent == r.ID || refs.records[r.Parent].ID == "") ||
		r.Figure != "" && (refs.blocks[r.Figure].Image == nil || refs.blocks[r.Figure].Scope != r.Scope) {
		return false
	}
	for _, f := range r.Fields {
		if f.Key == "" || f.Slot < 0 || !refs.validReading(f.Reading, r.Scope) {
			return false
		}
		if option := f.Option; option != nil {
			if option.Label == "" || !slices.Contains([]string{"YES", "NO", "UNKNOWN"}, option.Selected) {
				return false
			}
		}
		if f.Link != "" {
			target := refs.records[f.Link]
			if target.ID == "" || r.Figure != "" && r.Figure != target.Figure {
				return false
			}
		}
	}
	return true
}

// 用途 校验缺口原因和任务引用，保留服务给出的对象描述。
// 参数 g 是单项执行或取证缺口。
// 返回值 缺口结构和可选任务引用均有效时为真。
func (refs references) validGap(g Gap) bool {
	reasons := []string{"UNREADABLE", "UNCOVERED", "AMBIGUOUS", "DISAGREEMENT", "UNBOUND",
		"UNAUTHORIZED", "UNSUPPORTED", "EXECUTION", "INCOMPLETE_STRUCTURE"}
	return g.Target != "" && g.Detail != "" && slices.Contains(reasons, g.Reason) &&
		(g.Task == "" || refs.tasks[g.Task].kind != "")
}

// 用途 保持四态读数的原始语义，禁止把竞争候选值当成确定字面。
// 参数 r 为字段或底纹读数，scope 为其归属范围。
// 返回值 读数及全部候选证据有效时为真。
func (refs references) validReading(r Reading, scope string) bool {
	if !refs.validAnchors(r.Evidence, scope) || r.Placeholder && r.State != "OK" ||
		r.Candidates != nil && len(r.Candidates) == 0 {
		return false
	}
	// 同一字面在不同证据下可以重复，只有整个候选项完全相同才违反唯一性。
	seen := make(map[string]bool, len(r.Candidates))
	for _, candidate := range r.Candidates {
		key, err := json.Marshal(candidate)
		if err != nil || seen[string(key)] || !refs.validAnchors(candidate.Evidence, scope) {
			return false
		}
		seen[string(key)] = true
	}
	switch r.State {
	case "OK":
		return r.Raw != nil && *r.Raw != ""
	case "BLANK":
		return r.Raw != nil && *r.Raw == ""
	case "UNRESOLVED":
		return r.Raw == nil
	case "CONFLICT":
		return r.Raw == nil && len(r.Candidates) >= 2
	}
	return false
}

// 用途 只接受本范围的原件证据或覆盖该页该块的成功任务证据。
// 参数 anchors 是证据序列，scope 为记录归属范围。
// 返回值 每个锚点均有唯一来源且任务与来源一致时为真。
func (refs references) validAnchors(anchors []Anchor, scope string) bool {
	if len(anchors) == 0 || uniqueSet(anchors) == nil {
		return false
	}
	for _, a := range anchors {
		if refs.blocks[a.Block].Scope != scope {
			return false
		}
		switch a.Origin {
		case "PDF_TEXT", "PDF_OBJECT":
			if a.Task != "" {
				return false
			}
		case "OCR", "VLM":
			task := refs.tasks[a.Task]
			if task.kind != a.Origin || task.state != "SUCCEEDED" ||
				!task.pages[refs.pages[a.Block]] ||
				len(task.targets) > 0 && !task.targets[a.Block] {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// 用途 核对指向原件块的引用列表。
// 参数 ids 是同一集合的块标识。
// 返回值 每个标识都唯一且存在于本件时为真。
func (refs references) validBlocks(ids []string) bool {
	for _, id := range ids {
		if refs.blocks[id].ID == "" {
			return false
		}
	}
	return uniqueSet(ids) != nil
}

// 用途 核对协议中的非空唯一项集合，空数组本身允许保留。
// 参数 values 为需要去重检查的集合。
// 返回值 元素索引，遇到零值或重复项时为 nil。
func uniqueSet[T comparable](values []T) map[T]bool {
	seen := make(map[T]bool, len(values))
	var zero T
	for _, v := range values {
		if v == zero || seen[v] {
			return nil
		}
		seen[v] = true
	}
	return seen
}

// 用途 识别协议支持的两种覆盖范围。
// 参数 s 是文档、页面或章节的覆盖状态。
// 返回值 状态在协议枚举中时为真。
func coverage(s string) bool {
	return s == "OPEN" || s == "CLOSED"
}

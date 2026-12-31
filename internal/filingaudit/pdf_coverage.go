package filingaudit

import (
	"slices"
	"strconv"
	"strings"

	v1 "dbfilingreviewer/api/v1"
)

// StoppedPDF 用途 隔离未取得可审核结构的原件，避免对空材料执行字段或模型检查。
// 参数 无，接收者为本次读取的材料。
// 返回值 存在解析请求但无可审核正文时为真。
func (doc Document) StoppedPDF() bool {
	return doc.PDFReceipt != nil && (doc.ParsedPDF == nil || doc.UnreadableReason != "")
}

// RecordPDFStops 用途 将被隔离的技术失败和材料驳回纳入首版与终态覆盖。
// 参数 docs 为已经从可审核材料分离的原件。
// 返回值 无，不将驳回扩散到同批其他原件。
func (coverage *Coverage) RecordPDFStops(docs []Document) {
	for _, doc := range docs {
		if !doc.StoppedPDF() {
			continue
		}
		if doc.ParsedPDF != nil {
			coverage.recordPDFCoverage(doc)
			coverage.AddKind(GapKindUnreadable, doc, "PDF 解析", doc.UnreadableReason)
			continue
		}
		receipt := doc.PDFReceipt
		status := v1.PDFParseStatus{AttachmentID: doc.AttachmentID, MemberID: doc.PDFMemberID, ScopeID: doc.ScopeID,
			Job: receipt.Job, Status: "failed"}
		kind, location := GapKindExecutionFailed, "PDF 解析"
		if receipt.Rejected {
			kind, location = GapKindUnreadable, pdfEvidenceLocation(receipt.Page)
			status.Status, status.Code = "rejected", "ZERO_CHECKBOX"
			status.Page, status.Quote = receipt.Page, evidenceQuote(receipt.Quote)
		}
		coverage.PDFParses = append(coverage.PDFParses, status)
		coverage.AddKind(kind, doc, location, doc.UnreadableReason)
	}
}

// completePDFRange 用途 只允许范围完整且无未决证据的 PDF 参与总量、缺失和唯一性判断。
// 参数 doc 为本次审核的单个原件范围。
// 返回值 已完整识别且页面、各章和读数均可用时为真。
func completePDFRange(doc Document) bool {
	d := doc.ParsedPDF
	if d == nil || doc.UnreadableReason != "" || d.Coverage != "CLOSED" || len(doc.Lines) == 0 {
		return false
	}
	headingOnly := make(map[string]bool)
	for _, s := range d.Scopes {
		if s.Code == "UNKNOWN" && headingOnlyPDFScope(doc, s.ID) {
			headingOnly[s.ID] = true
			continue
		}
		if s.Coverage != "CLOSED" || s.Code == "UNKNOWN" {
			return false
		}
	}
	for _, p := range d.Pages {
		if p.Coverage != "CLOSED" {
			return false
		}
	}
	for _, task := range d.Tasks {
		if task.State != "SUCCEEDED" {
			return false
		}
	}
	blockScope := make(map[string]string, len(d.Blocks))
	for _, block := range d.Blocks {
		blockScope[block.ID] = block.Scope
	}
	for _, gap := range d.Gaps {
		if headingOnly[gap.Target] || headingOnly[blockScope[gap.Target]] {
			continue
		}
		return false
	}
	return !slices.ContainsFunc(doc.Lines, func(l Line) bool { return l.PDFUncertain })
}

// headingOnlyPDFScope 用途 识别只含标题的 UNKNOWN scope，避免解析器未归类标题永久阻断整件完整性。
// 参数 doc 为审核文档，scopeID 为解析范围 ID。
// 返回值 该范围至少有一个块且所有块都是标题、题签或页码时为真。
func headingOnlyPDFScope(doc Document, scopeID string) bool {
	if doc.ParsedPDF == nil {
		return false
	}
	seen := false
	for _, block := range doc.ParsedPDF.Blocks {
		if block.Scope != scopeID {
			continue
		}
		seen = true
		switch block.Type {
		case "HEADING", "TITLE", "PAGE_MARK":
		default:
			return false
		}
	}
	return seen
}

// pdfMatrixComplete 用途 只按当前等级矩阵已识别交叉格的等级和底纹读数判断矩阵完整性。
// 参数 doc 为报告材料，table 为 1 业务信息矩阵或 2 系统服务矩阵。
// 返回值 矩阵交叉格的等级、底纹可确认时为真；不要求整份报告其他页完整。
func pdfMatrixComplete(doc Document, table int) bool {
	if doc.ParsedPDF == nil {
		return true
	}
	cells := 0
	scopes := make(map[string]bool)
	pages := make(map[int]bool)
	for _, line := range doc.Lines {
		cell := line.Matrix
		if cell == nil || cell.Table != table || cell.X == 0 || cell.Y == 0 {
			continue
		}
		cells++
		if line.PDFUncertain || line.PDFBlockID == "" || cell.ActualText == "" || levelValue(cell.ActualText) == "" {
			return false
		}
		scopes[line.PDFScope] = true
		pages[line.PDFAnchor.Page] = true
	}
	if cells == 0 {
		return false
	}
	if cells == 9 {
		return true
	}
	// 片段矩阵只在自身 scope、页面明确闭合且没有被指向矩阵格的缺口时才可信。
	for _, scope := range doc.ParsedPDF.Scopes {
		if scopes[scope.ID] && scope.Coverage != "CLOSED" {
			return false
		}
	}
	for _, page := range doc.ParsedPDF.Pages {
		if pages[page.Page] && page.Coverage != "CLOSED" {
			return false
		}
	}
	blockScope := make(map[string]string, len(doc.ParsedPDF.Blocks))
	for _, block := range doc.ParsedPDF.Blocks {
		blockScope[block.ID] = block.Scope
	}
	for _, gap := range doc.ParsedPDF.Gaps {
		if scopes[gap.Target] || scopes[blockScope[gap.Target]] {
			return false
		}
		if page, ok := strings.CutPrefix(gap.Target, "page:"); ok {
			if number, err := strconv.Atoi(page); err == nil && pages[number] {
				return false
			}
		}
	}
	return true
}

// recordPDFCoverage 用途 复用块级证据，避免把单个空白值或图块判断为整页扫描缺口。
// 参数 doc 为经范围隔离的 PDF 原件。
// 返回值 无，只登记本范围内的缺口。
func (coverage *Coverage) recordPDFCoverage(doc Document) {
	d := doc.ParsedPDF
	if d == nil {
		return
	}
	if r := doc.PDFReceipt; r != nil {
		visualTasks, visualDone, visualPages := pdfVisualTaskCounts(doc)
		coverage.PDFParses = append(coverage.PDFParses, v1.PDFParseStatus{AttachmentID: doc.AttachmentID,
			MemberID: doc.PDFMemberID, ScopeID: doc.ScopeID, Job: r.Job, Version: d.Version, Status: "parsed", Coverage: d.Coverage,
			VisualTasks: visualTasks, VisualDone: visualDone, VisualPages: visualPages})
	}
	before := len(coverage.Gaps)
	locations := map[string]string{}
	for _, line := range doc.Lines {
		locations[line.PDFBlockID] = line.Location
		if locations[line.PDFScope] == "" {
			locations[line.PDFScope] = line.Location
		}
		page := line.PDFAnchor.Page
		locations["page:"+strconv.Itoa(page)] = pdfEvidenceLocation(page)
	}
	// 限制超长回包产生的提示数量，原始逐项明细仍随回执保留。
	add := func(kind GapKind, location, reason string) {
		if len(coverage.Gaps)-before < 128 {
			coverage.AddKind(kind, doc, location, reason)
		} else if len(coverage.Gaps)-before == 128 {
			coverage.AddKind(GapKindFieldUnverified, doc, "PDF 解析", "其余未核实项目请按原件与解析作业复核")
		}
	}
	if d.Coverage != "CLOSED" {
		add(GapKindFieldUnverified, "PDF 解析", "原件仅部分识别，未覆盖的内容不能据此判断缺失或总量")
	}
	for _, page := range d.Pages {
		loc := pdfEvidenceLocation(page.Page)
		if page.Coverage == "OPEN" && (doc.ScopeID == "" || locations["page:"+strconv.Itoa(page.Page)] != "") {
			add(GapKindFieldUnverified, loc, "本页仅部分识别")
		}
	}
	open := map[string]bool{}
	for _, s := range d.Scopes {
		if loc := locations[s.ID]; loc != "" && (s.Coverage != "CLOSED" || s.Code == "UNKNOWN") {
			open[s.ID] = true
			add(GapKindFieldUnverified, loc, "章节或表格范围未完整确认")
		}
	}
	recordPDFFieldGaps(doc, locations, add)
	recordPDFTaskGaps(doc, locations, add)
	recordPDFSourceGaps(doc, locations, open, add)
}

// pdfVisualTaskCounts 用途 从已验源的解析任务中提取视觉核验规模，不公开原始任务内容。
// 参数 doc 为带解析回包的单件材料。
// 返回值 VLM 任务总数、成功任务数和至少被一个 VLM 任务覆盖的去重物理页数。
func pdfVisualTaskCounts(doc Document) (tasks, done, pages int) {
	if doc.ParsedPDF == nil {
		return 0, 0, 0
	}
	seen := make(map[int]struct{})
	for _, task := range doc.ParsedPDF.Tasks {
		if task.Kind != "VLM" {
			continue
		}
		tasks++
		if task.State == "SUCCEEDED" {
			done++
		}
		for _, page := range task.Pages {
			if page > 0 {
				seen[page] = struct{}{}
			}
		}
	}
	return tasks, done, len(seen)
}

type pdfGapWriter func(GapKind, string, string)

// recordPDFFieldGaps 用途 将候选冲突和未决状态定位到有效原文。
// 参数 doc 为当前材料，locations 记录出处，add 为限量登记函数。
// 返回值 无。
func recordPDFFieldGaps(doc Document, locations map[string]string, add pdfGapWriter) {
	for _, r := range doc.ParsedPDF.Records {
		if locations[r.Scope] == "" {
			continue
		}
		locations[r.ID] = locations[r.Scope]
		for _, f := range r.Fields {
			loc := locations[r.Scope]
			if len(f.Reading.Evidence) > 0 && locations[f.Reading.Evidence[0].Block] != "" {
				loc = locations[f.Reading.Evidence[0].Block]
			}
			switch {
			case f.Reading.State == "CONFLICT":
				add(GapKindFieldUnverified, loc, "同一字段的识别读数冲突，请核对原件")
			case f.Reading.State == "UNRESOLVED" || f.Option != nil && f.Option.Selected == "UNKNOWN":
				add(GapKindFieldUnverified, loc, "字段或勾选状态未确认")
			}
		}
	}
	for _, l := range doc.Lines {
		if l.PDFUncertain {
			add(GapKindFieldUnverified, l.Location, "该原文块归属或读数未确认")
		}
	}
}

// recordPDFTaskGaps 用途 区分未授权、未运行和识别失败。
// 参数 doc 为当前材料，locations 关联本件页号，add 为限量登记函数。
// 返回值 无。
func recordPDFTaskGaps(doc Document, locations map[string]string, add pdfGapWriter) {
	for _, t := range doc.ParsedPDF.Tasks {
		for _, page := range t.Pages {
			if loc := locations["page:"+strconv.Itoa(page)]; loc != "" {
				locations[t.ID] = loc
				break
			}
		}
		if t.State != "SUCCEEDED" && (doc.ScopeID == "" || locations[t.ID] != "") {
			kind, reason := GapKindExecutionFailed, "解析任务执行失败"
			if t.State == "NOT_RUN" {
				kind, reason = GapKindFieldUnverified, "解析任务未执行"
			}
			if t.Kind == "VLM" {
				kind = GapKindVisualUnverified
			}
			add(kind, locations[t.ID], reason+"，请核对识别权限和作业状态")
		}
	}
}

// recordPDFSourceGaps 用途 将上游原因转为受控说明，避免将自由文本作为审核结论。
// 参数 doc 为当前材料，locations 定位出处，open 标记已有提示的范围，add 为限量登记函数。
// 返回值 无。
func recordPDFSourceGaps(doc Document, locations map[string]string, open map[string]bool, add pdfGapWriter) {
	for _, g := range doc.ParsedPDF.Gaps {
		loc := locations[g.Target]
		if loc == "" && doc.ScopeID != "" {
			continue
		}
		if loc == "" {
			loc = "PDF 解析"
		}
		if g.Reason == "UNCOVERED" && open[g.Target] {
			continue
		}
		kind, reason := GapKindFieldUnverified, "该处识别证据不足，请回查原件"
		switch g.Reason {
		case "DISAGREEMENT":
			reason = "同一字段的识别读数冲突，请核对原件"
		case "UNBOUND":
			reason = "原文块未能确认所属章节或对象"
		case "UNAUTHORIZED":
			reason = "该处识别未获得相应授权"
		case "EXECUTION":
			kind, reason = GapKindExecutionFailed, "该处识别执行未完成"
		}
		add(kind, loc, reason)
	}
}

// guardPDFMissing 用途 防止将开放识别范围中未观测的内容作为确定缺项发布。
// 参数 receipt 是单个待合并检查点，docs 是该检查点实际引用的原件集合。
// 返回值 无，缺乏完整性依据时保留出处并转为待核，独立原件的实证结论不受影响。
func guardPDFMissing(receipt *semanticReceipt, docs []Document) {
	result := &receipt.result
	if result.Status != "fail" {
		return
	}
	for _, finding := range result.findings {
		if finding.FindingType != "missing" {
			continue
		}
		refs := finding.Evidence
		if len(refs) == 0 {
			refs = result.Evidence
		}
		for _, doc := range docs {
			if doc.ParsedPDF == nil || completePDFRange(doc) {
				continue
			}
			if len(refs) > 0 && !slices.ContainsFunc(refs, func(ref Evidence) bool { return ref.materialKey() == doc.materialKey() }) {
				continue
			}
			*result = Result{RuleID: result.RuleID, CheckKeys: result.CheckKeys, Status: "manual", Evidence: refs,
				Message: "PDF 识别范围不完整，请核对原件后确认该项是否缺失"}
			return
		}
	}
}

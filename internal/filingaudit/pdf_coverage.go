package filingaudit

import (
	"slices"
	"strconv"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/dbfpclient"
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
			coverage.addPDFScopeGap(GapKindUnreadable, doc, "PDF 解析", doc.UnreadableReason)
			continue
		}
		receipt := doc.PDFReceipt
		status := v1.PDFParseStatus{AttachmentID: doc.AttachmentID, MemberID: doc.PDFMemberID, ScopeID: doc.ScopeID,
			InitialJob: doc.PDFInitialJob, Job: receipt.Job, Status: "failed"}
		if receipt.Rejected {
			status.Status, status.Code = "rejected", "ZERO_CHECKBOX"
			status.Page, status.Quote = receipt.Page, evidenceQuote(receipt.Quote)
			coverage.recordGap(CoverageGap{Kind: GapKindUnreadable, AttachmentID: doc.AttachmentID,
				FileName: doc.FileName, ScopeID: doc.ScopeID, Location: pdfEvidenceLocation(receipt.Page),
				Reason: doc.UnreadableReason, ReviewKind: "material"})
		} else {
			coverage.addPDFScopeGap(GapKindExecutionFailed, doc, "PDF 解析", doc.UnreadableReason)
		}
		coverage.PDFParses = append(coverage.PDFParses, status)
	}
}

// completePDFRange 用途 只允许范围完整且无未决证据的 PDF 参与总量、缺失和唯一性判断。
// 参数 doc 为本次审核的单个原件范围。
// 返回值 已完整识别且页面、各章和读数均可用时为真。
func completePDFRange(doc Document) bool {
	d := doc.ParsedPDF
	if d == nil || doc.UnreadableReason != "" || d.Coverage != "CLOSED" || len(doc.Lines) == 0 ||
		slices.ContainsFunc(doc.ParseGaps, func(gap CoverageGap) bool { return gap.Kind == GapKindExecutionFailed }) {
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
	for _, record := range d.Records {
		if slices.ContainsFunc(record.Fields, pdfUncertainField) {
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

// addPDFScopeGap 用途 独立登记解析器未完成的范围，避免进入业务补正。
// 参数 kind 为缺口类别，doc 为原件，location 为位置，reason 为受控说明。
// 返回值 无，保留每份材料的真实覆盖状态。
func (coverage *Coverage) addPDFScopeGap(kind GapKind, doc Document, location, reason string) {
	coverage.recordGap(CoverageGap{Kind: kind, AttachmentID: doc.AttachmentID, FileName: doc.FileName,
		ScopeID: doc.ScopeID, Location: location, Reason: reason, ReviewKind: "technical", ScopeOnly: true})
}

// recordPDFCoverage 用途 复用块级证据，避免把单个空白值或图块判断为整页扫描缺口。
// 参数 doc 为经范围隔离的 PDF 原件。
// 返回值 无，只登记本范围内的缺口。
func (coverage *Coverage) recordPDFCoverage(doc Document) {
	d := doc.ParsedPDF
	if d == nil {
		return
	}
	// 首版、终审和无可审正文的停止回执共用一次登记。
	for _, gap := range doc.ParseGaps {
		coverage.addPDFScopeGap(gap.Kind, doc, gap.Location, gap.Reason)
	}
	if r := doc.PDFReceipt; r != nil {
		visualTasks, visualDone, visualPages := pdfVisualTaskCounts(doc)
		coverage.PDFParses = append(coverage.PDFParses, v1.PDFParseStatus{AttachmentID: doc.AttachmentID,
			MemberID: doc.PDFMemberID, ScopeID: doc.ScopeID, InitialJob: doc.PDFInitialJob, Job: r.Job,
			Version: d.Version, Status: "parsed", Coverage: d.Coverage, Incomplete: !completePDFRange(doc),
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
			coverage.addPDFScopeGap(kind, doc, location, reason)
		} else if len(coverage.Gaps)-before == 128 {
			coverage.addPDFScopeGap(GapKindFieldUnverified, doc, "PDF 解析", "其余未核实项目请按原件与解析作业复核")
		}
	}
	if d.Coverage != "CLOSED" {
		add(GapKindFieldUnverified, "PDF 解析", "原件仅部分识别，未覆盖的内容不能据此判断缺失或总量")
	}
	handled := make(map[pdfGapCause]bool)
	// 优先给出可排障的失败及具体栏位，再列页面和章节概况。
	recordPDFTaskGaps(doc, locations, handled, add)
	recordPDFFieldGaps(doc, locations, handled, add)
	for _, page := range d.Pages {
		loc := pdfEvidenceLocation(page.Page)
		if page.Coverage == "OPEN" && (doc.ScopeID == "" || locations["page:"+strconv.Itoa(page.Page)] != "") {
			handled[pdfGapCause{"page:" + strconv.Itoa(page.Page), "UNCOVERED"}] = true
			add(GapKindFieldUnverified, loc, "本页仅部分识别")
		}
	}

	for _, s := range d.Scopes {
		if loc := locations[s.ID]; loc != "" && (s.Coverage != "CLOSED" || s.Code == "UNKNOWN") {
			handled[pdfGapCause{s.ID, "UNCOVERED"}] = true
			add(GapKindFieldUnverified, loc, "章节或表格范围未完整确认")
		}
	}
	recordPDFSourceGaps(doc, locations, handled, add)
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

// pdfGapCause 只在同一件的当前范围内归并相同目标、相同原因的上游提示。
type pdfGapCause struct{ target, reason string }

// recordPDFFieldGaps 用途 将候选冲突和未决状态定位到有效原文，优先提示可识别的栏名。
// 参数 doc 为当前材料，locations 记录出处，handled 登记已解释的缺口，add 为限量登记函数。
// 返回值 无，相同原文块有具体字段提示时不再追加笼统提示。
func recordPDFFieldGaps(doc Document, locations map[string]string, handled map[pdfGapCause]bool, add pdfGapWriter) {
	explained := make(map[string]bool)
	for _, r := range doc.ParsedPDF.Records {
		if locations[r.Scope] == "" {
			continue
		}
		locations[r.ID] = locations[r.Scope]
		for _, f := range r.Fields {
			if !pdfUncertainField(f) {
				continue
			}
			loc := locations[r.Scope]
			cause, reason := "UNREADABLE", "读数或勾选状态未确认"
			if f.Reading.State == "CONFLICT" {
				cause, reason = "DISAGREEMENT", "识别读数冲突"
			}
			handled[pdfGapCause{r.ID, cause}] = true
			for _, anchor := range f.Reading.Evidence {
				if locations[anchor.Block] != "" {
					loc = locations[anchor.Block]
					explained[loc] = true
					handled[pdfGapCause{anchor.Block, cause}] = true
					break
				}
			}
			label := pdfGapFieldLabel(&r, &f)
			add(GapKindFieldUnverified, loc, label+reason+"，请核对原件")
		}
	}
	for _, l := range doc.Lines {
		if l.PDFUncertain && !explained[l.Location] {
			handled[pdfGapCause{l.PDFBlockID, "UNREADABLE"}] = true
			add(GapKindFieldUnverified, l.Location, "该原文块归属或读数未确认")
		}
	}
}

// recordPDFTaskGaps 用途 区分授权、未运行和服务失败，不将失败任务转为材料问题。
// 参数 doc 为当前材料，locations 关联页号，handled 记录任务原因，add 为限量登记函数。
// 返回值 无，保留每种任务的实际状态和复核方向。
func recordPDFTaskGaps(doc Document, locations map[string]string, handled map[pdfGapCause]bool, add pdfGapWriter) {
	denied := map[string]bool{}
	for _, gap := range doc.ParsedPDF.Gaps {
		if gap.Reason == "UNAUTHORIZED" {
			denied[gap.Target] = true
		}
	}
	for _, t := range doc.ParsedPDF.Tasks {
		for _, page := range t.Pages {
			if loc := locations["page:"+strconv.Itoa(page)]; loc != "" {
				locations[t.ID] = loc
				break
			}
		}
		if t.State == "SUCCEEDED" || doc.ScopeID != "" && locations[t.ID] == "" {
			continue
		}
		kind, reason := pdfTaskFailure(t, denied[t.ID])
		handled[pdfGapCause{t.ID, "EXECUTION"}] = true
		if denied[t.ID] && t.State == "NOT_RUN" {
			handled[pdfGapCause{t.ID, "UNAUTHORIZED"}] = true
		}
		add(kind, locations[t.ID], reason)
	}
}

// pdfTaskFailure 用途 按任务类型和上游明确给出的授权状态选择排障说明。
// 参数 task 为未完成的取证任务，denied 表示已收到本任务的未授权缺口。
// 返回值 公开的缺口分类及受控说明，不返回服务端原始错误。
func pdfTaskFailure(task dbfpclient.Task, denied bool) (GapKind, string) {
	name := "解析"
	kind := GapKindFieldUnverified
	switch task.Kind {
	case "OCR":
		name = "OCR 文字识别"
	case "VLM":
		name, kind = "视觉识别", GapKindVisualUnverified
	}
	if task.State != "NOT_RUN" {
		return GapKindExecutionFailed, name + "任务执行失败，请核对解析作业状态"
	}
	if denied {
		return kind, name + "未获授权，请核对本办件授权范围"
	}
	return kind, name + "任务未执行，请核对解析作业状态"
}

// recordPDFSourceGaps 用途 将尚未解释的上游原因转为受控说明。
// 参数 doc 为当前材料，locations 定位出处，handled 为同件已处理的原因，add 为限量登记函数。
// 返回值 无，不用自由文本构造审核结论。
func recordPDFSourceGaps(doc Document, locations map[string]string, handled map[pdfGapCause]bool, add pdfGapWriter) {
	for _, g := range doc.ParsedPDF.Gaps {
		loc := locations[g.Target]
		if loc == "" && doc.ScopeID != "" {
			continue
		}
		if loc == "" {
			loc = "PDF 解析"
		}
		if handled[pdfGapCause{g.Target, g.Reason}] {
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
	var changed bool
	for i, finding := range result.findings {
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
			if !changed {
				result.findings = slices.Clone(result.findings)
				changed = true
			}
			result.findings[i] = reviewFinding{Kind: "pending", Field: finding.Field, CheckKey: finding.CheckKey,
				Place: finding.Place, Source: finding.Source, AuditScope: finding.AuditScope, Evidence: refs,
				Text: "PDF 识别范围不完整，请核对原件后确认该项是否缺失"}
			break
		}
	}
	if changed {
		// 重新从每条实证生成摘要，不能让一个缺项覆盖同一检查点的其他原件。
		findings := result.findings
		result.Status, result.Message, result.findings = "manual", "", nil
		*result = applyGradeObligationFindings(*result, findings)
	}
}

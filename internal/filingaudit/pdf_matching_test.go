package filingaudit

import (
	"fmt"
	"strings"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

// TestProjectPDFMultiFieldBlockKeepsLabelsOnRebuild 用途 验证视觉修正触发同一块正文重建后，
// 每个栏位在原件中已有的栏名都保留，且表格投影与正文投影值一致。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFMultiFieldBlockKeepsLabelsOnRebuild(t *testing.T) {
	raw := func(text string) *string { return &text }
	evidence := func(quote string) []dbfpclient.Anchor {
		return []dbfpclient.Anchor{{Block: "b", Origin: "PDF_TEXT", Quote: quote}}
	}
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "s", Code: "F2"}},
		Pages:  []dbfpclient.Page{{Page: 1, Blocks: []string{"b"}}},
		Blocks: []dbfpclient.Block{{ID: "b", Scope: "s", Type: "TEXT", Use: "CONTENT",
			Text: "源站IP地址范围 1.1.1.1 域名 example.com"}},
		Records: []dbfpclient.Record{{ID: "r", Scope: "s", Group: "F2.06", Fields: []dbfpclient.Field{
			{Key: "sourceIp", Reading: dbfpclient.Reading{State: "OK", Raw: raw("1.1.1.1"), Evidence: evidence("1.1.1.1")}},
			{Key: "domain", Reading: dbfpclient.Reading{State: "OK", Raw: raw("example.org"), Evidence: evidence("example.org")}},
		}}},
	}
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a"}, parsed)
	line := doc.Lines[0]
	if !strings.Contains(line.Text, "源站IP地址范围 1.1.1.1") || !strings.Contains(line.Text, "域名 example.org") ||
		strings.Contains(line.Text, "example.com") {
		t.Fatalf("重建正文丢失后续栏名或视觉修正值: %q", line.Text)
	}
	if line.FormRow == nil || len(line.FormRow.Cells) != 4 {
		t.Fatalf("表格投影未拆出独立栏位: %+v", line.FormRow)
	}
	if line.FormRow.Cells[2].Text != "域名" || line.FormRow.Cells[3].Text != "example.org" {
		t.Fatalf("表格投影的栏名或值不一致: %+v", line.FormRow.Cells)
	}
}

// TestComparableFoldsFullWidthASCII 用途 防止共享比较键再次漏掉全角 ASCII 字母。
// 参数 t 为测试上下文。
// 返回值 无。
func TestComparableFoldsFullWidthASCII(t *testing.T) {
	for _, pair := range [][2]string{{"ＩａａＳ", "IaaS"}, {"ＷＡＦ", "WAF"}, {"ＡＢＣ－０１", "abc01"}} {
		if comparable(pair[0]) != comparable(pair[1]) {
			t.Errorf("全角 ASCII 未归一: %q -> %q, %q -> %q",
				pair[0], comparable(pair[0]), pair[1], comparable(pair[1]))
		}
	}
}

// TestProjectPDFOptionSyncKeepsChecklistSeparators 用途 验证勾选状态同步不重建整句，
// “附件名称”等非字段原文和原勾选顺序保留，避免表三状态栏误判为无法确认。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFOptionSyncKeepsChecklistSeparators(t *testing.T) {
	raw := func(text string) *string { return &text }
	original := "☑有 ☐无 附件名称 定级报告.pdf"
	evidence := []dbfpclient.Anchor{{Block: "value", Origin: "VLM", Task: "v", Quote: "☑有"}}
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "s", Code: "F3"}},
		Pages:  []dbfpclient.Page{{Page: 1, Blocks: []string{"value"}}},
		Blocks: []dbfpclient.Block{{ID: "value", Scope: "s", Type: "CELL", Use: "CONTENT", Text: original,
			Cell: &dbfpclient.Cell{Table: "t", Row: 1, Column: 2, Role: "VALUE"}}},
		Records: []dbfpclient.Record{{ID: "r", Scope: "s", Group: "F3.05", Fields: []dbfpclient.Field{
			{Key: "choice", Option: &dbfpclient.Option{Label: "有", Selected: "YES"},
				Reading: dbfpclient.Reading{State: "OK", Raw: raw("☑"), Evidence: evidence}},
			{Key: "choice", Option: &dbfpclient.Option{Label: "无", Selected: "NO"},
				Reading: dbfpclient.Reading{State: "OK", Raw: raw("☐"), Evidence: []dbfpclient.Anchor{{Block: "value", Origin: "VLM", Task: "v", Quote: "☐无"}}}},
			{Key: "attachment", Reading: dbfpclient.Reading{State: "OK", Raw: raw("定级报告.pdf"),
				Evidence: []dbfpclient.Anchor{{Block: "value", Origin: "VLM", Task: "v", Quote: original}}}},
		}}},
		Tasks: []dbfpclient.Task{{ID: "v", Kind: "VLM", State: "SUCCEEDED", Pages: []int{1}, Revision: "test"}},
	}
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "备案表.pdf"}, parsed)
	line := doc.Lines[0]
	if line.Text != "☑有 □无 附件名称 定级报告.pdf" {
		t.Fatalf("勾选同步丢失非字段原文或改写顺序: %q", line.Text)
	}
	if line.FormRow == nil || len(line.FormRow.Cells) == 0 || !strings.Contains(line.FormRow.Cells[0].Text, "附件名称") {
		t.Fatalf("表格投影未保留附件名称栏: %+v", line.FormRow)
	}
}

// TestProjectPDFContinuationRowKeepsCountBlock 用途 验证合并标签栏的 PDF 续行不插造首栏标签，
// 表一 14/15 的分级数量仍归入同一数量块。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFContinuationRowKeepsCountBlock(t *testing.T) {
	raw := func(text string) *string { return &text }
	read := func(block, quote string) dbfpclient.Reading {
		return dbfpclient.Reading{State: "OK", Raw: raw(quote), Evidence: []dbfpclient.Anchor{{Block: block, Origin: "PDF_TEXT", Quote: quote}}}
	}
	cell := func(id, text string, row, column int, role string) dbfpclient.Block {
		return dbfpclient.Block{ID: id, Scope: "s", Type: "CELL", Use: "CONTENT", Text: text,
			Cell: &dbfpclient.Cell{Table: "t", Row: row, Column: column, Role: role}}
	}
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "s", Code: "F1"}},
		Pages:  []dbfpclient.Page{{Page: 1, Blocks: []string{"label", "total", "l2", "c2", "l4", "c4"}}},
		Blocks: []dbfpclient.Block{
			cell("label", "14本次备案的定级对象数量", 2, 1, "OTHER"),
			cell("total", "1个", 2, 2, "VALUE"),
			cell("l2", "第二级定级对象数", 2, 3, "VALUE"),
			cell("c2", "1个", 2, 4, "VALUE"),
			cell("l4", "第四级定级对象数", 3, 3, "VALUE"),
			cell("c4", "0个", 3, 4, "VALUE"),
		},
		Records: []dbfpclient.Record{{ID: "r", Scope: "s", Group: "F1.14", Fields: []dbfpclient.Field{
			{Key: "total", Reading: read("total", "1个")},
			{Key: "level", Reading: read("l2", "第二级定级对象数")},
			{Key: "count", Reading: read("c2", "1个")},
			{Key: "level", Reading: read("l4", "第四级定级对象数")},
			{Key: "count", Reading: read("c4", "0个")},
		}}},
	}
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "备案表.pdf"}, parsed)
	blocks := filingCountBlocks(doc)
	if len(blocks) != 1 || len(blocks[0].cells) != 6 {
		t.Fatalf("续行被拆成独立数量块: %+v", blocks)
	}
	if blocks[0].cells[4].Text != "第四级定级对象数" || blocks[0].cells[5].Text != "0个" {
		t.Fatalf("续行分级数量归属错误: %+v", blocks[0].cells)
	}
}

// TestPDFUnitSelectionIgnoresUnrelatedOpenRange 用途 验证其他页或 scope 的缺口不再让
// 已完整可读的单位类型勾选被判待核。
// 参数 t 为测试上下文。
// 返回值 无。
func TestPDFUnitSelectionIgnoresUnrelatedOpenRange(t *testing.T) {
	raw := func(text string) *string { return &text }
	option := func(label, quote string, selected bool, number string) dbfpclient.Field {
		state := "NO"
		if selected {
			state = "YES"
		}
		return dbfpclient.Field{Key: "choice", Option: &dbfpclient.Option{Label: label, Number: &number, Selected: state},
			Reading: dbfpclient.Reading{State: "OK", Raw: raw("☑"),
				Evidence: []dbfpclient.Anchor{{Block: "choices", Origin: "PDF_TEXT", Quote: quote}}}}
	}
	parsed := &dbfpclient.Document{
		Coverage: "OPEN",
		Scopes:   []dbfpclient.Scope{{ID: "s", Code: "F1", Coverage: "OPEN"}},
		Pages:    []dbfpclient.Page{{Page: 1, Blocks: []string{"title", "choices"}, Coverage: "OPEN"}},
		Blocks: []dbfpclient.Block{
			{ID: "title", Scope: "s", Type: "CELL", Use: "CONTENT", Text: "12单位类型",
				Cell: &dbfpclient.Cell{Table: "t", Row: 1, Column: 1, Role: "LABEL"}},
			{ID: "choices", Scope: "s", Type: "CELL", Use: "CONTENT", Text: "☐1党委机关 ☑2政府机关 ☐3事业单位 ☐4企业 ☐9其他",
				Cell: &dbfpclient.Cell{Table: "t", Row: 1, Column: 2, Role: "VALUE"}},
		},
		Records: []dbfpclient.Record{{ID: "r", Scope: "s", Group: "F1.12", Fields: []dbfpclient.Field{
			option("1党委机关", "☐1党委机关", false, "1"),
			option("2政府机关", "☑2政府机关", true, "2"),
			option("3事业单位", "☐3事业单位", false, "3"),
			option("4企业", "☐4企业", false, "4"),
			option("9其他", "☐9其他", false, "9"),
		}}},
		Gaps: []dbfpclient.Gap{
			{Target: "s", Reason: "UNCOVERED", Detail: "模板字段未投影"},
			{Target: "page:1", Reason: "AMBIGUOUS", Detail: "其他区域未确认"},
		},
	}
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "备案表.pdf"}, parsed)
	table := filingSubcheckTables(doc, 1)[0]
	row := readUnitSelectionRow(doc, table, unitTypeSelection)
	if !row.complete || len(row.marks) != 1 || row.marks[0].Quote != "☑2政府机关" {
		t.Fatalf("单位类型勾选仍被无关缺口阻断: %+v", row)
	}
	if check := unitSelectionSubcheck(doc, row); check.Status != "checked" {
		t.Fatalf("单位类型勾选应为已核，实际 %s: %s", check.Status, check.Message)
	}
}

// pdfOpenMatrixSample 用途 构造含九格和无关章节缺口的 PDF 矩阵。
// 参数 无。
// 返回值 每次新建的解析回包，允许用例独立修改读数。
func pdfOpenMatrixSample() *dbfpclient.Document {
	fill := func(block, raw string) *dbfpclient.Reading {
		return &dbfpclient.Reading{State: "OK", Raw: &raw,
			Evidence: []dbfpclient.Anchor{{Block: block, Origin: "PDF_TEXT", Quote: ""}}}
	}
	subjects := []string{"公民、法人和其他组织的合法权益", "社会秩序、公共利益", "国家安全或地区安全、国计民生"}
	degrees := []string{"一般损害", "严重损害", "特别严重损害"}
	levels := [][]string{{"第一级", "第二级", "第二级"}, {"第二级", "第三级", "第四级"}, {"第四级", "第五级", "第五级"}}
	blocks := make([]dbfpclient.Block, 0, 19)
	matrixBlocks := make([]string, 0, 15)
	add := func(id, text string, row, column int, role, rawFill string) {
		block := dbfpclient.Block{ID: id, Scope: "m", Type: "CELL", Use: "CONTENT", Text: text,
			Cell: &dbfpclient.Cell{Table: "matrix", Row: row, Column: column, Role: role}}
		if rawFill != "" {
			block.Cell.Fill = fill(id, rawFill)
		}
		blocks = append(blocks, block)
		matrixBlocks = append(matrixBlocks, id)
	}
	for column := range degrees {
		add(fmt.Sprintf("h%d", column), degrees[column], 1, column+2, "HEADER", "")
	}
	for row := range subjects {
		add(fmt.Sprintf("r%d", row), subjects[row], row+2, 1, "LABEL", "")
		for column := range degrees {
			rawFill := "NONE"
			if row == 0 && column == 1 {
				rawFill = "灰色"
			}
			add(fmt.Sprintf("v%d%d", row, column), levels[row][column], row+2, column+2, "VALUE", rawFill)
		}
	}
	other := dbfpclient.Block{ID: "other", Scope: "o", Type: "TEXT", Use: "CONTENT", Text: "其他章节"}
	blocks = append(blocks, other)
	return &dbfpclient.Document{
		Coverage: "OPEN",
		Pages: []dbfpclient.Page{{Page: 1, Blocks: matrixBlocks, Coverage: "OPEN"},
			{Page: 2, Blocks: []string{"other"}, Coverage: "OPEN"}},
		Scopes: []dbfpclient.Scope{{ID: "m", Code: "R09", Coverage: "OPEN"}, {ID: "o", Code: "R14", Coverage: "OPEN"}},
		Blocks: blocks,
		Gaps:   []dbfpclient.Gap{{Target: "o", Reason: "UNCOVERED", Detail: "无关范围未闭合"}, {Target: "page:2", Reason: "AMBIGUOUS", Detail: "无关页面"}},
	}
}

// TestPDFLocalMatrixEvidence 用途 确认无关缺口不掩盖报告正文与灰格的矛盾，局部缺口仍阻止定论。
// 参数 t 为合成定级报告的测试上下文。
// 返回值 无，丢失可确认矛盾或将不完整矩阵用于判错时失败。
func TestPDFLocalMatrixEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*dbfpclient.Document)
	}{
		{"无关章节开放", nil},
		{"未提供非选中格底纹", func(d *dbfpclient.Document) { d.Blocks[4].Cell.Fill = nil }},
		{"交叉格有冲突", func(d *dbfpclient.Document) {
			d.Gaps = append(d.Gaps, dbfpclient.Gap{Target: "v00", Reason: "DISAGREEMENT"})
		}},
		{"重复坐标不能凑足九格", func(d *dbfpclient.Document) {
			d.Blocks[4].Cell.Column = 3
		}},
		{"缺口指向矩阵记录", func(d *dbfpclient.Document) {
			d.Records = []dbfpclient.Record{{ID: "grid", Scope: "m", Group: "R09.matrix"}}
			d.Gaps = append(d.Gaps, dbfpclient.Gap{Target: "grid", Reason: "AMBIGUOUS"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed := pdfOpenMatrixSample()
			if tc.change != nil {
				tc.change(parsed)
			}
			doc := ProjectPDF(Document{Kind: report, AttachmentID: "r", FileName: "报告.pdf"}, parsed)
			var out evaluation
			checkMatrixSelection(&out, doc, 1, 1, 1, "正文选择社会秩序、公共利益")
			if tc.change == nil {
				if len(out.Failed) != 1 || !strings.Contains(out.Failed[0], "正文论证不一致") ||
					len(out.Evidence) == 0 || out.Evidence[0].PDFAnchor.Page != 1 {
					t.Fatalf("应保留有原件位置的错标结论 %+v", out)
				}
				return
			}
			if pdfMatrixComplete(doc, 1) || len(out.Failed) != 0 || len(out.Manual) == 0 {
				t.Fatalf("有缺口的矩阵必须待核 %+v", out)
			}
		})
	}
}

// TestPDFMatrixIgnoresUnrelatedOpenRange 用途 验证无关页或 scope 为 OPEN 时，
// 已识别且底纹完整的报告矩阵仍可参与表三对拍。
// 参数 t 为测试上下文。
// 返回值 无。
func TestPDFMatrixIgnoresUnrelatedOpenRange(t *testing.T) {
	left, _ := matrixAlignmentDocuments("☑对公民、法人和其他组织的合法权益造成严重损害", "☑第二级", "☑第二级")
	parsed := pdfOpenMatrixSample()
	right := ProjectPDF(Document{Kind: report, AttachmentID: "r", FileName: "报告.pdf"}, parsed)
	if !pdfMatrixComplete(right, 1) {
		t.Fatal("已完整识别的 R09 矩阵被无关缺口判为不完整")
	}
	check := plannedProtectionMatrixPairs(left, right, "合成对象")[0]
	if check.Status != "checked" {
		t.Fatalf("矩阵对拍应正常执行，实际 %s: %s", check.Status, check.Message)
	}
	// 任一矩阵值格等级未决或底纹未确认时，矩阵仍必须保持待核。
	for i := range parsed.Blocks {
		if parsed.Blocks[i].ID == "v01" {
			parsed.Blocks[i].Cell.Fill.State = "UNRESOLVED"
			parsed.Blocks[i].Cell.Fill.Raw = nil
			break
		}
	}
	parsed.Gaps = append(parsed.Gaps, dbfpclient.Gap{Target: "v01", Reason: "UNREADABLE", Detail: "底纹不可确认"})
	right = ProjectPDF(Document{Kind: report, AttachmentID: "r", FileName: "报告.pdf"}, parsed)
	if pdfMatrixComplete(right, 1) {
		t.Fatal("底纹未决的矩阵被误判为完整")
	}
	if check := plannedProtectionMatrixPairs(left, right, "合成对象")[0]; check.Status != "insufficient_evidence" {
		t.Fatalf("底纹未决时矩阵对拍必须待核，实际 %s: %s", check.Status, check.Message)
	}
}

// TestGrayMatrixFillAcceptsParserValues 用途 验证解析服务返回的 GRAY 与十六进制灰度被识别为选中底纹。
// 参数 t 为测试上下文。
// 返回值 无。
func TestGrayMatrixFillAcceptsParserValues(t *testing.T) {
	for _, fill := range []string{"灰色", "GRAY", "gray", "D9D9D9", "#d9d9d9"} {
		if !grayMatrixFill(fill) {
			t.Errorf("底纹 %q 应识别为灰色选中", fill)
		}
	}
	for _, fill := range []string{"", "NONE", "FFFFFF", "#ffffff"} {
		if grayMatrixFill(fill) {
			t.Errorf("底纹 %q 不应识别为灰色选中", fill)
		}
	}
}

// TestPDFProtectionPartCountsSameRowLabelOnce 用途 验证 PDF 同一行出现两个等价等级栏名时，
// 不会把分项标签计为重复，实勾仍可进入跨材料矩阵核对。
// 参数 t 为测试上下文。
// 返回值 无。
func TestPDFProtectionPartCountsSameRowLabelOnce(t *testing.T) {
	const value = "☑对公民、法人和其他组织的合法权益造成严重损害 ☑第二级"
	line := Line{Location: "第 1 页 · 原文块 1", Text: value, PDFBlockID: "b", PDFScope: "s",
		PDFAnchor: PDFEvidenceAnchor{Page: 1}, Structure: &wordLocation{Table: 1, Row: 1, Column: 1}}
	line.FormRow = &filingFormRow{Table: 3, Cells: []filingFormCell{
		{Text: "业务信息安全保护等级", Line: 0, End: 1, Location: line.Location},
		{Text: "01确定业务信息安全保护等级", Line: 0, End: 1, Location: line.Location},
		{Text: value, Line: 0, End: 1, Location: line.Location},
	}}
	doc := Document{Kind: form, AttachmentID: "a", FileName: "备案表.pdf", Lines: []Line{line},
		ParsedPDF: &dbfpclient.Document{}}
	tables := filingSubcheckTables(doc, 3)
	if len(tables) != 1 {
		t.Fatal("未定位到表三")
	}
	parts := filingTableProtectionParts(doc, tables[0])
	if parts[0].labelsRead != 1 || len(parts[0].marks) != 1 || len(parts[0].impacts) != 1 {
		t.Fatalf("同一行等价栏名被重复计数或实勾丢失: %+v", parts[0])
	}
}

// TestPDFHeadingOnlyUnknownScopeIgnored 用途 验证只含标题的 UNKNOWN scope 不再阻断整件完整性，
// 但含正文块的 UNKNOWN scope 仍然阻断。
// 参数 t 为测试上下文。
// 返回值 无。
func TestPDFHeadingOnlyUnknownScopeIgnored(t *testing.T) {
	newDoc := func(contentBlockType string) Document {
		return Document{
			ParsedPDF: &dbfpclient.Document{
				Coverage: "CLOSED",
				Scopes: []dbfpclient.Scope{
					{ID: "r", Code: "R14", Coverage: "CLOSED"},
					{ID: "u", Code: "UNKNOWN", Coverage: "CLOSED"},
				},
				Pages: []dbfpclient.Page{{Page: 1, Coverage: "CLOSED", Blocks: []string{"h", "b"}}},
				Blocks: []dbfpclient.Block{
					{ID: "h", Scope: "u", Type: "HEADING", Use: "CONTENT", Text: "未归类标题"},
					{ID: "b", Scope: "r", Type: contentBlockType, Use: "CONTENT", Text: "正文"},
				},
				Gaps: []dbfpclient.Gap{{Target: "u", Reason: "UNBOUND", Detail: "标题未归类"}},
			},
			Lines: []Line{{Location: "第 1 页", Text: "正文", PDFBlockID: "b", PDFAnchor: PDFEvidenceAnchor{Page: 1}}},
		}
	}
	if !completePDFRange(newDoc("TEXT")) {
		t.Fatal("只含标题的 UNKNOWN scope 不应阻断整件完整性")
	}
	doc := newDoc("TEXT")
	doc.ParsedPDF.Blocks[0].Type = "TEXT"
	if completePDFRange(doc) {
		t.Fatal("含正文的 UNKNOWN scope 必须阻断整件完整性")
	}
}

// TestPDFR14ConclusionRowsReconstructed 用途 验证解析器把结论表单元格都标成 OTHER 且缺少 R14.row 时，
// 审核器能从表头、列位置和值格补出等级行。
// 参数 t 为测试上下文。
// 返回值 无。
func TestPDFR14ConclusionRowsReconstructed(t *testing.T) {
	cell := func(id, text string, row, column int) dbfpclient.Block {
		return dbfpclient.Block{ID: id, Scope: "s", Type: "CELL", Use: "CONTENT", Text: text,
			Cell: &dbfpclient.Cell{Table: "t", Row: row, Column: column, Role: "OTHER"}}
	}
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "s", Code: "R14", Coverage: "OPEN"}},
		Pages: []dbfpclient.Page{{Page: 1, Coverage: "OPEN", Blocks: []string{
			"h1", "h2", "h3", "h4", "v1", "v2", "v3", "v4",
		}}},
		Blocks: []dbfpclient.Block{
			cell("h1", "定级对象名称", 1, 1), cell("h2", "安全保护等级", 1, 2),
			cell("h3", "业务信息安全保护等级", 1, 3), cell("h4", "系统服务安全保护等级", 1, 4),
			cell("v1", "测试系统", 2, 1), cell("v2", "第二级", 2, 2),
			cell("v3", "第二级", 2, 3), cell("v4", "第二级", 2, 4),
		},
	}
	doc := ProjectPDF(Document{Kind: report, AttachmentID: "r", FileName: "报告.pdf"}, parsed)
	for _, pair := range [][2]string{{"name", "测试系统"}, {"businessLevel", "第二级"}, {"serviceLevel", "第二级"}, {"finalLevel", "第二级"}} {
		values := pdfRecordValues(doc, "R14.row", pair[0])
		if len(values) != 1 || values[0].text != pair[1] {
			t.Fatalf("补出的 R14.row %s 错误: %+v", pair[0], values)
		}
	}
	if grades := pdfConclusionGrades(doc, doc.Lines); len(grades) != 3 {
		t.Fatalf("结论表等级未完整映射: %+v", grades)
	}
}

// TestPDFIndustrySelectionAcrossPages 用途 验证解析器把行业类别选项拆到两页记录时，
// 审核器仍按完整选项记录核对唯一实际勾选。
// 参数 t 为测试上下文。
// 返回值 无。
func TestPDFIndustrySelectionAcrossPages(t *testing.T) {
	read := func(block, quote string) dbfpclient.Reading {
		return dbfpclient.Reading{State: "OK", Raw: &quote,
			Evidence: []dbfpclient.Anchor{{Block: block, Origin: "PDF_TEXT", Quote: quote}}}
	}
	option := func(label, block, quote, selected string) dbfpclient.Field {
		return dbfpclient.Field{Key: "choice", Option: &dbfpclient.Option{Label: label, Selected: selected},
			Reading: read(block, quote)}
	}
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "s", Code: "F1", Coverage: "OPEN"}},
		Pages: []dbfpclient.Page{
			{Page: 1, Coverage: "OPEN", Blocks: []string{"p1"}},
			{Page: 2, Coverage: "OPEN", Blocks: []string{"p2"}},
		},
		Blocks: []dbfpclient.Block{
			{ID: "p1", Scope: "s", Type: "CELL", Use: "CONTENT", Text: "☐43教育 ☐44文旅",
				Cell: &dbfpclient.Cell{Table: "t1", Row: 1, Column: 2, Role: "VALUE"}},
			{ID: "p2", Scope: "s", Type: "CELL", Use: "CONTENT", Text: "☑49发展改革 ☐50科技",
				Cell: &dbfpclient.Cell{Table: "t2", Row: 1, Column: 2, Role: "VALUE"}},
		},
		Records: []dbfpclient.Record{
			{ID: "a", Scope: "s", Group: "F1.13", Fields: []dbfpclient.Field{
				option("43教育", "p1", "☐43教育", "NO"), option("44文旅", "p1", "☐44文旅", "NO"),
			}},
			{ID: "b", Scope: "s", Group: "F1.13", Fields: []dbfpclient.Field{
				option("49发展改革", "p2", "☑49发展改革", "YES"), option("50科技", "p2", "☐50科技", "NO"),
			}},
		},
	}
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "备案表.pdf"}, parsed)
	checks := planUnitSelectionSubchecks([]Document{doc})
	for _, check := range checks {
		if check.Key == "filing_industry_selection" {
			if check.Status != "checked" || len(check.Evidence) == 0 || check.Evidence[0].Quote != "☑49发展改革" {
				t.Fatalf("跨页行业勾选未正确合并: %+v", check)
			}
			return
		}
	}
	t.Fatalf("未生成行业类别回执: %+v", checks)
}

// TestPDFPartialMatrixNotCounted 用途 防止把未闭合矩阵的单个灰格当成唯一等级参与统计。
// 参数 t 为合成报告测试上下文。
// 返回值 无，片段影响等级统计或提前发布矩阵结论时失败。
func TestPDFPartialMatrixNotCounted(t *testing.T) {
	doc := ProjectPDF(Document{Kind: report, AttachmentID: "r", FileName: "报告.pdf"}, projectionSample(t, "report"))
	if tally := reportGradeFrequency(doc, reportProtection{}, 0); len(tally.positions) != 0 {
		t.Error("未闭合矩阵影响了报告内等级统计")
	}
	if issues := mathMatrixIssues([]Document{doc}); len(issues) > 0 {
		t.Fatalf("局部读数不能用于预判矩阵或重复报告未选中 %+v", issues)
	}
}

// TestPDFBoundCellsOnPartiallyBoundPage 用途 确认页内存在未归属内容时仍可核对已绑定的完整矩阵。
// 参数 t 为单页局部归属和格级归属的测试上下文。
// 返回值 无，页级提示覆盖可靠格子或误用未归属的矩阵格时失败。
func TestPDFBoundCellsOnPartiallyBoundPage(t *testing.T) {
	parsed := pdfOpenMatrixSample()
	parsed.Gaps = append(parsed.Gaps, dbfpclient.Gap{Target: "page:1", Reason: "UNBOUND"},
		dbfpclient.Gap{Target: "m", Reason: "UNBOUND"})
	for _, unbound := range []bool{false, true} {
		if unbound {
			parsed.Gaps = append(parsed.Gaps, dbfpclient.Gap{Target: "v01", Reason: "UNBOUND"})
		}
		doc := ProjectPDF(Document{Kind: report, FileName: "定级报告.pdf"}, parsed)
		if pdfMatrixComplete(doc, 1) == unbound || completePDFRange(doc) {
			t.Errorf("未区分矩阵格与页面归属，交叉格未归属=%v", unbound)
		}
	}
}

// TestPDFLocalMatrixFixedText 用途 核对一格底纹缺失时仍保留其他可定位格的模板文字差异。
// 参数 t 为合成矩阵的测试上下文。
// 返回值 无，独立文字错误丢失或未决底纹用于定论时失败。
func TestPDFLocalMatrixFixedText(t *testing.T) {
	parsed := pdfOpenMatrixSample()
	parsed.Blocks[4].Cell.Fill = nil
	parsed.Blocks[6].Text = "第五级"
	doc := ProjectPDF(Document{Kind: report, AttachmentID: "r", FileName: "报告.pdf"}, parsed)
	var out evaluation
	checkMatrixSelection(&out, doc, 1, 1, 1, "正文")
	if len(out.Manual) == 0 || len(out.Failed) != 1 || !strings.Contains(out.Failed[0], "固定文字") {
		t.Fatalf("应分别核对文字与底纹 %+v", out)
	}
}

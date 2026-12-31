package filingaudit

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

// projectionSample 用途 读取解析服务提供的合成回包，供本地审核规则直接核对。
// 参数 t 为测试上下文，name 为不带后缀的样例名。
// 返回值 独立的结构化文档，读取失败时终止当前测试。
func projectionSample(t *testing.T, name string) *dbfpclient.Document {
	t.Helper()
	data, err := os.ReadFile("../dbfpclient/testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var parsed dbfpclient.Document
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	return &parsed
}

// TestProjectPDFForm 用途 核对共享审核器区分实勾、未勾和空编号槽。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFForm(t *testing.T) {
	parsed := projectionSample(t, "form")
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "abc"}, parsed)
	if doc.ParsedPDF != parsed || len(doc.Lines) != 7 || doc.AttachmentID != "abc" {
		t.Fatal("解析证据或文档身份丢失")
	}
	numbers := filingNumberRows(doc)
	if len(numbers) != 1 || len(numbers[0]) != 4 {
		t.Fatalf("未保留编号槽位 %+v", numbers)
	}
	slots := numbers[0][1:]
	if slots[0].Text != "0" || slots[1].Text != "" || slots[2].Text != "8" ||
		len(collect([]Document{doc})[form]["object"]) != 0 {
		t.Fatalf("残号被当成完整读数 %+v", slots)
	}
	line := doc.Lines[1]
	if !strings.Contains(line.PDFRawText, "?第三级") ||
		!strings.Contains(line.Text, "□第二级 ☑第三级") {
		t.Fatalf("视觉勾选或原文错误 %+v", line)
	}
	levels := reportedLevelFields(doc)["level"]
	if len(levels) != 1 || levels[0].text != "3" || levels[0].source.Location != line.Location {
		t.Fatalf("表三原文等级错误 %+v", levels)
	}
}

// TestProjectPDFRepeatedSheets 用途 核对无格位的结构化记录按表六范围归属。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFRepeatedSheets(t *testing.T) {
	doc := ProjectPDF(Document{Kind: form}, projectionSample(t, "form"))
	tables := filingSubcheckTables(doc, 6)
	if len(tables) != 2 || len(filingFormCaptions(doc.Lines)) != 2 {
		t.Fatal("重复题签或表六被合并")
	}
	for i, name := range []string{"数据甲", "数据乙"} {
		cell, ok := findFilingConditionCell(tables[i], "数据名称")
		if !ok || cell.value.Text != name || doc.Lines[cell.value.Line].PDFAnchor.Page != i+1 {
			t.Fatalf("第 %d 张表六错位 %+v", i+1, cell)
		}
	}
	if _, ok := findFilingConditionCell(tables[0], "数据总量"); ok {
		t.Fatal("第一张表六借用第二张表六的总量")
	}
	volume, ok := findFilingConditionCell(tables[1], "数据总量")
	if !ok || volume.value.Text != "0.00 GB" || volume.value.Location != "第 2 页 · 原文块 7" {
		t.Fatalf("总量或页码错误 %+v", volume)
	}
}

// TestProjectPDFConflict 用途 防止竞争读数、图片或未决复选进入实填值。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFConflict(t *testing.T) {
	parsed := projectionSample(t, "conflict")
	parsed.Blocks[2].Text = "数据总量 6 GB"
	doc := ProjectPDF(Document{Kind: form}, parsed)
	if len(doc.Lines) != 3 || doc.Lines[1].Text != "" || !doc.Lines[2].PDFUncertain ||
		doc.Lines[2].Text != "" || doc.Lines[2].PDFRawText != "数据总量 6 GB" {
		t.Fatal("竞争读数或图片混入正文")
	}
	parsed = projectionSample(t, "form")
	parsed.Records[1].Fields[1].Option.Selected = "UNKNOWN"
	parsed.Blocks[1].Text = "03 定级对象安全保护等级 □第二级 ☑第三级"
	doc = ProjectPDF(Document{Kind: form}, parsed)
	if !doc.Lines[1].PDFUncertain || strings.Contains(doc.Lines[1].Text, "□第三级") ||
		len(reportedLevelFields(doc)["level"]) != 0 {
		t.Fatal("未知勾选被推测为已勾或未勾")
	}
}

// TestProjectPDFReport 用途 从真实行列标题定位稀疏等级矩阵并保留结论表物理位置。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFReport(t *testing.T) {
	doc := ProjectPDF(Document{Kind: report}, projectionSample(t, "report"))
	selection := readMatrixSelection(doc, 1)
	if len(selection.grades) != 1 || len(selection.rows) != 1 || len(selection.columns) != 0 {
		t.Fatalf("矩阵底纹错误 %+v", selection)
	}
	line := doc.Lines[selection.grades[0]]
	cell := line.Matrix
	if cell.X != 2 || cell.Y != 2 || cell.ActualText != "第三级" ||
		cell.DirectFill != "灰色" || line.PDFAnchor.Page != 2 {
		t.Fatalf("客体或损害程度定位错误 %+v", cell)
	}
	var out evaluation
	checkMatrixFixedText(&out, doc, 1, "表一")
	if len(out.Failed) != 0 {
		t.Fatalf("裁切后的矩阵被误判为模板错误 %+v", out)
	}
	name := doc.Lines[6]
	if name.PDFBlockID != "name" || name.PDFScope != "result" || name.Structure == nil ||
		name.Structure.Row != 2 || name.Structure.Column != 1 || name.PDFAnchor.Page != 3 ||
		name.Structure.Table == line.Structure.Table || name.Text != "示例系统" {
		t.Fatalf("结论表物理行列丢失 %+v", name)
	}
}

// TestProjectPDFRecordValues 用途 校验重名读数、引用越界、失败任务及占位值不会串入实际读数。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFRecordValues(t *testing.T) {
	parsed := projectionSample(t, "form")
	entries := pdfRecordValues(ProjectPDF(Document{Kind: form}, parsed), "F6.01", "name")
	if len(entries) != 2 || entries[0].text != "数据甲" || entries[1].text != "数据乙" ||
		entries[1].source.Location != "第 2 页 · 原文块 6" {
		t.Fatalf("同组记录被覆盖或证据错位 %+v", entries)
	}
	parsed.Records[3].Fields[0].Reading.Placeholder = true
	parsed.Records[5].Fields[0].Reading.Evidence[0].Block = "nameA"
	parsed.Tasks[0].State = "FAILED"
	doc := ProjectPDF(Document{Kind: form}, parsed)
	if len(pdfRecordValues(doc, "F6.01", "name")) != 0 || len(reportedLevelFields(doc)["level"]) != 0 {
		t.Fatal("跨范围引用、占位值或任务失败被认定为可靠实填")
	}
}

// TestProjectPDFPhysicalCells 用途 核对连续页同表、重复表、表头及合并格边界。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFPhysicalCells(t *testing.T) {
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "a", Code: "F6"}, {ID: "b", Code: "F6"}},
		Pages: []dbfpclient.Page{
			{Page: 1, Blocks: []string{"h", "label", "v"}},
			{Page: 2, Blocks: []string{"head", "carry", "more", "other", "note"}},
		},
		Blocks: []dbfpclient.Block{
			{ID: "h", Scope: "a", Type: "HEADING", Level: 1, Use: "CONTENT", Text: "甲类数据"},
			{ID: "v", Scope: "a", Type: "CELL", Use: "CONTENT", Text: "甲", Cell: &dbfpclient.Cell{
				Table: "t", Row: 1, Column: 3, Role: "VALUE"}},
			{ID: "label", Scope: "a", Type: "CELL", Use: "CONTENT", Text: "数据名称", Cell: &dbfpclient.Cell{
				Table: "t", Row: 1, Column: 1, RowSpan: 2, ColumnSpan: 2, Role: "LABEL"}},
			{ID: "head", Scope: "a", Type: "CELL", Use: "CONTENT", Text: "重复", Cell: &dbfpclient.Cell{
				Table: "t", Row: 1, Column: 1, Role: "REPEATED_HEADER"}},
			{ID: "carry", Scope: "a", Type: "CELL", Use: "CONTENT", Cell: &dbfpclient.Cell{
				Table: "t", Row: 2, Column: 1, ColumnSpan: 2, ContinuationOf: "label", Role: "LABEL"}},
			{ID: "more", Scope: "a", Type: "CELL", Use: "CONTENT", Text: "补充", Cell: &dbfpclient.Cell{
				Table: "t", Row: 2, Column: 3, Role: "VALUE"}},
			{ID: "other", Scope: "b", Type: "CELL", Use: "CONTENT", Text: "乙", Cell: &dbfpclient.Cell{
				Table: "t", Row: 1, Column: 1, Role: "VALUE"}},
			{ID: "note", Scope: "b", Type: "NOTE", Use: "CONTENT", Text: "示例数据"},
		},
	}
	doc := ProjectPDF(Document{Kind: form}, parsed)
	if len(doc.Lines) != 8 || doc.Lines[1].PDFBlockID != "label" ||
		doc.Lines[3].Text != "" || doc.Lines[7].Text != "" {
		t.Fatal("块顺序或实填范围错误")
	}
	first, carry, other := doc.Lines[1].Structure, doc.Lines[4].Structure, doc.Lines[6].Structure
	if first == nil || carry == nil || other == nil || first.ColumnSpan != 2 ||
		first.VerticalMerge != "restart" || carry.VerticalMerge != "continue" ||
		carry.Table != first.Table || first.Table == other.Table || first.Section != "甲类数据" ||
		other.Section != "" || len(filingSubcheckTables(doc, 6)) != 2 {
		t.Fatalf("表格或标题错位 %+v %+v %+v", first, carry, other)
	}
}

// TestProjectPDFMatrixEvidence 用途 核对非选中、未知底纹和其他表格证据不会生成选中项。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFMatrixEvidence(t *testing.T) {
	for _, state := range []string{"absent", "none", "unknown", "other", "cross", "header"} {
		parsed := projectionSample(t, "report")
		entry := parsed.Blocks[4].Cell
		switch state {
		case "absent":
			entry.Fill = nil
		case "none":
			*entry.Fill.Raw = "NONE"
		case "unknown":
			entry.Fill.State = "UNRESOLVED"
			entry.Fill.Raw = nil
		case "other":
			entry.Fill.Evidence[0].Block = "row"
		case "cross":
			entry.Headers = []string{"hname", "row"}
		case "header":
			parsed.Blocks[2].Cell.Table = "other"
		}
		doc := ProjectPDF(Document{Kind: report}, parsed)
		if len(readMatrixSelection(doc, 1).grades) != 0 {
			t.Fatalf("不可引用的底纹生成了选中格 %s", state)
		}
	}
}

// TestProjectPDFReportHeaders 用途 防止结论字段错误借用其他结果列或拆分范围外的列头。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFReportHeaders(t *testing.T) {
	parsed := projectionSample(t, "report")
	doc := ProjectPDF(Document{Kind: report}, parsed)
	items := pdfRecordValues(doc, "R14.row", "businessLevel")
	if len(items) != 1 || items[0].text != "第三级" || items[0].source.PDFAnchor.Page != 3 {
		t.Fatalf("结论栏目误读 %+v", items)
	}
	doc.Lines = doc.Lines[10:]
	if len(pdfRecordValues(doc, "R14.row", "businessLevel")) != 0 {
		t.Fatal("借用范围外标题")
	}
	parsed.Blocks[10].Cell.Headers = []string{"hfinalLevel"}
	doc = ProjectPDF(Document{Kind: report}, parsed)
	if len(pdfRecordValues(doc, "R14.row", "businessLevel")) != 0 {
		t.Fatal("跨列取值")
	}
	parsed.Blocks[10].Cell.Headers = []string{"hbusinessLevel"}
	parsed.Blocks[9].Text = "系统服务等级"
	doc = ProjectPDF(Document{Kind: report}, parsed)
	if len(pdfRecordValues(doc, "R14.row", "businessLevel")) != 0 {
		t.Fatal("列头语义与读数不一致")
	}
}

// TestProjectPDFDigits 用途 验证完整编号按槽号而非回包顺序读取，缺格时不拼接。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFDigits(t *testing.T) {
	parsed := projectionSample(t, "form")
	parsed.Blocks[0].Text = "编号格"
	var digits []dbfpclient.Field
	for _, slot := range []int{2, 1, 4, 3, 5} {
		raw := "08001"[slot-1 : slot]
		digits = append(digits, dbfpclient.Field{Key: "digit", Slot: slot, Reading: dbfpclient.Reading{
			State: "OK", Raw: &raw, Evidence: []dbfpclient.Anchor{
				{Block: "digits", Origin: "VLM", Task: "v", Quote: raw},
			},
		}})
	}
	parsed.Records[0].Fields = digits
	doc := ProjectPDF(Document{Kind: form}, parsed)
	values := collect([]Document{doc})[form]["object"]
	if len(values) != 1 || objectNumberDigits(values[0].text) != "08001" ||
		values[0].source.Location != doc.Lines[0].Location ||
		values[0].source.Quote != "0 8 0 0 1" {
		t.Fatalf("编号、引文或位置错误 %+v", values)
	}
	parsed.Records[0].Fields[3].Slot = 6
	doc = ProjectPDF(Document{Kind: form}, parsed)
	if len(collect([]Document{doc})[form]["object"]) != 0 {
		t.Fatal("槽号不连续时仍拼接编号")
	}
}

// TestProjectPDFUnitSelection 用途 验证表一实勾回执需要真实同一行的可核验值格。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFUnitSelection(t *testing.T) {
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "one", Code: "F1", Coverage: "CLOSED"}},
		Pages:  []dbfpclient.Page{{Page: 1, Blocks: []string{"title", "choices"}, Coverage: "CLOSED"}},
		Blocks: []dbfpclient.Block{
			{ID: "title", Scope: "one", Type: "CELL", Use: "CONTENT", Text: "12 单位类型",
				Cell: &dbfpclient.Cell{Table: "t", Row: 2, Column: 1, ColumnSpan: 2, Role: "LABEL"}},
			{ID: "choices", Scope: "one", Type: "CELL", Use: "CONTENT", Text: "□1党委机关 ☑2政府机关",
				Cell: &dbfpclient.Cell{Table: "t", Row: 2, Column: 3, Role: "VALUE"}},
		},
		Coverage: "CLOSED",
	}
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a"}, parsed)
	table := filingSubcheckTables(doc, 1)[0]
	row := readUnitSelectionRow(doc, table, unitTypeSelection)
	if !row.complete || len(row.marks) != 1 || row.marks[0].Quote != "☑2政府机关" ||
		row.marks[0].PDFAnchor.Page != 1 || row.marks[0].WordAnchor.Paragraph != 0 {
		t.Fatalf("表一证据错误 %+v", row)
	}
	doc.Lines[1].PDFUncertain = true
	if readUnitSelectionRow(doc, table, unitTypeSelection).complete {
		t.Fatal("未经证实的值格被认定可读")
	}
	doc.Lines[1].PDFUncertain = false
	doc.Lines[1].PDFScope = "two"
	if readUnitSelectionRow(doc, table, unitTypeSelection).complete {
		t.Fatal("跨范围值格被认定可读")
	}
	parsed.Scopes = append(parsed.Scopes, dbfpclient.Scope{ID: "cover", Code: "F0", Coverage: "CLOSED"})
	parsed.Pages[0].Blocks = []string{"cover-title", "title", "choices"}
	parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{
		ID: "cover-title", Scope: "cover", Type: "CELL", Use: "CONTENT", Text: "封面",
		Cell: &dbfpclient.Cell{Table: "cover", Row: 1, Column: 1, Role: "HEADER"},
	})
	doc = ProjectPDF(Document{Kind: form, AttachmentID: "a"}, parsed)
	table = filingSubcheckTables(doc, 1)[0]
	if !readUnitSelectionRow(doc, table, unitTypeSelection).complete {
		t.Fatal("封面表格导致单位类型物理位置错位")
	}
}

// TestProjectPDFMultiFieldBlock 用途 同一块中不同栏位的结构化值不得相互污染。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFMultiFieldBlock(t *testing.T) {
	parsed := projectionSample(t, "form")
	parsed.Blocks[5].Text = "数据乙 0.00 GB"
	parsed.Pages[1].Blocks = []string{"captionB", "nameB"}
	parsed.Blocks = parsed.Blocks[:6]
	for i := range parsed.Records[6].Fields {
		parsed.Records[6].Fields[i].Reading.Evidence[0].Block = "nameB"
	}
	doc := ProjectPDF(Document{Kind: form}, parsed)
	table := filingSubcheckTables(doc, 6)[1]
	name, ok := findFilingConditionCell(table, "数据名称")
	amount, read := findFilingConditionCell(table, "数据总量")
	if !ok || !read || name.value.Text != "数据乙" || amount.value.Text != "0.00 GB" ||
		name.value.Location != amount.value.Location {
		t.Fatalf("字段混淆 %+v %+v", name, amount)
	}
}

// TestProjectPDFImageAnnotation 用途 验证图内标注与表格说明不会作为正文业务值。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFImageAnnotation(t *testing.T) {
	parsed := projectionSample(t, "report")
	parsed.Pages[0].Blocks = append(parsed.Pages[0].Blocks, "annotation")
	parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{
		ID: "annotation", Scope: "diagram", Type: "TEXT", Use: "CONTENT", Text: "系统名称：图内标注", Parent: "fig",
	})
	doc := ProjectPDF(Document{Kind: report}, parsed)
	if doc.Lines[2].Text != "" || doc.Lines[2].PDFRawText != "系统名称：图内标注" {
		t.Fatal("图内标注进入正文或丢失原件")
	}
}

// TestProjectPDFMatrixScope 用途 避免把 R13 正文中普通三行三列表当成等级矩阵。
// 参数 t 为测试上下文。
// 返回值 无。
func TestProjectPDFMatrixScope(t *testing.T) {
	parsed := &dbfpclient.Document{
		Scopes: []dbfpclient.Scope{{ID: "scope", Code: "R13"}},
		Pages:  []dbfpclient.Page{{Page: 1, Blocks: []string{"a", "b", "c", "d", "e", "f", "g"}}},
	}
	for i, id := range parsed.Pages[0].Blocks {
		cell := &dbfpclient.Cell{Table: "table", Row: 1, Column: i + 2, Role: "HEADER"}
		if i >= 3 {
			cell.Row, cell.Column, cell.Role = i-1, 1, "LABEL"
		}
		if i == 6 {
			cell.Row, cell.Column, cell.Role = 2, 2, "VALUE"
		}
		parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{
			ID: id, Scope: "scope", Type: "CELL", Use: "CONTENT", Text: id, Cell: cell,
		})
	}
	doc := ProjectPDF(Document{Kind: report}, parsed)
	if doc.Lines[6].Matrix != nil {
		t.Fatal("普通表格被误认为等级矩阵")
	}
	parsed.Blocks[0].Text = "一般损害"
	parsed.Blocks[3].Text = "公民、法人和其他组织的合法权益"
	parsed.Blocks[6].Text = "第三级"
	doc = ProjectPDF(Document{Kind: report}, parsed)
	cell := doc.Lines[6].Matrix
	if cell == nil || cell.Table != 2 || cell.X != 1 || cell.Y != 1 || cell.ActualText != "第三级" {
		t.Fatalf("实体表格错误被整理掉 %+v", cell)
	}
}

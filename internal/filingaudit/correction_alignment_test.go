package filingaudit

import (
	"reflect"
	"strings"
	"testing"
)

// TestCorrectionAlignWord 用途 确认同一行多栏与勾选变化分别引用真实的原始值格。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignWord(t *testing.T) {
	doc := func(id, unit, selection string) Document {
		lines := wordLines([]string{"单位名称", unit, "隶属关系", selection})
		for i := range lines {
			lines[i].Structure = &wordLocation{Table: 1, Row: 2, Column: i + 1}
		}
		lines[0].FormRow = &filingFormRow{Table: 1}
		return Document{Kind: form, AttachmentID: id, FileName: id + ".docx", Lines: lines}
	}
	rows, gaps := AlignCorrectionDocuments(
		[]Document{doc("原表", "甲  机构", "☑中央 □省")},
		[]Document{doc("补正", "乙机构", "□中央 ☑省")})
	want := []CorrectionRow{
		{Kind: "field", Label: "表一 单位名称", Change: "modified",
			Before: &CorrectionQuote{"原表", "原表.docx", "第 2 段", "甲  机构"},
			After:  &CorrectionQuote{"补正", "补正.docx", "第 2 段", "乙机构"}},
		{Kind: "field", Label: "表一 隶属关系", Change: "modified",
			Before: &CorrectionQuote{"原表", "原表.docx", "第 4 段", "☑中央 □省"},
			After:  &CorrectionQuote{"补正", "补正.docx", "第 4 段", "□中央 ☑省"}},
	}
	if len(gaps) != 0 || !reflect.DeepEqual(rows, want) {
		t.Fatalf("应保留实际值格与段落，得到 %+v，缺口 %v", rows, gaps)
	}
}

// TestCorrectionAlignPDF 用途 核对增删、移位、同页多栏及改写的段落各出现一次。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignPDF(t *testing.T) {
	old := Document{Kind: report, FileName: "原.pdf", AttachmentID: "a",
		Lines: pdfLines([]string{"标题\n日期：昨日；负责人：甲\n删去的文字", "系统面向全市居民提供线上申报服务。\n结论"})}
	newDoc := Document{Kind: report, FileName: "新.pdf", AttachmentID: "b",
		Lines: pdfLines([]string{"结论\n标题\n新部署的服务器", "负责人：乙；日期：昨日\n系统面向全省居民提供线上申报服务。"})}
	rows, gaps := AlignCorrectionDocuments([]Document{old}, []Document{newDoc})
	got := map[string]string{}
	for _, row := range rows {
		left, right := "", ""
		if row.Before != nil {
			left = row.Before.Location + row.Before.Quote
		}
		if row.After != nil {
			right = row.After.Location + row.After.Quote
		}
		got[left+"→"+right] = row.Kind + " " + row.Change
	}
	want := map[string]string{
		"第 1 页标题→第 1 页标题":       "paragraph unchanged",
		"第 2 页结论→第 1 页结论":       "paragraph unchanged",
		"第 1 页日期：昨日→第 2 页日期：昨日": "field unchanged",
		"第 1 页负责人：甲→第 2 页负责人：乙": "field modified",
		"第 1 页删去的文字→":           "paragraph removed",
		"→第 1 页新部署的服务器":         "paragraph added",
		"第 2 页系统面向全市居民提供线上申报服务。→第 2 页系统面向全省居民提供线上申报服务。": "paragraph modified",
	}
	if len(gaps) != 0 || len(rows) != len(want) || !reflect.DeepEqual(got, want) {
		t.Fatalf("移动或改写关联错误 %v，缺口 %v", got, gaps)
	}
}

// TestCorrectionAlignObjects 用途 确认同包同文件名换序和重命名时按对象隔离，不跨对象借用原文。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignObjects(t *testing.T) {
	doc := func(id, file, name, grade string) Document {
		return Document{Kind: report, AttachmentID: id, FileName: id + ".zip / " + file,
			Lines: wordLines([]string{"定级对象名称：" + name, "安全保护等级：" + grade})}
	}
	left := []Document{doc("原", "甲/报告.docx", "甲平台", "二"), doc("原", "乙/报告.docx", "乙平台", "三")}
	right := []Document{doc("新", "甲/报告.docx", "乙平台", "二"), doc("新", "改名.docx", "甲平台", "三")}
	rows, gaps := AlignCorrectionDocuments(left, right)
	if len(gaps) > 0 || len(rows) != 4 {
		t.Fatalf("应各关联两项 %v %v", rows, gaps)
	}
	for _, row := range rows {
		if row.Before == nil || row.After == nil ||
			strings.Contains(row.Before.FileName, "甲/") != strings.Contains(row.After.FileName, "改名") {
			t.Fatalf("错误绑定原件 %+v", row)
		}
	}
}

// TestCorrectionAlignGaps 用途 阻止将缺失原文、重复材料或重复字段当作已确认的变动。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignGaps(t *testing.T) {
	doc := func(id string, text ...string) Document {
		return Document{Kind: form, AttachmentID: id, FileName: "备案表.docx", Lines: wordLines(text)}
	}
	old, current := doc("a", "负责人：甲"), doc("b", "负责人：乙")
	unreadable := current
	unreadable.UnreadableReason = "读取中断"
	for _, pair := range []struct{ left, right []Document }{
		{[]Document{old}, []Document{unreadable}},
		{[]Document{old}, []Document{doc("b")}},
		{[]Document{old}, []Document{current, doc("c", "负责人：丙")}},
		{[]Document{doc("a", "负责人：甲", "负责人：丁")}, []Document{current}},
		{[]Document{old}, nil},
	} {
		rows, gaps := AlignCorrectionDocuments(pair.left, pair.right)
		if len(gaps) == 0 || len(rows) != 0 {
			t.Fatalf("缺口应单独标明，得到 %+v %v", rows, gaps)
		}
	}
}

// TestCorrectionAlignRepeatedValues 用途 核对重复值被局部修改时不武断认定具体段落。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignRepeatedValues(t *testing.T) {
	left := Document{Kind: form, AttachmentID: "a", FileName: "表.docx",
		Lines: wordLines([]string{"负责人：甲", "负责人：甲"})}
	right := Document{Kind: form, AttachmentID: "b", FileName: "表.docx",
		Lines: wordLines([]string{"负责人：乙", "负责人：甲"})}
	rows, gaps := AlignCorrectionDocuments([]Document{left}, []Document{right})
	if len(gaps) == 0 || len(rows) != 0 {
		t.Fatalf("重复原值无法反推修改位置 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignLegacy 用途 验证旧版逻辑行仅用于确定栏名，证据仍取原段。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignLegacy(t *testing.T) {
	doc := func(id, value string) Document {
		lines := wordLines([]string{"单位名称", value})
		lines[0].FormRow = &filingFormRow{Legacy: true, Table: 1, Cells: []filingFormCell{
			{Line: 0, End: 1, Text: "单位名称"}, {Line: 1, End: 2, Text: "摘要"},
		}}
		return Document{Kind: form, FileName: "备案.doc", AttachmentID: id, Lines: lines}
	}
	rows, gaps := AlignCorrectionDocuments([]Document{doc("a", "甲")}, []Document{doc("b", "乙")})
	if len(gaps) != 0 || len(rows) != 1 || rows[0].Before == nil || rows[0].After == nil ||
		rows[0].Label != "表一 单位名称" || rows[0].Before.Quote != "甲" || rows[0].After.Quote != "乙" {
		t.Fatalf("逻辑行错误代替物理原文 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignSameFileObjects 用途 验证一份材料内多对象换序，字段归属仍跟随对象。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignSameFileObjects(t *testing.T) {
	old := Document{Kind: form, AttachmentID: "a", FileName: "表.docx",
		Lines: wordLines([]string{"系统名称：甲", "等级：二", "系统名称：乙", "等级：三"})}
	current := Document{Kind: form, AttachmentID: "b", FileName: "表.docx",
		Lines: wordLines([]string{"系统名称：乙", "等级：二", "系统名称：甲", "等级：三"})}
	rows, gaps := AlignCorrectionDocuments([]Document{old}, []Document{current})
	if len(gaps) != 0 || len(rows) != 4 || rows[1].Change != "modified" ||
		rows[1].Before.Location != "第 2 段" || rows[1].After.Location != "第 4 段" {
		t.Fatalf("同一份材料内的归属发生串用 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignLimits 用途 确认容量不足时不拿部分原文判定增删。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignLimits(t *testing.T) {
	old := Document{Kind: form, AttachmentID: "a", FileName: "表.docx",
		Lines: wordLines([]string{"系统名称：甲", "等级：二", strings.Repeat("文", 65537)})}
	current := Document{Kind: form, AttachmentID: "b", FileName: "表.docx",
		Lines: wordLines([]string{"系统名称：甲", "等级：三"})}
	rows, gaps := AlignCorrectionDocuments([]Document{old}, []Document{current})
	if len(gaps) == 0 || len(rows) != 0 {
		t.Fatalf("超大原文应标明缺口 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignSplitObjectNumber 用途 确认分格对象编号按整行识别但仍逐格引用。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignSplitObjectNumber(t *testing.T) {
	doc := func(id, digit, grade string) Document {
		lines := wordLines([]string{"02", "定级对象编号", "2", "6", "0", "0", digit, "等级：" + grade})
		for i := range lines[:7] {
			lines[i].Structure = &wordLocation{Table: 1, Row: 1, Column: i + 1}
		}
		lines[0].FormRow = &filingFormRow{Table: 2}
		return Document{Kind: form, FileName: "表.docx", AttachmentID: id, Lines: lines}
	}
	before := []Document{doc("a", "1", "二"), doc("b", "2", "三")}
	after := []Document{doc("c", "2", "二"), doc("d", "1", "三")}
	rows, gaps := AlignCorrectionDocuments(before, after)
	if len(gaps) > 0 || len(rows) != 12 || rows[0].Label != "表二 定级对象编号" ||
		rows[0].Before.Quote != "2" || rows[0].After.AttachmentID != "d" ||
		rows[5].Change != "modified" || rows[5].After.AttachmentID != "d" {
		t.Fatalf("分格编号关联失败 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignMissingIdentity 用途 确认没有真实附件定位信息时不能发送可核验对照。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignMissingIdentity(t *testing.T) {
	old := Document{Kind: form, FileName: "表.docx", Lines: wordLines([]string{"单位名称：甲"})}
	current := Document{Kind: form, AttachmentID: "b", FileName: "表.docx", Lines: wordLines([]string{"单位名称：乙"})}
	rows, gaps := AlignCorrectionDocuments([]Document{old}, []Document{current})
	if len(gaps) == 0 || len(rows) > 0 {
		t.Fatalf("无法回查的引用 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignPDFTable 用途 核对文字层内独立的正式表题和跨行栏名。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignPDFTable(t *testing.T) {
	doc := func(id, unit string) Document {
		return Document{Kind: form, FileName: "表.pdf", AttachmentID: id,
			Lines: pdfLines([]string{"表一 单位基本情况\n单位名称\n" + unit + "\n隶属关系：□中央 ☑省"})}
	}
	rows, gaps := AlignCorrectionDocuments([]Document{doc("a", "甲单位")}, []Document{doc("b", "乙单位")})
	if len(gaps) != 0 || len(rows) != 3 || rows[1].Change != "modified" ||
		rows[1].Label != "表一 单位名称" || rows[1].After.Quote != "乙单位" || rows[2].Label != "表一 隶属关系" {
		t.Fatalf("PDF 表内字段错误 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignIdentityConflict 用途 防止重复文件名覆盖上游已确认的对象归属。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignIdentityConflict(t *testing.T) {
	old := Document{Kind: form, objectID: "26001", AttachmentID: "a", FileName: "表.docx",
		Lines: wordLines([]string{"单位名称：甲"})}
	current := Document{Kind: form, objectID: "26002", AttachmentID: "b", FileName: "表.docx",
		Lines: wordLines([]string{"单位名称：乙"})}
	rows, gaps := AlignCorrectionDocuments([]Document{old}, []Document{current})
	if len(gaps) == 0 || len(rows) > 0 {
		t.Fatalf("不同对象同名材料发生串用 %v %v", rows, gaps)
	}
}

// TestCorrectionAlignEmptySimilarity 用途 防止去除通用套话后均为空的两个无关段落误配。
// 参数 t 为测试上下文。
// 返回值 无。
func TestCorrectionAlignEmptySimilarity(t *testing.T) {
	old := Document{Kind: report, AttachmentID: "a", FileName: "报告.docx", Lines: wordLines([]string{"系统"})}
	current := Document{Kind: report, AttachmentID: "b", FileName: "报告.docx", Lines: wordLines([]string{"平台"})}
	rows, gaps := AlignCorrectionDocuments([]Document{old}, []Document{current})
	if len(gaps) != 0 || len(rows) != 2 || rows[0].Change != "removed" || rows[1].Change != "added" {
		t.Fatalf("无有效相似依据的段落误配 %v %v", rows, gaps)
	}
}

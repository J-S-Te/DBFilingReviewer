package filingaudit

import (
	"strings"
	"testing"
)

const namedR04DataList = "商品信息、推广任务、推广计划、推广人员信息（渠道商名称及电话、推广人员姓名及电话）"

// namedR04GradeList 对应实报中省略括号明细但沿用同一主类名的“均为一般数据”声明。
const namedR04GradeList = "商品信息、推广任务、推广计划、推广人员信息"

// namedR04ReportFixture 用途 构造带系统名前缀与“推广计划”数据名的 R04 实际承载数据段落。
// 参数 无。
// 返回值 可定位的合成定级报告。
func namedR04ReportFixture() Document {
	line := "零售终端推广运营管理系统承载的数据主要包括：" + namedR04DataList + "。"
	grade := namedR04GradeList + "均为一般数据，无重要数据和核心数据。"
	return Document{Kind: report, AttachmentID: "named-r04-report", FileName: "示例定级报告.docx",
		Lines: wordLines([]string{"定级对象名称：档案系统", "（四）承载数据", line, grade,
			"（十四）定级结论", "最终安全保护等级：第二级"})}
}

// TestReportR04NamedSubjectCategoriesAndGrade 用途 验证报告以系统名开头的 R04 明确清单及含“推广计划”的同句分级仍可配对。
// 参数 t 为回归测试上下文。
// 返回值 无，误报“报告 R04 未定位到数据名称”或未合并地点缺口时失败。
func TestReportR04NamedSubjectCategoriesAndGrade(t *testing.T) {
	doc := namedR04ReportFixture()
	categories := batchReportCategories(doc)
	if len(categories) != 4 {
		t.Fatalf("带系统名前缀的 R04 清单应识别 4 类数据，实际 %d：%+v", len(categories), categories)
	}
	found := false
	for _, item := range categories {
		if item.text == "推广计划" {
			found = true
		}
	}
	if !found {
		t.Fatalf("数据名“推广计划”不应被推测语气过滤：%+v", categories)
	}
	grades := reportCarriedGradeReadings(doc)
	if len(grades) != 1 || grades[0].class != dataClass("一般数据") || !grades[0].ref.HasDirectQuote() ||
		!strings.Contains(grades[0].name, "推广人员信息（渠道商名称及电话、推广人员姓名及电话）") {
		t.Fatalf("含“推广计划”的具名统一分级应被识别，并对齐到 R04 的完整类别名，得到 %+v", grades)
	}
	filing := comprehensiveDataForm(t, [3]string{namedR04DataList, "√1 一般数据", "中心机房"})
	rows := comprehensiveData(filing, doc)
	if len(rows) != 4 {
		t.Fatalf("应按四个类别逐项核对，实际 %d", len(rows))
	}
	for _, row := range rows {
		if row.Status != "pending" || row.Message == "" {
			t.Fatalf("缺少地点时仍应为地点待核：%+v", row)
		}
		if strings.Contains(row.Message, "未定位到与表六对应的数据名称") {
			t.Fatalf("报告第 48 段明确列名且分级相同，不应再报未定位到：%s", row.Message)
		}
		if !strings.Contains(row.Message, "数据级别相符") {
			t.Fatalf("应把实际具名分级读取为与表六级别相符：%s", row.Message)
		}
	}
	grouped := groupedDataPublications(rows)
	if len(grouped) != 1 || grouped[0].Subject != "4 类数据的主存储位置" || !grouped[0].storageGapOnly {
		t.Fatalf("同根因的地点缺口应合并成一张 4 类数据的主存储位置卡：%+v", grouped)
	}
	hasReport := false
	for _, ref := range grouped[0].Evidence {
		if ref.FileName == "示例定级报告.docx" && ref.HasDirectQuote() {
			hasReport = true
		}
	}
	if !hasReport {
		t.Fatalf("合并卡必须带定级报告的原件位置和引文，实际 %+v", grouped[0].Evidence)
	}
}

// TestReportR04SpeculativeGradeWithDeclaredListStillPending 用途 已声明清单也不能让“计划将……划分”成为实际分级。
// 参数 t 为推测声明回归上下文。
// 返回值 无，推测分级被采纳时失败。
func TestReportR04SpeculativeGradeWithDeclaredListStillPending(t *testing.T) {
	doc := Document{Kind: report, AttachmentID: "speculative-r04", FileName: "示例定级报告.docx",
		Lines: wordLines([]string{"定级对象名称：档案系统", "（四）承载数据",
			"档案系统承载的数据主要包括：" + namedR04DataList + "。",
			"计划将" + namedR04DataList + "均划分为重要数据。", "（十四）定级结论", "最终安全保护等级：第二级"})}
	filing := comprehensiveDataForm(t, [3]string{namedR04DataList, "√1 一般数据", "中心机房"})
	rows := comprehensiveData(filing, doc)
	if len(rows) != 4 {
		t.Fatalf("推测分级不应把四类数据删掉，实际 %d", len(rows))
	}
	for _, row := range rows {
		if row.Status != "pending" || strings.Contains(row.Message, "数据级别相符") {
			t.Fatalf("计划中的分级不得被当成实际分级：%+v", row)
		}
	}
}

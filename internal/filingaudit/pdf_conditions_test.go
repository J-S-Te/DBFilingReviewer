package filingaudit

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

// pdfBranchForm 用途 从合成原格和识别记录构造可进入正式规则的 PDF 备案表。
// 参数 code 为表号，rows 为印刷行列，records 为解析服务读数。
// 返回值 含物理页码、实际行列和独立范围的审核材料。
func pdfBranchForm(code string, rows [][]string, records ...dbfpclient.Record) Document {
	page := dbfpclient.Page{Page: 3, Coverage: "OPEN"}
	parsed := &dbfpclient.Document{Coverage: "OPEN", Records: records,
		Scopes: []dbfpclient.Scope{{ID: "sheet", Code: code, Coverage: "OPEN"}}}
	for i, row := range rows {
		for j, text := range row {
			id := fmt.Sprintf("c%d%d", i, j)
			role := "VALUE"
			if j == 0 {
				role = "LABEL"
			}
			page.Blocks = append(page.Blocks, id)
			parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{ID: id, Scope: "sheet", Type: "CELL", Use: "CONTENT", Text: text,
				Cell: &dbfpclient.Cell{Table: "t", Role: role, Row: i + 1, Column: j + 1, RowSpan: 1, ColumnSpan: 1}})
		}
	}
	if len(records) > 0 {
		page.Blocks = append(page.Blocks, "options")
		parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{
			ID: "options", Scope: "sheet", Type: "TEXT", Use: "CONTENT", Text: "□",
		})
	}
	parsed.Pages = []dbfpclient.Page{page}
	return ProjectPDF(Document{Kind: form, AttachmentID: "f", FileName: "备案表.pdf"}, parsed)
}

// TestPDFConditionalAttachments 用途 核对材料适用性或附件状态未决时只提示直接前提。
// 参数 t 为合成原件的测试上下文。
// 返回值 无，漏报已触发缺项、生成连锁提示或影响 Word 时失败。
func TestPDFConditionalAttachments(t *testing.T) {
	rows := [][]string{{"05定级报告", "□有 □无", "附件名称", ""}}
	pdf := pdfBranchForm("F3", rows)
	word := branchWordFixture(t, "表三 定级对象定级情况", rows)
	for _, doc := range []Document{pdf, word} {
		checks := planFilingBranchSubchecks([]Document{doc})
		status := branchTestCheck(t, checks, "grading_05_status")
		if status.Status != "insufficient_evidence" {
			t.Fatalf("未确认的附件状态被判定 %+v", status)
		}
		attachment := slices.ContainsFunc(checks, func(c AuditSubcheck) bool { return strings.HasSuffix(c.Key, "grading_05_attachment") })
		if attachment != (doc.ParsedPDF == nil) {
			t.Errorf("%s 附件依赖处理不符合预期", doc.FileName)
		}
	}
	rows[0][1] = "☑有 □无"
	pdf = pdfBranchForm("F3", rows)
	check := branchTestCheck(t, planFilingBranchSubchecks([]Document{pdf}), "grading_05_attachment")
	if check.Status != "issue_found" {
		t.Errorf("明确有附件且名称为空时应保留缺项 %+v", check)
	}
	materials := pdfBranchForm("F5", [][]string{{"01网络拓扑及说明", "☑有 □无", "附件名称", ""}})
	plan := planFilingBranchSubchecks([]Document{materials})
	if len(plan) != 1 || plan[0].Status != "insufficient_evidence" || plan[0].Key != "filing_form_branch_materials_applicability" {
		t.Errorf("表五未确认等级只应提示适用性，实际 %d 项", len(plan))
	}
}

// TestPDFUncertainTechnology 用途 确认表四采用栏读不清时仅保留采用待核，同页独立技术仍核对。
// 参数 t 为合成表四的测试上下文。
// 返回值 无，误用文字层、丢失待核或跳过独立分区时失败。
func TestPDFUncertainTechnology(t *testing.T) {
	rows := [][]string{{"是否采用云计算技术", "☑是 □否"}, {"责任主体类型", "☑云服务商 □云服务客户"},
		{"客户数量", ""}, {"是否采用物联网技术", "□是 ☑否"}}
	for _, block := range []string{"c01", "options"} {
		option := pdfUnknownOption("F4.cloud", "adopted")
		option.Fields[0].Reading.Evidence[0].Block = block
		doc := pdfBranchForm("F4", rows, option)
		plan := planFilingBranchSubchecks([]Document{doc})
		if len(plan) != 2 {
			t.Errorf("采用栏未确认时应仅有两项采用核对，锚点 %q，实际 %d 项", block, len(plan))
			continue
		}
		cloud := branchTestCheck(t, plan, "cloud_adoption")
		if cloud.Status != "insufficient_evidence" || len(cloud.Evidence) == 0 || cloud.Evidence[0].PDFAnchor.Page != 3 {
			t.Errorf("云计算未保留可定位的待核 %+v", cloud)
		}
		if other := branchTestCheck(t, plan, "iot_adoption"); other.Status != "checked" {
			t.Errorf("物联网明确未采用，应独立核对 %+v", other)
		}
	}
}

// pdfUnknownOption 用途 构造选项符号位于独立块的未决记录。
// 参数 group、key 为字段组和待核选项键。
// 返回值 位于合成表单范围的未决读数。
func pdfUnknownOption(group, key string) dbfpclient.Record {
	return dbfpclient.Record{ID: group, Scope: "sheet", Group: group, Fields: []dbfpclient.Field{
		{Key: key, Option: &dbfpclient.Option{Label: "待核选项", Selected: "UNKNOWN"},
			Reading: dbfpclient.Reading{State: "UNRESOLVED", Evidence: []dbfpclient.Anchor{
				{Block: "options", Origin: "PDF_TEXT", Quote: "□"},
			}}},
	}}
}

// TestPDFUnresolvedNetworkCondition 用途 防止独立锚点的未决选项被原始字符覆盖。
// 参数 t 为使用合成表二的测试上下文。
// 返回值 无，误报源站或上级系统缺项时失败。
func TestPDFUnresolvedNetworkCondition(t *testing.T) {
	doc := pdfBranchForm("F2", [][]string{{"网络性质", "☑互联网"}, {"源站IP范围", ""}, {"是否分系统", "☑是 □否"}, {"上级系统名称", ""}, {"地理服务范围", "☑跨省____个"}},
		pdfUnknownOption("F2.06", "nature"), pdfUnknownOption("F2.09", "choice"), pdfUnknownOption("F2.05", "scope"))
	for _, check := range planNetworkFilingConditions(doc, filingSubcheckTables(doc, 2)[0]) {
		if strings.Contains(check.Key, "internet_") || strings.Contains(check.Key, "parent_") || strings.Contains(check.Key, "cross_province") {
			t.Errorf("未决条件触发下游核验 %s", check.Key)
		}
	}
}

// TestPDFUnresolvedDataCondition 用途 核对表六选择未确认时暂缓对应说明及数量核验，月增长量独立执行。
// 参数 t 为合成表六的测试上下文。
// 返回值 无，前提不明仍判缺或独立空白漏报时失败。
func TestPDFUnresolvedDataCondition(t *testing.T) {
	doc := pdfBranchForm("F6", [][]string{{"个人信息涉及情况", "☑一般个人信息 □不涉及"}, {"数据总量", "____万条"},
		{"数据来源", "☑其他____"}, {"月增长量", "____GB"}}, pdfUnknownOption("F6.06", "choice"), pdfUnknownOption("F6.09", "choice"))
	plan := planDataFilingConditions(doc, filingSubcheckTables(doc, 6)[0])
	if len(plan) != 2 || branchTestCheck(t, plan, "personal_selection").Status != "insufficient_evidence" ||
		branchTestCheck(t, plan, "monthly_growth").Status != "issue_found" {
		for _, item := range plan {
			t.Log(item.Key, item.Status)
		}
		t.Fatal("表六前置依赖未正确隔离")
	}
}

// TestPDFGradeGate 用途 核对表五仅接受同一对象实填且无解析冲突的表三等级。
// 参数 t 为同一份 PDF 中两张物理表的测试上下文。
// 返回值 无，未知等级触发缺项或已确认等级未触发时失败。
func TestPDFGradeGate(t *testing.T) {
	grade := pdfBranchForm("F3", [][]string{{"定级对象名称", "合成系统"}, {"03定级对象安全保护等级", "☑第三级 □第四级"}},
		pdfUnknownOption("F3.03", "level"))
	materials := pdfBranchForm("F5", [][]string{{"定级对象名称", "合成系统"}, {"01网络拓扑及说明", "☑有 □无", "附件名称", ""}})
	parsed := grade.ParsedPDF
	parsed.Scopes = append(parsed.Scopes, dbfpclient.Scope{ID: "materials", Code: "F5", Coverage: "OPEN"})
	page := dbfpclient.Page{Page: 4, Coverage: "OPEN"}
	for _, b := range materials.ParsedPDF.Blocks {
		b.ID, b.Scope = "m"+b.ID, "materials"
		page.Blocks = append(page.Blocks, b.ID)
		parsed.Blocks = append(parsed.Blocks, b)
	}
	parsed.Pages = append(parsed.Pages, page)
	for _, unknown := range []bool{true, false} {
		if !unknown {
			parsed.Records = nil
		}
		doc := ProjectPDF(Document{Kind: form, AttachmentID: "f", FileName: "备案表.pdf"}, parsed)
		plan := planFilingBranchSubchecks([]Document{doc})
		attached := slices.ContainsFunc(plan, func(c AuditSubcheck) bool {
			return c.Key == "filing_form_branch_materials_01_attachment" && c.Status == "issue_found"
		})
		if attached == unknown {
			t.Errorf("等级未决=%v，是否判定缺少附件名称=%v", unknown, attached)
		}
	}
}

// TestPDFCloudPrerequisiteAcrossChecks 用途 核对云计算采用未决时，跨材料和证明检查也不会启用。
// 参数 t 为带可信平台信息和未决采用栏的合成原件。
// 返回值 无，错误比较平台、漏掉独立范围或忽略未决状态时失败。
func TestPDFCloudPrerequisiteAcrossChecks(t *testing.T) {
	rows := [][]string{{"是否采用云计算技术", "☑是 □否"}, {"部署模式", "☑公有云 □私有云 □混合云"}}
	doc := pdfBranchForm("F4", rows, pdfUnknownOption("F4.cloud", "adopted"))
	if input := branchFieldInput(doc, filingSubcheckTables(doc, 4)[0].rows, filingCloudAdoptionLabels); input.known {
		t.Error("跨材料仍采信未决的采用栏文字")
	}
	for _, scope := range []string{"tech", "other"} {
		parsed := pdfVisualForm(t, "0002")
		option := pdfUnknownOption("F4.cloud", "adopted")
		option.Scope = scope
		if scope == "other" {
			parsed.Scopes = append(parsed.Scopes, dbfpclient.Scope{ID: scope, Code: "F4", Coverage: "OPEN"})
		}
		parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{ID: "options", Scope: scope, Type: "TEXT", Use: "CONTENT", Text: "□"})
		parsed.Pages[0].Blocks = append(parsed.Pages[0].Blocks, "options")
		parsed.Records = append(parsed.Records, option)
		formDoc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "表.pdf"}, parsed)
		coverage := &Coverage{}
		coverage.recordPDFCoverage(formDoc)
		n := len(coverage.Gaps)
		checks := pdfVisualChecks(semanticObject{documents: []Document{formDoc}}, nil, coverage)
		if scope == "tech" && (len(checks) != 0 || len(coverage.Gaps) != n) {
			t.Error("采用未确认时重复发布证明问题")
		}
		if scope == "other" && (len(checks) != 1 || checks[0].Status != "issue_found") {
			t.Error("其他表的未决状态干扰了本表的证明差异")
		}
	}
}

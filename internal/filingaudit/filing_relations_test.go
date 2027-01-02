package filingaudit

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

const relationPolicy = `{"version":"rel","filingRelationChecks":true}`

// relationPDF 用途 将同源表格按物理页和表号构造独立的 PDF 解析回包。
// 参数 tables 为只含合成文字的备案表。
// 返回值 通过真实投影生成的审核材料。
func relationPDF(tables []originalBranchTable) Document {
	parsed := &dbfpclient.Document{Coverage: "OPEN"}
	for i, table := range tables {
		code := fmt.Sprintf("F%d", slices.Index([]rune(" 一二三四五六"), []rune(table.caption)[1]))
		id := fmt.Sprintf("s%d", i)
		part := pdfBranchForm(code, table.rows).ParsedPDF
		parsed.Scopes = append(parsed.Scopes, dbfpclient.Scope{ID: id, Code: code, Coverage: "OPEN"})
		page := dbfpclient.Page{Page: i + 1, Coverage: "OPEN"}
		for _, block := range part.Blocks {
			block.ID = id + block.ID
			block.Scope = id
			page.Blocks = append(page.Blocks, block.ID)
			parsed.Blocks = append(parsed.Blocks, block)
		}
		parsed.Pages = append(parsed.Pages, page)
	}
	return ProjectPDF(Document{Kind: form, AttachmentID: "f", FileName: "合成备案表.pdf"}, parsed)
}

// relationReportPDF 用途 将合成报告正文按原章节送入实际 PDF 投影。
// 参数 doc 为带章节名的合成报告。
// 返回值 具有 PDF 物理页和章节范围的报告。
func relationReportPDF(doc Document) Document {
	parsed := &dbfpclient.Document{Coverage: "OPEN"}
	page := dbfpclient.Page{Page: 1, Coverage: "OPEN"}
	scope := ""
	for i, line := range doc.Lines {
		if line.Text == "" {
			continue
		}
		kind := "TEXT"
		if strings.HasPrefix(line.Text, "R0") || strings.HasPrefix(line.Text, "R1") {
			scope = line.Text[:3]
			parsed.Scopes = append(parsed.Scopes, dbfpclient.Scope{ID: scope, Code: scope, Coverage: "OPEN"})
			kind = "HEADING"
		}
		id := fmt.Sprintf("p%d", i)
		page.Blocks = append(page.Blocks, id)
		parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{ID: id, Scope: scope, Type: kind, Use: "CONTENT", Text: line.Text})
	}
	parsed.Pages = []dbfpclient.Page{page}
	return ProjectPDF(Document{Kind: report, AttachmentID: "r-pdf", FileName: "合成定级报告.pdf"}, parsed)
}

// TestFilingRelationGrades 用途 验证默认复核表三与表一等级分布及显式关闭行为。
// 参数 t 为合成的多对象表单测试上下文。
// 返回值 无，漏判分布矛盾、误用重复材料或不完整等级时失败。
func TestFilingRelationGrades(t *testing.T) {
	tables := batchCrossFixtureTables()
	tables[2].rows = append(tables[2].rows, []string{"定级对象名称", "合成甲系统"})
	tables[6].rows = append(tables[6].rows, []string{"定级对象名称", "合成乙系统"})
	tables[6].rows[0][1] = "☑第三级"
	for _, doc := range []Document{inventoryWordFixture(t, "", tables), relationPDF(tables)} {
		assertExtensionChecks(t, []Document{doc}, map[string]string{"relation_grades": "issue_found"})
	}
	t.Run("显式关闭关联核验", func(t *testing.T) {
		useBusinessPolicy(t, `{"version":"rel-off","filingRelationChecks":false}`)
		for _, doc := range []Document{inventoryWordFixture(t, "", tables), relationPDF(tables)} {
			assertExtensionChecks(t, []Document{doc}, nil)
		}
	})
	tables[6].rows[0][1] = "☑第二级"
	assertExtensionChecks(t, []Document{inventoryWordFixture(t, "", tables)}, nil)
	tables[6].rows[0][1] = "□第二级 □第三级"
	assertExtensionChecks(t, []Document{relationPDF(tables)}, nil)
	tables[6].rows[0][1] = "☑第三级"
	tables[6].rows[1][1] = "合成甲系统"
	assertExtensionChecks(t, []Document{inventoryWordFixture(t, "", tables)}, nil)
}

// TestFilingRelationTables 用途 核对同一对象技术、存储、部署和主管部门的关联提示。
// 参数 t 为同源表二到表六的测试上下文。
// 返回值 无，缺少提示或跨用其他对象证据时失败。
func TestFilingRelationTables(t *testing.T) {
	useBusinessPolicy(t, relationPolicy)
	tables := inventoryFixtureTables("第三级")
	tables[1].rows = append(tables[1].rows, []string{"承载业务情况", "本系统提供微信小程序服务。"},
		[]string{"部署范围", "全部部署在单位内部机房"})
	tables[2].rows = append(tables[2].rows, []string{"07是否有上级行业主管部门", "□有 ☑无"})
	tables[3].rows = append(tables[3].rows, []string{"责任主体类型", "☑云服务客户"},
		[]string{"云平台名称", "甲云平台"}, []string{"是否采用移动互联技术", "□是 ☑否"})
	tables[4].rows = append(tables[4].rows, []string{"06上级行业主管部门指导定级文件", "☑有 □无", "附件名称", "合成指导文件"})
	tables[5].rows = append(tables[5].rows, []string{"数据存储位置", "全部存储在乙云平台"})
	for _, doc := range []Document{inventoryWordFixture(t, "", tables), relationPDF(tables)} {
		assertExtensionChecks(t, []Document{doc}, map[string]string{"relation_technology": "insufficient_evidence",
			"relation_supervisor": "insufficient_evidence", "relation_hosting": "insufficient_evidence"})
	}
	tables[1].rows[3][1] = "本系统计划提供微信小程序服务。"
	tables[1].rows[4][1] = "☑局域网"
	tables[4].rows[2][1] = "□有 ☑无"
	tables[5].rows[1][1] = "乙云平台异地备份"
	assertExtensionChecks(t, []Document{relationPDF(tables)}, nil)
}

// TestFilingRelationReports 用途 验证两种格式交叉配对时仅使用同一对象、时期、数据单元的明确事实。
// 参数 t 为合成表单和定级报告的审核上下文。
// 返回值 无，混合原件漏判、未保留两侧证据或把疑点当缺陷时失败。
func TestFilingRelationReports(t *testing.T) {
	useBusinessPolicy(t, relationPolicy)
	tables := inventoryFixtureTables("第二级")
	tables[1].rows = append(tables[1].rows, []string{"服务对象", "☑仅单位内部人员"},
		[]string{"地理服务范围", "☑本地市"}, []string{"是否为分系统", "□是 ☑否"},
		[]string{"部署范围", "全部部署在单位内部机房"})
	tables[3].rows = append(tables[3].rows, []string{"责任主体类型", "☑云服务客户"}, []string{"云平台名称", "甲云平台"})
	tables[5].rows = append(tables[5].rows, []string{"数据总量", "10GB 个人信息 10万条"},
		[]string{"数据存储位置", "☑境内 □境外"})
	other := batchCrossFixtureReport("report-a", "合成甲系统", "260001",
		"本系统云平台名称为乙云平台。本系统全部部署在云上。本系统是上级平台的分系统。",
		"本系统面向社会公众提供服务。本系统服务范围为全国。",
		"合成业务数据全部存储在境外。合成业务数据包含个人信息100万条。", "")
	want := map[string]string{"relation_audience": "issue_found", "relation_scope": "issue_found",
		"relation_parent": "issue_found", "relation_platform": "insufficient_evidence",
		"relation_deployment": "issue_found", "relation_jurisdiction": "issue_found",
		"relation_records": "insufficient_evidence"}
	for _, doc := range []Document{inventoryWordFixture(t, "", tables), relationPDF(tables)} {
		for _, r := range []Document{other, relationReportPDF(other)} {
			assertExtensionChecks(t, []Document{doc, r}, want)
			for _, check := range PlanAuditSubchecks([]Document{doc, r}, Unit{}) {
				if !strings.HasPrefix(check.Key, "relation_") {
					continue
				}
				if len(check.Evidence) < 2 || check.Evidence[0].AttachmentID != doc.AttachmentID ||
					check.Evidence[len(check.Evidence)-1].AttachmentID != r.AttachmentID {
					t.Errorf("未保留双方原文 %s", check.Key)
				}
			}
		}
	}
	unmatched := batchCrossFixtureReport("other", "合成乙系统", "260002", "本系统是上级平台的分系统。",
		"本系统面向社会公众提供服务。", "合成业务数据全部存储在境外。", "")
	negative := batchCrossFixtureReport("report-b", "合成甲系统", "260001",
		"本系统拟全部部署在云上。本系统不属于任何分系统。", "本系统面向医生、护士提供服务。计划面向社会公众提供服务。",
		"其他业务数据全部存储在境外。合成业务数据备份存储在境外。", "")
	for _, docs := range [][]Document{{relationPDF(tables), unmatched}, {relationPDF(tables), negative}, {relationPDF(tables), other, negative}} {
		assertExtensionChecks(t, docs, nil)
	}
}

// TestFilingRelationDisambiguation 用途 证明同数据名多张表、时间不同及同一事项存在两种报告描述时不强判。
// 参数 t 为多份合成原件的上下文。
// 返回值 无，范围未闭合却报缺陷时失败。
func TestFilingRelationDisambiguation(t *testing.T) {
	useBusinessPolicy(t, relationPolicy)
	tables := inventoryFixtureTables("第二级")
	tables[1].rows = append(tables[1].rows, []string{"服务对象", "☑单位内部人员"})
	tables[5].rows = append(tables[5].rows, []string{"数据存储位置", "☑境内 □境外"})
	reportA := batchCrossFixtureReport("r", "合成甲系统", "260001", "",
		"本系统仅面向内部人员提供服务。本系统面向社会公众提供服务。",
		"合成业务数据全部存储在境内。合成业务数据全部存储在境外。", "")
	assertExtensionChecks(t, []Document{relationPDF(tables), reportA}, nil)
	reportB := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "", "合成业务数据全部存储在境外。", "")
	repeated := append(tables, tables[5])
	assertExtensionChecks(t, []Document{relationPDF(repeated), reportB}, nil)
	tables[2].rows = append(tables[2].rows, []string{"定级时间", "2026年1月1日"})
	reportC := batchCrossFixtureReport("r", "合成甲系统", "260001", "定级时间：2025年1月1日",
		"本系统面向社会公众提供服务。", "", "")
	assertExtensionChecks(t, []Document{inventoryWordFixture(t, "", tables), reportC}, nil)
}

// TestFilingRelationScopeGuards 用途 检查云客户冲突、历史文案和报告分项不可靠时保持保守。
// 参数 t 为只触发关联核对的上下文。
// 返回值 无，多角色、说明文字或存在歧义的数据触发新增问题时失败。
func TestFilingRelationScopeGuards(t *testing.T) {
	useBusinessPolicy(t, relationPolicy)
	tables := inventoryFixtureTables("第二级")
	tables[1].rows = append(tables[1].rows, []string{"承载业务情况", "本系统未开通微信小程序服务。"})
	tables[3].rows = append(tables[3].rows, []string{"责任主体类型", "☑云服务商 ☑云服务客户"},
		[]string{"云平台名称", "甲云平台"}, []string{"是否采用移动互联技术", "□是 ☑否"})
	tables[5].rows = append(tables[5].rows, []string{"数据存储位置", "全部存储在乙云平台"})
	reportA := batchCrossFixtureReport("r", "合成甲系统", "260001", "本系统云平台名称为乙云平台。", "", "", "")
	assertExtensionChecks(t, []Document{relationPDF(tables), reportA}, nil)
	tables[1].rows[3][1] = "旧系统曾提供微信小程序服务。"
	assertExtensionChecks(t, []Document{inventoryWordFixture(t, "", tables), reportA}, nil)
}

// TestFilingRelationPlainRegion 用途 核实明确写出的地域冲突并区分内部人员的职业细分。
// 参数 t 为合成 Word 与 PDF 原件的上下文。
// 返回值 无，明确相反的存储地域漏报或将人员细分判错时失败。
func TestFilingRelationPlainRegion(t *testing.T) {
	useBusinessPolicy(t, relationPolicy)
	tables := inventoryFixtureTables("第二级")
	tables[1].rows = append(tables[1].rows, []string{"服务对象", "☑仅单位内部人员"})
	tables[5].rows = append(tables[5].rows, []string{"数据存储位置", "全部存储在境内"})
	reportA := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "本系统面向医生、护士及行政人员提供服务。",
		"合成业务数据全部存储在境外。", "")
	for _, doc := range []Document{inventoryWordFixture(t, "", tables), relationPDF(tables)} {
		assertExtensionChecks(t, []Document{doc, reportA}, map[string]string{"relation_jurisdiction": "issue_found"})
	}
}

// TestRelationDuplicateObjectNumber 用途 阻止用冲突编号凑齐表一声明后产生等级分布硬错误。
// 参数 t 为同一批内两个不同名称共用编号的测试上下文。
// 返回值 无，对象归属未确认却产生分布结论时失败。
func TestRelationDuplicateObjectNumber(t *testing.T) {
	useBusinessPolicy(t, relationPolicy)
	tables := batchCrossFixtureTables()
	tables[1].rows[1][1] = "26001"
	tables[5].rows[1][1] = "26001"
	tables[6].rows[0][1] = "☑第三级"
	assertExtensionChecks(t, []Document{inventoryWordFixture(t, "", tables)}, nil)
}

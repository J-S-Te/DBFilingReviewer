package filingaudit

import (
	"slices"
	"strings"
	"testing"
)

// checkBusinessData 用途 对账审核计划、双侧原文及正式首版，确保每项只发布一次。
// 参数 t 为测试环境，docs 为同批材料，want 为预期业务数据检查及状态。
// 返回值 无，漏报、重复、误判或丢失原件位置时失败。
func checkBusinessData(t *testing.T, docs []Document, want map[string]string) {
	t.Helper()
	plan := PlanAuditSubchecks(docs, Unit{})
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	seen := map[string]int{}
	for _, check := range plan {
		if !strings.HasPrefix(check.Key, "business_use_") {
			continue
		}
		seen[check.Key]++
		if seen[check.Key] != 1 || want[check.Key] != check.Status || len(check.Evidence) < 2 ||
			len(check.RequiredRead) == 0 || check.ReadMode != "local" {
			t.Errorf("%s 意外回执 %s %s 证据%d", docs[0].FileName, check.Key, check.Status, len(check.Evidence))
		}
		for _, ref := range check.Evidence {
			if !ref.HasDirectQuote() || ref.WordAnchor.Paragraph == 0 && ref.PDFAnchor.Page == 0 {
				t.Errorf("缺少定位 %s %s", check.Key, ref.Location)
			}
		}
		n := 0
		for _, issue := range issues {
			if issue.Field == check.Key && issue.Status == "confirmed" {
				n++
			}
		}
		if check.Status == "issue_found" && n != 1 || check.Status == "insufficient_evidence" && (n != 0 ||
			!slices.ContainsFunc(coverage.Gaps, func(g CoverageGap) bool { return g.SubcheckKey == check.Key && g.Reason == check.Message })) {
			t.Errorf("%s 正式缺陷数%d 或缺少可复核原因", check.Key, n)
		}
	}
	for key := range want {
		if seen[key] == 0 {
			t.Errorf("%s 缺少%s", docs[0].FileName, key)
		}
	}
}

// TestBusinessDataReports 用途 验证两种格式的业务、个人信息和流转声明，仅在明确冲突时判错。
// 参数 t 为带章节、原件位置和离线 PDF 回包的测试环境。
// 返回值 无，重复报错、错判严重程度或未覆盖任一格式时失败。
func TestBusinessDataReports(t *testing.T) {
	for _, tc := range []struct{ name, action, claim, key, status string }{
		{"档案漏列", "本系统维护学生档案。", "本系统仅存储系统日志。", "inventory", "insufficient_evidence"},
		{"清单合计", "本系统保存患者挂号记录。", "本系统数据共1类，分别为系统日志。", "inventory", "insufficient_evidence"},
		{"手机号注册", "用户通过手机号注册账号。", "本系统不涉及个人信息。", "personal", "issue_found"},
		{"无存储不免处理", "本系统仅查询用户身份证号码，不落地保存。", "本系统不处理个人信息。", "personal", "issue_found"},
		{"明确收集行为", "本系统采集患者病历。", "本系统不采集个人信息。", "personal", "issue_found"},
		{"合成名册", "本系统保存学生姓名及学籍号。", "本系统不涉及个人信息。", "personal", "issue_found"},
		{"业务明细互传", "本系统向省审批平台回传审批结果。", "本系统只接收数据，不对外发送数据。", "flow", "issue_found"},
		{"工资明细", "本系统保存工资明细。", "本系统承载数据仅包括运行日志和操作日志。", "inventory", "insufficient_evidence"},
		{"加密仍处理", "本系统加密保存患者身份证号码。", "本系统不涉及个人信息。", "personal", "issue_found"},
		{"只查不存", "本系统查询用户手机号，但不保存。", "本系统不处理任何个人信息。", "personal", "issue_found"},
		{"生物识别", "本系统采集访客人脸特征。", "本系统不涉及敏感个人信息。", "personal", "issue_found"},
		{"明确动作重复", "本系统保存患者病历。本系统保存患者病历。", "本系统不涉及个人信息。", "personal", "issue_found"},
		{"外部来源", "本系统每天从公安系统获取人员身份信息。", "本系统所有数据均由本单位自行采集。", "source", "insufficient_evidence"},
		{"对外提供", "本系统定期向第三方公司发送业务明细。", "本系统不存在任何对外数据交互。", "flow", "issue_found"},
		{"回传结果", "本系统向省审批平台回传审批结果。", "本系统仅允许单向接收数据。", "flow", "issue_found"},
		{"实际落库", "本系统将预约记录保存到本地业务数据库。", "本系统所有数据均不落地存储。", "storage", "issue_found"},
		{"历史查询", "本系统支持查询本地历史业务记录。", "本系统不保存历史业务数据。", "storage", "insufficient_evidence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := batchCrossFixtureReport("r", "合成甲系统", "260001", "", tc.action, tc.claim, "")
			for _, d := range []Document{doc, relationReportPDF(doc)} {
				checkBusinessData(t, []Document{d}, map[string]string{"business_use_" + tc.key: tc.status})
			}
		})
	}
}

// TestBusinessDataGuards 用途 保证未对齐的对象、未发生的业务和单纯未存储不会被推定为矛盾。
// 参数 t 为本地反例测试环境。
// 返回值 无，产生任何额外业务问题时失败。
func TestBusinessDataGuards(t *testing.T) {
	for _, tc := range [][2]string{
		{"本系统使用第三方平台核验用户手机号，仅接收核验结果。", "本系统不涉及个人信息。"},
		{"本系统维护手机号字段说明。", "本系统不涉及个人信息。"},
		{"本系统支持从外部系统查询学生档案。", "本系统仅存储系统日志。"},
		{"本系统只查询用户手机号。", "本系统不采集个人信息。"},
		{"本系统不把预约记录写入本地数据库。", "本系统所有数据均不落地存储。"},
		{"本系统保存学生档案。", "本系统共有2类数据，分别为系统日志、学生档案。"},
		{"本系统保存患者病历。", "本系统不涉及未成年人的个人信息。"},
		{"本系统使用第三方完成身份核验，仅接收核验结果。", "本系统不涉及个人信息。"},
		{"第三方平台采集用户人脸特征，本系统仅接收核验结果。", "本系统不涉及个人信息。"},
		{"本系统查询用户手机号。", "本系统不保存个人信息。"},
		{"本系统不采集用户手机号。", "本系统不涉及个人信息。"},
		{"本系统仅处理匿名化后的患者病历统计量。", "本系统不涉及个人信息。"},
		{"系统联系人姓名及手机号。", "本系统不涉及个人信息。"},
		{"例如，本系统保存患者病历。", "本系统不涉及个人信息。"},
		{"本系统拟采集访客人脸特征。", "本系统不涉及敏感个人信息。"},
		{"本系统保存患者病历。", "日志模块不涉及个人信息。"},
		{"本系统保存学生档案。", "本系统承载数据包括操作日志。"},
		{"本系统接收来自省审批平台的数据。", "本系统仅允许单向接收数据。"},
		{"本系统向内部部门发送业务明细。", "本系统不存在任何对外数据交互。"},
		{"本系统将预约记录保存到本地数据库。", "本系统支付数据不落地存储。"},
		{"本系统支持历史查询。", "本系统不保存历史业务数据。"},
	} {
		d := batchCrossFixtureReport("r", "合成甲系统", "260001", "", tc[0], tc[1], "")
		checkBusinessData(t, []Document{d}, nil)
	}
	d := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "本系统保存患者病历。", "本系统不涉及个人信息。", "")
	pdf := relationReportPDF(d)
	for i := range pdf.Lines {
		if strings.Contains(pdf.Lines[i].Text, "患者病历") {
			pdf.Lines[i].PDFUncertain = true
		}
	}
	checkBusinessData(t, []Document{pdf}, nil)
	d.Lines[7].Location = ""
	checkBusinessData(t, []Document{d}, nil)
}

// TestBusinessDataPaired 用途 验证表二真实动作与报告声明共用检查，已明确的表六问题优先。
// 参数 t 为同对象和跨对象、混合办件的测试环境。
// 返回值 无，重复或跨对象借用时失败。
func TestBusinessDataPaired(t *testing.T) {
	tables := inventoryFixtureTables("第二级")
	tables[1].rows = append(tables[1].rows, []string{"业务描述", "本系统查询患者手机号，但不保存。"})
	r := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "", "本系统不涉及个人信息。", "")
	for _, docs := range [][]Document{{inventoryWordFixture(t, "", tables), relationReportPDF(r)}, {relationPDF(tables), r}} {
		checkBusinessData(t, docs, map[string]string{"business_use_personal": "issue_found"})
	}
	other := batchCrossFixtureReport("other", "合成乙系统", "260002", "", "", "本系统不涉及个人信息。", "")
	checkBusinessData(t, []Document{relationPDF(tables), other}, nil)
	checkBusinessData(t, []Document{relationPDF(tables), r, relationReportPDF(r)}, nil)
}

// TestBusinessDataPolicy 用途 验证旧配置继承新默认值，仅关闭业务数据时旧核验依然生效。
// 参数 t 为隔离策略的测试上下文。
// 返回值 无，开关误伤既有规则时失败。
func TestBusinessDataPolicy(t *testing.T) {
	d := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "本系统保存患者病历。", "本系统不涉及个人信息。", "")
	prior := ActiveAuditPolicy()
	t.Cleanup(func() { _ = SetAuditPolicy(prior) })
	old, err := LoadAuditPolicyJSON(`{"version":"old","responsibilityNameMatchRequired":false}`)
	if err != nil || old.ResponsibilityNameMatchRequired {
		t.Fatal("旧姓名策略改变", err)
	}
	if err = SetAuditPolicy(old); err != nil {
		t.Fatal(err)
	}
	checkBusinessData(t, []Document{d}, map[string]string{"business_use_personal": "issue_found"})
	useBusinessPolicy(t, `{"version":"off","businessDataChecks":false}`)
	checkBusinessData(t, []Document{d}, nil)
	if p := ActiveAuditPolicy(); !p.FilingRelationChecks || !p.FilingValueChecks || !p.ResponsibilityNameMatchRequired {
		t.Fatal("关闭新规则改变原有策略")
	}
}

// TestBusinessDataSheets 用途 验证表二或报告中的真实动作只约束同名且唯一的表六。
// 参数 t 为本地 Word 及合成 PDF 回包测试环境。
// 返回值 无，同名读数漏审、重复报错或误借其他表时失败。
func TestBusinessDataSheets(t *testing.T) {
	for _, tc := range []struct{ action, name, label, choice, key, status string }{
		{"本系统查询预约记录中的患者手机号，但不保存。", "预约记录", "个人信息涉及情况", "☑不涉及", "personal", "issue_found"},
		{"本系统向第三方公司发送审批结果。", "审批结果", "与其他数据处理者的交互情况", "☑无交互", "flow", "issue_found"},
		{"本系统从公安系统获取人员身份信息。", "人员身份信息", "数据来源", "☑自行采集", "source", "insufficient_evidence"},
		{"本系统将预约记录写入本地数据库。", "预约记录", "数据存储位置", "不落地存储", "storage", "issue_found"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			tables := inventoryFixtureTables("第二级")
			tables[5].rows = [][]string{{"数据名称", tc.name}, {tc.label, tc.choice}}
			r := batchCrossFixtureReport("r", "合成甲系统", "260001", "", tc.action, "", "")
			want := map[string]string{"business_use_" + tc.key: tc.status}
			for _, docs := range [][]Document{{inventoryWordFixture(t, "", tables), relationReportPDF(r)}, {relationPDF(tables), r}} {
				checkBusinessData(t, docs, want)
			}
			tables[1].rows = append(tables[1].rows, []string{"业务描述", tc.action})
			checkBusinessData(t, []Document{relationPDF(tables)}, want)
			checkBusinessData(t, []Document{inventoryWordFixture(t, "", tables), r}, want)
			checkBusinessData(t, []Document{relationPDF(append(tables, tables[5])), r}, nil)
			tables[5].rows[0][1] = "其他记录"
			checkBusinessData(t, []Document{relationPDF(tables), r}, nil)
		})
	}
}

// TestBusinessDataExistingReceipt 用途 既有个人信息、流转检查已处理的证据不再派生同因问题。
// 参数 t 为合成备案表及报告测试环境。
// 返回值 无，原问题丢失或新增重复提示时失败。
func TestBusinessDataExistingReceipt(t *testing.T) {
	for _, tc := range []struct {
		action, claim, name, key string
		rows                     [][]string
	}{
		{"本系统保存患者病历。", "本系统不涉及个人信息。", "患者病历", filingFormBranchPrefix + "personal_selection", [][]string{{"个人信息涉及情况", "☑不涉及"}}},
		{"本系统向第三方公司发送审批数据。", "本系统无对外数据交互。", "审批数据", crossDataFlowKey, [][]string{{"单位间数据流转情况", "无"}, {"与其他数据处理者的交互情况", "☑无交互"}}},
	} {
		tables := inventoryFixtureTables("第二级")
		tables[5].rows = append([][]string{{"数据名称", tc.name}}, tc.rows...)
		r := batchCrossFixtureReport("r", "合成甲系统", "260001", "", tc.action, tc.claim, "")
		docs := []Document{inventoryWordFixture(t, "", tables), r}
		if !slices.ContainsFunc(PlanAuditSubchecks(docs, Unit{}), func(c AuditSubcheck) bool { return c.Key == tc.key && c.Status == "issue_found" }) {
			t.Fatalf("原有%s未命中", tc.key)
		}
		checkBusinessData(t, docs, nil)
	}
}

// TestBusinessDataFinalDuplicates 用途 验证同一对证据的模型与本地发现仅保留一项，其他问题不受影响。
// 参数 t 为终审发布上下文。
// 返回值 无，同一问题出现两次或另一问题被误合并时失败。
func TestBusinessDataFinalDuplicates(t *testing.T) {
	doc := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "本系统采集用户手机号。", "本系统不涉及个人信息。", "")
	docs := []Document{doc}
	plan := PlanAuditSubchecks(docs, Unit{})
	var refs []Evidence
	for _, c := range plan {
		if c.Key == "business_use_personal" {
			refs = c.Evidence
		}
	}
	if len(refs) != 2 {
		t.Fatal("缺少双边证据")
	}
	other := reviewFinding{Kind: "defect", Field: "report_data_categories", Text: "未写明其他业务类别", Evidence: refs[:1]}
	same := reviewFinding{Kind: "defect", Field: "report_data_categories", Text: "实际采集手机号与不涉及个人信息的声明不一致", Evidence: []Evidence{refs[1], refs[0]}}
	checks := []Result{{RuleID: carriedDataRuleID, Status: "fail", findings: []reviewFinding{same, other}}}
	ApplyProvenFieldSubchecks(checks, plan)
	if len(checks[0].findings) != 2 || !slices.ContainsFunc(checks[0].findings, func(f reviewFinding) bool { return f.Text == other.Text }) {
		t.Errorf("模型和本地发现未按事实去重，得到%d项", len(checks[0].findings))
	}
}

// TestBusinessDataQualityDuplicate 用途 同一原件的两句矛盾在质量复核中只能发布一次。
// 参数 t 为同一对引文不同描述的质量发布上下文。
// 返回值 无，重复或错误吞并独立问题时失败。
func TestBusinessDataQualityDuplicate(t *testing.T) {
	d := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "本系统采集用户手机号。", "本系统不涉及个人信息。", "")
	docs := []Document{d}
	plan := PlanAuditSubchecks(docs, Unit{})
	for _, c := range plan {
		if c.Key != "business_use_personal" {
			continue
		}
		f := QualityFinding{Category: "classification", Type: "fact_conflict", Severity: "defect", Message: "实际采集手机号与不涉及个人信息的声明不一致", Evidence: c.Evidence}
		other := f
		other.Message = "同段的定级对象名称前后不符"
		result := filterQualityPublicationFindings(&QualityReview{Findings: []QualityFinding{f, other}}, plan, docs, nil)
		if result == nil || len(result.Findings) != 1 || result.Findings[0].Message != other.Message {
			t.Error("同一事实未去重或误伤不同事项")
		}
		return
	}
	t.Fatal("没有触发本地检查")
}

// TestBusinessDataDistinctObjects 用途 防止同名字段、相同段号及相同句子合并不同对象的真实问题。
// 参数 t 为两份独立报告的审核环境。
// 返回值 无，跨对象合并、借用或丢失问题时失败。
func TestBusinessDataDistinctObjects(t *testing.T) {
	first := batchCrossFixtureReport("a", "合成甲系统", "260001", "", "本系统查询用户手机号。", "本系统不涉及个人信息。", "")
	second := batchCrossFixtureReport("b", "合成乙系统", "260002", "", "本系统查询用户手机号。", "本系统不涉及个人信息。", "")
	docs := []Document{first, second}
	coverage, issues := InitialPreparedAuditReview(docs, PlanAuditSubchecks(docs, Unit{}))
	counts := map[string]int{}
	for _, c := range BuildAuditConclusions(coverage, issues, docs...) {
		if c.CheckKey != "business_use_personal" {
			continue
		}
		if c.Conclusion != "defect" || len(c.Evidence) < 2 || c.Evidence[0].AttachmentID != c.Evidence[1].AttachmentID {
			t.Fatal("报告证据越界或缺失")
		}
		counts[c.Evidence[0].AttachmentID]++
	}
	if counts["a"] != 1 || counts["b"] != 1 {
		t.Errorf("预期每个对象一个独立问题，实际%v", counts)
	}
	first.Lines[9].Text = ""
	second.Lines[7].Text = ""
	checkBusinessData(t, []Document{first, second}, nil)
}

// TestBusinessDataOptionGuards 用途 仅按同对象本期的唯一实选判定，已有报告内部问题独立保留。
// 参数 t 为单对象表六原件与不同版本报告的测试环境。
// 返回值 无，读数未决时推定勾选或吞掉报告原有实证时失败。
func TestBusinessDataOptionGuards(t *testing.T) {
	tables := inventoryFixtureTables("第二级")
	tables[5].rows = [][]string{{"数据名称", "预约记录"}, {"个人信息涉及情况", "☑不涉及 ☑涉及一般个人信息"}}
	r := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "本系统查询预约记录中的用户手机号。", "本系统不涉及个人信息。", "")
	checkBusinessData(t, []Document{relationPDF(tables), r}, map[string]string{"business_use_personal": "issue_found"})
	tables[5].rows[1][1] = "☑不涉及"
	r.Lines[9].Text = ""
	tables[2].rows = append(tables[2].rows, []string{"定级时间", "2024年1月1日"})
	r.Lines[5].Text = "定级时间：2025年1月1日"
	checkBusinessData(t, []Document{inventoryWordFixture(t, "", tables), r}, nil)
}

// TestBusinessDataComprehensive 用途 验证全面审核与本地用相同两句原文核对同一事项时只出一条。
// 参数 t 为数据清单疑点和独立业务问题的合成发布上下文。
// 返回值 无，误删独立问题或重复发布同一矛盾时失败。
func TestBusinessDataComprehensive(t *testing.T) {
	doc := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "本系统维护学生档案。", "本系统仅存储系统日志。", "")
	docs := []Document{doc}
	plan := PlanAuditSubchecks(docs, Unit{})
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	var refs []Evidence
	for _, c := range plan {
		if c.Key == "business_use_inventory" {
			refs = c.Evidence
		}
	}
	if len(refs) != 2 {
		t.Fatal("缺少业务及日志证据")
	}
	pair := ComprehensiveItem{ObjectID: "r", Domain: "consistency", Key: "business_data", Subject: "业务功能与承载数据",
		Status: "pending", Message: "报告所列数据与业务功能的对应关系不明确。", Evidence: []Evidence{refs[1], refs[0]}}
	coverage.Comprehensive = &ComprehensiveReview{Status: "complete", Items: []ComprehensiveItem{pair}}
	count := 0
	for _, card := range BuildAuditConclusions(coverage, issues, docs...) {
		if card.CheckKey == "business_use_inventory" || card.CheckKey == "business_data" {
			count++
			if card.CheckKey != "business_use_inventory" || !slices.Contains(card.Sources, "全面审核") {
				t.Errorf("未复用带双边证据的具体问题 %s %v", card.CheckKey, card.Sources)
			}
		}
	}
	if count != 1 {
		t.Errorf("全面审核后同一整改事项有%d条", count)
	}
}

// TestBusinessDataGradeIsolation 用途 防止新增业务数据回执改变原有定级规则的待核展示。
// 参数 t 为原有保护等级检查点测试环境。
// 返回值 无，旧定级检查被纳入新业务提示时失败。
func TestBusinessDataGradeIsolation(t *testing.T) {
	c := AuditSubcheck{RuleID: "protection_level", Key: "business_data_grade_floor", ScopeKey: "report", Title: "业务信息等级",
		Status: "insufficient_evidence", Message: "分级字段未确认"}
	coverage := &Coverage{Subchecks: []AuditSubcheck{c}}
	recordRequiredFieldGaps(coverage)
	if len(coverage.Gaps) != 1 || !strings.Contains(coverage.Gaps[0].Reason, c.Title) {
		t.Fatal("原定级规则的待核标题被业务数据提示覆盖")
	}
}

package filingaudit

import (
	"slices"
	"strings"
	"testing"
)

// impactReport 用途 生成可分别控制两类实填论证的离线报告。
// 参数 info、service 为业务信息和系统服务的客体、程度、后果原句。
// 返回值 包含真实章节和可定位段号的合成报告。
func impactReport(info, service []string) Document {
	lines := []string{"R02 定级对象构成", "定级对象名称：合成审批系统", "定级对象编号：260001"}
	for i, part := range [][]string{info, service} {
		if len(part) == 0 {
			continue
		}
		headings := [][3]string{
			{"R07 业务信息受到破坏时所侵害客体的确定", "R08 业务信息受到破坏时的侵害程度", "R09 业务信息安全保护等级的确定"},
			{"R11 系统服务受到破坏时所侵害客体的确定", "R12 系统服务受到破坏时的侵害程度", "R13 系统服务安全保护等级的确定"},
		}[i]
		lines = append(lines, headings[0], part[0], headings[1])
		lines = append(lines, part[1:]...)
		lines = append(lines, headings[2])
	}
	return Document{Kind: report, AttachmentID: "impact", FileName: "合成报告.docx", Lines: wordLines(lines)}
}

// impactPDF 用途 将同源段落投影为章节和页面覆盖完整的合成 PDF。
// 参数 doc 为上述 Word 报告。
// 返回值 带 PDF 原始物理位置的审核对象。
func impactPDF(doc Document) Document {
	pdf := relationReportPDF(doc)
	pdf.ParsedPDF.Coverage = "CLOSED"
	for i := range pdf.ParsedPDF.Pages {
		pdf.ParsedPDF.Pages[i].Coverage = "CLOSED"
	}
	for i := range pdf.ParsedPDF.Scopes {
		pdf.ParsedPDF.Scopes[i].Coverage = "CLOSED"
	}
	return pdf
}

// checkImpactReview 用途 核对首版业务结论、可回查原文、证据数量和发布次数。
// 参数 t 为测试上下文，doc 为待核文档，want 为预期问题后缀及原因关键字。
// 返回值 审核计划供重复审核和矩阵检查使用。
func checkImpactReview(t *testing.T, doc Document, want map[string]string) []AuditSubcheck {
	t.Helper()
	docs := []Document{doc}
	plan := PlanAuditSubchecks(docs, Unit{})
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	planned, shown := map[string]int{}, map[string]int{}
	for _, c := range plan {
		key, ok := strings.CutPrefix(c.Key, "impact_review_")
		if !ok {
			continue
		}
		planned[key]++
		if c.RuleID != "protection_level" || c.Status != "insufficient_evidence" || c.ReadMode != "local" || len(c.RequiredRead) == 0 ||
			want[key] == "" || !strings.Contains(c.Message, want[key]) {
			t.Errorf("%s 意外回执 %s %s %s", doc.FileName, key, c.Status, c.Message)
		}
	}
	for _, c := range BuildAuditConclusions(coverage, issues, docs...) {
		key, ok := strings.CutPrefix(c.CheckKey, "impact_review_")
		if !ok {
			continue
		}
		shown[key]++
		if c.Conclusion != "pending" || want[key] == "" || !strings.Contains(c.Reason, want[key]) || len(c.Evidence) < 2 {
			t.Errorf("意外发布 %s %s 引文%d 原因%s", key, c.Conclusion, len(c.Evidence), c.Reason)
		}
		for _, e := range c.Evidence {
			if !e.HasDirectQuote() || e.materialKey() != doc.materialKey() || doc.ParsedPDF != nil && e.PDFAnchor.Page == 0 ||
				doc.ParsedPDF == nil && e.WordAnchor.Paragraph == 0 {
				t.Errorf("%s 引文无原件位置 %s", key, e.Location)
			}
		}
	}
	for key := range want {
		if planned[key] != 1 || shown[key] != 1 {
			t.Errorf("%s %s 计划%d 展示%d", doc.FileName, key, planned[key], shown[key])
		}
	}
	return plan
}

const (
	rightsClaim  = "侵害的客体为公民、法人和其他组织的合法权益。"
	socialClaim  = "侵害的客体为社会秩序、公共利益。"
	generalClaim = "侵害程度为一般损害。"
	severeClaim  = "侵害程度为严重损害。"
	extremeClaim = "侵害程度为特别严重损害。"
)

// TestImpactReviewFormats 用途 覆盖客体、程度、两类后果混用、照搬和论证空泛。
// 参数 t 为 Word 和 PDF 的同源对照测试环境。
// 返回值 无，各类疑点只允许人工核实并保留原句。
func TestImpactReviewFormats(t *testing.T) {
	copied := "全市参保人员将无法办理异地就医报销申请，造成医疗费用结算延误并影响补偿款发放。"
	for _, tc := range []struct {
		name          string
		info, service []string
		key, reason   string
	}{
		{"公共服务受损", nil, []string{rightsClaim, severeClaim, "系统中断会导致全市公共服务大面积停摆。"}, "service_subject", "公共服务"},
		{"仅限内部人员", []string{"侵害的客体为国家安全。", severeClaim, "泄露影响仅限于本单位少量内部员工。"}, nil, "business_subject", "国家安全"},
		{"大范围瘫痪", nil, []string{socialClaim, generalClaim, "将导致大范围业务瘫痪并造成重大经济损失。"}, "service_degree", "一般损害"},
		{"短时恢复", []string{socialClaim, extremeClaim, "可在短时间内恢复，不影响正常业务。"}, nil, "business_degree", "特别严重损害"},
		{"业务写服务", []string{rightsClaim, severeClaim, "系统宕机导致网络中断，群众无法在线办理业务。"}, nil, "business_basis", "系统服务"},
		{"服务写业务", nil, []string{rightsClaim, severeClaim, "会导致个人信息泄露和档案数据被篡改。"}, "service_basis", "业务信息"},
		{"同一后果照搬", []string{rightsClaim, severeClaim, copied}, []string{socialClaim, generalClaim, copied}, "reuse", "相同"},
		{"只有损害程度", []string{rightsClaim, "对公民、法人和其他组织的合法权益造成严重损害。"}, nil, "business_basis", "具体后果"},
		{"只有公共利益", nil, []string{socialClaim, "会影响社会秩序和公共利益。"}, "service_basis", "具体后果"},
		{"三级依据空泛", nil, []string{socialClaim, severeClaim, "影响十分严重。"}, "service_basis", "具体后果"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			word := impactReport(tc.info, tc.service)
			if tc.name == "三级依据空泛" {
				word.Lines = append(word.Lines, Line{Location: "第 10 段", Text: "系统服务安全保护等级为第三级。"})
			}
			for _, doc := range []Document{word, impactPDF(word)} {
				checkImpactReview(t, doc, map[string]string{tc.key: tc.reason})
			}
		})
	}
}

// TestImpactReviewBoundaries 用途 排除否定、示例、混合因果、范围未闭合和同名模板用语。
// 参数 t 为独立反例测试环境。
// 返回值 无，任何新问题或因识别缺口推断出材料缺项均失败。
func TestImpactReviewBoundaries(t *testing.T) {
	for _, d := range []Document{
		impactReport([]string{rightsClaim, severeClaim, "学生档案泄露会导致个人隐私受损。"}, nil),
		impactReport(nil, []string{rightsClaim, generalClaim, "不会导致全市公共服务瘫痪或重大经济损失。"}),
		impactReport(nil, []string{rightsClaim, generalClaim, "例如，造成大范围业务瘫痪。"}),
		impactReport([]string{rightsClaim, severeClaim, "数据被篡改导致系统中断，业务无法正常办理。"}, nil),
		impactReport(nil, []string{socialClaim, severeClaim, "系统服务中断可能导致个人信息泄露，用户无法办理业务。"}),
		impactReport(nil, []string{socialClaim, extremeClaim, "短时间内无法恢复，严重影响业务办理。"}),
		impactReport([]string{rightsClaim, generalClaim, "会导致档案信息泄露。"}, []string{rightsClaim, generalClaim, "会导致审批业务中断。"}),
		impactReport(nil, []string{rightsClaim, ""}),
		impactReport([]string{"侵害客体为公民、法人和其他组织的合法权益及社会秩序、公共利益。", severeClaim, "会导致全市公共服务中断。"}, nil),
		impactReport(nil, []string{socialClaim, "若仅为一般损害则无需扩大处置。", "本次侵害程度为严重损害。", "会造成重大经济损失。"}),
	} {
		checkImpactReview(t, d, nil)
	}
	bare := impactReport([]string{rightsClaim, severeClaim}, nil)
	checkImpactReview(t, relationReportPDF(bare), nil)
	bare.Lines[6].Location = ""
	checkImpactReview(t, bare, nil)
	pdf := impactPDF(impactReport(nil, []string{socialClaim, generalClaim, "会造成重大经济损失。"}))
	for i := range pdf.Lines {
		if strings.Contains(pdf.Lines[i].Text, "经济损失") {
			pdf.Lines[i].PDFUncertain = true
		}
	}
	checkImpactReview(t, pdf, nil)
}

// TestImpactReviewPolicy 用途 核实历史配置默认启用且单独关闭不影响现有业务规则。
// 参数 t 为按测试恢复原策略的上下文。
// 返回值 无，联动其他阶段或策略错误时失败。
func TestImpactReviewPolicy(t *testing.T) {
	doc := impactReport(nil, []string{socialClaim, generalClaim, "会造成重大经济损失。"})
	useBusinessPolicy(t, `{"version":"old","businessContextChecks":false,"businessDataChecks":false}`)
	checkImpactReview(t, doc, map[string]string{"service_degree": "一般损害"})
	useBusinessPolicy(t, `{"version":"off","impactReasoningChecks":false}`)
	checkImpactReview(t, doc, nil)
	previous := batchCrossFixtureReport("r", "合成甲系统", "260001", "本系统仅供内部人员使用。", "公众直接登录本系统。", "", "")
	if !slices.ContainsFunc(PlanAuditSubchecks([]Document{previous}, Unit{}), func(c AuditSubcheck) bool { return c.Key == "business_context_access" }) {
		t.Error("关闭定级合理性核验影响了 2.3.2")
	}
}

// TestImpactReviewSemanticPlan 用途 已明确要人工复核的同一论证不再请求模型或被误判通过。
// 参数 t 为同一对象及另一份独立报告的离线语义调度环境。
// 返回值 无，跨对象核销、重复调度或其他分项被跳过时失败。
func TestImpactReviewSemanticPlan(t *testing.T) {
	doc := impactReport([]string{rightsClaim, severeClaim, "系统宕机导致网络中断，群众无法正常办理业务。"},
		[]string{socialClaim, generalClaim, "全市公共服务大面积瘫痪。"})
	other := impactReport([]string{rightsClaim, severeClaim}, nil)
	other.AttachmentID = "other"
	model := newDeepSeek(defaultDeepSeekConfig(), "loopback").WithDefaultSemanticBundles()
	model.auditSubcheckPlan = PlanAuditSubchecks([]Document{doc}, Unit{})
	for _, original := range []Document{doc, other} {
		object := semanticSingleObject(original)
		scheduled, manual := map[string]int{}, map[string]int{}
		for _, job := range model.planSemanticJobs(object, model.semanticSources(original, object.id), Unit{}) {
			for _, spec := range job.checks {
				scheduled[spec.CheckpointID]++
			}
			for _, receipt := range job.local {
				if receipt.result.Status == "manual" && len(receipt.result.Evidence) >= 2 {
					manual[receipt.spec.CheckpointID]++
				}
			}
		}
		if original.AttachmentID == "other" {
			if scheduled["business_impact_reason"] != 1 || manual["business_impact_reason"] != 0 {
				t.Error("另一对象的论证被错误复用")
			}
			continue
		}
		if scheduled["business_impact_reason"] != 0 || manual["business_impact_reason"] != 1 {
			t.Errorf("同一论证仍请求模型或被误判通过，模型%d 待核%d", scheduled["business_impact_reason"], manual["business_impact_reason"])
		}
		if scheduled["business_degree"] != 1 || scheduled["service_degree"] != 1 {
			t.Error("原有程度提取被错误跳过")
		}
	}
}

// TestImpactReviewPublication 用途 同一证据的 AI、质量复核和全面审核应共用一处展示。
// 参数 t 为含逆序引文、人工意见与其他检查的回执环境。
// 返回值 无，同因重报或吞并其他事实时失败。
func TestImpactReviewPublication(t *testing.T) {
	doc := impactReport(nil, []string{rightsClaim, severeClaim, "系统中断会导致全市公共服务大面积停摆。"})
	docs := []Document{doc}
	plan := checkImpactReview(t, doc, map[string]string{"service_subject": "公共服务"})
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	for _, c := range plan {
		if c.Key != "impact_review_service_subject" {
			continue
		}
		refs := []Evidence{c.Evidence[1], c.Evidence[0]}
		reason := "请核实受侵害客体与实际影响范围是否相符"
		issues = append(issues, Issue{ID: "impact", RuleID: c.RuleID, Source: "deepseek", Status: "pending",
			CheckKey: "service_impact_subject", Message: reason, Evidence: refs})
		pair := ComprehensiveItem{ObjectID: "impact", Domain: "consistency", Key: "service_interest", Subject: "服务受侵害客体与损害程度",
			Status: "pending", Message: reason, Evidence: refs}
		coverage.Comprehensive = &ComprehensiveReview{Status: "complete", Items: []ComprehensiveItem{pair}}
		hits := 0
		for _, card := range BuildAuditConclusions(coverage, issues, docs...) {
			if !slices.Contains([]string{c.Key, "service_impact_subject", "service_interest"}, card.CheckKey) {
				continue
			}
			hits++
			if card.CheckKey != c.Key || !slices.Contains(card.Sources, "AI") || !slices.Contains(card.Sources, "全面审核") {
				t.Errorf("未合并 %s %v", card.CheckKey, card.Sources)
			}
		}
		if hits != 1 {
			t.Errorf("同一客体疑点发布了%d次", hits)
		}
		if repeatsBusinessCheck(c, "请核实定级时间", refs) {
			t.Error("独立日期问题被误合并")
		}
		f := QualityFinding{Category: "classification", Type: "fact_conflict", Severity: "review", Message: reason, Evidence: refs}
		other := f
		other.Severity, other.Message = "defect", "系统名称与实际项目名称不一致"
		q := filterQualityPublicationFindings(&QualityReview{Findings: []QualityFinding{f, other}}, plan, docs, nil)
		if q == nil || len(q.Findings) != 1 || q.Findings[0].Message != other.Message {
			t.Error("质量复核去重错误")
		}
	}
}

// TestImpactReviewMatrix 用途 正文与矩阵的明确错标继续由原矩阵规则报告一次。
// 参数 t 为带实际错选等级格的 Word 报告。
// 返回值 无，旧矩阵缺陷丢失或派生重复问题时失败。
func TestImpactReviewMatrix(t *testing.T) {
	d := impactReport([]string{rightsClaim, severeClaim, "会造成学生档案信息泄露。"}, nil)
	d.Lines = append(d.Lines, Line{Location: "第 10 段", Text: "第一级", Matrix: &matrixCell{Table: 1, X: 1, Y: 1, ActualText: "第一级", DirectFill: "A6A6A6"}})
	plan := checkImpactReview(t, d, nil)
	coverage, _ := InitialPreparedAuditReview([]Document{d}, plan)
	n := 0
	for _, check := range coverage.Subchecks {
		if check.Key == "business_matrix" && check.Status == "issue_found" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("矩阵错标回执%d条", n)
	}
}

// TestImpactReviewOriginals 用途 核对真实 DOCX 解析的中文标题、同段证据和多段照搬。
// 参数 t 为本地合成原件环境。
// 返回值 无，漏读自然章节、引文丢失或复用判断越界时失败。
func TestImpactReviewOriginals(t *testing.T) {
	doc := filingInventoryReportFixture(t, []string{"定级对象构成", "定级对象名称：合成审批系统",
		"系统服务受到破坏时所侵害客体的确定", socialClaim,
		"系统服务受到破坏时对侵害客体的侵害程度的确定", "侵害程度为一般损害，但会造成重大经济损失。",
		"系统服务安全保护等级的确定", "系统服务安全保护等级为第二级。"}, nil)
	checkImpactReview(t, doc, map[string]string{"service_degree": "一般损害"})
	bare := impactReport(nil, []string{socialClaim, severeClaim})
	bare.Lines = append(bare.Lines, Line{Location: "第 9 段", Text: "系统服务安全保护等级为第三级。"})
	for _, d := range []Document{bare, impactPDF(bare)} {
		plan := checkImpactReview(t, d, map[string]string{"service_basis": "第三级"})
		for _, c := range plan {
			if c.Key == "impact_review_service_basis" && len(c.Evidence) != 3 {
				t.Error("应附已填写的对应分项等级")
			}
		}
	}
	a, b := "参保人员将无法办理医疗费用报销申请。", "报销款项发放延误将造成经济纠纷。"
	copyDoc := impactReport([]string{rightsClaim, severeClaim, a, b}, []string{socialClaim, generalClaim, a, b})
	checkImpactReview(t, copyDoc, map[string]string{"reuse": "相同"})
	different := impactReport([]string{rightsClaim, severeClaim, a, "还会造成个人信息泄露。"}, []string{socialClaim, generalClaim, a, b})
	checkImpactReview(t, different, nil)
}

// TestImpactReviewSafety 用途 保留跨分项合理因果及矛盾以外的其他审核。
// 参数 t 为真实原件与 OCR 不确定、跨对象、混合语句等反例环境。
// 返回值 无，误判缺项、覆盖原有模板提示或重复审核时失败。
func TestImpactReviewSafety(t *testing.T) {
	for _, d := range []Document{
		impactReport(nil, []string{socialClaim, generalClaim, "不会出现全市公共服务瘫痪。"}),
		impactReport(nil, []string{socialClaim, generalClaim, "公共服务不至于大面积瘫痪。"}),
		impactReport([]string{rightsClaim, "对社会秩序、公共利益造成严重损害。"}, nil),
		impactReport([]string{rightsClaim, severeClaim, "档案泄露将造成严重损害，系统服务也可能中断。"}, nil),
		impactReport(nil, []string{rightsClaim, generalClaim, "不会发生数据泄露。"}),
		impactReport([]string{rightsClaim, generalClaim, "示例说明：将导致大范围业务瘫痪。"}, nil),
	} {
		checkImpactReview(t, d, nil)
	}
	open := relationReportPDF(impactReport([]string{rightsClaim, severeClaim, "会造成系统服务中断。"}, nil))
	checkImpactReview(t, open, nil)
	ambiguous := impactReport([]string{rightsClaim, generalClaim, "会造成重大经济损失。"}, nil)
	ambiguous.Lines = append(ambiguous.Lines, Line{Location: "第 12 段", Text: "定级对象名称：另一对象"})
	checkImpactReview(t, ambiguous, nil)
	d := impactReport(nil, []string{socialClaim, severeClaim, "将导致患者无法挂号就诊，病历数据泄露。"})
	d.Lines = append([]Line{{Location: "第 23 段", Text: "R03 承载业务情况"}, {Location: "第 24 段", Text: "本系统仅用于学生学籍管理。"}}, d.Lines...)
	contextResults(t, []Document{d}, map[string]string{"impact": "pending"})
	checkImpactReview(t, d, nil)
}

// TestImpactReviewDefectPrecedence 用途 已确认的同因问题与定级待核合并，人工意见及独立原文保持独立。
// 参数 t 为包含 AI 缺陷、全面审核和人工结论的终审台账。
// 返回值 无，重复报错、确证等级被降级或误删人工意见时失败。
func TestImpactReviewDefectPrecedence(t *testing.T) {
	d := impactReport(nil, []string{rightsClaim, severeClaim, "会导致全市公共服务中断。"})
	plan := checkImpactReview(t, d, map[string]string{"service_subject": "公共服务"})
	for _, c := range plan {
		if c.Key != "impact_review_service_subject" {
			continue
		}
		local := AuditConclusion{ID: "local", CheckKey: c.Key, Reason: c.Message, Evidence: c.Evidence, Conclusion: "pending", Sources: []string{"子项回执"}}
		model := AuditConclusion{ID: "model", CheckKey: "service_impact_subject", Reason: "侵害客体前后不符", Evidence: c.Evidence, Conclusion: "defect", Sources: []string{"AI"}}
		human := model
		human.Sources = []string{"human"}
		human.ID = "human"
		comprehensive := model
		comprehensive.Sources = []string{"全面审核"}
		comprehensive.Conclusion = "pending"
		for _, items := range [][]AuditConclusion{{model, local, human, comprehensive}, {local, comprehensive, model, human}} {
			ledger := newReviewIssueLedger(items)
			ledger.consolidateRepeated()
			if len(ledger.items) != 2 || !slices.ContainsFunc(ledger.items, func(x AuditConclusion) bool {
				return x.ID == "model" && x.Conclusion == "defect" && slices.Contains(x.Sources, "子项回执") && slices.Contains(x.Sources, "全面审核")
			}) || !slices.ContainsFunc(ledger.items, func(x AuditConclusion) bool { return x.ID == "human" }) {
				t.Errorf("确证问题与同因待核归并失败，共%d条", len(ledger.items))
			}
		}
	}
}

// TestImpactReviewNarrative 用途 真实模板里的受损条件不能被误当作具体后果，客体同句中的其他事实也不能丢失。
// 参数 t 为两种原件的自然行文及分段场景。
// 返回值 无，只凭受损前提结清审核、重复发布或错借另一对象时失败。
func TestImpactReviewNarrative(t *testing.T) {
	subject := "业务信息受到破坏时，所侵害的客体为公民、法人和其他组织的合法权益。"
	degree := "业务信息受到破坏时，会对公民、法人和其他组织的合法权益造成严重损害。"
	d := impactReport([]string{subject, degree}, nil)
	for _, doc := range []Document{d, impactPDF(d)} {
		checkImpactReview(t, doc, map[string]string{"business_basis": "具体后果"})
	}
	d.Lines[4].Text = "侵害的客体为公民、法人和其他组织的合法权益，会导致档案信息泄露。"
	checkImpactReview(t, d, nil)
	d.Lines[4].Text = subject
	d.Lines[6].Text = "侵害程度为严重损害。会造成档案信息泄露。"
	checkImpactReview(t, d, nil)
	a := impactReport([]string{rightsClaim, severeClaim}, nil)
	b := impactReport([]string{rightsClaim, severeClaim}, nil)
	b.AttachmentID, b.FileName = "second", "另一报告.docx"
	b.Lines[1].Text, b.Lines[2].Text = "定级对象名称：合成乙系统", "定级对象编号：260002"
	docs := []Document{a, b, a}
	coverage, issues := InitialPreparedAuditReview(docs, PlanAuditSubchecks(docs, Unit{}))
	hits := map[string]int{}
	for _, card := range BuildAuditConclusions(coverage, issues, docs...) {
		if card.CheckKey != "impact_review_business_basis" {
			continue
		}
		if len(card.Evidence) != 2 || card.Evidence[0].materialKey() != card.Evidence[1].materialKey() {
			t.Fatal("两份报告依据混用")
		}
		hits[card.Evidence[0].AttachmentID]++
	}
	if hits["impact"] != 1 || hits["second"] != 1 {
		t.Errorf("同一报告重报或不同对象被合并 %v", hits)
	}
}

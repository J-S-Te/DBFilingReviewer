package filingaudit

import (
	"slices"
	"strings"
	"testing"
)

// contextResults 用途 通过正式规划与首版发布核对每个独立问题及原件定位。
// 参数 t 为合成材料测试环境，docs 为同批 Word 或 PDF 原件，want 为新增问题及对应严重程度。
// 返回值 无，漏判、重复发布、误报或定位不完整时失败。
func contextResults(t *testing.T, docs []Document, want map[string]string) {
	t.Helper()
	plan := PlanAuditSubchecks(docs, Unit{})
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	seen := map[string]bool{}
	for _, card := range BuildAuditConclusions(coverage, issues, docs...) {
		key, ok := strings.CutPrefix(card.CheckKey, "business_context_")
		if !ok {
			continue
		}
		if seen[key] || want[key] != card.Conclusion {
			t.Errorf("%s %s 重复或非预期结论 %s %s", docs[0].FileName, key, card.Conclusion, card.Reason)
		}
		seen[key] = true
		if len(card.Evidence) == 0 || key != "placeholder" && len(card.Evidence) < 2 {
			t.Errorf("%s 未保留必要引文", key)
		}
		for _, ref := range card.Evidence {
			if !ref.HasDirectQuote() || ref.WordAnchor.Paragraph == 0 && ref.PDFAnchor.Page == 0 {
				t.Errorf("%s 定位丢失 %s", key, ref.Location)
			}
		}
		if card.Conclusion == "defect" && !slices.ContainsFunc(issues, func(i Issue) bool { return i.Field == card.CheckKey && i.Status == "confirmed" }) {
			t.Errorf("%s 未进入首版缺陷", key)
		}
	}
	for key := range want {
		if !seen[key] {
			t.Errorf("%s 缺少 %s", docs[0].FileName, key)
		}
	}
	for _, c := range plan {
		if key, ok := strings.CutPrefix(c.Key, "business_context_"); ok && (want[key] == "" || len(c.RequiredRead) == 0 || c.ReadMode != "local") {
			t.Errorf("不应新增本地回执或缺少证据 %s", key)
		}
	}
}

// TestBusinessContextFormats 用途 同源报告在 Word 与 PDF 中应输出相同的规模、服务和模板疑点。
// 参数 t 为带原件位置的离线测试环境。
// 返回值 无，两种格式的结论、数量或严重性不符时失败。
func TestBusinessContextFormats(t *testing.T) {
	for _, tc := range []struct{ name, r2, r3, r4, key, status string }{
		{"子集超总数", "", "本系统共有注册用户5000人。其中审批子系统有独立注册用户8000人。", "", "users", "defect"},
		{"同口径档案", "", "本系统有10万名注册用户，所有注册用户均有独立档案。", "本系统现有用户档案100份。", "records", "pending"},
		{"存量偏小", "", "本系统已连续运行5年。", "业务记录每月新增1万条，全部永久保存。目前共有业务记录2万条。", "retention", "pending"},
		{"同句年度业务量", "", "2025年日均办理10万笔，全年办理100万笔。", "", "volume", "pending"},
		{"仅内网访问", "本系统仅限内网访问。", "群众从互联网直接访问本系统。", "", "access", "defect"},
		{"直接注册", "本系统仅供内部人员使用。", "群众可直接在本系统注册账号。", "", "access", "defect"},
		{"同年业务量", "", "2025年日均办理10万笔业务。2025年全年办理100万笔业务。", "", "volume", "pending"},
		{"公网与专网", "本系统仅允许通过单位内部专网登录。", "社会公众通过互联网直接登录本系统办理业务。", "", "access", "defect"},
		{"内部与直接注册", "本系统仅供内部工作人员使用。", "群众可直接注册账号并登录本系统。", "", "access", "defect"},
		{"移动端入口存疑", "本系统仅通过单位内网访问。", "群众可通过微信小程序在线办理业务。", "", "access", "pending"},
		{"统一认证依赖", "本系统不依赖任何外部系统。", "本系统必须通过外部统一身份认证平台才能登录。", "", "dependency", "defect"},
		{"占位名称", "", "本系统名称为XXX系统，主要提供业务审批。", "", "placeholder", "pending"},
		{"填表提示", "", "业务描述：请根据实际情况填写。", "", "placeholder", "pending"},
		{"残留其他系统", "", "本次定级对象为财务报销系统，主要负责报销审批。", "", "mismatch", "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			word := batchCrossFixtureReport("r", "合成甲系统", "260001", tc.r2, tc.r3, tc.r4, "")
			for _, doc := range []Document{word, relationReportPDF(word)} {
				contextResults(t, []Document{doc}, map[string]string{tc.key: tc.status})
			}
		})
	}
}

// TestBusinessContextGuards 用途 不同统计口径、工作人员代办及规范模板均不可推断出问题。
// 参数 t 为独立反例测试环境。
// 返回值 无，出现额外业务提示时失败。
func TestBusinessContextGuards(t *testing.T) {
	for _, tc := range [][3]string{
		{"", "本系统共有注册用户5000人。其中审批子系统有独立注册用户0.5万人。", ""},
		{"", "本系统共有注册用户5000人。其中审批子系统累计访问8000人次。", ""},
		{"", "2024年本系统共有注册用户5000人。2025年其中审批子系统有独立注册用户8000人。", ""},
		{"", "本系统有10万名注册用户。", "本系统现有用户档案100份。"},
		{"", "2025年日均办理10万笔业务。2024年全年办理100万笔业务。", ""},
		{"", "2024年日均办理1万笔业务。2024年全年办理366万笔业务。", ""},
		{"", "本系统已运行5年。", "业务记录每月新增1万条，按月清理。目前共有业务记录2万条。"},
		{"本系统仅允许通过单位内部专网登录。", "窗口工作人员代群众在线办理业务。", ""},
		{"本系统仅供内部人员使用。", "公众无法直接登录本系统，由窗口人员代办。", ""},
		{"本系统仅供内部人员使用。", "拟支持群众直接注册账号并登录本系统。", ""},
		{"运维后台仅允许通过单位内网登录。", "公众通过互联网直接登录本系统。", ""},
		{"本系统仅通过单位内网访问。", "群众通过外部门户申报，网关转发后由工作人员在本系统办理。", ""},
		{"本系统为独立定级对象。", "本系统必须通过外部统一身份认证平台才能登录。", ""},
		{"本系统不依赖任何外部系统。", "本系统可选择使用外部统一身份认证平台登录。", ""},
		{"", "填写说明：请根据实际情况填写。", ""},
		{"", "例如，XXX系统支持财务报销。", ""},
		{"", "本系统与财务报销系统交换数据。", ""},
		{"", "合成甲系统（以下简称财务报销系统）。本次定级对象为财务报销系统。", ""},
	} {
		d := batchCrossFixtureReport("r", "合成甲系统", "260001", tc[0], tc[1], tc[2], "")
		contextResults(t, []Document{d}, nil)
	}
}

// TestBusinessContextMixed 用途 复用表二实选和唯一匹配，保留原有关联核验的一条反馈。
// 参数 t 为混合格式的同一对象与不同对象测试环境。
// 返回值 无，原有关联规则被覆盖、重复报错或跨对象借用证据时失败。
func TestBusinessContextMixed(t *testing.T) {
	tables := inventoryFixtureTables("第二级")
	tables[1].rows = append(tables[1].rows, []string{"服务对象", "☑仅单位内部人员"})
	r := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "公众可直接登录本系统办理业务。", "", "")
	for _, docs := range [][]Document{{inventoryWordFixture(t, "", tables), relationReportPDF(r)}, {relationPDF(tables), r}} {
		contextResults(t, docs, map[string]string{"access": "defect"})
	}
	other := batchCrossFixtureReport("s", "合成乙系统", "260002", "", "公众可直接登录本系统办理业务。", "", "")
	contextResults(t, []Document{relationPDF(tables), other}, nil)
	contextResults(t, []Document{relationPDF(tables), r, relationReportPDF(r)}, nil)
	r.Lines[7].Text = "本系统面向社会公众提供服务。公众可直接登录本系统办理业务。"
	docs := []Document{relationPDF(tables), r}
	contextResults(t, docs, nil)
	if !slices.ContainsFunc(PlanAuditSubchecks(docs, Unit{}), func(c AuditSubcheck) bool { return c.Key == "relation_audience" && c.Status == "issue_found" }) {
		t.Fatal("表二对照缺陷丢失")
	}
}

// TestBusinessContextPolicy 用途 验证旧策略继承启用，显式关闭时原有 2.3.1 检查保持生效。
// 参数 t 为按用例恢复全局策略的上下文。
// 返回值 无，开关错误联动时失败。
func TestBusinessContextPolicy(t *testing.T) {
	d := batchCrossFixtureReport("r", "合成甲系统", "260001", "本系统仅供内部人员使用。", "公众直接登录本系统。本系统查询用户手机号。", "本系统不涉及个人信息。", "")
	useBusinessPolicy(t, `{"version":"previous","businessDataChecks":false}`)
	contextResults(t, []Document{d}, map[string]string{"access": "defect"})
	checkBusinessData(t, []Document{d}, nil)
	useBusinessPolicy(t, `{"version":"off","businessContextChecks":false}`)
	contextResults(t, []Document{d}, nil)
	checkBusinessData(t, []Document{d}, map[string]string{"business_use_personal": "issue_found"})
}

// TestBusinessContextImpact 用途 只有明确受限的业务范围或跨对象复用的具体后果才提示核实。
// 参数 t 为同单位两份报告的离线测试环境。
// 返回值 无，套用分析漏检或把通用基础设施与同对象重报视为照搬时失败。
func TestBusinessContextImpact(t *testing.T) {
	reportWithImpact := func(id, name, number, business, impact string) Document {
		d := batchCrossFixtureReport(id, name, number, "", business, "", "")
		d.Lines[1].Text = "定级责任单位：合成备案单位"
		d.Lines = append(d.Lines, Line{Location: "第 13 段", Text: "R12 系统服务受到破坏时的侵害程度"},
			Line{Location: "第 14 段", Text: impact})
		return d
	}
	for _, tc := range [][2]string{
		{"本系统仅用于学生学籍管理。", "系统中断将导致患者无法挂号就诊。"},
		{"本系统仅用于线下窗口受理。", "本商城用户将无法在线下单购买商品。"},
		{"本系统服务范围仅限本市。", "本系统服务中断将导致全国用户无法办理业务。"},
	} {
		d := reportWithImpact("r", "合成甲系统", "260001", tc[0], tc[1])
		for _, doc := range []Document{d, relationReportPDF(d)} {
			contextResults(t, []Document{doc}, map[string]string{"impact": "pending"})
		}
	}
	shared := "系统服务中断将导致参保人员无法在线提交异地就医报销申请，造成医疗费用结算延误并影响后续补偿款项发放。"
	left := reportWithImpact("a", "合成甲系统", "260001", "本系统负责学生学籍和转学手续管理。", shared)
	right := reportWithImpact("b", "合成乙系统", "260002", "本系统负责事业单位人员工资核算与发放。", shared)
	contextResults(t, []Document{left, relationReportPDF(right)}, map[string]string{"copied": "pending"})
	contextResults(t, []Document{left, relationReportPDF(left)}, nil)
	right.Lines[1].Text = "定级责任单位：合成乙单位"
	contextResults(t, []Document{left, right}, nil)
	right.Lines[1].Text = left.Lines[1].Text
	right.Lines[13].Text = "系统服务中断会导致网络基础设施、服务器和存储设备无法正常工作，严重损害公民法人和其他组织的合法权益。"
	left.Lines[13].Text = right.Lines[13].Text
	contextResults(t, []Document{left, right}, nil)
}

// TestBusinessContextDuplicates 用途 复核相同事实在语义、质量及全面审核中只显示一次。
// 参数 t 为带本地确定缺陷及独立待核项的合成环境。
// 返回值 无，同一证据重复发布、同段其他问题被吞或人工判断被覆盖时失败。
func TestBusinessContextDuplicates(t *testing.T) {
	doc := batchCrossFixtureReport("r", "合成甲系统", "260001", "本系统仅通过单位内网访问。",
		"公众通过互联网直接登录本系统。公众通过互联网直接登录本系统。业务描述：请根据实际情况填写。", "", "")
	docs := []Document{doc}
	contextResults(t, docs, map[string]string{"access": "defect", "placeholder": "pending"})
	plan := PlanAuditSubchecks(docs, Unit{})
	i := slices.IndexFunc(plan, func(c AuditSubcheck) bool { return c.Key == "business_context_access" })
	if i < 0 || len(plan[i].Evidence) != 2 {
		t.Fatal("缺少双边证据")
	}
	refs := plan[i].Evidence
	same := reviewFinding{Kind: "defect", Field: "report_service_audience", Text: "内网限制与公众登录网络矛盾", Evidence: []Evidence{refs[1], refs[0]}}
	other, human := same, same
	other.Text = "业务描述引用的项目名称有误"
	human.Source = "human"
	checks := []Result{{RuleID: plan[i].RuleID, Status: "fail", findings: []reviewFinding{same, other, human}}}
	ApplyProvenFieldSubchecks(checks, plan)
	if len(checks[0].findings) != 3 || !slices.ContainsFunc(checks[0].findings, func(f reviewFinding) bool { return f.Source == "human" }) ||
		!slices.ContainsFunc(checks[0].findings, func(f reviewFinding) bool { return f.Text == other.Text }) {
		t.Errorf("终审问题合并错误，共%d条", len(checks[0].findings))
	}
	f := QualityFinding{Category: "classification", Type: "fact_conflict", Severity: "defect", Message: same.Text, Evidence: same.Evidence}
	different := f
	different.Message = other.Text
	result := filterQualityPublicationFindings(&QualityReview{Findings: []QualityFinding{f, different}}, plan, docs, nil)
	if result == nil || len(result.Findings) != 1 || result.Findings[0].Message != other.Text {
		t.Error("质量复核去重错误")
	}
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	pair := ComprehensiveItem{ObjectID: "r", Domain: "consistency", Key: "service_boundary", Subject: "系统边界与服务对象", Status: "pending", Message: same.Text, Evidence: same.Evidence}
	coverage.Comprehensive = &ComprehensiveReview{Status: "complete", Items: []ComprehensiveItem{pair}}
	var n int
	for _, card := range BuildAuditConclusions(coverage, issues, docs...) {
		if card.CheckKey == "business_context_access" || card.CheckKey == "service_boundary" {
			n++
			if card.Conclusion != "defect" || !slices.Contains(card.Sources, "全面审核") {
				t.Error("未保留确证缺陷和全面审核来源")
			}
		}
	}
	if n != 1 {
		t.Errorf("服务边界发布%d条", n)
	}
}

// TestBusinessContextBoundaries 用途 验证同句双侧定位、真实填写栏位及不确定识别的边界。
// 参数 t 为带不同数量单位、非当前行为和非本系统角色的材料环境。
// 返回值 无，同句证据丢失或未决读数被当成事实时失败。
func TestBusinessContextBoundaries(t *testing.T) {
	for _, tc := range []struct {
		r2, r3, r4 string
		want       map[string]string
	}{
		{"", "本系统共有注册用户5000人，其中审批子系统有独立注册用户0.6万人。", "", map[string]string{"users": "defect"}},
		{"", "本系统仅供内部人员使用，社会公众可以直接登录本系统。", "", map[string]string{"access": "defect"}},
		{"", "本系统共有注册用户5000人。其中审批子系统累计注册用户8000人。", "", nil},
		{"", "本系统共有注册用户5000人。其中审批子系统有独立注册用户约8000人。", "", nil},
		{"", "本系统共有注册用户5000人。本系统现有注册用户9000人。其中审批子系统有独立注册用户8000人。", "", nil},
		{"", "2025年日均办理10万笔业务。2025年全年办理100万件业务。", "", nil},
		{"", "本系统已运行5年。", "业务记录每月新增1万条，全部永久保存。旧业务记录已迁移。目前共有业务记录2万条。", nil},
		{"本系统仅供内部人员使用。", "历史上，群众直接登录本系统。", "", nil},
		{"本系统仅通过单位内网访问。", "群众可通过微信公众号在线办理业务。外部门户经网关转发给内网。", "", nil},
		{"本系统仅供内部人员使用。", "通过窗口办理后，群众可直接登录其他系统。", "", nil},
		{"本系统仅供内部人员使用。", "公众直接登录本系统运维后台。", "", nil},
		{"", "本次定级对象为财务报销系统的子系统。", "", nil},
		{"", "本系统名称已脱敏为XXX系统。", "", nil},
		{"本系统仅供内部人员使用。", "群众可在外部门户注册账号。", "", nil},
		{"本系统仅限内网访问。", "公众无法从互联网直接访问本系统。", "", nil},
		{"", "2025年日均办理10万笔，2024年全年办理100万笔。", "", nil},
	} {
		d := batchCrossFixtureReport("r", "合成甲系统", "260001", tc.r2, tc.r3, tc.r4, "")
		contextResults(t, []Document{d}, tc.want)
	}
	d := batchCrossFixtureReport("r", "合成甲系统", "260001", "本系统仅供内部人员使用。", "群众直接登录本系统。", "", "")
	pdf := relationReportPDF(d)
	for i := range pdf.Lines {
		if strings.Contains(pdf.Lines[i].Text, "直接登录") {
			pdf.Lines[i].PDFUncertain = true
		}
	}
	contextResults(t, []Document{pdf}, nil)
	d.Lines[1].Text = "定级责任单位：某某单位"
	d.Lines[7].Text = "本系统仅用于学生学籍管理。"
	d.Lines = append(d.Lines, Line{Location: "第 13 段", Text: "R08 业务信息受到破坏时的侵害程度"},
		Line{Location: "第 14 段", Text: "本系统不涉及患者挂号就诊。"})
	contextResults(t, []Document{d}, map[string]string{"placeholder": "pending"})
	d.Lines[1].Text = "负责人：某某"
	contextResults(t, []Document{relationReportPDF(d)}, nil)
}

// TestBusinessContextPendingSources 用途 确保同一对原文的模型待核与本地待核归并并保留来源。
// 参数 t 为先收到模型提示再发布本地待核的上下文。
// 返回值 无，顺序影响归并、遗失模型来源或吞并独立问题时失败。
func TestBusinessContextPendingSources(t *testing.T) {
	doc := batchCrossFixtureReport("r", "合成甲系统", "260001", "", "2025年日均办理10万笔。2025年全年办理100万笔。", "", "")
	docs := []Document{doc}
	plan := PlanAuditSubchecks(docs, Unit{})
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	for _, c := range plan {
		if c.Key != "business_context_volume" {
			continue
		}
		duplicate := Issue{ID: "model", Source: "deepseek", Status: "pending", RuleID: c.RuleID,
			CheckKey: "report_business_scale", Message: "请核对同年度的日均和全年办理量", Evidence: c.Evidence}
		issues = append(issues, duplicate)
		n := 0
		for _, card := range BuildAuditConclusions(coverage, issues, docs...) {
			if card.CheckKey != c.Key && card.CheckKey != duplicate.CheckKey {
				continue
			}
			n++
			if card.CheckKey != c.Key || card.Conclusion != "pending" || !slices.Contains(card.Sources, "AI") {
				t.Errorf("待核未合并 %s %v", card.CheckKey, card.Sources)
			}
		}
		if n != 1 {
			t.Errorf("同一统计口径重复发布%d条", n)
		}
		return
	}
	t.Fatal("缺少业务量核对")
}

// TestBusinessContextSources 用途 核对独立表二与关联报告的共用依据，未决对象名不作反证。
// 参数 t 为本地解析的合成 Word 表格和 PDF 投影环境。
// 返回值 无，单表漏判、配对后重报或未决名称作为证据时失败。
func TestBusinessContextSources(t *testing.T) {
	business := "本系统共有注册用户5000人。其中审批子系统有独立注册用户8000人。"
	tables := inventoryFixtureTables("第二级")
	tables[1].rows = append(tables[1].rows, []string{"业务描述", business})
	doc := batchCrossFixtureReport("r", "合成甲系统", "260001", "", business, "", "")
	for _, f := range []Document{inventoryWordFixture(t, "", tables), relationPDF(tables)} {
		contextResults(t, []Document{f}, map[string]string{"users": "defect"})
		contextResults(t, []Document{f, doc}, map[string]string{"users": "defect"})
	}
	doc.Lines[7].Text = "本次定级对象为财务报销系统。"
	pdf := relationReportPDF(doc)
	for i := range pdf.Lines {
		if strings.Contains(pdf.Lines[i].Text, "定级对象名称") {
			pdf.Lines[i].PDFUncertain = true
		}
	}
	contextResults(t, []Document{pdf}, nil)
}

package filingaudit

import (
	"slices"
	"strings"
	"testing"
)

// useBusinessPolicy 用途 在当前测试中走生产策略加载路径，结束时恢复旧快照。
// 参数 t 为串行测试上下文，raw 为显式配置。
// 返回值 无，配置无效时终止测试。
func useBusinessPolicy(t *testing.T, raw string) {
	t.Helper()
	prior := ActiveAuditPolicy()
	t.Cleanup(func() { _ = SetAuditPolicy(prior) })
	p, err := LoadAuditPolicyJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = SetAuditPolicy(p); err != nil {
		t.Fatal(err)
	}
	if !ActiveAuditPolicy().ResponsibilityNameMatchRequired {
		t.Fatal("开启新规则不能放宽既有主管姓名核对")
	}
}

// TestFilingValueChecks 用途 验证两种格式默认核对表二、表六，单独关闭后回到旧口径。
// 参数 t 为合成 Word 与解析回包的测试上下文。
// 返回值 无，漏判、缺少证据、改变旧口径或误报时失败。
func TestFilingValueChecks(t *testing.T) {
	rows := [][]string{{"地理服务范围", "☑跨省 0 个省 ☑跨地市 １ 个地市"},
		{"网络性质", "☑互联网"}, {"源站IP地址范围", "192.168.1.300"}, {"主要协议及端口", "HTTPS/99999"},
		{"是否为分系统", "□是 ☑否"}, {"上级系统名称", "合成平台"}, {"上级系统所属单位名称", "合成单位"}}
	data := [][]string{{"个人信息涉及情况", "□一般个人信息 ☑不涉及"},
		{"数据总量", "100GB 个人信息 10万条"}, {"数据月增长量", "500GB"}}
	network := []Document{branchWordFixture(t, "表二 定级对象情况", rows), pdfBranchForm("F2", rows)}
	units := []Document{branchWordFixture(t, "表六 数据摸底调查表", data), pdfBranchForm("F6", data)}
	for _, doc := range network {
		assertExtensionChecks(t, []Document{doc}, map[string]string{
			"value_province": "issue_found", "value_city": "insufficient_evidence",
			"value_ip": "issue_found", "value_port": "issue_found", "value_parent": "insufficient_evidence"})
	}
	for _, doc := range units {
		assertExtensionChecks(t, []Document{doc}, map[string]string{
			"value_personal": "issue_found", "value_growth": "insufficient_evidence"})
	}
	useBusinessPolicy(t, `{"version":"values-off","filingValueChecks":false}`)
	for _, doc := range append(slices.Clone(network), units...) {
		assertExtensionChecks(t, []Document{doc}, nil)
	}
}

// assertExtensionChecks 用途 走完整规划及首版发布，检查每项新增提示的严重性、原件和唯一性。
// 参数 t 为测试上下文，docs 为本案原件，want 为预期新增的非通过回执。
// 返回值 无，出现多余或缺失的提示时失败。
func assertExtensionChecks(t *testing.T, docs []Document, want map[string]string) {
	t.Helper()
	plan := PlanAuditSubchecks(docs, Unit{})
	coverage, issues := InitialPreparedAuditReview(docs, plan)
	seen := map[string]bool{}
	for _, check := range plan {
		if !strings.HasPrefix(check.Key, "value_") && !strings.HasPrefix(check.Key, "relation_") {
			continue
		}
		if seen[check.Key] || check.Status != want[check.Key] || len(check.RequiredRead) == 0 {
			t.Errorf("%s 多余或状态异常 %s %s", docs[0].FileName, check.Key, check.Status)
		}
		seen[check.Key] = true
		if check.Status == "insufficient_evidence" && !slices.ContainsFunc(coverage.Gaps, func(gap CoverageGap) bool {
			return gap.SubcheckKey == check.Key && gap.Reason == check.Message
		}) {
			t.Errorf("%s 缺少可读的业务待核原因", check.Key)
		}
		if len(check.Evidence) == 0 || slices.ContainsFunc(check.Evidence, func(e Evidence) bool { return !e.HasDirectQuote() }) {
			t.Errorf("%s 证据不完整", check.Key)
		}
		if check.Status == "issue_found" && !slices.ContainsFunc(issues, func(i Issue) bool { return i.Field == check.Key && i.Status == "confirmed" }) {
			t.Errorf("%s 缺陷未进入正式首版", check.Key)
		}
	}
	for key := range want {
		if !seen[key] {
			t.Errorf("%s 缺少 %s", docs[0].FileName, key)
		}
	}
}

// TestFilingValueBoundaries 用途 排除正常范围、占位文字、未选模板以及识别不确定的字段。
// 参数 t 为合成表格测试上下文。
// 返回值 无，正常或未决数据被判错时失败。
func TestFilingValueBoundaries(t *testing.T) {
	useBusinessPolicy(t, `{"version":"new","filingValueChecks":true}`)
	cases := []Document{
		pdfBranchForm("F2", [][]string{{"网络性质", "☑互联网"}, {"源站IP地址范围", "192.168.1.0/24、2001:db8::1"}, {"主要协议及端口", "HTTPS/443 TCP 8000-8080"}, {"地理服务范围", "□跨省0个省 ☑跨地市 12 个地市"}, {"是否为分系统", "☑否"}, {"上级系统名称", "无"}}),
		pdfBranchForm("F2", [][]string{{"网络性质", "☑互联网"}, {"源站IP地址范围", "256.1.1.1"}, {"端口", "65536"}}, pdfUnknownOption("F2.06", "nature")),
		pdfBranchForm("F6", [][]string{{"个人信息涉及情况", "☑不涉及"}, {"数据总量", "1TB 0万条"}, {"数据月增长量", "999GB"}}),
		pdfBranchForm("F6", [][]string{{"个人信息涉及情况", "☑不涉及"}, {"数据总量", "1TB 123万条"}}, pdfUnknownOption("F6.06", "choice")),
		branchWordFixture(t, "表六 数据摸底调查表", [][]string{{"个人信息涉及情况", "☑不涉及"}, {"数据总量", "3万条业务记录"}, {"数据月增长量", "10GB"}}),
	}
	for _, doc := range cases {
		assertExtensionChecks(t, []Document{doc}, nil)
	}
}

// TestValueCheckUnits 用途 覆盖现有表六容量和个人万条共用一个格子的写法。
// 参数 t 为合成表六上下文。
// 返回值 无，混淆万条与业务条数或漏掉独立条数槽位时失败。
func TestValueCheckUnits(t *testing.T) {
	useBusinessPolicy(t, `{"version":"unit","filingValueChecks":true}`)
	for _, quantity := range []string{"１ GB；２万条", "200 GB 10 万条", "2GB；个人信息数量：1.5万条"} {
		rows := [][]string{{"06 个人信息涉及情况", "☑04不涉及"}, {"07 数据总量", quantity}}
		for _, doc := range []Document{pdfBranchForm("F6", rows), branchWordFixture(t, "表六（1/1）数据摸底调查表", rows)} {
			assertExtensionChecks(t, []Document{doc}, map[string]string{"value_personal": "issue_found"})
		}
	}
	for _, v := range []string{"10GB；3万条业务记录", "非个人信息10万条", "2GB；0万条", "5GB；个人信息约5万条"} {
		assertExtensionChecks(t, []Document{pdfBranchForm("F6", [][]string{{"个人信息涉及情况", "☑不涉及"}, {"数据总量", v}})}, nil)
	}
}

// TestExtensionPolicyBoundaries 用途 验证空配置和旧策略默认启用，显式关闭互不干扰。
// 参数 t 为隔离策略解析测试上下文。
// 返回值 无，改变原有开关或接受无效配置时失败。
func TestExtensionPolicyBoundaries(t *testing.T) {
	for _, raw := range []string{"", `{"version":"old","responsibilityNameMatchRequired":true}`} {
		policy, err := LoadAuditPolicyJSON(raw)
		if err != nil || !policy.ResponsibilityNameMatchRequired || !policy.FilingValueChecks || !policy.FilingRelationChecks {
			t.Fatalf("未指定新开关时应同时核对数值和关联 %v", err)
		}
	}
	p, err := LoadAuditPolicyJSON(`{"version":"new","responsibilityNameMatchRequired":false,"filingValueChecks":false}`)
	if err != nil || p.ResponsibilityNameMatchRequired || p.FilingValueChecks || !p.FilingRelationChecks {
		t.Fatalf("开关相互影响 %v", err)
	}
	p, err = LoadAuditPolicyJSON(`{"version":"rel-off","filingRelationChecks":false}`)
	if err != nil || !p.ResponsibilityNameMatchRequired || !p.FilingValueChecks || p.FilingRelationChecks {
		t.Fatalf("关闭关联核验时影响其他检查 %v", err)
	}
	for _, raw := range []string{`{"version":"bad","filingRelationChecks":"false"}`, `{"version":"bad"} {}`, `{"version":"bad","filingValueChecks":null}`} {
		if _, err := LoadAuditPolicyJSON(raw); err == nil {
			t.Errorf("接受无效配置 %s", raw)
		}
	}
}

// TestFilingValueNumericAmbiguity 用途 防止把带千分位的容量或协议版本误读为小数值。
// 参数 t 为本地合成表六和表二上下文。
// 返回值 无，正常值误判或不确认的原文被判错时失败。
func TestFilingValueNumericAmbiguity(t *testing.T) {
	useBusinessPolicy(t, `{"version":"format","filingValueChecks":true}`)
	for _, value := range []string{"1,000 GB", "1，000GB", "2TB（备份 1GB）", "约1 TB"} {
		doc := pdfBranchForm("F6", [][]string{{"数据总量", value}, {"月增长量", "300 GB"}})
		assertExtensionChecks(t, []Document{doc}, nil)
	}
	doc := pdfBranchForm("F2", [][]string{{"网络性质", "☑互联网"}, {"源站IP地址范围", "10.2.3.0/33"}, {"端口", "TCP 65535-80"}})
	assertExtensionChecks(t, []Document{doc}, map[string]string{"value_ip": "issue_found", "value_port": "issue_found"})
}

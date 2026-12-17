package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
)

// TestDirectCorrection 用途 用与直传入口共用的解析器验证单份合订原件可参与离线回归。
// 参数 t 为合成样本测试上下文。
// 返回值 无，丢失逻辑范围或混入另一套原件时失败。
func TestDirectCorrection(t *testing.T) {
	dir := t.TempDir()
	writeSyntheticDOCX(t, filepath.Join(dir, "直传材料.docx"), `
 <w:p><w:r><w:t>网络安全等级保护备案表</w:t></w:r></w:p>
 <w:p><w:r><w:t>备案单位：〔代称1〕</w:t></w:r></w:p>
 <w:p><w:r><w:t>表一 单位基本情况</w:t></w:r></w:p>
 <w:p><w:r><w:t>定级报告</w:t></w:r></w:p>
 <w:p><w:r><w:t>定级对象描述</w:t></w:r></w:p>
 <w:p><w:r><w:t>定级对象名称：〔代称2〕</w:t></w:r></w:p>`)
	docs, err := caseDocuments(t.Context(), dir)
	if err != nil || len(docs) != 2 || docs[0].Kind != "filing_form" || docs[1].Kind != "classification_report" {
		t.Fatalf("未能保留两类原件，得到 %d 件，错误 %v", len(docs), err)
	}
	writeSyntheticDOCX(t, filepath.Join(dir, "备案表.docx"), "")
	if _, err = caseDocuments(t.Context(), dir); err == nil {
		t.Fatal("混合输入不应被静默忽略")
	}
}

// TestCorrectionExpectations 用途 验证已纠正的误报按检查点禁报，漏报按显式范围召回。
// 参数 t 为评测断言测试。
// 返回值 无。
func TestCorrectionExpectations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "expected.json")
	label := `{"id":"fp","rule_id":"unit_information","severity":"明确缺陷","check_key":"filing_unit_name"}`
	if err := os.WriteFile(path, []byte(`{"must_hit":[],"must_not_hit":[`+label+`]}`), 0600); err != nil {
		t.Fatal(err)
	}
	labels, err := readExpectation(path)
	if err != nil {
		t.Fatal(err)
	}
	other := filingaudit.AuditConclusion{ID: "other", RuleIDs: []string{"unit_information"}, CheckKey: "address", Conclusion: "defect"}
	if scoreCase("case_1", labels, nil).Verdict != "partial" {
		t.Fatal("不得将缺少核验回执视为已排除误报")
	}
	coverage := &filingaudit.Coverage{Subchecks: []filingaudit.AuditSubcheck{{RuleID: "unit_information", Key: "filing_unit_name", Status: "checked"}}}
	labels.verifyExclusions(coverage)
	if scoreCase("case_1", labels, []filingaudit.AuditConclusion{other}).Verdict != "passed" {
		t.Fatal("其他问题不应触发本条禁报")
	}
	coverage.Gaps = []filingaudit.CoverageGap{{SubcheckRuleID: "unit_information", SubcheckKey: "filing_unit_name"}}
	labels.verifyExclusions(coverage)
	if scoreCase("case_1", labels, nil).Verdict != "partial" {
		t.Fatal("目标缺口未结清时不能排除误报")
	}
	other.CheckKey = "filing_unit_name"
	failed := scoreCase("case_1", labels, []filingaudit.AuditConclusion{other})
	if failed.Verdict != "failed" {
		t.Fatal("误报再次出现必须失败")
	}
	data, err := json.Marshal(report{Cases: []caseResult{failed}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	replay, err := rescoreReport(path)
	if err != nil || replay.Cases[0].Verdict != "failed" {
		t.Fatal("重新评分丢失禁报", err)
	}
	if err = os.WriteFile(path, []byte(`{"must_hit":[{"id":"fn","rule_id":"unit_information","severity":"明确缺陷","match_rule_only":true}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	labels, err = readExpectation(path)
	if err != nil || scoreCase("case_2", labels, nil).Verdict != "failed" || scoreCase("case_2", labels, []filingaudit.AuditConclusion{other}).Verdict != "passed" {
		t.Fatal("规则级漏报期望无效", err)
	}
	if err = os.WriteFile(path, []byte(`{"must_hit":[],"must_not_hit":[{"id":"fp","rule_id":"unit_information","severity":"明确缺陷","match_rule_only":true,"requires_model":true}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	labels, err = readExpectation(path)
	if err != nil || scoreCase("case_3", labels, nil).Verdict != "partial" {
		t.Fatal("未运行模型不应视为排除误报", err)
	}
}

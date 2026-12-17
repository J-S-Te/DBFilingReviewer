package filingaudit

import (
	"strings"
	"testing"
)

// TestAuditPolicyResponsibilityNameOptional 用途 验证主管人员姓名匹配是显式业务策略：默认为现行口径，配置关闭后不再判缺陷。
func TestAuditPolicyResponsibilityNameOptional(t *testing.T) {
	previous := ActiveAuditPolicy()
	defer func() { _ = SetAuditPolicy(previous) }()
	if err := SetAuditPolicy(DefaultAuditPolicy()); err != nil {
		t.Fatal(err)
	}
	formDoc, reportDoc, _ := personnelDocs(personnelCase{head: "另人甲", contact: "李样", data: "王样",
		reportLine: "直接负责的主管人员：张样", reportSystem: "同一系统"}, "甲")
	var strict evaluation
	evaluateResponsibilityContact(&strict, []Document{formDoc, reportDoc})
	if len(strict.Failed) == 0 {
		t.Fatalf("默认策略应保留既有的姓名不一致缺陷：%+v", strict)
	}
	optional := DefaultAuditPolicy()
	optional.Version = "test-optional-1"
	optional.ResponsibilityNameMatchRequired = false
	if err := SetAuditPolicy(optional); err != nil {
		t.Fatal(err)
	}
	var relaxed evaluation
	evaluateResponsibilityContact(&relaxed, []Document{formDoc, reportDoc})
	if len(relaxed.Failed) != 0 || len(relaxed.Manual) != 0 {
		t.Fatalf("关闭姓名匹配策略后不应再产生该缺陷或待核：%+v", relaxed)
	}
	if len(relaxed.Notes) == 0 || !strings.Contains(strings.Join(relaxed.Notes, "\n"), "test-optional-1") {
		t.Fatalf("应记录当前策略版本用于追溯：%+v", relaxed)
	}
}

// TestAuditPolicyJSONValidation 用途 验证策略配置必须带版本且拒绝未知字段，避免拼写错误静默生效。
func TestAuditPolicyJSONValidation(t *testing.T) {
	if _, err := LoadAuditPolicyJSON("{\"responsibilityNameMatchRequired\":false}"); err == nil {
		t.Fatal("缺少 version 必须报错")
	}
	if _, err := LoadAuditPolicyJSON("{\"version\":\"v1\",\"unknown\":true}"); err == nil {
		t.Fatal("未知字段必须报错")
	}
	policy, err := LoadAuditPolicyJSON("{\"version\":\"v1\",\"responsibilityNameMatchRequired\":false}")
	if err != nil || policy.Version != "v1" || policy.ResponsibilityNameMatchRequired {
		t.Fatalf("有效策略解析失败：%+v %v", policy, err)
	}
}

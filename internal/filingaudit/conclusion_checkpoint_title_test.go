package filingaudit

import "testing"

// TestProtectionLevelCardsCarryCheckpointTitles 用途 保护等级四个并发的模型缺口卡片应使用可区分的检查点标题。
// 参数 t 为测试上下文。
// 返回值 无，标题仍共用规则名或缺少检查点后缀时失败。
func TestProtectionLevelCardsCarryCheckpointTitles(t *testing.T) {
	want := map[string]string{
		"business_impact_subject": "安全保护等级 · 业务信息侵害客体论证",
		"business_degree":         "安全保护等级 · 业务信息侵害程度",
		"service_impact_subject":  "安全保护等级 · 系统服务侵害客体论证",
		"service_degree":          "安全保护等级 · 系统服务侵害程度",
	}
	for key, title := range want {
		coverage := &Coverage{Status: "partial"}
		issues := []Issue{{ID: "g-" + key, RuleID: "protection_level", CheckKey: key, Kind: "coverage",
			Status: "pending", Source: "coverage", Message: "模型返回格式无效，待人工复核"}}
		got := buildAuditConclusions(coverage, issues, nil, nil)
		found := false
		for _, item := range got {
			if item.CheckKey == key {
				found = true
				if item.Title != title {
					t.Fatalf("检查点 %s 卡片标题为 %q，期望 %q", key, item.Title, title)
				}
			}
		}
		if !found {
			t.Fatalf("未生成检查点 %s 的结论卡片：%+v", key, got)
		}
	}
}

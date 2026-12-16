package filingaudit

import "testing"

// TestPresentReviewReasonStripsModelHintPrefix 用途 验证内部模型提示标记只在发布边界清洗，不改变其他业务待核理由。
func TestPresentReviewReasonStripsModelHintPrefix(t *testing.T) {
	if got := presentReviewReason("模型提示（待人工核对）：报告未说明部署地点"); got != "报告未说明部署地点" {
		t.Fatalf("模型提示前缀未清除：%q", got)
	}
	if got := presentReviewReason("备案表缺少填表日期"); got != "备案表缺少填表日期" {
		t.Fatalf("普通原因被改动：%q", got)
	}
}

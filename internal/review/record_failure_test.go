package review

import (
	"context"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
)

// TestRecordReviewFailureKeepsSpecificModelGaps 用途 已有检查点级模型缺口时不再追加泛化模型卡片，并保留续审许可。
// 参数 t 为测试上下文。
// 返回值 无，重复追加缺口或丢失续审许可时失败。
func TestRecordReviewFailureKeepsSpecificModelGaps(t *testing.T) {
	batch := filingaudit.BatchResult{Coverage: &filingaudit.Coverage{Status: "partial", Gaps: []filingaudit.CoverageGap{{
		Kind: filingaudit.GapKindModelIncomplete, Reason: "模型返回格式无效，待人工复核",
		SubcheckRuleID: "protection_level", SubcheckKey: "business_impact_subject",
	}}}}
	if !recordReviewFailure(&batch, context.DeadlineExceeded, nil) {
		t.Fatal("模型超时这类可恢复缺口应允许同版续审")
	}
	if len(batch.Coverage.Gaps) != 1 {
		t.Fatalf("已有具体模型缺口时不应追加泛化模型缺口，现有 %d 条", len(batch.Coverage.Gaps))
	}
}

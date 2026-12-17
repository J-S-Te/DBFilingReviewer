package filingaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type goldenManual struct {
	BatchID           string         `json:"batchId"`
	Expected          map[string]int `json:"expected"`
	EffectiveExpected map[string]int `json:"effectiveExpected"`
	ManualReviews     []struct {
		ID                  string `json:"id"`
		Decision            string `json:"decision"`
		EffectiveConclusion string `json:"effectiveConclusion"`
	} `json:"manualReviews"`
	Conclusions     []AuditConclusion `json:"conclusions"`
	QualityFindings []QualityFinding  `json:"qualityFindings"`
}

// goldenManualCounts 用途 按机器结论或人工复核后的有效结论统计各类数量。
// 参数 items 为结论列表，quality 为质量意见数，effective 为人工复核后的结论映射。
// 返回值 各状态及待核去向的数量。
func goldenManualCounts(items []AuditConclusion, quality int, effective map[string]string) map[string]int {
	counts := map[string]int{"qualityFindings": quality}
	for _, item := range items {
		state := item.Conclusion
		if value, ok := effective[item.ID]; ok && value != "" {
			state = value
		}
		counts[state]++
		if state == "pending" {
			counts["pendingMaterial"] += 0
			if item.ReviewKind == "material" {
				counts["pendingMaterial"]++
			}
			if item.ReviewKind == "external" {
				counts["pendingExternal"]++
			}
			if item.ReviewKind == "technical" {
				counts["pendingTechnical"]++
			}
		}
	}
	return counts
}

// assertGoldenManualCounts 用途 检查机器审核和人工确认两个阶段的计数。
// 参数 t 为测试上下文，label 为审核阶段，want 为预期数量，got 为实际统计。
// 返回值 无，数量不符时报告对应的审核阶段和指标。
func assertGoldenManualCounts(t *testing.T, label string, want map[string]int, got map[string]int) {
	t.Helper()
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s %s 预期 %d，实际 %d", label, key, value, got[key])
		}
	}
}

// TestGoldenBatchManualReplay 用途 验证人工确认后的缺陷、待核和关注计数。
// 参数 t 为回放测试上下文。
// 返回值 无，回放结果与预期不符时报告失败。
func TestGoldenBatchManualReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "golden_batch_manual.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden goldenManual
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	coverage := &Coverage{Status: "partial", Conclusions: golden.Conclusions,
		Quality: &QualityReview{Status: "complete", Findings: golden.QualityFindings}}
	if problems := ValidateReviewIssueLedger(coverage); len(problems) != 0 {
		t.Fatalf("manual golden 违反台账不变量：%v", problems)
	}
	assertGoldenManualCounts(t, "机器", golden.Expected, goldenManualCounts(golden.Conclusions, len(golden.QualityFindings), nil))
	effective := map[string]string{}
	for _, review := range golden.ManualReviews {
		effective[review.ID] = review.EffectiveConclusion
	}
	got := goldenManualCounts(golden.Conclusions, len(golden.QualityFindings), effective)
	assertGoldenManualCounts(t, "人工确认后", golden.EffectiveExpected, got)
	if got["defect"] != 4 || got["attention"] != 1 || got["pending"] != 13 {
		t.Fatalf("人工确认后的有效计数不符：%v", got)
	}
}

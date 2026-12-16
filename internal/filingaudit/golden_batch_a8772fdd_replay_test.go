package filingaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGoldenBatchA8772fddReplay 用途 P3 第二份真实批次回放：在引入源级质量归并前有 4 条质量意见，经 mergeQualityFindings 后应成 3 条、证据合并，台账不变量及状态计数保持一致。
func TestGoldenBatchA8772fddReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "golden_batch_a8772fdd.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden goldenBatch04874
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.QualityFindings) != 4 {
		t.Fatalf("a8772fdd 历史快照应有 4 条源级质量意见，实际 %d", len(golden.QualityFindings))
	}
	merged := mergeQualityFindings(golden.QualityFindings)
	if len(merged) != 3 {
		t.Fatalf("质量意见归并后应为 3 条，实际 %d", len(merged))
	}
	typo := merged[1]
	if typo.Message == "" || len(typo.Evidence) != 2 {
		t.Fatalf("同文案质量意见应保留两处位置，实际 %+v", typo)
	}
	coverage := &Coverage{Status: "partial", Conclusions: golden.Conclusions,
		Quality: &QualityReview{Status: "complete", Findings: merged}}
	if problems := ValidateReviewIssueLedger(coverage); len(problems) != 0 {
		t.Fatalf("a8772fdd 快照经质量归并后违反统一台账不变量：%v", problems)
	}
	counts := map[string]int{}
	pendingKinds := map[string]int{}
	for _, item := range coverage.Conclusions {
		counts[item.Conclusion]++
		if item.Conclusion == "pending" {
			pendingKinds[item.ReviewKind]++
		}
	}
	for key, want := range golden.Expected {
		if strings.HasPrefix(key, "qualityFindings") {
			continue
		}
		var got int
		switch key {
		case "defect", "attention", "pending":
			got = counts[key]
		case "pendingMaterial":
			got = pendingKinds["material"]
		case "pendingExternal":
			got = pendingKinds["external"]
		case "pendingTechnical":
			got = pendingKinds["technical"]
		default:
			t.Fatalf("未知 golden 预期键 %q", key)
		}
		if got != want {
			t.Errorf("golden %s 预期 %d，实际 %d", key, want, got)
		}
	}
	if golden.Expected["qualityFindingsBeforeMerge"] != 4 || golden.Expected["qualityFindingsAfterMerge"] != len(merged) {
		t.Fatalf("质量意见归并计数漂移：before/after=%v，实际 %d", golden.Expected, len(merged))
	}
	t.Logf("golden replay %s passed: conclusions=%d quality findings 4->%d", golden.BatchID,
		len(coverage.Conclusions), len(merged))
}

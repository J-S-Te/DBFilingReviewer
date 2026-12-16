package filingaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestGoldenBatch2dd855d4Replay 用途 回放修复权限回归后的真实成功批次，锁定无重复、无 technical、质量与结论一致及最终计数。
func TestGoldenBatch2dd855d4Replay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "golden_batch_2dd855d4.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden goldenBatch04874
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	coverage := &Coverage{Status: "partial", Conclusions: golden.Conclusions,
		Quality: &QualityReview{Status: "complete", Findings: golden.QualityFindings}}
	if problems := ValidateReviewIssueLedger(coverage); len(problems) != 0 {
		t.Fatalf("2dd855d4 golden 违反统一台账不变量：%v", problems)
	}
	counts := map[string]int{}
	pendingKinds := map[string]int{}
	qualityCards := 0
	for _, item := range coverage.Conclusions {
		counts[item.Conclusion]++
		if item.Conclusion == "pending" {
			pendingKinds[item.ReviewKind]++
		}
		if item.Quality && item.Conclusion != "defect" {
			qualityCards++
		}
	}
	for key, want := range golden.Expected {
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
		case "qualityFindings":
			got = len(coverage.Quality.Findings)
		default:
			t.Fatalf("未知 golden 预期键 %q", key)
		}
		if got != want {
			t.Errorf("golden %s 预期 %d，实际 %d", key, want, got)
		}
	}
	if qualityCards != len(coverage.Quality.Findings) || len(coverage.Quality.Findings) != 3 {
		t.Fatalf("质量卡与质量意见不等：cards=%d findings=%d", qualityCards, len(coverage.Quality.Findings))
	}
	t.Logf("golden replay %s passed: conclusions=%d quality=%d pending=%v", golden.BatchID,
		len(coverage.Conclusions), len(coverage.Quality.Findings), pendingKinds)
}

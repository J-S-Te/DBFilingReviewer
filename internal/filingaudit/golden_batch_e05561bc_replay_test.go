package filingaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type goldenE055 struct {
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

func goldenE055Counts(items []AuditConclusion, quality int, effective map[string]string) map[string]int {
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

func assertGoldenE055Counts(t *testing.T, label string, want map[string]int, got map[string]int) {
	t.Helper()
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s %s 预期 %d，实际 %d", label, key, value, got[key])
		}
	}
}

// TestGoldenBatchE05561bcReplay 用途 回放 e05561bc 的机器结论和人工确认状态，锁定有效口径 4/13/1。
func TestGoldenBatchE05561bcReplay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "golden_batch_e05561bc.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden goldenE055
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	coverage := &Coverage{Status: "partial", Conclusions: golden.Conclusions,
		Quality: &QualityReview{Status: "complete", Findings: golden.QualityFindings}}
	if problems := ValidateReviewIssueLedger(coverage); len(problems) != 0 {
		t.Fatalf("e05561bc golden 违反台账不变量：%v", problems)
	}
	assertGoldenE055Counts(t, "机器", golden.Expected, goldenE055Counts(golden.Conclusions, len(golden.QualityFindings), nil))
	effective := map[string]string{}
	for _, review := range golden.ManualReviews {
		effective[review.ID] = review.EffectiveConclusion
	}
	got := goldenE055Counts(golden.Conclusions, len(golden.QualityFindings), effective)
	assertGoldenE055Counts(t, "人工确认后", golden.EffectiveExpected, got)
	if got["defect"] != 4 || got["attention"] != 1 || got["pending"] != 13 {
		t.Fatalf("人工确认后的有效计数不符：%v", got)
	}
}

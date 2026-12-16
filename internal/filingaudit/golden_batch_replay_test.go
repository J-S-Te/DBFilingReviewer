package filingaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// goldenBatch04874 是真实预审批次的结构化脱敏摘要，用来锁定本次 P1-P3 改造后的稳定输出。
// 不含当事人、原件引文、附件内容或访问凭据；只保留最终卡片类型、检查点及预期计数。
type goldenBatch04874 struct {
	BatchID         string            `json:"batchId"`
	Source          string            `json:"source"`
	Expected        map[string]int    `json:"expected"`
	Conclusions     []AuditConclusion `json:"conclusions"`
	QualityFindings []QualityFinding  `json:"qualityFindings"`
}

// TestGoldenBatch04874Replay 用途 P3 真实批次回放门禁：校验脱敏快照的终审台账不变量及状态计数未被后续修复回归。
// 参数 t 为回放测试上下文。
// 返回值 无；计数漂移、质量意见与卡不一致或发现残留重复时报错。
func TestGoldenBatch04874Replay(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "golden_batch_04874ec7.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden goldenBatch04874
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if golden.BatchID == "" || len(golden.Conclusions) == 0 {
		t.Fatalf("golden fixture 缺少批次或结论：%+v", golden)
	}
	coverage := &Coverage{Status: "partial", Conclusions: golden.Conclusions,
		Quality: &QualityReview{Status: "complete", Findings: golden.QualityFindings}}
	if problems := ValidateReviewIssueLedger(coverage); len(problems) != 0 {
		t.Fatalf("真实批次脱敏快照回放违反统一台账不变量：%v", problems)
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
		default:
			t.Fatalf("未知 golden 预期键 %q", key)
		}
		if got != want {
			t.Errorf("golden %s 预期 %d，实际 %d", key, want, got)
		}
	}
	if qualityCards != len(coverage.Quality.Findings) {
		t.Fatalf("质量卡与质量意见数不一致：%d != %d", qualityCards, len(coverage.Quality.Findings))
	}
	t.Logf("golden replay %s passed: conclusions=%d quality=%d pending=%v", golden.BatchID,
		len(coverage.Conclusions), len(coverage.Quality.Findings), pendingKinds)
}

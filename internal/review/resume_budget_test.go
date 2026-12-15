package review

import (
	"errors"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
)

// TestResumeModelBudgetIsAtomicAndSurvivesReclaim 用途 验证并发预扣、真实结算、重启和旧领取失效。
// 参数 t 为隔离服务卷和不访问模型的竞态测试上下文。
// 返回值 无，超出预算、丢失累计用量或失效请求覆盖新任务时失败。
func TestResumeModelBudgetIsAtomicAndSurvivesReclaim(t *testing.T) {
	dir := t.TempDir()
	first := testDiskCache(t, dir)
	entry, status := first.acquire("case", [32]byte{})
	if status != 0 {
		t.Fatal(status)
	}
	limits := filingaudit.ModelBatchLimits{Calls: 3, Tokens: 80}
	budget := newModelBudget(limits, &entry.receipts)
	outcomes := make(chan error, 4)
	for range 4 {
		go func() { outcomes <- budget.reserve(t.Context(), 40) }()
	}
	granted := 0
	for range 4 {
		switch err := <-outcomes; {
		case err == nil:
			granted++
		case errors.Is(err, filingaudit.ErrModelTokenBudget):
		default:
			t.Fatal(err)
		}
	}
	if granted != 2 {
		t.Fatalf("应只放行两次预扣，实际 %d", granted)
	}
	if !errors.Is(budget.reserve(t.Context(), 1), filingaudit.ErrModelTokenBudget) {
		t.Fatal("超额预扣未被拒绝")
	}
	budget.settle(40, filingaudit.Usage{Reported: true, PromptTokens: 7, CompletionTokens: 4})
	first.release(entry)
	second := testDiskCache(t, dir)
	resumed, status := second.acquire("case", [32]byte{})
	if status != 0 {
		t.Fatal(status)
	}
	retry := newModelBudget(limits, &resumed.receipts)
	if err := retry.reserve(t.Context(), 29); err != nil {
		t.Fatal("重启后应可使用真实回执释放的额度", err)
	}
	if !errors.Is(retry.reserve(t.Context(), 0), filingaudit.ErrModelCallBudget) {
		t.Fatal("重启后丢失整案请求次数预算")
	}
	if err := budget.reserve(t.Context(), 0); !errors.Is(err, filingaudit.ErrReviewCheckpoint) {
		t.Fatal("旧领取不应继续消耗额度")
	}
	second.release(resumed)
	latest, status := first.acquire("case", [32]byte{})
	if status != 0 {
		t.Fatal(status)
	}
	defer first.release(latest)
	if calls, tokens := latest.receipts.modelBudget(); calls != 3 || tokens != 80 {
		t.Fatalf("旧领取不能覆盖当前任务的预算，实际 %d/%d", calls, tokens)
	}
}

// TestResumeCompletedCount 用途 验证重试进度只认可新增可复用结果或原有引文升级。
// 参数 t 为纯内存审核检查点上下文。
// 返回值 无，重复响应、空标记、预扣被算成进展或成功窗口被遗漏时失败。
func TestResumeCompletedCount(t *testing.T) {
	var s auditReceipts
	if err := s.saveModelBudget(1, 10); err != nil {
		t.Fatal(err)
	}
	save := func(key string, result filingaudit.BatchResult, expected int) {
		t.Helper()
		if err := s.Save(t.Context(), key, result); err != nil {
			t.Fatal(err)
		}
		if count := s.completedCount(); count != expected {
			t.Fatalf("%s 应有 %d，实际 %d", key, expected, count)
		}
	}
	save("empty", filingaudit.BatchResult{}, 0)
	check := filingaudit.Result{RuleID: "assets", Status: "manual", Message: "图示名称无法读取"}
	save("pending", filingaudit.BatchResult{Checks: []filingaudit.Result{check}}, 1)
	check.Evidence = []filingaudit.Evidence{{Kind: "image", Quote: "图示设备", Location: "原图"}}
	data := filingaudit.BatchResult{Checks: []filingaudit.Result{check, check}}
	save("pending", data, 2)
	save("duplicate", data, 2)
	data.Quality = &filingaudit.QualityReview{CompletedWindows: map[string]filingaudit.QualityWindowReceipt{"window": {}}}
	data.Relations = &filingaudit.ComprehensiveReview{RelationWindows: map[string]filingaudit.RelationWindowReceipt{"window": {}}}
	save("windows", data, 4)
	save("duplicate-windows", data, 4)
}

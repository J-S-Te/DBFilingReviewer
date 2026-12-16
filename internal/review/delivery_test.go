package review

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"dbfilingreviewer/internal/filingaudit"
)

// wireModel 使用本地规则和合成回执，仅用于验证授权、进度和重试决策。
type wireModel struct {
	resumeStageFixture
	err                         error
	qualityRetry, relationRetry bool
	imagePermission             bool
}

// AssessWithCheckpoints 用途 采集模型边界的授权和进度，并模拟确定的阶段退出原因。
// 参数 ctx 为受控审核任务，docs 为合成原件，unit 为单位，progress 为阶段通知，store 为本案存储。
// 返回值 可用的本地规则和合成的模型覆盖或阶段错误。
func (m *wireModel) AssessWithCheckpoints(ctx context.Context, docs []filingaudit.Document,
	unit filingaudit.Unit, progress filingaudit.BatchProgress, store filingaudit.ReviewCheckpoints,
) (filingaudit.BatchResult, error) {
	m.assess++
	m.imagePermission = filingaudit.TargetImagesAuthorized(ctx)
	if progress != nil {
		if err := progress("independent", []filingaudit.MaterialReview{{AttachmentID: docs[0].AttachmentID}}, len(docs)); err != nil {
			return filingaudit.BatchResult{}, err
		}
	}
	if m.err != nil && store != nil {
		saved := filingaudit.BatchResult{Checks: []filingaudit.Result{{RuleID: "assets", Status: "pass",
			Evidence: []filingaudit.Evidence{{AttachmentID: docs[0].AttachmentID, Location: "第 1 段", Quote: "材料说明"}}}}}
		if err := store.Save(ctx, "completed", saved); err != nil {
			return filingaudit.BatchResult{}, err
		}
	}
	if m.err != nil {
		return filingaudit.BatchResult{}, m.err
	}
	batch := filingaudit.BatchResult{
		Checks:    filingaudit.Evaluate(docs, unit, time.Now()),
		Coverage:  &filingaudit.Coverage{Status: "complete"},
		Relations: &filingaudit.ComprehensiveReview{Status: "complete"},
	}
	if m.relationRetry {
		batch.Relations.Status = "partial"
		batch.Relations.RelationRetryable = true
	}
	return batch, nil
}

// ReviewQualityResuming 用途 区分可恢复窗口和已完结的文字核验。
// 参数 ctx、docs 和 prior 分别为任务、合成材料和历史回执，不访问外部系统。
// 返回值 合成的完整回执或可补审窗口。
func (m *wireModel) ReviewQualityResuming(ctx context.Context, docs []filingaudit.Document, prior *filingaudit.QualityReview) (filingaudit.QualityReview, error) {
	if m.qualityRetry {
		return filingaudit.QualityReview{Status: "partial", UnfinishedRanges: []filingaudit.QualityRange{{Retryable: true}}}, context.DeadlineExceeded
	}
	return filingaudit.QualityReview{Status: "complete"}, nil
}

// TestStreamModelRecovery 用途 验证仅技术性中断发出补审提示，普通材料问题和预算耗尽不重发。
// 参数 t 为无外发合成回执的测试上下文。
// 返回值 无，误发授权、缺少阶段或错误安排续审时失败。
func TestStreamModelRecovery(t *testing.T) {
	docs := []filingaudit.Document{{AttachmentID: "report", Kind: "classification_report",
		FileName: "定级报告.docx", Lines: []filingaudit.Line{{Location: "第 1 段", Text: "示例报告"}}}}
	for _, tc := range []struct {
		name          string
		model         wireModel
		images, retry bool
		mode          string
	}{
		{"complete", wireModel{}, true, false, "model"},
		{"material", wireModel{err: filingaudit.ErrNoEvidence}, false, false, "partial"},
		{"budget", wireModel{err: filingaudit.ErrModelCallBudget}, false, false, "partial"},
		{"timeout", wireModel{err: context.DeadlineExceeded}, false, true, "partial"},
		{"quality", wireModel{qualityRetry: true}, true, true, "partial"},
		{"relations", wireModel{relationRetry: true}, false, true, "partial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rec := httptest.NewRecorder()
			stream := &auditStream{writer: rec, cancel: cancel}
			tc.model.ModelClient = &filingaudit.ModelClient{}
			var out Output
			out.runAudit(ctx, Input{AuthorizeText: true, AuthorizeImages: tc.images}, docs, &tc.model, nil, nil, stream)
			if tc.model.assess != 1 || tc.model.imagePermission != tc.images {
				t.Fatal("模型授权错误")
			}
			raw, err := json.Marshal(out)
			var reply struct {
				Retryable bool
				Coverage  struct{ ResumeEligible *bool }
			}
			if err != nil || json.Unmarshal(raw, &reply) != nil || reply.Retryable != tc.retry || out.Mode != tc.mode {
				t.Fatalf("mode=%q retryable=%t", out.Mode, reply.Retryable)
			}
			if reply.Coverage.ResumeEligible == nil || *reply.Coverage.ResumeEligible != tc.retry {
				t.Fatalf("持久化的续审许可与批次决策不一致，期望 %v", tc.retry)
			}
			dec := json.NewDecoder(rec.Body)
			var progress bool
			for dec.More() {
				var event auditEvent
				if err := dec.Decode(&event); err != nil {
					t.Fatal(err)
				}
				if event.Type == "progress" && event.Stage == "independent" && event.Total == 1 && len(event.Materials) == 1 {
					progress = true
				}
			}
			if !progress {
				t.Fatal("未同步引擎进度")
			}
		})
	}
}

// TestPersistedBudget 用途 补审累计计费，实际用量替换预留，仅确认未发送时退回调用次数。
// 参数 t 为重建同案计量的测试上下文。
// 返回值 无，重复续审绕过上限、未实发错误计费或断电后可超额发送时失败。
func TestPersistedBudget(t *testing.T) {
	receipts := &auditReceipts{}
	limits := filingaudit.ModelBatchLimits{Calls: 2, Tokens: 100}
	b := newModelBudget(limits, receipts)
	if err := b.reserve(t.Context(), 90); err != nil {
		t.Fatal(err)
	}
	b.settle(90, filingaudit.Usage{Trace: &filingaudit.ModelCallTrace{CatalogFailure: &filingaudit.CatalogFailure{Reason: "catalog"}}})
	if calls, tokens := receipts.modelBudget(); calls != 0 || tokens != 0 {
		t.Fatal("未发起推理仍扣费")
	}
	if err := b.reserve(t.Context(), 90); err != nil {
		t.Fatal(err)
	}
	b.settle(90, filingaudit.Usage{Reported: true, PromptTokens: 5, CompletionTokens: 15})
	resumed := newModelBudget(limits, receipts)
	if !errors.Is(resumed.reserve(t.Context(), 81), filingaudit.ErrModelTokenBudget) {
		t.Fatal("续审未继承已用令牌")
	}
	if err := resumed.reserve(t.Context(), 80); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(newModelBudget(limits, receipts).reserve(t.Context(), 0), filingaudit.ErrModelCallBudget) {
		t.Fatal("续审绕过调用次数")
	}
}

// TestRetrySavedProgress 用途 验证相同已完成核验窗口只在首次补审贡献进度，下一次不能延长重试。
// 参数 t 为连续领取同一案件的测试上下文。
// 返回值 无，重试未挂超时或重复认定进展时失败。
func TestRetrySavedProgress(t *testing.T) {
	docs := []filingaudit.Document{{AttachmentID: "r", Kind: "classification_report", FileName: "测试.docx",
		Lines: []filingaudit.Line{{Location: "第 1 段", Text: "材料说明"}}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	model := &wireModel{err: context.DeadlineExceeded}
	model.ModelClient = &filingaudit.ModelClient{}
	store := &auditReceipts{}
	for i := range 2 {
		stream := &auditStream{writer: httptest.NewRecorder(), cancel: cancel}
		var out Output
		out.runAudit(ctx, Input{AuthorizeText: true, ResumeKey: "same"}, docs, model, store, nil, stream)
		var reply struct{ Retryable, TimedOut, SavedProgress bool }
		raw, err := json.Marshal(out)
		if err != nil || json.Unmarshal(raw, &reply) != nil || !reply.Retryable || !reply.TimedOut || reply.SavedProgress != (i == 0) {
			t.Fatalf("第%d次请求恢复判定不符 %+v", i+1, reply)
		}
	}
}

// TestStreamMissingModelReceipts 用途 模型未交付任何核验时仍保留本地可证据化的问题，但不能替它通过。
// 参数 t 为模拟供应商超时和旧式回执缺失的测试上下文。
// 返回值 无，本地判断覆盖了未执行状态时失败。
func TestStreamMissingModelReceipts(t *testing.T) {
	model := &wireModel{err: context.DeadlineExceeded}
	model.ModelClient = &filingaudit.ModelClient{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream := &auditStream{writer: httptest.NewRecorder(), cancel: cancel}
	docs := []filingaudit.Document{{AttachmentID: "f", Kind: "filing_form", FileName: "原件.docx",
		Lines: []filingaudit.Line{{Location: "第 1 段", Text: "统一社会信用代码：91330000000000000A"}}}}
	var out Output
	out.runAudit(ctx, Input{AuthorizeText: true}, docs, model, nil, nil, stream)
	if out.Coverage == nil || out.Coverage.Status != "partial" || len(out.Coverage.RuleExecutions) != len(filingaudit.Rules()) {
		t.Fatal("模型无回执缺口未记录")
	}
	for _, entry := range out.Coverage.RuleExecutions {
		if entry.Status != "execution_failed" && entry.Status != "not_applicable" {
			t.Fatalf("缺失回执被本地结果覆盖 %s %s", entry.RuleID, entry.Status)
		}
	}
}

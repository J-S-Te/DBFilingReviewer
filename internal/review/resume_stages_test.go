package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
)

type resumeStageFixture struct {
	*filingaudit.ModelClient
	assess, quality, relations int
	missingSection             bool
}

// AssessWithCheckpoints 用途 用单个独立的已验收检查点记录模型阶段是否重复调用。
// 参数 ctx 为审核上下文，材料、单位及进度参数为接口占位，store 为本案服务端检查点。
// 返回值 合成的首轮覆盖和检查点读写错误。
func (m *resumeStageFixture) AssessWithCheckpoints(ctx context.Context, _ []filingaudit.Document,
	_ filingaudit.Unit, _ filingaudit.BatchProgress, store filingaudit.ReviewCheckpoints,
) (filingaudit.BatchResult, error) {
	if store != nil {
		if prior, ok, err := store.Load(ctx, "semantic"); ok || err != nil {
			return prior, err
		}
	}
	m.assess++
	out := filingaudit.BatchResult{Coverage: &filingaudit.Coverage{Status: "complete"}}
	if store != nil {
		return out, store.Save(ctx, "semantic", out)
	}
	return out, nil
}

// ReviewQualityResuming 用途 仅在收到首轮已验收的窗口后完成质量阶段。
// 参数 上下文与材料不访问外部模型，prior 为本案已执行的质量窗口。
// 返回值 首次返回带窗口的中断结果，同版续审返回完成状态。
func (m *resumeStageFixture) ReviewQualityResuming(_ context.Context, _ []filingaudit.Document,
	prior *filingaudit.QualityReview,
) (filingaudit.QualityReview, error) {
	m.quality++
	if prior != nil && prior.CompletedWindows["quality-marker"].Dropped == 2 {
		return filingaudit.QualityReview{Status: "complete"}, nil
	}
	return filingaudit.QualityReview{
		Status:           "partial",
		CompletedWindows: map[string]filingaudit.QualityWindowReceipt{"quality-marker": {Dropped: 2}},
	}, errors.New("合成质量窗口中断")
}

// ReviewRelationsResuming 用途 验证跨章窗口与质量窗口互不替代，区分中断和客观缺章。
// 参数 上下文、材料及首轮结果为合成输入，prior 为同案跨章记录。
// 返回值 合成中断回执或已完成的跨章结果。
func (m *resumeStageFixture) ReviewRelationsResuming(_ context.Context, _ []filingaudit.Document,
	_ *filingaudit.Coverage, prior *filingaudit.ComprehensiveReview,
) *filingaudit.ComprehensiveReview {
	m.relations++
	if prior != nil && prior.RelationWindows["relation-marker"].Count == 1 {
		if m.missingSection {
			return &filingaudit.ComprehensiveReview{Status: "partial", Limitations: []string{"报告缺少对应章节"}}
		}
		return &filingaudit.ComprehensiveReview{Status: "complete"}
	}
	return &filingaudit.ComprehensiveReview{
		RelationRetryable: true,
		Status:            "partial",
		RelationWindows:   map[string]filingaudit.RelationWindowReceipt{"relation-marker": {Count: 1}},
	}
}

// TestResumeSettledRelationLimit 用途 确认客观缺章覆盖旧技术缺口，首轮证据变化后重新评估。
// 参数 t 为跨章复核从中断恢复到仅有材料限制的测试上下文。
// 返回值 无，同依据重复执行、丢失客观限制或依据变化未执行时失败。
func TestResumeSettledRelationLimit(t *testing.T) {
	model := &resumeStageFixture{missingSection: true}
	var store auditReceipts
	first := &filingaudit.Coverage{Status: "complete"}
	initial := store.reviewRelations(t.Context(), model, nil, first)
	if !initial.RelationRetryable {
		t.Fatal("首轮中断没有留下补审标志")
	}
	for range 2 {
		got := store.reviewRelations(t.Context(), model, nil, first)
		if got.RelationRetryable || got.Status != "partial" || len(got.Limitations) != 1 {
			t.Fatal("续审后应保留客观范围限制")
		}
	}
	if model.relations != 2 {
		t.Fatalf("客观缺章不应触发第 %d 次复核", model.relations)
	}
	first.Subchecks = []filingaudit.AuditSubcheck{{Key: "scope", Status: "insufficient_evidence"}}
	store.reviewRelations(t.Context(), model, nil, first)
	if model.relations != 3 {
		t.Error("首轮依据变化后沿用了旧的跨章结果")
	}
}

// TestResumeModelStages 用途 验证同版重试只补缺口，未指定缓存时保持独立，终审不输出内部回执。
// 参数 t 为使用内存模型替身的审核上下文。
// 返回值 无，缺少续审、窗口泄漏或隐式复用时失败。
func TestResumeModelStages(t *testing.T) {
	model := &resumeStageFixture{ModelClient: &filingaudit.ModelClient{}}
	in := Input{AuthorizeText: true, ReviewProfile: v1.Comprehensive}
	var store auditReceipts
	for i := 0; i < 3; i++ {
		result := audit(t.Context(), in, nil, model, &store)
		raw, err := json.Marshal(result)
		if err != nil || bytes.Contains(raw, []byte("completedWindows")) ||
			bytes.Contains(raw, []byte("relationWindows")) || bytes.Contains(raw, []byte("-marker")) {
			t.Fatal("内部窗口记录进入了发布结果")
		}
	}
	if model.assess != 1 || model.quality != 2 || model.relations != 2 {
		t.Fatalf("续审调用次数异常 %+v", model)
	}
	audit(t.Context(), in, nil, model, nil)
	if model.assess != 2 || model.quality != 3 || model.relations != 3 {
		t.Fatal("未选择续审时仍复用了其他请求的状态")
	}
}

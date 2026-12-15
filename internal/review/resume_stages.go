package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"dbfilingreviewer/internal/filingaudit"
)

// auditModel 限制审核管道可访问的模型职责，具体实例与模型档案由服务端绑定。
type auditModel interface {
	MathPrefilterEnabled() bool
	ModelBatchLimits() filingaudit.ModelBatchLimits
	AssessWithCheckpoints(context.Context, []filingaudit.Document, filingaudit.Unit,
		filingaudit.BatchProgress, filingaudit.ReviewCheckpoints) (filingaudit.BatchResult, error)
	ReviewQualityResuming(context.Context, []filingaudit.Document,
		*filingaudit.QualityReview) (filingaudit.QualityReview, error)
	ReviewRelationsResuming(context.Context, []filingaudit.Document, *filingaudit.Coverage,
		*filingaudit.ComprehensiveReview) *filingaudit.ComprehensiveReview
}

// assess 用途 复用同一原件范围内已验收的主审，保留本轮重新执行本地规则的机会。
// 参数 ctx 控制审核，model 为模型，docs 为原件，unit 为单位，progress 通知材料状态。
// 返回值 主审回执和读取、审核或保存错误，有待恢复缺口的主审不缓存为完整结果。
func (s *auditReceipts) assess(ctx context.Context, model auditModel, docs []filingaudit.Document,
	unit filingaudit.Unit, progress filingaudit.BatchProgress,
) (filingaudit.BatchResult, error) {
	if s == nil {
		return model.AssessWithCheckpoints(ctx, docs, unit, progress, nil)
	}
	const key = "assessment"
	batch, hit, err := s.Load(ctx, key)
	if hit && progress != nil {
		err = progress(filingaudit.ReviewingMaterials, batch.Materials, len(docs))
	}
	if hit || err != nil {
		return batch, err
	}
	batch, err = model.AssessWithCheckpoints(ctx, docs, unit, progress, s)
	if err == nil && batch.RecoverableReviewGap() == nil && len(batch.Checks) > 0 {
		err = s.Save(ctx, key, batch)
	}
	return batch, err
}

// reviewQuality 用途 跳过已完整核验的质量阶段，部分结果交给引擎按窗口验收。
// 参数 ctx 为审核上下文，model 为服务端模型，docs 为当前版本材料。
// 返回值 本次质量结果及质量复核或检查点错误。
func (s *auditReceipts) reviewQuality(ctx context.Context, model auditModel,
	docs []filingaudit.Document,
) (filingaudit.QualityReview, error) {
	if s == nil {
		return model.ReviewQualityResuming(ctx, docs, nil)
	}
	prior, _, err := s.Load(ctx, "quality")
	if err != nil {
		return filingaudit.QualityReview{Status: "partial"}, err
	}
	if q := prior.Quality; q != nil {
		// 单句超长等客观限制不会随重发改变，只补可恢复的窗口。
		manual := q.Status == "partial" && len(q.UnfinishedRanges) > 0 &&
			!slices.ContainsFunc(q.UnfinishedRanges, func(r filingaudit.QualityRange) bool { return r.Retryable })
		if manual || q.Status == "complete" || q.Status == "disabled" || q.Status == "skipped" {
			return *q, nil
		}
	}
	result, err := model.ReviewQualityResuming(ctx, docs, prior.Quality)
	if err == nil || len(result.CompletedWindows) != 0 {
		err = errors.Join(err, s.Save(ctx, "quality", filingaudit.BatchResult{Quality: &result}))
	}
	return result, err
}

// reviewRelations 用途 复用首轮依据未变且无需补审的结果，客观缺章仍保留原有限制。
// 参数 ctx 为审核上下文，model 为服务端模型，docs 为当前材料，first 为本次首轮证据。
// 返回值 跨章明细，检查点无效时保留技术未完成状态。
func (s *auditReceipts) reviewRelations(ctx context.Context, model auditModel,
	docs []filingaudit.Document, first *filingaudit.Coverage,
) *filingaudit.ComprehensiveReview {
	if s == nil {
		return model.ReviewRelationsResuming(ctx, docs, first, nil)
	}
	prior, _, err := s.Load(ctx, "relations")
	// 首轮部分核实的内部标志也会改变跨章送审顺序，使用引擎检查点编码保留这些字段。
	data, encodeErr := json.Marshal(filingaudit.BatchResult{Coverage: first})
	if err != nil || encodeErr != nil {
		return &filingaudit.ComprehensiveReview{Status: "partial", RelationRetryable: true}
	}
	scope := sha256.Sum256(data)
	if prior.Relations != nil && !prior.Relations.RelationRetryable && scope == s.relationsFor {
		return prior.Relations
	}
	result := model.ReviewRelationsResuming(ctx, docs, first, prior.Relations)
	if result != nil && (result.Status == "complete" || result.Status == "partial") {
		// 指纹与窗口必须在同一次原子落盘中发布。
		s.mu.Lock()
		s.relationsFor = scope
		err := s.saveLocked("relations", filingaudit.BatchResult{Relations: result})
		s.mu.Unlock()
		if err != nil {
			result.Status = "partial"
			result.RelationRetryable = true
			result.Limitations = append(result.Limitations, "跨章核验记录保存失败。")
		}
	}
	return result
}

// prepareSummary 用途 将跨材料拒绝标记、扩额去重与累计终审耗时绑定到同一次审核。
// 参数 ctx 为批次上下文，key 为平台签发的同案标识，progress 为原有进度通知。
// 返回值 供主审核使用的上下文、进度回调及审核返回时立即调用的计时结算函数。
func (s *auditReceipts) prepareSummary(ctx context.Context, key string, progress filingaudit.BatchProgress) (
	context.Context, filingaudit.BatchProgress, func(),
) {
	if s == nil || key == "" {
		return ctx, progress, func() {}
	}
	ctx = filingaudit.WithSummaryOutputResumeJob(ctx, key)
	ctx = filingaudit.WithPriorSummaryDuration(ctx, s.summaryElapsed)
	tracked := func(stage string, reviews []filingaudit.MaterialReview, total int) error {
		if progress != nil {
			if err := progress(stage, reviews, total); err != nil {
				return err
			}
		}
		if stage == filingaudit.SummarizingReview {
			s.mu.Lock()
			if s.summaryStarted.IsZero() {
				s.summaryStarted = time.Now()
			}
			s.mu.Unlock()
		}
		return nil
	}
	return ctx, tracked, s.finishSummary
}

// elapsedSummary 用途 将本轮已观察到的终审时长与旧记录相加，忽略两次重试间的停机时间。
// 参数 无，调用时持有回执锁。
// 返回值 截至本次预扣、验收或终审返回时累计的终审时长。
func (s *auditReceipts) elapsedSummary() time.Duration {
	if s.summaryStarted.IsZero() {
		return s.summaryElapsed
	}
	return s.summaryElapsed + time.Since(s.summaryStarted)
}

// finishSummary 用途 即使调用方中止请求也结算已实际使用的终审额度。
// 参数 无。
// 返回值 无，落盘失败由服务在发布前统一拦截。
func (s *auditReceipts) finishSummary() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.summaryStarted.IsZero() {
		return
	}
	s.summaryElapsed = s.elapsedSummary()
	s.summaryStarted = time.Time{}
	if s.flush != nil && s.failure == nil {
		s.failure = s.flush()
	}
}

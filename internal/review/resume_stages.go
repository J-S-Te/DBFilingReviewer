package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"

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
	if prior.Quality != nil && prior.Quality.Status == "complete" {
		return *prior.Quality, nil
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
		if err := s.Save(ctx, "relations", filingaudit.BatchResult{Relations: result}); err != nil {
			result.Status = "partial"
			result.RelationRetryable = true
			result.Limitations = append(result.Limitations, "跨章核验记录保存失败。")
		} else {
			s.relationsFor = scope
		}
	}
	return result
}

package review

import (
	"context"
	"sync"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
)

type Input = v1.Manifest[filingaudit.AuditConclusion]

type Output struct {
	IndustryType  string                           `json:"industryType,omitempty"`
	Usage         []filingaudit.Usage              `json:"usage,omitempty"`
	Comprehensive *filingaudit.ComprehensiveReview `json:"comprehensive,omitempty"`
	Checks        []filingaudit.Result             `json:"checks"`
	Issues        []filingaudit.Issue              `json:"issues"`
	Coverage      *filingaudit.Coverage            `json:"coverage"`

	Mode             string `json:"mode"`
	Calls            int64  `json:"calls"`
	PromptTokens     int64  `json:"promptTokens"`
	CompletionTokens int64  `json:"completionTokens"`
}

// Audit 用途 对宿主授权的一版材料执行确定性核验、可选语义与视觉核验并发布。
// 参数 ctx 控制取消，input 提供授权和名录，docs 为已解析材料，client 为可选调用客户端。
// 返回值 终审快照，模型中断会明确标成 partial，避免把降级当作完整审核。
func Audit(ctx context.Context, input Input, docs []filingaudit.Document, client *filingaudit.ModelClient) Output {
	docs = filingaudit.FilingReviewMaterials(docs)
	unit := filingaudit.Unit{DirectoryUnbound: true}
	if input.Unit != nil {
		unit = filingaudit.Unit(*input.Unit)
	}
	directory := make(map[string]filingaudit.DirectoryAuditRecord, len(input.Directory))
	for code, record := range input.Directory {
		directory[code] = filingaudit.DirectoryAuditRecord(record)
	}
	plan := Plan(docs, unit)
	plan = append(plan, filingaudit.PlanDirectoryAuditChecks(docs, directory)...)
	var batch filingaudit.BatchResult
	var metrics Output
	var blocked map[string]string
	comprehensive := input.ReviewProfile == v1.Comprehensive
	mode := "local"
	finished := false
	if input.AuthorizeText && client != nil {
		if input.AuthorizeImages {
			ctx = filingaudit.WithTargetImageAuthorization(ctx)
		}
		if client.MathPrefilterEnabled() {
			math := filingaudit.BuildMathPrefilter(docs, plan)
			blocked = math.BlockedRules
			plan = append(plan, math.Subchecks...)
			ctx = filingaudit.WithMathPrefilterResults(ctx, math)
		}
		ctx = observe(ctx, client.ModelBatchLimits(), &metrics)
		var err error
		batch, err = client.AssessBatch(ctx, docs, unit, nil)
		finished = err == nil && batch.RecoverableReviewGap() == nil && len(batch.Checks) > 0
		quality, qerr := client.ReviewQuality(ctx, docs)
		batch.Quality = &quality
		if comprehensive && err == nil && batch.Relations == nil && ctx.Err() == nil {
			before := metrics.Calls
			batch.Relations = client.ReviewRelations(ctx, docs, batch.Coverage)
			if batch.Relations != nil {
				batch.Relations.SecondaryCalls = metrics.Calls - before
			}
		}
		mode = "partial"
		if finished && qerr == nil && (quality.Status == "complete" || quality.Status == "disabled" || quality.Status == "skipped") {
			mode = "model"
		}
	}
	checks := batch.Checks
	if len(checks) == 0 {
		checks = filingaudit.Evaluate(docs, unit, time.Now().In(time.FixedZone("CST", 8*3600)))
	}
	result := Publish(docs, plan, checks, batch, finished, input.Level, true, blocked, comprehensive)
	if mode == "model" && result.Comprehensive != nil && result.Comprehensive.Status == "partial" {
		mode = "partial"
	}
	if input.Previous != nil {
		result.Coverage.ComparePreviousConclusions(input.Previous)
	}
	result.Mode = mode
	result.Usage = metrics.Usage
	result.Calls = metrics.Calls
	result.PromptTokens = metrics.PromptTokens
	result.CompletionTokens = metrics.CompletionTokens
	return result
}

// observe 用途 并行语义包和质量窗口共享单案预算，汇总计量和白名单审计摘要。
// 参数 ctx 为审核任务，limits 为单案预算，metrics 为请求级统计。
// 返回值 带预算和用量观察器的上下文。
func observe(ctx context.Context, limits filingaudit.ModelBatchLimits, metrics *Output) context.Context {
	var mu sync.Mutex
	var calls, tokens int64
	ctx = filingaudit.WithModelRequestGate(ctx, func(_ context.Context, n int64) error {
		mu.Lock()
		defer mu.Unlock()
		if limits.Calls > 0 && calls >= limits.Calls {
			return filingaudit.ErrModelCallBudget
		}
		if limits.Tokens > 0 && n > limits.Tokens-tokens {
			return filingaudit.ErrModelTokenBudget
		}
		calls++
		tokens += n
		return nil
	})
	return filingaudit.WithUsageObserver(ctx, func(_ context.Context, u filingaudit.Usage) {
		if u.HTTPStatus == 0 && (u.Trace == nil || u.Trace.RequestSentUnixMS == 0) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		// 只向平台同步计量、调用跨度和经过字段白名单的审核摘要。
		u.Content = nil
		if trace := u.Trace; trace != nil {
			kind := trace.CallKind
			if kind == "" && trace.SemanticBundle != "" {
				kind = "semantic"
			}
			if kind == "" && u.Stage == filingaudit.ObservingImages {
				kind = "vision"
			}
			u.Trace = &filingaudit.ModelCallTrace{
				CallID: trace.CallID, InputDigest: trace.InputDigest, ImageCount: trace.ImageCount,
				Returned: trace.PublicReviewMetadata(), CallKind: kind, Attempt: trace.Attempt,
				RequestSentUnixMS: trace.RequestSentUnixMS, ResponseEndedUnixMS: trace.ResponseEndedUnixMS,
			}
		}
		metrics.Usage = append(metrics.Usage, u)
		metrics.Calls++
		metrics.PromptTokens += u.PromptTokens
		metrics.CompletionTokens += u.CompletionTokens
	})
}

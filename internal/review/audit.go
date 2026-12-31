package review

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
)

type Input = v1.Manifest[filingaudit.AuditConclusion]

type Output struct {
	TimedOut        bool                             `json:"timedOut,omitempty"`
	SavedProgress   bool                             `json:"savedProgress,omitempty"`
	Retryable       bool                             `json:"retryable,omitempty"`
	VisualResolved  bool                             `json:"visualResolved,omitempty"`
	VisualCompared  bool                             `json:"visualCompared,omitempty"`
	CatalogFailures []filingaudit.CatalogFailure     `json:"catalogFailures,omitempty"`
	IndustryType    string                           `json:"industryType,omitempty"`
	Usage           []filingaudit.Usage              `json:"usage,omitempty"`
	Comprehensive   *filingaudit.ComprehensiveReview `json:"comprehensive,omitempty"`
	Checks          []filingaudit.Result             `json:"checks"`
	Issues          []filingaudit.Issue              `json:"issues"`
	Coverage        *filingaudit.Coverage            `json:"coverage"`

	Mode             string `json:"mode"`
	Calls            int64  `json:"calls"`
	PromptTokens     int64  `json:"promptTokens"`
	CompletionTokens int64  `json:"completionTokens"`
}

// Audit 用途 独立执行当前版材料审核并发布，不跨调用保存回执。
// 参数 ctx 控制取消，input 提供授权和名录，docs 为已解析材料，client 为可选调用客户端。
// 返回值 终审快照，模型中断会明确标成 partial，避免把降级当作完整审核。
func Audit(ctx context.Context, input Input, docs []filingaudit.Document, client *filingaudit.ModelClient) Output {
	if client == nil {
		return audit(ctx, input, docs, nil, nil)
	}
	return audit(ctx, input, docs, client, nil)
}

// audit 用途 按本轮原件重建本地检查，仅复用同版服务端验收的模型回执。
// 参数 ctx 为请求上下文，input 为备案清单，docs 为本轮材料，client 为模型，receipts 为可选续审记录。
// 返回值 仅含本次调用量、当前发布结论的终审快照。
func audit(ctx context.Context, input Input, docs []filingaudit.Document, client auditModel, receipts *auditReceipts) Output {
	var out Output
	out.runAudit(ctx, input, docs, client, receipts, nil, nil)
	return out
}

// reviewUnit 用途 为本地规划与模型使用同一份单位绑定信息。
// 参数 input 为已验证的清单。
// 返回值 已绑定的单位或明确未绑定的空记录。
func reviewUnit(input Input) filingaudit.Unit {
	unit := filingaudit.Unit{DirectoryUnbound: true}
	if input.Unit != nil {
		unit = filingaudit.Unit(*input.Unit)
	}
	return unit
}

// runAudit 用途 执行同一组本地及已授权模型核验，并在最终发布前核对历史。
// 参数 ctx 控制超时，input 为清单，docs 为原件，client 为模型，receipts 为续审回执。
// 参数 prior 为宿主保存的历史，events 为可选的实时进度流。
// 返回值 无，仅向当前输出写入已通过证据门禁的数据，断连时取消本次审核。
func (result *Output) runAudit(ctx context.Context, input Input, docs []filingaudit.Document, client auditModel,
	receipts *auditReceipts, prior *priorReview, events *auditStream,
) {
	docs = filingaudit.FilingReviewMaterials(docs)
	var stopped []filingaudit.Document
	docs = slices.DeleteFunc(docs, func(doc filingaudit.Document) bool {
		if !doc.StoppedPDF() {
			return false
		}
		stopped = append(stopped, doc)
		return true
	})
	publicationDocs := docs
	certificate := func(doc filingaudit.Document) bool { return doc.Kind == "certificate" && doc.ParsedPDF != nil }
	if slices.ContainsFunc(docs, certificate) {
		ctx = filingaudit.WithPDFCertificates(ctx, docs)
		docs = slices.DeleteFunc(slices.Clone(docs), certificate)
	}
	unit := reviewUnit(input)
	directory := make(map[string]filingaudit.DirectoryAuditRecord, len(input.Directory))
	for code, record := range input.Directory {
		directory[code] = filingaudit.DirectoryAuditRecord(record)
	}
	plan := Plan(docs, unit)
	plan = append(plan, filingaudit.PlanDirectoryAuditChecks(docs, directory)...)
	const missing = "未取得可审核的备案表或定级报告，本批无法核对材料内容"
	var progress filingaudit.BatchProgress
	if events != nil {
		coverage, issues := filingaudit.InitialPreparedAuditReview(publicationDocs, plan)
		coverage.RecordPDFStops(stopped)
		if len(docs) == 0 && len(stopped) == 0 {
			coverage.AddKind(filingaudit.GapKindUnreadable, filingaudit.Document{}, "主材料", missing)
		}
		if events.send(auditEvent{Type: "initial", Coverage: coverage, ConfirmedIssues: issues}) != nil {
			return
		}
		progress = events.progress
	}
	var batch filingaudit.BatchResult
	var metrics Output
	var blocked map[string]string
	comprehensive := input.ReviewProfile == v1.Comprehensive
	mode := "local"
	finished := false
	retryable := false
	timedOut := false
	previousProgress := receipts.completedCount()
	if len(docs) == 0 && (events != nil || len(stopped) > 0 || len(publicationDocs) > 0) {
		if input.AuthorizeText || len(stopped) > 0 || len(publicationDocs) > 0 {
			mode = "partial"
		}
		batch.Coverage = &filingaudit.Coverage{}
		if len(stopped) == 0 {
			batch.Coverage.AddKind(filingaudit.GapKindUnreadable, filingaudit.Document{}, "主材料", missing)
		}
	} else if input.AuthorizeText && client != nil {
		if input.AuthorizeImages {
			ctx = filingaudit.WithTargetImageAuthorization(ctx)
		}
		if client.MathPrefilterEnabled() {
			math := filingaudit.BuildMathPrefilter(docs, plan)
			blocked = math.BlockedRules
			plan = append(plan, math.Subchecks...)
			ctx = filingaudit.WithMathPrefilterResults(ctx, math)
		}
		ctx = observe(ctx, client.ModelBatchLimits(), &metrics, events, receipts)
		if vision, ok := client.(interface {
			VisionSealChecks(context.Context, []filingaudit.Document, filingaudit.Unit) []filingaudit.AuditSubcheck
		}); ok {
			plan = append(plan, vision.VisionSealChecks(ctx, docs, unit)...)
		}
		var err error
		// 本机识别标签只用于发布阶段的原件证据，避免其进入模型或检查点。
		modelDocs := slices.Clone(docs)
		for i := range modelDocs {
			modelDocs[i].LocalTopologyText = nil
			if !input.AuthorizeImages {
				modelDocs[i].Images = nil
				modelDocs[i].TargetImages = nil
			}
		}
		summaryCtx, tracked, finish := receipts.prepareSummary(ctx, input.ResumeKey, progress)
		batch, err = receipts.assess(summaryCtx, client, modelDocs, unit, tracked)
		finish()
		finished = err == nil && batch.RecoverableReviewGap() == nil && len(batch.Checks) > 0
		quality, qerr := receipts.reviewQuality(ctx, client, modelDocs)
		quality.CompletedWindows = nil
		batch.Quality = &quality
		if comprehensive && err == nil && batch.Relations == nil && ctx.Err() == nil {
			before := metrics.Calls
			batch.Relations = receipts.reviewRelations(ctx, client, modelDocs, batch.Coverage)
			if batch.Relations != nil {
				batch.Relations.SecondaryCalls = metrics.Calls - before
			}
		}
		if batch.Relations != nil {
			batch.Relations.RelationWindows = nil
		}
		mode = "partial"
		modelErr := errors.Join(err, batch.RecoverableReviewGap())
		retryable = recordReviewFailure(&batch, modelErr, qerr)
		timedOut = retryable && filingaudit.IsReviewTimeout(errors.Join(modelErr, qerr))
		if !retryable && finished && qerr == nil && (quality.Status == "complete" || quality.Status == "disabled" || quality.Status == "skipped") {
			mode = "model"
		}
	}
	if mode == "local" && events.progress("local_rules", nil, 0) != nil {
		return
	}
	if prior != nil {
		carryForwardQualityDefects(batch.Quality, prior.Coverage.Quality)
		if input.Previous == nil {
			input.Previous = prior.Coverage.Conclusions
		}
	}
	if len(stopped) > 0 {
		if batch.Coverage == nil {
			batch.Coverage = &filingaudit.Coverage{}
		}
		batch.Coverage.RecordPDFStops(stopped)
		if mode == "model" {
			mode = "partial"
		}
	}
	checks := batch.Checks
	// 流式平台按模型执行状态续审，外部调用无回执时不得用整批本地结果代替。
	modelRan := len(checks) > 0 || events != nil && input.AuthorizeText && len(docs) > 0
	if !modelRan && (len(docs) > 0 || len(stopped)+len(publicationDocs) == 0) {
		checks = filingaudit.Evaluate(docs, unit, time.Now().In(time.FixedZone("CST", 8*3600)))
	}
	result.publish(publicationDocs, plan, checks, batch, finished, input.Level, true, blocked, comprehensive, modelRan)
	if len(docs) == 0 && len(result.Coverage.PDFParses) > 0 && result.Checks == nil {
		// 未进入审核的回执也满足快照的数组契约，避免伪造已执行的规则。
		result.Checks = []filingaudit.Result{}
	}
	if mode == "model" && result.Comprehensive != nil && result.Comprehensive.Status == "partial" {
		mode = "partial"
	}
	if input.Previous != nil {
		result.Coverage.ComparePreviousConclusions(input.Previous)
	}
	result.Mode = mode
	result.Retryable = retryable
	result.Coverage.ResumeEligible = &retryable
	if events != nil {
		result.TimedOut = timedOut
		result.SavedProgress = receipts.completedCount() > previousProgress
	}
	result.CatalogFailures = metrics.CatalogFailures
	result.Usage = metrics.Usage
	result.Calls = metrics.Calls
	result.PromptTokens = metrics.PromptTokens
	result.CompletionTokens = metrics.CompletionTokens
}

// hasModelIncompleteGap 用途 判断覆盖账本是否已有可定位的模型未完成缺口。
// 参数 coverage 为当前批次覆盖记录。
// 返回值 已有模型未完成缺口时为真，供续审记录避免追加泛化卡片。
func hasModelIncompleteGap(coverage *filingaudit.Coverage) bool {
	if coverage == nil {
		return false
	}
	return slices.ContainsFunc(coverage.Gaps, func(gap filingaudit.CoverageGap) bool {
		return gap.Kind == filingaudit.GapKindModelIncomplete
	})
}

// recordReviewFailure 用途 分开记录模型中断、预算上限和材料待核，仅允许技术缺口自动续审。
// 参数 batch 为各阶段已核结果，modelErr 为整批或可恢复窗口错误，qualityErr 为文字核验错误。
// 返回值 整案预算仍允许补审且存在可恢复的语义、文字或跨章缺口时为真。
func recordReviewFailure(batch *filingaudit.BatchResult, modelErr, qualityErr error) bool {
	failed := errors.Join(modelErr, qualityErr)
	blocked := errors.Is(failed, filingaudit.ErrModelBatchBudget) || errors.Is(failed, filingaudit.ErrSummaryBudgetExhausted)
	if blocked {
		if batch.Coverage == nil {
			batch.Coverage = &filingaudit.Coverage{}
		}
		reason := "本批模型额度已用完，未执行的检查不计通过"
		if errors.Is(failed, filingaudit.ErrSummaryBudgetExhausted) {
			reason = "汇总终审达到累计时间上限，未完成的检查不计通过"
		}
		batch.Coverage.AddKind(filingaudit.GapKindBudgetSkipped, filingaudit.Document{}, "模型审核", reason)
		return false
	}
	if errors.Is(failed, filingaudit.ErrReviewCheckpoint) || errors.Is(failed, context.Canceled) {
		return false
	}
	if message := filingaudit.ModelFailureMessage(modelErr); message != "" {
		if batch.Coverage == nil {
			batch.Coverage = &filingaudit.Coverage{}
		}
		// 语义包已按检查点登记具体模型缺口时不再追加无位置的通用卡片；
		// 续审许可仍由本函数的返回值给出。
		if !hasModelIncompleteGap(batch.Coverage) {
			batch.Coverage.AddKind(filingaudit.GapKindModelIncomplete, filingaudit.Document{}, "模型审核", message)
		}
	}
	return modelErr != nil && (filingaudit.IsRetryableReviewGap(modelErr) || filingaudit.IsReviewTimeout(modelErr)) ||
		batch.Relations != nil && batch.Relations.RelationRetryable ||
		batch.Quality != nil && slices.ContainsFunc(batch.Quality.UnfinishedRanges, func(r filingaudit.QualityRange) bool {
			return r.Retryable
		})
}

// observe 用途 将语义、视觉、文字和跨章审核的请求绑定到同一份可续审预算。
// 参数 ctx 为审核上下文，limits 为整案上限，metrics 为本次计量，events 为进度流。
// 参数 receipts 记录同版累计预留和实际用量，未启用续审时只在内存使用。
// 返回值 含实际外送门禁和计量回调的审核上下文。
func observe(ctx context.Context, limits filingaudit.ModelBatchLimits, metrics *Output,
	events *auditStream, receipts *auditReceipts,
) context.Context {
	budget := newModelBudget(limits, receipts)
	ctx = filingaudit.WithModelRequestGate(ctx, budget.reserve)
	var mu sync.Mutex
	return filingaudit.WithUsageObserver(ctx, func(callCtx context.Context, u filingaudit.Usage) {
		if reserved, ok := filingaudit.ModelRequestReservation(callCtx); ok {
			budget.settle(reserved, u)
		}
		if u.UnsentCatalogFailure() {
			failure := u.Trace.CatalogFailure
			events.sendUsage(u, failure)
			mu.Lock()
			metrics.CatalogFailures = append(metrics.CatalogFailures, *failure)
			mu.Unlock()
			return
		}
		if u.HTTPStatus == 0 && (u.Trace == nil || u.Trace.RequestSentUnixMS == 0) {
			return
		}
		events.sendUsage(u, nil)
		mu.Lock()
		defer mu.Unlock()
		metrics.Usage = append(metrics.Usage, publicUsage(u))
		metrics.Calls++
		metrics.PromptTokens += u.PromptTokens
		metrics.CompletionTokens += u.CompletionTokens
	})
}

// publicUsage 用途 终审 JSON 仅保留用量、调用跨度与白名单审核摘要。
// 参数 u 为模型服务已脱敏的当前调用信息。
// 返回值 不含正文、内部来源及未筛选明细的独立计量。
func publicUsage(u filingaudit.Usage) filingaudit.Usage {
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
	return u
}

type modelBudget struct {
	mu            sync.Mutex
	limits        filingaudit.ModelBatchLimits
	receipts      *auditReceipts
	calls, tokens int64
}

// newModelBudget 用途 从同版检查点恢复累计模型额度。
// 参数 limits 是服务端整案上限，receipts 记录历史外送与预留。
// 返回值 供同一案并行请求共享的本次预算。
func newModelBudget(limits filingaudit.ModelBatchLimits, receipts *auditReceipts) *modelBudget {
	calls, tokens := receipts.modelBudget()
	return &modelBudget{limits: limits, receipts: receipts, calls: calls, tokens: tokens}
}

// reserve 用途 逐次外送前扣除保守估算，先保存再允许模型请求。
// 参数 ctx 为模型调用上下文，n 是待预留令牌数量。
// 返回值 超时、预算耗尽或存储异常时阻止该调用。
func (b *modelBudget) reserve(ctx context.Context, n int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.limits.Calls > 0 && b.calls >= b.limits.Calls {
		return filingaudit.ErrModelCallBudget
	}
	if b.limits.Tokens > 0 && n > b.limits.Tokens-b.tokens {
		return filingaudit.ErrModelTokenBudget
	}
	if err := b.receipts.saveModelBudget(b.calls+1, b.tokens+n); err != nil {
		return errors.Join(filingaudit.ErrReviewCheckpoint, err)
	}
	b.calls++
	b.tokens += n
	return nil
}

// settle 用途 以实际令牌结算预留，只有明确未发起推理的目录故障退回次数。
// 参数 reserved 为本次预留数，usage 为模型层确认的实际用量。
// 返回值 无，未知用量保留预留，持久化错误由存储门禁阻断后续调用和发布。
func (b *modelBudget) settle(reserved int64, usage filingaudit.Usage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case usage.UnsentCatalogFailure():
		b.calls--
		b.tokens -= reserved
	case usage.Reported:
		b.tokens += usage.PromptTokens + usage.CompletionTokens - reserved
	default:
		return
	}
	b.receipts.saveModelBudget(b.calls, b.tokens)
}

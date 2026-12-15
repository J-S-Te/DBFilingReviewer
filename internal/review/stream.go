package review

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"sync"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
)

const storageUnavailable = "续审检查点不可用，请检查服务存储或是否轮换过服务密钥"

type auditEvent struct {
	Version         int                           `json:"version"`
	Type            string                        `json:"type"`
	Stage           string                        `json:"stage,omitempty"`
	Materials       []filingaudit.MaterialReview  `json:"materials,omitempty"`
	Total           int                           `json:"total,omitempty"`
	Coverage        *filingaudit.Coverage         `json:"coverage,omitempty"`
	ConfirmedIssues []filingaudit.Issue           `json:"confirmedIssues,omitempty"`
	Usage           *filingaudit.Usage            `json:"usage,omitempty"`
	Content         *filingaudit.ModelCallContent `json:"content,omitempty"`
	CatalogFailure  *filingaudit.CatalogFailure   `json:"catalogFailure,omitempty"`
	Retained        *Output                       `json:"retained,omitempty"`
	Result          *Output                       `json:"result,omitempty"`
	Error           string                        `json:"error,omitempty"`
}

type auditStream struct {
	mu             sync.Mutex
	writer         http.ResponseWriter
	cancel         context.CancelFunc
	includeContent bool
	closed         bool
}

// send 用途 将并行调用产生的每条事件完整写出，断连时停止后续审核和计费。
// 参数 event 为准备发布的单个阶段、计量或终态，发送前统一附加协议版本。
// 返回值 写入或刷新失败原因，终态后禁止发送，未请求流式回执时返回空。
func (s *auditStream) send(event auditEvent) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	event.Version = 1
	controller := http.NewResponseController(s.writer)
	// 避免慢消费者长时间占用所有模型审核名额。测试等不支持写截止时间的实现仍可刷新。
	if controller.SetWriteDeadline(time.Now().Add(30*time.Second)) == nil {
		defer controller.SetWriteDeadline(time.Time{})
	}
	err := json.NewEncoder(s.writer).Encode(event)
	if err == nil {
		err = controller.Flush()
	}
	if err != nil {
		s.cancel()
	}
	s.closed = err != nil || event.Type == "result" || event.Type == "error"
	return err
}

// progress 用途 向平台推送审核阶段及逐件处理进度。
// 参数 stage 为引擎阶段，reviews 为已完成的材料回执，total 为该阶段总件数。
// 返回值 写入失败时中止后续任务。
func (s *auditStream) progress(stage string, reviews []filingaudit.MaterialReview, total int) error {
	return s.send(auditEvent{Type: "progress", Stage: stage, Materials: reviews, Total: total})
}

// sendUsage 用途 向受信宿主回传实发计量或目录故障，仅按配置附带已脱敏的正文。
// 参数 source 为模型层已脱敏的实际调用，failure 为可选的目录错误。
// 返回值 无，推送失败由事件流取消上下文。
func (s *auditStream) sendUsage(source filingaudit.Usage, failure *filingaudit.CatalogFailure) {
	if s == nil {
		return
	}
	event := auditEvent{Type: "usage", Usage: &source}
	if failure != nil {
		event.Type = "catalogFailure"
		event.CatalogFailure = failure
	}
	if s.includeContent {
		event.Content = source.Content
	}
	s.send(event)
}

// streamRequested 用途 将事件流协商限定于明确请求该协议的审核入口。
// 参数 r 是带有 Accept 头的审核请求。
// 返回值 明确选择本协议时为真，不影响其他路由及旧 JSON 客户端。
func streamRequested(r *http.Request) bool {
	accepted, params, err := mime.ParseMediaType(r.Header.Get("Accept"))
	return r.URL.Path == v1.AuditPath && err == nil && accepted == v1.StreamType && params["q"] != "0"
}

// serveAudit 用途 在同一条原件审核链上返回旧版 JSON 或逐条可验证的事件流。
// 参数 w 和 r 为已鉴权的响应与请求，in 为审核清单，client 和 reader 提供模型与材料读取。
// 参数 receipts 保护同版续审，prior 为历史回执，includeContent 控制流内脱敏明细。
// 返回值 无，只有审核管道和持久化均成功才发布结果，错误单独结束响应。
func serveAudit(w http.ResponseWriter, r *http.Request, in Input, client *filingaudit.ModelClient,
	reader auditReader, receipts *auditReceipts, prior *priorReview, includeContent bool,
) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var events *auditStream
	if streamRequested(r) {
		w.Header().Set("Content-Type", v1.StreamType)
		w.Header().Set("X-Accel-Buffering", "no")
		events = &auditStream{writer: w, cancel: cancel, includeContent: includeContent}
		if events.progress("materials", nil, len(in.Attachments)) != nil {
			return
		}
	}
	fail := func(reason string, status int) {
		if events == nil {
			http.Error(w, reason, status)
		} else {
			events.send(auditEvent{Type: "error", Error: reason})
		}
	}
	var out Output
	defer func() {
		if recover() != nil {
			failure := salvageReviewAfterPanic(out)
			if events != nil {
				events.send(failure)
			} else {
				http.Error(w, failure.Error, http.StatusInternalServerError)
			}
		}
	}()
	docs, err := readFiles(ctx, r, in, reader, client)
	if err != nil {
		fail(err.Error(), http.StatusBadRequest)
		return
	}
	if in.VisualRecheck != nil {
		ctx = filingaudit.WithTargetImageAuthorization(ctx)
		out = prior.recheck(ctx, in, docs, client, receipts, events)
	} else {
		var model auditModel
		if client != nil {
			model = client
		}
		auditCtx := ctx
		if events != nil && in.AuthorizeText && client != nil {
			duration := batchReviewTimeout(client.Timeout(), len(docs))
			var stop context.CancelFunc
			auditCtx, stop = context.WithTimeout(ctx, duration)
			defer stop()
		}
		out.runAudit(auditCtx, in, docs, model, receipts, prior, events)
	}
	switch {
	case receipts.storageError() != nil:
		fail(storageUnavailable, http.StatusServiceUnavailable)
	case ctx.Err() != nil:
		fail("审核已中止或超时", http.StatusGatewayTimeout)
	case events != nil:
		events.send(auditEvent{Type: "result", Result: &out})
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}
}

// salvageReviewAfterPanic 用途 技术异常只返回错误，允许平台单独归档已通过证据门禁的核验。
// 参数 out 为已公开的检查及问题，未完成证据核验时为空。
// 返回值 不包含异常原文、未完成汇总结论或可写回行业信息的失败终态。
func salvageReviewAfterPanic(out Output) auditEvent {
	event := auditEvent{Type: "error", Error: "材料正文暂时无法检查，请重新发起预审。"}
	if len(out.Checks) == 0 {
		return event
	}
	event.Error = "审核后处理异常，已保留已完成的核验结果。"
	coverage := &filingaudit.Coverage{}
	coverage.AddKind(filingaudit.GapKindExecutionFailed, filingaudit.Document{}, "审核后处理", "后处理异常，覆盖与问题发布未完成")
	event.Retained = &Output{Mode: "partial", Checks: out.Checks, Issues: out.Issues, Coverage: coverage}
	return event
}

// batchReviewTimeout 用途 按材料数分配逐件审核和两次汇总的时间，独立限制流式模型批次。
// 参数 request 是单次模型调用上限，documents 是本次解析出的材料数量。
// 返回值 五至三十分钟的动态总时限，空材料按一份计算。
func batchReviewTimeout(request time.Duration, documents int) time.Duration {
	estimate := request * time.Duration(3*max(documents, 1)+2)
	return min(30*time.Minute, max(5*time.Minute, estimate))
}

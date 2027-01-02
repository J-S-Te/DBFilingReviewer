package material

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"dbfilingreviewer/internal/dbfpclient"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/filingpolicy"
	"dbfilingreviewer/internal/localwork"
	"dbfilingreviewer/internal/reportextract"
)

type pdfPermissionKey struct{}
type pdfPermission struct {
	reuse, ocr, text, visual bool
	deadline                 time.Time
}

// WithPDFPermission 用途 仅在已获原件授权的正式审核中启用逐件提交。
// 参数 ctx 为办件上下文，resumeKey 表示宿主申请复用，ocr、text、visual 分别授予识别、文本和视觉权限。
// 返回值 带本批共享解析期限的上下文；申请复用时同一原件内容与授权共享短期解析快照，续审标识变化不重新解析。
func WithPDFPermission(ctx context.Context, resumeKey string, ocr, text, visual bool) context.Context {
	permission := pdfPermission{reuse: resumeKey != "", ocr: ocr, text: text, visual: visual}
	if end, ok := ctx.Deadline(); ok {
		permission.deadline = end.Add(-time.Until(end) / 3)
	}
	return context.WithValue(ctx, pdfPermissionKey{}, permission)
}

// PDFParser 只接受后端配置的解析器，材料不能指定目的地址。
type PDFParser interface {
	Profile() string
	Parse(context.Context, dbfpclient.Input, io.ReaderAt, int64) (dbfpclient.Result, error)
}

type pdfKey struct {
	source [32]byte
	input  dbfpclient.Input
}

type pdfProcessor struct {
	parser   PDFParser
	receipts *localwork.Cache[pdfKey, dbfpclient.Result]
}

// SetPDFParser 用途 在服务启动时绑定解析器，每个配置实例独享短期回执缓存。
// 参数 parser 为后端解析器，空配置关闭该能力。
// 返回值 无。
func (s *Service) SetPDFParser(parser PDFParser) {
	s.pdf = nil
	if parser != nil && parser.Profile() != "" {
		s.pdf = &pdfProcessor{parser: parser, receipts: localwork.NewCache[pdfKey, dbfpclient.Result](64<<20, 32, 10*time.Minute)}
	}
}

// PDFProfile 用途 标识本实例的解析能力，避免异版沿用续审回执。
// 参数 无。
// 返回值 解析器的非敏感身份，未配置时为空。
func (s *Service) PDFProfile() string {
	if s.pdf == nil {
		return ""
	}
	return s.pdf.parser.Profile()
}

// shouldParsePDF 用途 限制原件出站范围，防止按辅助附件的文件名擅自升级授权。
// 参数 ctx 为办件授权，doc 为已分类材料，name 为真实文件名，kind 是外层清单类别。
// 返回值 已授权且属于主件或正式直传 PDF 时为真。
func shouldParsePDF(ctx context.Context, doc filingaudit.Document, name, kind string) bool {
	_, allowed := ctx.Value(pdfPermissionKey{}).(pdfPermission)
	if !allowed || !strings.EqualFold(path.Ext(name), ".pdf") || kind == "supporting" {
		return false
	}
	return doc.Kind == directAuditForm || doc.Kind == directAuditReport || doc.Kind == filingpolicy.DirectDocumentKind
}

// readPDF 用途 在本批期限内提交原件，隔离执行错误、材料驳回与可用证据。
// 参数 ctx 为读取授权，doc 为材料身份，src 和 size 为已限量的原件及其长度，model 为视觉通道。
// 返回值 附带受控缺口或可供共用审核的文档。
func (s *Service) readPDF(ctx context.Context, doc filingaudit.Document, src io.ReaderAt, size int64,
	model *filingaudit.ModelClient,
) filingaudit.Document {
	doc.PDFReceipt = &dbfpclient.Result{}
	if s.pdf == nil {
		doc.UnreadableReason = "未启用 PDF 解析服务，请核对服务配置"
		return doc
	}
	permission := ctx.Value(pdfPermissionKey{}).(pdfPermission)
	if !permission.deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, permission.deadline)
		defer cancel()
	}
	in := dbfpclient.Input{AttachmentID: doc.AttachmentID, MemberID: doc.PDFMemberID, KindHint: doc.Kind,
		AllowOCR: permission.ocr, AllowText: permission.text, AllowVisual: permission.visual}
	if ctx.Err() != nil {
		doc.UnreadableReason = pdfFailure(ctx.Err())
		return doc
	}
	// 与归档格式校验共用头尾门禁，摘要和提交内容使用同一份限量快照。
	data, err := io.ReadAll(io.NewSectionReader(src, 0, size))
	if err != nil || int64(len(data)) != size || !validFilingPackagePDF(data) {
		doc.UnreadableReason = "PDF 原件格式错误或内容不完整，未提交解析"
		return doc
	}
	result, fallback, err := s.pdf.parse(ctx, permission, in, data)
	if err != nil {
		var status dbfpclient.HTTPError
		if errors.As(err, &status) {
			doc.PDFReceipt.Job = status.Job
		}
		doc.UnreadableReason = pdfFailure(err)
		if fallback {
			doc.UnreadableReason = "首次请求返回 HTTP 422，关闭 OCR 后仍未完成。" + doc.UnreadableReason
		}
		return doc
	}
	if fallback && !result.Rejected {
		slog.Warn("PDF 解析首次返回 HTTP 422，已关闭 OCR 重试", "job", result.Job)
		doc.ParseGaps = append(doc.ParseGaps, filingaudit.CoverageGap{
			Kind: filingaudit.GapKindExecutionFailed, Location: "PDF 解析",
			Reason: "首次解析返回 HTTP 422，已关闭 OCR 重试。请核对解析作业及扫描页识别范围",
		})
	}
	if result.Document != nil {
		trimBlankPDFPages(ctx, data, result.Document)
	}
	doc.PDFReceipt = &result
	if result.Rejected {
		doc.UnreadableReason = "填表说明将复选标记显示为数字 0，请修复复选框字体后重新导出并提交备案表"
		return doc
	}
	projected := filingaudit.ProjectPDF(doc, result.Document)
	return attachPDFSealImage(ctx, projected, data, model)
}

// attachPDFSealImage 用途 在获准图像外发时准备待复核的盖章页，不在此阶段调用模型。
// 参数 ctx 为办件上下文，doc 为已投影材料，data 为已验源 PDF，model 为可选视觉通道。
// 返回值 附加了盖章页图像的材料；未获授权、未配置视觉或无法定位页面时不附加。
func attachPDFSealImage(ctx context.Context, doc filingaudit.Document, data []byte,
	model *filingaudit.ModelClient,
) filingaudit.Document {
	if model == nil || !model.FilingVisionEnabled() ||
		!filingaudit.IsPDFSealMaterial(doc.FileName) || (doc.Kind != "filing_form" && doc.Kind != "classification_report") {
		return doc
	}
	page := filingaudit.SealTargetPage(doc)
	if page == 0 && doc.ParsedPDF != nil {
		page = doc.ParsedPDF.Source.PageCount
	}
	if page < 1 {
		return doc
	}
	picture, ok := reportextract.FilingPDFPageImage(ctx, bytes.NewReader(data), page)
	if !ok {
		return doc
	}
	doc.SealImages = append(doc.SealImages, filingaudit.Image{RuleID: "seals",
		Location: fmt.Sprintf("第 %d 页", page), MIME: picture.MIME, Data: picture.Data,
		PDFAnchor: filingaudit.PDFEvidenceAnchor{Page: page}})
	return doc
}

// parse 用途 合并同源同授权的解析快照，并在 OCR 请求被解析服务拒绝时关闭 OCR 重试一次。
// 参数 ctx 为剩余预算，permission 为授权及复用开关，in 为成员与权限，data 为本次原件快照。
// 返回值 已验源的只读回执、是否启用 OCR 降级，以及执行错误。
func (p *pdfProcessor) parse(ctx context.Context, permission pdfPermission,
	in dbfpclient.Input, data []byte,
) (dbfpclient.Result, bool, error) {
	src, size := bytes.NewReader(data), int64(len(data))
	parseOnce := func(input dbfpclient.Input) (dbfpclient.Result, error) {
		if !permission.reuse {
			return p.parser.Parse(ctx, input, src, size)
		}
		key := pdfKey{source: sha256.Sum256(data), input: input}
		return p.receipts.Compute(ctx, key, func() (dbfpclient.Result, int, error) {
			result, err := p.parser.Parse(ctx, input, src, size)
			// 同案可复用已验源的确定性驳回，技术失败由调用者决定是否再次提交。
			return result, len(result.Raw) * 3, err
		})
	}
	result, err := parseOnce(in)
	if err == nil || !in.AllowOCR || ctx.Err() != nil || !isPDFUnprocessable(err) {
		return result, false, err
	}
	// 普通 422 不足以确认故障原因。保留现有一次无 OCR 补偿，不把技术失败判作材料驳回。
	// 审核器关闭 OCR 保留文本与视觉授权重试，降级结果按其自身授权键缓存，
	// 避免污染 OCR 可用时的请求快照。
	fallback := in
	fallback.AllowOCR = false
	result, fallbackErr := parseOnce(fallback)
	return result, true, fallbackErr
}

// isPDFUnprocessable 用途 识别允许尝试无 OCR 补偿的普通 HTTP 422。
// 参数 err 为解析器返回的错误。
// 返回值 HTTP 422 时为真；已验源的 ZERO_CHECKBOX 驳回以结果返回，不属于错误。
func isPDFUnprocessable(err error) bool {
	var status dbfpclient.HTTPError
	return errors.As(err, &status) && status.Status == http.StatusUnprocessableEntity
}

// pdfFailure 用途 将服务异常转换为不包含原件或凭据的执行缺口。
// 参数 err 为解析器或请求上下文错误。
// 返回值 可展示的错误说明。
func pdfFailure(err error) string {
	var status dbfpclient.HTTPError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "PDF 解析超时，请核对作业状态"
	case errors.Is(err, context.Canceled):
		return "PDF 解析已取消"
	case errors.As(err, &status):
		hint := "请核对解析作业状态"
		switch status.Status {
		case http.StatusBadRequest:
			hint = "请核对请求格式及材料标识"
		case http.StatusUnauthorized, http.StatusForbidden:
			hint = "请核对服务鉴权配置和办件授权"
		case http.StatusRequestEntityTooLarge:
			hint = "请核对 PDF 和请求体大小限制"
		case http.StatusUnprocessableEntity:
			hint = "请核对请求及回包契约"
		case http.StatusTooManyRequests:
			hint = "服务限流，请核对作业状态后再试"
		case http.StatusGatewayTimeout, http.StatusRequestTimeout:
			hint = "服务超时，请先核对作业是否已执行"
		}
		return fmt.Sprintf("PDF 解析服务返回 HTTP %d，%s", status.Status, hint)
	default:
		return "PDF 解析未完成，服务不可用或回包未通过契约校验"
	}
}

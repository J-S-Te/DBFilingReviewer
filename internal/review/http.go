package review

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/filingpolicy"
	"dbfilingreviewer/internal/material"
)

// revision 仅由镜像构建注入，开发环境不冒充已发布版本。
var revision = "development"

const maxFiles = v1.MaxAttachments
const maxBytes = v1.MaxBytes

// Handler 用途 提供受限审核入口，可按宿主指定的同版标识暂存本实例的核验回执。
// 参数 token 为服务间密钥，reader 为材料处理器，client 为空时仅允许本地规则。
// 返回值 路由处理器，配置不安全时拒绝启动。
func Handler(token string, reader *material.Service, client *filingaudit.ModelClient) (http.Handler, error) {
	if err := filingaudit.ApplyRulesDictFromEnvIfConfigured(); err != nil {
		return nil, err
	}
	maxConcurrency, err := reviewConcurrencyFromEnv()
	if err != nil {
		return nil, err
	}
	store, err := newResumeStore(context.Background(), "", token)
	if err != nil {
		return nil, err
	}
	return handlerWithResumes(token, reader, client, store, maxConcurrency)
}

// handlerWithResumes 用途 将审核流程与当前实例选用的回执存储绑定。
// 参数 token 为认证密钥，reader 为原件处理器，client 为可选模型，resumes 为回执存储。
// 参数 maxConcurrency 为同一实例允许的并发审核数。
// 返回值 处理器或初始化失败原因。
func handlerWithResumes(token string, reader *material.Service, client *filingaudit.ModelClient, resumes ResumeStore, maxConcurrency int) (http.Handler, error) {
	if len(strings.TrimSpace(token)) < 32 || reader == nil {
		return nil, errors.New("请提供至少 32 字符的服务密钥及材料处理器")
	}
	slots := make(chan struct{}, maxConcurrency)
	// 解析服务可能长时间排队，多槽实例保留一个审核名额给其他请求。
	pdfSlots := make(chan struct{}, max(1, maxConcurrency-1))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"service": "DBFilingReviewer", "apiVersion": "v1", "revision": revision,
		})
	})
	mux.HandleFunc("GET "+v1.ReadyPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ready"}`)
	})
	includeContent := os.Getenv("REVIEW_AUDIT_CALL_CONTENT") == "true"
	mux.HandleFunc("GET "+v1.ProfilePath, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r, token) {
			return
		}
		profile := filingaudit.RuleProfile()
		if client != nil {
			profile = client.Profile()
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"revision": revision, "profile": profile,
			"pdfEnabled":  reader.PDFProfile() != "",
			"textEnabled": client != nil, "imagesEnabled": client.FilingVisionEnabled(),
		})
	})
	mux.HandleFunc("POST "+v1.CorrectionPath, correctionHandler(token, reader, client, slots))
	mux.HandleFunc("POST "+v1.PreparePath, prepareHandler(token, reader, slots))
	mux.HandleFunc("POST "+v1.ExtractionPath, extractionsHandler(token, slots))
	mux.HandleFunc("POST /v1/trace-restore", traceRestoreHandler(token, slots))
	mux.HandleFunc("POST "+v1.HistoryPath, historyHandler(token, reader, slots))
	mux.HandleFunc("POST "+v1.AuditPath, guardedHandler(token, slots, func(w http.ResponseWriter, r *http.Request, input Input) {
		prior, err := readPrior(r, input)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if input.AuthorizeText && client == nil {
			http.Error(w, "未配置语义模型", 503)
			return
		}
		if input.AuthorizeImages && !client.FilingVisionEnabled() {
			http.Error(w, client.VisionDiagnostic(), 503)
			return
		}
		if input.AuthorizePDF && reader.PDFProfile() != "" && maySubmitPDF(r, input) {
			select {
			case pdfSlots <- struct{}{}:
				defer func() { <-pdfSlots }()
			default:
				w.Header().Set("Retry-After", "3")
				http.Error(w, "PDF 审核繁忙", http.StatusTooManyRequests)
				return
			}
		}
		var receipts *auditReceipts
		if input.ResumeKey != "" {
			profile := "local"
			if input.AuthorizeText {
				profile = client.Profile()
			}
			if input.AuthorizePDF {
				profile += "|" + reader.PDFProfile()
			}
			scope, err := resumeScope(r, input, profile)
			if err != nil {
				http.Error(w, "附件摘要读取失败", http.StatusBadRequest)
				return
			}
			entry, status := resumes.Acquire(r.Context(), input.ResumeKey, scope)
			if status == http.StatusServiceUnavailable {
				http.Error(w, storageUnavailable, status)
				return
			}
			if status != 0 {
				if status == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "3")
				}
				http.Error(w, "续审标识正在使用、审核范围变化或续审容量已满", status)
				return
			}
			defer resumes.Release(context.WithoutCancel(r.Context()), entry)
			receipts = &entry.receipts
		}
		serveAudit(w, r, input, client, reader, receipts, prior, includeContent)
	}))
	return mux, nil
}

// maySubmitPDF 用途 仅对可能提交 PDF 的主审请求限制同时占用的审核槽位。
// 参数 r 为已验收文件清单的请求，in 为真实附件类别及身份。
// 返回值 存在独立主件 PDF 或尚未展开的备案包时为真。
func maySubmitPDF(r *http.Request, in Input) bool {
	for _, item := range in.Attachments {
		if item.Kind == "filing_package" {
			return true
		}
		if item.Kind == "supporting" || filingaudit.IsSupplementalMaterial(item.Kind) {
			continue
		}
		file := r.MultipartForm.File[item.ID][0]
		if strings.EqualFold(filepath.Ext(file.Filename), ".pdf") {
			return true
		}
	}
	return false
}

// authorized 用途 在读取平台材料或模型能力前验证身份和版本。
// 参数 w 传回版本及错误，r 包含服务凭据与期望版本，token 为本服务密钥。
// 返回值 请求通过两个门禁时为真。
func authorized(w http.ResponseWriter, r *http.Request, token string) bool {
	w.Header().Set("Cache-Control", "no-store")
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
		http.Error(w, "服务凭据无效", 401)
		return false
	}
	w.Header().Set("X-Reviewer-Revision", revision)
	if expected := r.Header.Get("X-Reviewer-Revision"); expected != "" && expected != revision {
		http.Error(w, "审核版本已变化，请重新读取路由", http.StatusConflict)
		return false
	}
	return true
}

// guardedHandler 用途 在读取任何原件前统一处理身份、版本、并发和上传边界。
// 参数 token 为服务凭据，slots 限制并发，handle 处理已授权且通过校验的清单。
// 返回值 可注册到审核或历史查询路由的处理器。
func guardedHandler(token string, slots chan struct{}, handle func(http.ResponseWriter, *http.Request, Input)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r, token) {
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "3")
			http.Error(w, "审核繁忙", 429)
			return
		}
		limitDuration := 10 * time.Minute
		if streamRequested(r) {
			limitDuration = 30*time.Minute + 45*time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), limitDuration)
		defer cancel()
		limit := int64(maxBytes + (1 << 20))
		if platformUpload(r) {
			// 仅容纳已验证备案 ZIP 的原件传输。清单另限普通文档，读取预算仍为 80 MiB。
			limit = v1.MaxPlatformPackageBytes + (1 << 20)
		}
		if r.URL.Path == v1.CorrectionPath {
			limit *= 2
		}
		if r.URL.Path == v1.AuditPath || r.URL.Path == v1.CorrectionPath {
			limit += v1.MaxPriorBytes
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, "材料表单无效或超过本次上传限额", 400)
			return
		}
		defer r.MultipartForm.RemoveAll()
		input, err := manifest(r)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		handle(w, r.WithContext(ctx), input)
	}
}

// platformUpload 用途 仅在已通过服务凭据校验的平台材料入口协商兼容格式。
// 参数 r 为宿主上传请求，审核入口还须明确请求事件流。
// 返回值 是否按平台版本读取旧工作簿和备案包，不能替代鉴权或外送许可。
func platformUpload(r *http.Request) bool {
	return r.Header.Get("X-Reviewer-Platform") == "v1" &&
		(streamRequested(r) || r.URL.Path == v1.CorrectionPath || r.URL.Path == v1.HistoryPath || r.URL.Path == v1.PreparePath)
}

// manifest 用途 严格校验附件身份、续审标识和授权范围，双轮复审再单独核对各版限额。
// 参数 r 为已通过服务认证的请求。
// 返回值 本次审核输入或可公开的参数错误。
func manifest(r *http.Request) (Input, error) {
	var in Input
	fields := r.MultipartForm.Value["manifest"]
	invalid := errors.New("请核对 manifest、等级、授权及附件清单")
	if len(fields) != 1 || len(fields[0]) > v1.MaxManifestBytes {
		return in, invalid
	}
	dec := json.NewDecoder(strings.NewReader(fields[0]))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Level < 0 || in.Level > 5 || in.AuthorizeImages && !in.AuthorizeText {
		return in, invalid
	}
	if in.AuthorizeOCR && !in.AuthorizePDF ||
		in.AuthorizePDF && (r.URL.Path != v1.AuditPath || in.VisualRecheck != nil) {
		return in, invalid
	}
	if !v1.ValidResumeKey(in.ResumeKey) {
		return in, invalid
	}
	if in.ReviewProfile != "" && in.ReviewProfile != v1.Comprehensive {
		return in, errors.New("审核策略仅支持 comprehensive 或省略")
	}
	fileCount := len(r.MultipartForm.File)
	copies := 1
	if r.URL.Path == v1.CorrectionPath {
		copies = 2
	}
	if (r.URL.Path == v1.AuditPath || r.URL.Path == v1.CorrectionPath) && len(r.MultipartForm.File["prior"]) != 0 {
		fileCount--
	}
	if in.Attachments == nil || len(in.Attachments) == 0 && !streamRequested(r) ||
		len(in.Attachments) > maxFiles*copies || fileCount != len(in.Attachments) {
		return in, invalid
	}
	seen := map[string]bool{"manifest": true, "prior": true}
	platform := platformUpload(r)
	var size, documents int64
	for _, item := range in.Attachments {
		files := r.MultipartForm.File[item.ID]
		if len(files) != 1 || seen[item.ID] || item.ID == "" || len(item.ID) > 128 || strings.ContainsAny(item.ID, "/\\\x00\r\n") {
			return in, invalid
		}
		seen[item.ID] = true
		file := files[0]
		size += file.Size
		if file.Size <= 0 || size > int64(copies)*v1.MaxPlatformPackageBytes || !platform && size > int64(copies)*maxBytes {
			return in, invalid
		}
		ext := strings.ToLower(filepath.Ext(file.Filename))
		switch item.Kind {
		case "filing_package":
			if ext != ".zip" {
				return in, invalid
			}
		case "supporting", "filing_form", "classification_report", filingpolicy.DirectDocumentKind, filingaudit.ExpertOpinion, filingaudit.AuthorizationLetter:
			documents += file.Size
			workbook := platform && ext == ".xlsx" && item.Kind != filingpolicy.DirectDocumentKind
			if documents > int64(copies)*maxBytes || file.Size > v1.MaxDocumentBytes ||
				(!workbook && ext != ".doc" && ext != ".docx" && ext != ".pdf") {
				return in, invalid
			}
		default:
			return in, invalid
		}
	}
	return in, nil
}

// auditReader 区分正文预读和经原件授权的审核证据提取。
type auditReader interface {
	Read(context.Context, material.Attachment, io.ReaderAt, *filingaudit.ModelClient, int, *int64) []filingaudit.Document
	ReadText(context.Context, material.Attachment, io.ReaderAt, int, *int64) []filingaudit.Document
}

// readFiles 用途 按主材料优先、同类清单顺序读取原件，附件名相同时仍保留各自的宿主标识。
// 参数 ctx 控制时限，r 提供文件，in 为清单，reader 执行解析，model 控制图像准备。
// 返回值 同一批材料和读取失败原因。
func readFiles(ctx context.Context, r *http.Request, in Input, reader auditReader, model *filingaudit.ModelClient) ([]filingaudit.Document, error) {
	var docs []filingaudit.Document
	budget := int64(maxBytes)
	if r.URL.Path == v1.AuditPath && in.VisualRecheck == nil && in.AuthorizePDF {
		ctx = material.WithPDFPermission(ctx, in.ResumeKey, in.AuthorizeOCR,
			in.AuthorizeText, in.AuthorizeImages)
	}
	if in.AuthorizeText && in.AuthorizeImages {
		ctx = filingaudit.WithTargetImageAuthorization(ctx)
	} else {
		model = nil
	}
	items := make([]material.Attachment, 0, len(in.Attachments))
	for _, item := range in.Attachments {
		file := r.MultipartForm.File[item.ID][0]
		items = append(items, material.Attachment{ID: item.ID, FileName: file.Filename, Kind: item.Kind, Size: file.Size})
	}
	material.SortForAudit(items)
	partial := platformUpload(r) && streamRequested(r)
	var omitted int
	var firstMissing material.Attachment
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, errors.New("材料读取中止")
		}
		if len(docs) >= maxFiles || budget <= 0 {
			if !partial {
				return nil, errors.New("展开后材料超过限制")
			}
			firstMissing, omitted = item, len(items)-i
			break
		}
		file := r.MultipartForm.File[item.ID][0]
		stream, err := file.Open()
		if err != nil {
			return nil, errors.New("附件读取失败")
		}
		var parts []filingaudit.Document
		func() {
			defer stream.Close()
			if r.URL.Path == v1.HistoryPath || r.URL.Path == v1.PreparePath || r.URL.Path == v1.CorrectionPath {
				parts = reader.ReadText(ctx, item, stream, maxFiles-len(docs), &budget)
			} else {
				parts = reader.Read(ctx, item, stream, model, maxFiles-len(docs), &budget)
			}
		}()
		if spare := maxFiles - len(docs); partial && len(parts) > spare {
			// 解包器为每个超额成员返回未读占位。合并这些占位，不再解析后续附件。
			omitted = len(parts) - spare + len(items) - i - 1
			firstMissing = item
			docs = append(docs, parts[:spare]...)
			break
		}
		docs = append(docs, parts...)
	}
	if omitted > 0 {
		// 附加的记录只有范围说明，不含新正文或待外发图片。
		return append(docs, filingaudit.Document{AttachmentID: firstMissing.ID, FileName: firstMissing.FileName,
			UnreadableReason: fmt.Sprintf("已达到本批 32 件或 80 MiB 读取上限，另有 %d 份附件或归档成员未读取", omitted),
		}), nil
	}
	if len(docs) == 0 && !streamRequested(r) || len(docs) > maxFiles {
		return nil, errors.New("未识别出可审材料或展开后超过限制")
	}
	return docs, nil
}

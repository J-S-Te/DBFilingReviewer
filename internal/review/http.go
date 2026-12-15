package review

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
	if len(strings.TrimSpace(token)) < 32 || reader == nil {
		return nil, errors.New("请提供至少 32 字符的服务密钥及材料处理器")
	}
	slots := make(chan struct{}, 2)
	resumes := newResumeCache()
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
	mux.HandleFunc("POST "+v1.AuditPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "服务凭据无效", 401)
			return
		}
		w.Header().Set("X-Reviewer-Revision", revision)
		if expected := r.Header.Get("X-Reviewer-Revision"); expected != "" && expected != revision {
			http.Error(w, "审核版本已变化，请重新读取路由", http.StatusConflict)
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
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(1<<20))
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, "请使用 multipart/form-data，材料总量不超过 80 MiB", 400)
			return
		}
		defer r.MultipartForm.RemoveAll()
		input, err := manifest(r)
		if err != nil {
			http.Error(w, err.Error(), 400)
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
		var receipts *auditReceipts
		if input.ResumeKey != "" {
			profile := "local"
			if input.AuthorizeText {
				profile = client.Profile()
			}
			scope, err := resumeScope(r, input, profile)
			if err != nil {
				http.Error(w, "附件摘要读取失败", http.StatusBadRequest)
				return
			}
			entry, status := resumes.acquire(input.ResumeKey, scope)
			if status != 0 {
				if status == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "3")
				}
				http.Error(w, "续审标识正在使用、审核范围变化或续审容量已满", status)
				return
			}
			defer resumes.release(entry)
			receipts = &entry.receipts
		}
		docs, err := readFiles(ctx, r, input, reader, client)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		result := audit(ctx, input, docs, client, receipts)
		if ctx.Err() != nil {
			http.Error(w, "审核已中止或超时", 504)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	})
	return mux, nil
}

// manifest 用途 严格校验附件身份、续审标识、授权范围和宿主提交的元数据。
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
	if !v1.ValidResumeKey(in.ResumeKey) {
		return in, invalid
	}
	if in.ReviewProfile != "" && in.ReviewProfile != v1.Comprehensive {
		return in, errors.New("审核策略仅支持 comprehensive 或省略")
	}
	if len(in.Attachments) == 0 || len(in.Attachments) > maxFiles || len(r.MultipartForm.File) != len(in.Attachments) {
		return in, invalid
	}
	seen := map[string]bool{}
	var size int64
	for _, item := range in.Attachments {
		files := r.MultipartForm.File[item.ID]
		if len(files) != 1 || seen[item.ID] || item.ID == "" || len(item.ID) > 128 || strings.ContainsAny(item.ID, "/\\\x00\r\n") {
			return in, invalid
		}
		seen[item.ID] = true
		file := files[0]
		size += file.Size
		if file.Size == 0 || size > maxBytes {
			return in, invalid
		}
		ext := strings.ToLower(filepath.Ext(file.Filename))
		switch item.Kind {
		case "filing_package":
			if ext != ".zip" {
				return in, invalid
			}
		case "filing_form", "classification_report", filingpolicy.DirectDocumentKind, filingaudit.ExpertOpinion, filingaudit.AuthorizationLetter:
			if file.Size > v1.MaxDocumentBytes || (ext != ".doc" && ext != ".docx" && ext != ".pdf") {
				return in, invalid
			}
		default:
			return in, invalid
		}
	}
	return in, nil
}

// readFiles 用途 按清单顺序读取原件，附件名相同时仍保留各自的宿主标识。
// 参数 ctx 控制时限，r 提供文件，in 为清单，reader 执行解析，model 控制图像准备。
// 返回值 同一批材料和读取失败原因。
func readFiles(ctx context.Context, r *http.Request, in Input, reader *material.Service, model *filingaudit.ModelClient) ([]filingaudit.Document, error) {
	var docs []filingaudit.Document
	budget := int64(maxBytes)
	if !in.AuthorizeImages {
		model = nil
	}
	for _, item := range in.Attachments {
		if len(docs) >= maxFiles || budget <= 0 {
			return nil, errors.New("展开后材料超过限制")
		}
		file := r.MultipartForm.File[item.ID][0]
		stream, err := file.Open()
		if err != nil {
			return nil, errors.New("附件读取失败")
		}
		meta := material.Attachment{ID: item.ID, FileName: file.Filename, Kind: item.Kind, Size: file.Size}
		parts := reader.Read(ctx, meta, stream, model, maxFiles-len(docs), &budget)
		stream.Close()
		docs = append(docs, parts...)
	}
	if len(docs) == 0 || len(docs) > maxFiles {
		return nil, errors.New("未识别出可审材料或展开后超过限制")
	}
	return docs, nil
}

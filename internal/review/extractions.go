package review

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/extraction"
)

const extractionMultipartMemory = 4 << 20

// extractionsHandler 用途 在共享并发门禁内读取单件明确原件，只返回只读取证结果。
// 参数 token 为平台服务凭据，slots 为共享处理槽。
// 返回值 仅接受 POST、服务令牌和 extraction.v1 表单；不调用模型、回执存储或审核流程。
func extractionsHandler(token string, slots chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r, token) {
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "3")
			http.Error(w, "审核繁忙", http.StatusTooManyRequests)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		r.Body = http.MaxBytesReader(w, r.Body, v1.MaxDocumentBytes+(1<<20))
		if err := r.ParseMultipartForm(extractionMultipartMemory); err != nil {
			http.Error(w, "取证表单无效或超过本次上传限额", http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if len(r.MultipartForm.Value) != 1 || len(r.MultipartForm.File) != 1 ||
			len(r.MultipartForm.Value["request"]) != 1 || len(r.MultipartForm.File["original"]) != 1 {
			http.Error(w, "取证仅接受 request 参数和一件 original 原件", http.StatusBadRequest)
			return
		}
		rawParams := r.MultipartForm.Value["request"][0]
		if len(rawParams) == 0 || len(rawParams) > v1.MaxExtractionParamsBytes {
			http.Error(w, "取证件参数为空或超过 16 KiB", http.StatusBadRequest)
			return
		}
		var request v1.ExtractionRequest
		decoder := json.NewDecoder(strings.NewReader(rawParams))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "取证件参数不是受支持的 extraction.v1 JSON", http.StatusBadRequest)
			return
		}
		if err := v1.ValidateExtractionRequest(request); err != nil {
			http.Error(w, "请核对取证协议版本、材料类别、格式范围和对象线索", http.StatusBadRequest)
			return
		}
		file := r.MultipartForm.File["original"][0]
		if file.Size <= 0 || file.Size > v1.MaxDocumentBytes {
			http.Error(w, "原件为空或超过 20 MiB", http.StatusBadRequest)
			return
		}
		if strings.ContainsAny(file.Filename, "\x00\r\n") ||
			!strings.EqualFold(filepath.Ext(file.Filename), ".docx") {
			http.Error(w, "首批只读取证仅接受 DOCX 扩展名", http.StatusBadRequest)
			return
		}
		mediaType := strings.ToLower(strings.TrimSpace(strings.Split(file.Header.Get("Content-Type"), ";")[0]))
		if mediaType != "" && mediaType != "application/octet-stream" &&
			mediaType != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" {
			http.Error(w, "原件媒体类型不是受支持的 DOCX", http.StatusBadRequest)
			return
		}
		stream, err := file.Open()
		if err != nil {
			http.Error(w, "原件读取失败", http.StatusBadRequest)
			return
		}
		data, readErr := io.ReadAll(io.LimitReader(stream, v1.MaxDocumentBytes+1))
		stream.Close()
		if readErr != nil || len(data) == 0 || len(data) > v1.MaxDocumentBytes {
			http.Error(w, "原件读取失败或超过 20 MiB", http.StatusBadRequest)
			return
		}
		if ctx.Err() != nil {
			http.Error(w, "取证已中止或超时", http.StatusGatewayTimeout)
			return
		}
		result := extraction.Extract(request, data)
		if ctx.Err() != nil {
			http.Error(w, "取证已中止或超时", http.StatusGatewayTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result); err != nil {
			http.Error(w, "取证结果写出失败", http.StatusInternalServerError)
		}
	}
}

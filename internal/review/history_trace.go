package review

import (
	"dbfilingreviewer/internal/filingaudit"
	"encoding/json"
	"io"
	"net/http"
)

// traceRestoreHandler 用途 只用已有脱敏记录复原旧协议的调用摘要，不触发新的模型请求。
// 参数 token 为审核服务凭据，slots 为与审核及预读共享的处理名额。
// 返回值 受身份和容量限制的历史详情处理器，不回显原始请求和响应。
func traceRestoreHandler(token string, slots chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r, token) {
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "审核繁忙", http.StatusTooManyRequests)
			return
		}
		var in struct {
			Trace   filingaudit.ModelCallTrace
			Content filingaudit.ModelCallContent
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "历史调用格式无效", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if !in.Trace.RestoreSemanticContent(&in.Content) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(in.Trace)
	}
}

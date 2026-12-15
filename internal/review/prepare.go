package review

import (
	"io"
	"net/http"

	"dbfilingreviewer/internal/material"
)

// prepareHandler 用途 提前完成主审可复用的本机正文提取、旧版 Word 转换及 PDF 坐标读取。
// 参数 token 为服务间凭据，reader 为本机原件处理器，slots 为共享的审核并发槽。
// 返回值 仅报告读取状态的处理器，不接收模型授权、业务上下文或续审回执。
func prepareHandler(token string, reader *material.Service, slots chan struct{}) http.HandlerFunc {
	return guardedHandler(token, slots, func(w http.ResponseWriter, r *http.Request, in Input) {
		if len(r.MultipartForm.Value) != 1 || in.AuthorizeText || in.AuthorizeImages ||
			in.Unit != nil || in.Directory != nil || in.Level != 0 || in.ReviewProfile != "" ||
			in.ResumeKey != "" || in.VisualRecheck != nil || in.Previous != nil {
			http.Error(w, "预读仅接受附件清单和原件", http.StatusBadRequest)
			return
		}
		// 无模型客户端，也不创建调用计量、审核结果或同案检查点。
		docs, err := readFiles(r.Context(), r, in, reader, nil)
		if r.Context().Err() != nil {
			http.Error(w, "预读已中止或超时", http.StatusGatewayTimeout)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, doc := range docs {
			if doc.UnreadableReason != "" || len(doc.Lines) == 0 {
				http.Error(w, "部分原件未能完成正文预读", http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"prepared":true}`)
	})
}

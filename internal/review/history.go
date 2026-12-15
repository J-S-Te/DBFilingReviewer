package review

import (
	"encoding/json"
	"net/http"

	"dbfilingreviewer/internal/creditcode"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/filingpolicy"
	"dbfilingreviewer/internal/material"
)

// historyHandler 用途 从一份已批准历史备案原件提取同单位的对象编号，禁止调用模型。
// 参数 token 为服务凭据，reader 为本地原件读取器，slots 为审核服务共享的并发槽。
// 返回值 仅返回去重对象编号与取证是否完整的处理器，不能核实的历史不计作完整。
func historyHandler(token string, reader *material.Service, slots chan struct{}) http.HandlerFunc {
	return guardedHandler(token, slots, func(w http.ResponseWriter, r *http.Request, in Input) {
		if !validHistoryRequest(r, in) {
			http.Error(w, "历史取证仅接受已绑定单位的信用代码和备案原件", http.StatusBadRequest)
			return
		}
		docs, err := readFiles(r.Context(), r, in, reader, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		numbers, verified := filingaudit.DirectoryHistoricalObjects(docs, in.Unit.Code)
		if r.Context().Err() != nil {
			http.Error(w, "历史取证已中止或超时", http.StatusGatewayTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			ApprovedObjects []string `json:"approvedObjects"`
			Verified        bool     `json:"verified"`
		}{numbers, verified})
	})
}

// validHistoryRequest 用途 限制历史取证的材料和授权，禁止携带续审或模型请求。
// 参数 r 为通过公共鉴权和清单校验的请求，in 为已验证的附件和单位信息。
// 返回值 仅包含单位与备案表来源时为真。
func validHistoryRequest(r *http.Request, in Input) bool {
	if in.Unit == nil || in.Unit.DirectoryUnbound || !creditcode.ValidCharacters(in.Unit.Code) || len(r.MultipartForm.Value) != 1 {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(r.MultipartForm.Value["manifest"][0]), &fields) != nil ||
		len(fields) != 2 || fields["unit"] == nil || fields["attachments"] == nil {
		return false
	}
	for _, item := range in.Attachments {
		switch item.Kind {
		case "filing_form", filingpolicy.DirectDocumentKind, filingpolicy.PackageKind:
		default:
			return false
		}
	}
	return true
}

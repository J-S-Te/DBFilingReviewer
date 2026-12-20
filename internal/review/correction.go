package review

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// correctionHandler 用途 受理受信平台限定的两轮原件，不开放图片或独立材料读取入口。
// 参数 token 是服务凭据，reader 读取原件，client 为可选文本模型，slots 是共享并发限制。
// 返回值 通过校验时给出逐项复审及原文差异，否则报告安全的输入或读取错误。
func correctionHandler(token string, reader *material.Service, client *filingaudit.ModelClient, slots chan struct{}) http.HandlerFunc {
	return guardedHandler(token, slots, func(w http.ResponseWriter, r *http.Request, in Input) {
		w.Header().Set("Cache-Control", "no-store")
		prior, ok := correctionInput(r, in)
		if !ok {
			http.Error(w, "请核对退回要求和前后两轮原件清单", 400)
			return
		}
		old, ok1 := correctionFiles(r, in, prior.BeforeIDs)
		current, ok2 := correctionFiles(r, in, prior.AfterIDs)
		if !ok1 || !ok2 {
			http.Error(w, "材料缺失、重复或超出单轮限额", 400)
			return
		}
		ctx := r.Context()
		before, err := readFiles(ctx, r, old, reader, nil)
		if err != nil {
			http.Error(w, "上轮材料读取失败", 400)
			return
		}
		after, err := readFiles(ctx, r, current, reader, nil)
		if err != nil {
			http.Error(w, "本轮材料读取失败", 400)
			return
		}
		report := compareRounds(ctx, client, in, prior, before, after)
		if ctx.Err() != nil {
			http.Error(w, "复审中止或超时", 504)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(report)
	})
}

// correctionInput 用途 只允许明确列入两版集合的文件，并严格限制退回意见和历史记录。
// 参数 r 为已鉴权的表单，in 为公共清单。
// 返回值 补正上下文以及是否符合协议；不接受图片授权、模型配置或旧审核续审标识。
func correctionInput(r *http.Request, in Input) (filingaudit.CorrectionRequest, bool) {
	var input filingaudit.CorrectionRequest
	if in.AuthorizeImages || in.ResumeKey != "" || in.VisualRecheck != nil || in.Previous != nil || in.Directory != nil ||
		len(r.MultipartForm.Value) != 1 || len(r.MultipartForm.File["prior"]) != 1 {
		return input, false
	}
	reader, err := openPrior(r)
	if err != nil {
		return input, false
	}
	defer reader.Close()
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || len(input.Requirements) == 0 || len(input.Requirements) > 20 ||
		len(input.PriorIssues) > 2000 || (!input.PreviousReviewed && len(input.PriorIssues) > 0) {
		return input, false
	}
	for _, item := range input.Requirements {
		if strings.TrimSpace(item.Target) == "" || strings.TrimSpace(item.Requirement) == "" || utf8.RuneCountInString(item.Target) > 80 ||
			utf8.RuneCountInString(item.Requirement) > 1000 || strings.ContainsRune(item.Target+item.Requirement, 0) {
			return input, false
		}
	}
	seen := map[string]bool{}
	for _, id := range input.BeforeIDs {
		seen[id] = true
	}
	for _, id := range input.AfterIDs {
		seen[id] = true
	}
	for _, a := range in.Attachments {
		if !seen[a.ID] {
			return input, false
		}
	}
	return input, true
}

// correctionFiles 用途 同一附件可被两轮沿用，每轮仍受原审核的数量和总字节限制。
// 参数 r 为表单，in 是去重后的文件清单，ids 是某一轮的实际附件标识。
// 返回值 独立读取清单及其是否完整合法。
func correctionFiles(r *http.Request, in Input, ids []string) (Input, bool) {
	var result Input
	if len(ids) == 0 || len(ids) > maxFiles {
		return result, false
	}
	selected := map[string]bool{}
	for _, id := range ids {
		selected[id] = true
	}
	var total, documents int64
	for _, file := range in.Attachments {
		if !selected[file.ID] {
			continue
		}
		result.Attachments = append(result.Attachments, file)
		size := r.MultipartForm.File[file.ID][0].Size
		total += size
		if file.Kind != "filing_package" {
			documents += size
		}
	}
	return result, len(result.Attachments) == len(ids) && documents <= maxBytes && total <= v1.MaxPlatformPackageBytes
}

// compareRounds 用途 按原件对照退回事项，使用同一规则版本复算当地可核验的问题。
// 参数 ctx 为限时任务，client 为平台配置的模型，in 为授权清单，prior 保存正式退回和已审问题。
// 参数 before、after 分别为两轮单独解析的文档，避免同名附件串案。
// 返回值 仅包含可展示的证据、结论和调用计数，不把未核验项当作通过。
func compareRounds(ctx context.Context, client *filingaudit.ModelClient, in Input, prior filingaudit.CorrectionRequest, before, after []filingaudit.Document) filingaudit.CorrectionReport {
	rows, gaps := filingaudit.AlignCorrectionDocuments(before, after)
	local := Input{Unit: in.Unit, Level: in.Level}
	current := Audit(ctx, local, after, nil)
	old := prior.PriorIssues
	if !prior.PreviousReviewed {
		old = Audit(ctx, local, before, nil).Issues
	}
	var metrics Output
	if !in.AuthorizeText {
		client = nil
	}
	if client != nil {
		ctx = observe(ctx, client.ModelBatchLimits(), &metrics, nil, nil)
	} else if in.AuthorizeText {
		gaps = append(gaps, "文本模型未启用，仅完成本地核对。")
	}
	items, mode, warnings := filingaudit.ReviewCorrectionRequirements(ctx, client, prior.Requirements, rows)
	findings, extra := filingaudit.ReviewCorrectionFindings(ctx, client, rows, old, current.Issues, current.Coverage, items)
	warnings = append(warnings, extra...)
	if len(extra) > 0 && mode == "ai" {
		mode = "partial"
	}
	if in.AuthorizeText && mode == "local" {
		mode = "partial"
		warnings = append(warnings, "补正要求未取得可核验的模型回执。")
	}
	report := filingaudit.CorrectionReport{Mode: mode, Items: items, Warnings: append(gaps, warnings...), Calls: metrics.Calls, Tokens: metrics.PromptTokens + metrics.CompletionTokens}
	report.Items = append(report.Items, findings...)
	for _, row := range rows {
		if row.Change != "unchanged" {
			report.Changes = append(report.Changes, row)
		}
	}
	return report
}

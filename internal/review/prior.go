package review

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
)

// priorReview 只允许受信宿主提交已发布的历史快照，模型窗口和使用量由服务端独立管理。
type priorReview struct {
	IndustryType string                `json:"industryType,omitempty"`
	Checks       []filingaudit.Result  `json:"checks"`
	Issues       []filingaudit.Issue   `json:"issues"`
	Coverage     *filingaudit.Coverage `json:"coverage"`
}

// readPrior 用途 校验历史快照边界及单图补审的授权、附件和历史缺口。
// 参数 r 包含一份可选的 prior 表单或文件，in 是通过授权边界校验的清单。
// 返回值 可供本次使用的历史结果，没有历史时为空，非法历史及补审范围返回错误。
func readPrior(r *http.Request, in Input) (*priorReview, error) {
	values, files := r.MultipartForm.Value["prior"], r.MultipartForm.File["prior"]
	if len(values)+len(files) == 0 && in.VisualRecheck == nil {
		return nil, nil
	}
	invalid := errors.New("历史审核回执缺失、重复、格式错误或超过 32 MiB")
	source, err := openPrior(r)
	if err != nil {
		return nil, invalid
	}
	defer source.Close()
	var prior priorReview
	dec := json.NewDecoder(source)
	dec.DisallowUnknownFields()
	if dec.Decode(&prior) != nil || dec.Decode(new(any)) != io.EOF || prior.Coverage == nil {
		return nil, invalid
	}
	if in.VisualRecheck != nil && !prior.permitsRecheck(in) {
		return nil, errors.New("补审需要同版标识、文本及图像授权、对应原件和已登记的拓扑图缺口")
	}
	return &prior, nil
}

// permitsRecheck 用途 限制单图补审只能申请历史回执确实记载的待核位置。
// 参数 in 为经身份认证的审核清单及本次请求授权。
// 返回值 已取得所需授权且待核目标属于上传清单和原批次时为真。
func (p *priorReview) permitsRecheck(in Input) bool {
	target := filingaudit.VisualRecheckTarget(*in.VisualRecheck)
	return in.ResumeKey != "" && in.AuthorizeText && in.AuthorizeImages &&
		len(target.FileName) <= 2048 && len(target.Location) <= 2048 && len(target.ScopeID) <= 128 &&
		slices.ContainsFunc(in.Attachments, func(a v1.Attachment) bool { return a.ID == target.AttachmentID }) &&
		slices.ContainsFunc(p.Checks, func(c filingaudit.Result) bool { return c.RuleID == "assets" }) &&
		slices.ContainsFunc(p.Coverage.Gaps, target.MatchesGap)
}

// visualModel 不暴露整批审核入口，补审失败时不得自动改为重审全案。
type visualModel interface {
	Timeout() time.Duration
	ModelBatchLimits() filingaudit.ModelBatchLimits
	RecheckVisualGap(context.Context, []filingaudit.Document, filingaudit.Unit,
		filingaudit.VisualRecheckTarget, string, filingaudit.ReviewCheckpoints) (filingaudit.VisualRecheckResult, error)
}

// recheck 用途 仅外送当前原件复核通过的唯一目标图，失败时保留全案原结论和缺口。
// 参数 ctx 控制取消，in 指定目标和补审标识，docs 为本轮重新解析的原件。
// 参数 client 为启用图像的模型，receipts 持久化回执，events 为可选进度流。
// 返回值 按本次实际调用计量的合并快照，读图和图文比对分别记录完成情况。
func (p *priorReview) recheck(ctx context.Context, in Input, docs []filingaudit.Document,
	client visualModel, receipts *auditReceipts, events *auditStream,
) Output {
	out := Output{
		Mode: "partial", IndustryType: p.IndustryType, Checks: p.Checks, Issues: p.Issues,
		Coverage: p.Coverage, Comprehensive: p.Coverage.Comprehensive,
	}
	target := filingaudit.VisualRecheckTarget(*in.VisualRecheck)
	// 未核准或未取得图像观察时也要按旧回执的实际缺口提示风险。
	defer func() {
		if !out.VisualResolved {
			out.Coverage.RefreshExecutiveSummary()
		}
	}()
	if !filingaudit.HasApprovedVisualRecheckTarget(docs, target) {
		return out
	}
	if err := events.progress(filingaudit.ObservingImages, nil, 1); err != nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, min(4*time.Minute, 2*client.Timeout()))
	defer cancel()
	ctx = observe(ctx, client.ModelBatchLimits(), &out, events, receipts)
	observation, err := client.RecheckVisualGap(ctx, docs, reviewUnit(in), target, in.ResumeKey, receipts)
	out.Issues, out.VisualResolved = filingaudit.ApplyVisualRecheck(out.Checks, out.Coverage, out.Issues, target, observation, docs...)
	if out.VisualResolved {
		out.VisualCompared = err == nil && observation.Compared
		if out.VisualCompared {
			out.Mode = "model"
		}
	}
	return out
}

// carryForwardQualityDefects 用途 按审批卡原件身份去重并结转上次同版审核未复现的文字缺陷。
// 参数 current 为本轮文字质量结果，previous 为宿主校验同版后的历史质量回执。
// 返回值 无，已审完的窗口或只有泛化定位的旧意见只进入待复核。
func carryForwardQualityDefects(current, previous *filingaudit.QualityReview) {
	if current == nil || previous == nil {
		return
	}
	seen := make(map[string]bool, len(current.Findings))
	for _, finding := range current.Findings {
		seen[finding.ConclusionID()] = true
	}
	for _, finding := range previous.Findings {
		if finding.Severity != "defect" {
			continue
		}
		id := finding.ConclusionID()
		if seen[id] {
			continue
		}
		seen[id] = true
		finding.CarriedOver = true
		if current.Status == "complete" || weakCarriedQualityEvidence(finding) {
			finding.Severity = "review"
			finding.Message = "历史审核发现本次未复现，待复查：" + finding.Message
		}
		current.Findings = append(current.Findings, finding)
	}
}

// weakCarriedQualityEvidence 用途 避免把缺少准确定位的旧提示再次判为明确缺陷。
// 参数 finding 为上次已发布的质量问题。
// 返回值 缺少原件证据或仅保留泛化候选位置时为真。
func weakCarriedQualityEvidence(finding filingaudit.QualityFinding) bool {
	return len(finding.Evidence) == 0 || strings.Contains(finding.Message, "无法确认引用位置") ||
		strings.Contains(finding.Message, "已定位原件候选位置") ||
		strings.Contains(finding.Message, "无法确认字段对应关系")
}

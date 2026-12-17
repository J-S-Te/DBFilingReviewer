package review

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
)

type visualReceiptProbe struct {
	filingaudit.ModelClient
	called int
}

// Timeout 用途 为合成单图核验提供有界时限。
// 参数 无。
// 返回值 一秒钟的本地调用上限。
func (p *visualReceiptProbe) Timeout() time.Duration { return time.Second }

// RecheckVisualGap 用途 只接收已与原件双重匹配的单图，模拟读图成功但图文证据不足。
// 参数 ctx 为授权上下文，docs 为原件，unit 为名录，target 为唯一选图，key 为续审键，store 为回执。
// 返回值 本轮图像观察或授权异常，不执行真实外送。
func (p *visualReceiptProbe) RecheckVisualGap(ctx context.Context, docs []filingaudit.Document, unit filingaudit.Unit,
	target filingaudit.VisualRecheckTarget, key string, store filingaudit.ReviewCheckpoints,
) (filingaudit.VisualRecheckResult, error) {
	p.called++
	if !filingaudit.TargetImagesAuthorized(ctx) || store == nil || key == "" || !filingaudit.HasApprovedVisualRecheckTarget(docs, target) {
		return filingaudit.VisualRecheckResult{}, filingaudit.ErrVisualRecheckUnavailable
	}
	return filingaudit.VisualRecheckResult{Observation: filingaudit.Evidence{
		AttachmentID: target.AttachmentID, FileName: target.FileName, ScopeID: target.ScopeID,
		Location: target.Location, Kind: "image", VisualRegionID: "region-a", Quote: "合成区域",
	}}, nil
}

// TestVisualRecheckWire 用途 文件段回传旧回执，复核原件和单图授权，只关闭命中的一个缺口。
// 参数 t 为摄取合成附件和回执的本地测试上下文。
// 返回值 无，错位、无授权仍可发送，或误删另一缺口和上一批缺陷时失败。
func TestVisualRecheckWire(t *testing.T) {
	const loc = "第 2 段 · 内嵌图像 image.png · assets 图像区域 (0,0 240×160)"
	target := &v1.VisualRecheckTarget{AttachmentID: "r", FileName: "报告.docx", Location: loc}
	in := Input{VisualRecheck: target, AuthorizeText: true, AuthorizeImages: true, ResumeKey: strings.Repeat("k", 32),
		Attachments: []v1.Attachment{{ID: "r", Kind: "classification_report"}}}
	previous := priorReview{Checks: []filingaudit.Result{{RuleID: "assets", Status: "manual"}},
		Issues: []filingaudit.Issue{{ID: "old", Status: "confirmed"}},
		Coverage: &filingaudit.Coverage{Status: "partial", Gaps: []filingaudit.CoverageGap{
			{AttachmentID: "r", FileName: "报告.docx", Location: loc, VisualRecheck: "topology", Reason: "该处批准的图像区域缺少可复核的结论"},
			{AttachmentID: "r", Location: "第 3 段", Reason: "另一处需核验"},
		}},
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	manifestField, err := form.CreateFormField("manifest")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(manifestField).Encode(in); err != nil {
		t.Fatal(err)
	}
	file, err := form.CreateFormFile("r", "报告.docx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, "合成原件占位，仅校验上传边界"); err != nil {
		t.Fatal(err)
	}
	priorPart, err := form.CreateFormFile("prior", "prior.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(priorPart).Encode(previous); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", v1.AuditPath, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	if err = req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	in, err = manifest(req)
	if err != nil {
		t.Fatal(err)
	}
	prior, err := readPrior(req, in)
	if err != nil {
		t.Fatal(err)
	}
	bad := in
	bad.AuthorizeImages = false
	if _, err = readPrior(req, bad); err == nil {
		t.Fatal("缺少图像授权")
	}
	bad = in
	bad.VisualRecheck = &v1.VisualRecheckTarget{AttachmentID: "r", FileName: "报告.docx", Location: loc + "2"}
	if _, err = readPrior(req, bad); err == nil {
		t.Fatal("历史回执与目标不符")
	}
	probe := &visualReceiptProbe{}
	docs := []filingaudit.Document{{AttachmentID: "r", FileName: "报告.docx", Kind: "classification_report",
		Images: []filingaudit.Image{{RuleID: "assets", Topology: true, Location: loc, Data: []byte("图像测试")}},
	}}
	ctx := filingaudit.WithTargetImageAuthorization(t.Context())
	receipts := &auditReceipts{}
	out := prior.recheck(ctx, in, docs, probe, receipts, nil)
	if probe.called != 0 || out.VisualResolved || len(out.Coverage.Gaps) != 2 {
		t.Fatal("未重新核准的原件仍发出单图请求")
	}
	if summary := out.Coverage.ExecutiveSummary; summary == nil || summary.RiskLevel != "medium_risk" {
		t.Fatal("未核准单图的历史回包仍有技术缺口，应提供待复核摘要")
	}
	docs[0].Images[0].Approved = true
	out = prior.recheck(ctx, in, docs, probe, receipts, nil)
	if probe.called != 1 || !out.VisualResolved || out.VisualCompared || out.Mode != "partial" ||
		len(out.Coverage.Gaps) != 1 || out.Coverage.Gaps[0].Location != "第 3 段" ||
		len(out.Issues) < 2 || out.Issues[0].ID != "old" {
		t.Fatal("没有保留原批次无关缺口、缺陷和新的图文比对缺口")
	}
}

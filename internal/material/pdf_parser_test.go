package material

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
	"dbfilingreviewer/internal/filingaudit"
)

type pdfProbe struct {
	requests []dbfpclient.Input
	err      error
	ocrErr   error
	noOCRErr error
	rejected bool
}

// Profile 用途 标识隔离测试中的解析服务。
// 参数 无。
// 返回值 固定的测试身份。
func (*pdfProbe) Profile() string { return "synthetic" }

// Parse 用途 记录实际送审件数并模拟已验源的回包。
// 参数 ctx 为读取上下文，in 为授权，src 和 size 是待解析原件及大小。
// 返回值 合成回执或测试预设错误。
func (p *pdfProbe) Parse(ctx context.Context, in dbfpclient.Input, src io.ReaderAt, size int64) (dbfpclient.Result, error) {
	p.requests = append(p.requests, in)
	if p.err != nil {
		return dbfpclient.Result{}, p.err
	}
	if in.AllowOCR && p.ocrErr != nil {
		return dbfpclient.Result{}, p.ocrErr
	}
	if !in.AllowOCR && p.noOCRErr != nil {
		return dbfpclient.Result{}, p.noOCRErr
	}
	if p.rejected {
		return dbfpclient.Result{Job: "job-1", Rejected: true, Page: 1, Quote: "复选框标记为 0"}, nil
	}
	name := "form"
	if in.KindHint == directAuditReport {
		name = "report"
	}
	data, err := os.ReadFile("../dbfpclient/testdata/" + name + ".json")
	if err != nil {
		return dbfpclient.Result{}, err
	}
	doc := new(dbfpclient.Document)
	if err = json.Unmarshal(data, doc); err != nil {
		return dbfpclient.Result{}, err
	}
	return dbfpclient.Result{Document: doc, Raw: data, Job: "job-1"}, ctx.Err()
}

// TestPDFOCRFallback 用途 验证解析服务拒绝 OCR 请求时自动关闭 OCR 重试，降级不污染正常快照。
// 参数 t 为使用合成文件和无网络替身的测试上下文。
// 返回值 无，未降级、未记录缺口或授权隔离不符时失败。
func TestPDFOCRFallback(t *testing.T) {
	data := []byte(filingPackagePDF)
	item := Attachment{"f", "备案表.pdf", directAuditForm, int64(len(data))}
	p := &pdfProbe{ocrErr: dbfpclient.HTTPError{Status: http.StatusUnprocessableEntity}}
	reader := &Service{}
	reader.SetPDFParser(p)
	ctx := WithPDFPermission(t.Context(), "k", true, false, false)
	budget := int64(maxAuditInputBytes)
	read := func(ctx context.Context) []filingaudit.Document {
		budget = maxAuditInputBytes
		return reader.Read(ctx, item, bytes.NewReader(data), nil, 32, &budget)
	}
	docs := read(ctx)
	if len(docs) != 1 || docs[0].ParsedPDF == nil || docs[0].UnreadableReason != "" {
		t.Fatal("OCR 不可用时未完成降级解析")
	}
	if len(docs[0].ParseGaps) != 1 || docs[0].ParseGaps[0].Reason == "" {
		t.Fatal("降级解析未记录覆盖缺口")
	}
	if len(p.requests) != 2 || !p.requests[0].AllowOCR || p.requests[1].AllowOCR {
		t.Fatalf("未关闭 OCR 重试：%+v", p.requests)
	}
	// 再次审核仍先尝试 OCR，失败后复用按关闭 OCR 授权保存的解析快照。
	docs = read(ctx)
	if len(p.requests) != 3 || !p.requests[2].AllowOCR || len(docs[0].ParseGaps) != 1 {
		t.Fatalf("降级快照复用错误：%+v", p.requests)
	}
	// 用户原本就未授权 OCR 时复用同一无 OCR 回执，不得误报 OCR 不可用。
	other := WithPDFPermission(t.Context(), "m", false, false, false)
	docs = read(other)
	if len(p.requests) != 3 || len(docs[0].ParseGaps) != 0 || docs[0].ParsedPDF == nil {
		t.Fatal("未授权 OCR 的快照被污染")
	}
}

// TestPDFOCRFallbackFailure 用途 核对降级仍失败时保留受控错误且不无限重试。
// 参数 t 为合成解析服务测试上下文。
// 返回值 无，未限制重试次数或泄露服务原文时失败。
func TestPDFOCRFallbackFailure(t *testing.T) {
	data := []byte(filingPackagePDF)
	item := Attachment{"f", "备案表.pdf", directAuditForm, int64(len(data))}
	status := dbfpclient.HTTPError{Status: http.StatusUnprocessableEntity}
	p := &pdfProbe{ocrErr: status, noOCRErr: status}
	reader := &Service{}
	reader.SetPDFParser(p)
	ctx := WithPDFPermission(t.Context(), "", true, false, false)
	budget := int64(maxAuditInputBytes)
	docs := reader.Read(ctx, item, bytes.NewReader(data), nil, 32, &budget)
	if len(p.requests) != 2 || !p.requests[0].AllowOCR || p.requests[1].AllowOCR {
		t.Fatalf("降级重试次数错误：%+v", p.requests)
	}
	if len(docs) != 1 || !strings.Contains(docs[0].UnreadableReason, "HTTP 422") || len(docs[0].Lines) != 0 {
		t.Fatalf("降级失败未保留受控错误：%q", docs[0].UnreadableReason)
	}
}

// TestPDFNoFallbackWithoutOCR 用途 验证未授权 OCR 或材料驳回时不触发 OCR 降级。
// 参数 t 为合成解析服务测试上下文。
// 返回值 无，额外外发请求或误用降级流程时失败。
func TestPDFNoFallbackWithoutOCR(t *testing.T) {
	data := []byte(filingPackagePDF)
	item := Attachment{"f", "备案表.pdf", directAuditForm, int64(len(data))}
	ctx := WithPDFPermission(t.Context(), "", false, false, false)
	budget := int64(maxAuditInputBytes)
	p := &pdfProbe{ocrErr: dbfpclient.HTTPError{Status: http.StatusUnprocessableEntity}}
	reader := &Service{}
	reader.SetPDFParser(p)
	docs := reader.Read(ctx, item, bytes.NewReader(data), nil, 32, &budget)
	if len(p.requests) != 1 || p.requests[0].AllowOCR || len(docs[0].ParseGaps) != 0 {
		t.Fatal("未授权 OCR 仍触发降级")
	}
	rejected := &pdfProbe{rejected: true}
	reader.SetPDFParser(rejected)
	ctx = WithPDFPermission(t.Context(), "", true, false, false)
	budget = maxAuditInputBytes
	docs = reader.Read(ctx, item, bytes.NewReader(data), nil, 32, &budget)
	if len(rejected.requests) != 1 || len(docs) != 1 || docs[0].UnreadableReason == "" {
		t.Fatal("材料驳回被错误重试或未保留驳回说明")
	}
}

// TestPDFArchiveScope 用途 验证安全展开后仅主件出站、归档身份稳定，且同一内容与授权的
// 解析快照可跨续审范围复用，不同授权仍须重新提交。
// 参数 t 为使用合成文件和无网络替身的测试上下文。
// 返回值 无，成员身份、授权或复用不符时失败。
func TestPDFArchiveScope(t *testing.T) {
	data := buildFilingPackage(t, filingPackageFixtureMember{"备案表.pdf", filingPackagePDF},
		filingPackageFixtureMember{"定级报告.pdf", filingPackagePDF}, filingPackageFixtureMember{"专家意见表.pdf", filingPackagePDF})
	item := Attachment{"package", "材料.zip", "filing_package", int64(len(data))}
	p := new(pdfProbe)
	reader := &Service{}
	reader.SetPDFParser(p)
	read := func(ctx context.Context) {
		budget := int64(maxAuditInputBytes)
		docs := reader.Read(ctx, item, bytes.NewReader(data), nil, 32, &budget)
		if len(docs) < 2 || docs[0].ParsedPDF == nil || docs[1].ParsedPDF == nil {
			t.Fatal("主件没有结构化证据")
		}
	}
	ctx := WithPDFPermission(t.Context(), "a", true, false, false)
	read(ctx)
	read(ctx)
	if len(p.requests) != 2 || p.requests[0].MemberID == "" || p.requests[0].MemberID == p.requests[1].MemberID {
		t.Fatalf("成员或重放错误 %+v", p.requests)
	}
	for _, in := range p.requests {
		if in.AttachmentID != item.ID || !in.AllowOCR || in.AllowText || in.AllowVisual {
			t.Fatalf("授权错误 %+v", in)
		}
	}
	read(WithPDFPermission(t.Context(), "b", true, false, false))
	read(WithPDFPermission(t.Context(), "b", false, false, false))
	if len(p.requests) != 4 {
		t.Fatalf("同内容同授权应复用解析快照、不同授权须重新提交，实际请求 %d 次", len(p.requests))
	}
	if p.requests[2].MemberID != p.requests[0].MemberID || p.requests[2].AllowOCR || p.requests[3].AllowOCR {
		t.Fatal("不同授权不应复用解析快照，同一成员的解析标识应保持稳定")
	}
	before := len(p.requests)
	read(WithPDFPermission(t.Context(), "", true, false, false))
	if len(p.requests) != before+2 {
		t.Fatalf("未申请续审复用时不应使用解析快照：%d -> %d", before, len(p.requests))
	}
}

// TestPDFNoUnapprovedSubmission 用途 核对预读、无授权和失败的材料边界。
// 参数 t 为仅使用合成 PDF 的测试上下文。
// 返回值 无，非正式审核出站或远程错误原文外泄时失败。
func TestPDFNoUnapprovedSubmission(t *testing.T) {
	p := &pdfProbe{err: errors.New("sensitive")}
	reader := &Service{}
	reader.SetPDFParser(p)
	data := []byte(filingPackagePDF)
	item := Attachment{"f", "备案表.pdf", directAuditForm, int64(len(data))}
	budget := int64(maxAuditInputBytes)
	ctx := WithPDFPermission(t.Context(), "k", false, false, false)
	reader.ReadText(ctx, item, bytes.NewReader(data), 32, &budget)
	reader.Read(t.Context(), item, bytes.NewReader(data), nil, 32, &budget)
	if len(p.requests) != 0 {
		t.Fatal("未授权外发")
	}
	for range 2 {
		docs := reader.Read(ctx, item, bytes.NewReader(data), nil, 32, &budget)
		if len(docs) != 1 || docs[0].UnreadableReason == "" || docs[0].UnreadableReason == "sensitive" || len(docs[0].Lines) != 0 {
			t.Fatal("异常后错误降级")
		}
	}
	if len(p.requests) != 2 {
		t.Fatal("失败被缓存或重复发送")
	}
}

// TestPDFCombinedScopes 用途 核对一件合订 PDF 分成独立审核范围后表单行与证据仍对应原件。
// 参数 t 为合成回执测试环境。
// 返回值 无，跨界投影、丢页或未重建行号时失败。
func TestPDFCombinedScopes(t *testing.T) {
	d := &dbfpclient.Document{Coverage: "OPEN",
		Scopes: []dbfpclient.Scope{{ID: "r", Code: "R01"}, {ID: "f", Code: "F3"}},
		Pages:  []dbfpclient.Page{{Page: 1, Blocks: []string{"r1", "r2", "f1", "f2"}}},
		Blocks: []dbfpclient.Block{
			{ID: "r1", Scope: "r", Type: "TEXT", Use: "CONTENT", Text: "责任主体"},
			{ID: "r2", Scope: "r", Type: "TEXT", Use: "CONTENT", Text: "合成单位"},
			{ID: "f1", Scope: "f", Type: "CELL", Use: "CONTENT", Text: "定级时间", Cell: &dbfpclient.Cell{Table: "t", Row: 1, Column: 1}},
			{ID: "f2", Scope: "f", Type: "CELL", Use: "CONTENT", Text: "2025年11月4日", Cell: &dbfpclient.Cell{Table: "t", Row: 1, Column: 2}},
		}}
	doc := filingaudit.ProjectPDF(filingaudit.Document{AttachmentID: "m", FileName: "合订.pdf", Kind: "filing_document"}, d)
	docs := routeParsedPDF(doc, 2)
	if len(docs) != 2 || docs[0].ScopeID != directAuditReport || docs[1].ScopeID != directAuditForm || len(docs[0].Lines) != 2 || len(docs[1].Lines) != 2 {
		t.Fatal("合订材料边界错误")
	}
	first := docs[1].Lines[0]
	if first.PDFAnchor.Page != 1 || first.PDFBlockID != "f1" || first.FormRow == nil || first.FormRow.Cells[1].Line != 1 {
		t.Fatal("分割后行号未指向范围内原文")
	}
}

// TestPDFUnusableContent 用途 区分没有正文的有效解析与技术失败，拦截仅伪装扩展名的附件。
// 参数 t 为本地合成原件环境。
// 返回值 无，无文字 PDF 进入字段审核或文件损坏仍外发时失败。
func TestPDFUnusableContent(t *testing.T) {
	data, err := os.ReadFile("../dbfpclient/testdata/document.json")
	if err != nil {
		t.Fatal(err)
	}
	parsed := new(dbfpclient.Document)
	if err = json.Unmarshal(data, parsed); err != nil {
		t.Fatal(err)
	}
	base := filingaudit.Document{Kind: "filing_document", FileName: "表.pdf", AttachmentID: "id",
		PDFReceipt: &dbfpclient.Result{Document: parsed, Job: "job-123"}}
	docs := routeParsedPDF(filingaudit.ProjectPDF(base, parsed), 2)
	if !docs[0].StoppedPDF() {
		t.Error("无确定正文仍进入审核")
	}
	var coverage filingaudit.Coverage
	coverage.RecordPDFStops(docs)
	if len(coverage.PDFParses) != 1 || coverage.PDFParses[0].Status != "parsed" || len(coverage.Gaps) == 0 {
		t.Error("未识别正文应保留解析作业及缺口")
	}
	reader := &Service{}
	p := new(pdfProbe)
	reader.SetPDFParser(p)
	ctx := WithPDFPermission(t.Context(), "", false, false, false)
	budget := int64(maxAuditInputBytes)
	damaged := []byte("%PDF-1.7\ntruncated")
	item := Attachment{ID: "m", Kind: directAuditForm, FileName: "f.pdf", Size: int64(len(damaged))}
	reader.Read(ctx, item, bytes.NewReader(damaged), nil, 32, &budget)
	if len(p.requests) != 0 {
		t.Error("截断 PDF 外发")
	}
}

// TestPDFTechnicalFailures 用途 核实不同 HTTP 异常的排障提示和降级失败的真实状态。
// 参数 t 为无外部请求的读取测试上下文。
// 返回值 无，错误分类不明或泄露未核实的材料原因时失败。
func TestPDFTechnicalFailures(t *testing.T) {
	for code, want := range map[int]string{400: "格式", 403: "授权", 413: "大小", 429: "限流", 504: "超时"} {
		if reason := pdfFailure(dbfpclient.HTTPError{Status: code}); !strings.Contains(reason, want) {
			t.Errorf("HTTP %d 未指出排障方向 %s", code, reason)
		}
	}
	data := []byte(filingPackagePDF)
	item := Attachment{"f", "测试.pdf", directAuditForm, int64(len(data))}
	p := &pdfProbe{ocrErr: dbfpclient.HTTPError{Status: 422}, noOCRErr: dbfpclient.HTTPError{Status: 403}}
	reader := &Service{}
	reader.SetPDFParser(p)
	budget := int64(maxAuditInputBytes)
	ctx := WithPDFPermission(t.Context(), "", true, false, false)
	docs := reader.Read(ctx, item, bytes.NewReader(data), nil, 32, &budget)
	reason := docs[0].UnreadableReason
	if !strings.Contains(reason, "HTTP 422") || !strings.Contains(reason, "HTTP 403") || strings.Contains(reason, "重新导出") {
		t.Errorf("二次错误丢失或分类错误 %s", reason)
	}
}

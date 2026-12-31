package filingaudit

import (
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

// TestPDFParseStatusCountsVisualTasks 用途 验证 PDF 回执公开的视觉任务计数和覆盖页数。
// 参数 t 为当前测试上下文。
// 返回值 无，统计只计 VLM 任务或按物理页去重错误时失败。
func TestPDFParseStatusCountsVisualTasks(t *testing.T) {
	doc := Document{
		Kind: "filing_form", AttachmentID: "pdf", FileName: "form.pdf",
		PDFReceipt: &dbfpclient.Result{Job: "job-1"},
		ParsedPDF: &dbfpclient.Document{
			Coverage: "CLOSED", Version: "1.2.0",
			Pages: []dbfpclient.Page{{Page: 1, Coverage: "CLOSED"}, {Page: 2, Coverage: "CLOSED"}, {Page: 3, Coverage: "CLOSED"}},
			Scopes: []dbfpclient.Scope{{ID: "scope", Code: "F1", Coverage: "CLOSED"}},
			Tasks: []dbfpclient.Task{
				{ID: "ocr", Kind: "OCR", State: "SUCCEEDED", Pages: []int{1, 2, 3}},
				{ID: "vision1", Kind: "VLM", State: "SUCCEEDED", Pages: []int{1}},
				{ID: "vision2", Kind: "VLM", State: "SUCCEEDED", Pages: []int{2}},
				{ID: "graph-2", Kind: "VLM", State: "SUCCEEDED", Pages: []int{2}},
				{ID: "vision3", Kind: "VLM", State: "FAILED", Pages: []int{3}},
			},
		},
	}
	var coverage Coverage
	coverage.recordPDFCoverage(doc)
	if len(coverage.PDFParses) != 1 {
		t.Fatalf("PDF 回执数量错误：%+v", coverage.PDFParses)
	}
	receipt := coverage.PDFParses[0]
	if receipt.VisualTasks != 4 || receipt.VisualDone != 3 || receipt.VisualPages != 3 {
		t.Fatalf("视觉任务统计错误：%+v", receipt)
	}
}

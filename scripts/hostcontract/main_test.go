package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestStandalonePDFView 用途 确认平台可离线读取 PDF 回执且不会引入解析执行依赖。
// 参数 t 为测试上下文。
// 返回值 无，生成或契约隔离失败时报告错误。
func TestStandalonePDFView(t *testing.T) {
	cmd := exec.Command("go", "run", "./scripts/hostcontract")
	cmd.Dir = "../.."
	source, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("生成视图失败 %v: %s", err, source)
	}
	for _, private := range []string{"dbfpclient", "grade-business/api/v1", "ParsedPDF", "PDFReceipt", "PDFRawText"} {
		if strings.Contains(string(source), private) {
			t.Fatalf("视图包含解析器内部依赖 %q", private)
		}
	}
	for _, public := range []string{"type PDFParseStatus struct", "pdfParses,omitempty", "pdfAnchor,omitzero"} {
		if !strings.Contains(string(source), public) {
			t.Fatalf("缺少公开回执字段 %q", public)
		}
	}
}

package reportextract

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestFilingPDFEvidence 用途 验证 PDF 文字层和用于视觉预审的实际页面图片。
// 参数 t 为本地 PDF 工具和合成 PDF 的检查上下文。
// 返回值 无。
func TestFilingPDFEvidence(t *testing.T) {
	requireTestPDFTools(t, "pdfinfo", "pdftotext", "pdftoppm")
	raw, err := os.ReadFile(filepath.Join("testdata", "text.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	reader := bytes.NewReader(raw)
	pages, err := FilingPDFText(t.Context(), reader)
	if err != nil || len(pages) != 1 || !strings.Contains(pages[0], "中风险") {
		t.Fatalf("未读取真实 PDF 文字层: %v", err)
	}
	images := FilingPDFImages(t.Context(), reader)
	if len(images) != 1 || images[0].MIME != "image/jpeg" || images[0].Location != "第 1 页" {
		t.Fatal("未渲染可定位的真实 PDF JPEG")
	}
}

// requireTestPDFTools 用途 判断当前隔离测试环境能否执行真实格式提取用例。
// 参数 t 为测试上下文，names 为该用例依赖的本地工具。
// 返回值 无，缺少工具时跳过依赖该工具的用例。
func requireTestPDFTools(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("需要本地 PDF 提取工具 %s", name)
		}
	}
}

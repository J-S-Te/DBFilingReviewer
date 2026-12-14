package review

import (
	"archive/zip"
	"bytes"
	"dbfilingreviewer/internal/material"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAuditBoundary 用途 通过真实 HTTP 路由和合成 Word 检查身份、授权、确定性判定和出处。
// 参数 t 为测试上下文。
// 返回值 无，错误请求被放行或原件定位丢失时失败。
func TestAuditBoundary(t *testing.T) {
	token := strings.Repeat("a", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest("POST", "/v1/audits", nil))
	if unauth.Code != 401 {
		t.Fatal(unauth.Code)
	}
	for _, tc := range []struct {
		extra string
		code  int
	}{
		{`"authorizeImages":true,`, 400},
		{`"authorizeText":true,`, 503},
		{`"level":6,`, 400},
		{`"base_url":"https://invalid.invalid",`, 400},
		{"", 200},
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, syntheticRequest(t, token, tc.extra))
		if res.Code != tc.code {
			t.Fatalf("期望 %d 实际 %d", tc.code, res.Code)
		}
		if tc.code != 200 {
			continue
		}
		var out Output
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Mode != "local" || out.Calls != 0 || len(out.Checks) != 12 || out.Coverage == nil {
			t.Fatal("未完整核对本地规则")
		}
		for _, issue := range out.Coverage.Conclusions {
			if issue.Conclusion != "defect" || !strings.Contains(issue.Reason, "定级时间") {
				continue
			}
			for _, ref := range issue.Evidence {
				if ref.AttachmentID == "form" && strings.Contains(ref.Location, "段") {
					return
				}
			}
		}
		t.Fatal("本地核验必须发布含原件段落出处的日期缺陷")
	}
}

// syntheticRequest 用途 构造包含定级时间和填表日期不一致的合成文件，不依赖本机案件。
// 参数 t 为测试上下文，token 为服务凭据，extra 为清单字段。
// 返回值 可直接交给审核处理器的上传请求。
func syntheticRequest(t *testing.T, token, extra string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("manifest", `{`+extra+`"attachments":[{"id":"form","kind":"filing_form"},{"id":"report","kind":"classification_report"}]}`); err != nil {
		t.Fatal(err)
	}
	for id, xml := range map[string]string{
		"form": `<w:p><w:r><w:t>表三（1/1）定级对象定级情况</w:t></w:r></w:p>
 <w:tbl><w:tr><w:tc><w:p><w:r><w:t>定级时间</w:t></w:r></w:p></w:tc>
 <w:tc><w:p><w:r><w:t>2025年11月4日</w:t></w:r></w:p></w:tc></w:tr>
 <w:tr><w:tc><w:p><w:r><w:t>填表日期</w:t></w:r></w:p></w:tc>
 <w:tc><w:p><w:r><w:t>2025年11月3日</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`,
		"report": `<w:p><w:r><w:t>测试系统网络安全等级保护定级报告</w:t></w:r></w:p>`,
	} {
		file, err := writer.CreateFormFile(id, id+".docx")
		if err != nil {
			t.Fatal(err)
		}
		archive := zip.NewWriter(file)
		part, err := archive.Create("word/document.xml")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(part, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`+xml+`</w:body></w:document>`); err != nil {
			t.Fatal(err)
		}
		if err = archive.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/audits", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

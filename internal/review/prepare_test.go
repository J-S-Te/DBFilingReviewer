package review

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// TestPrepareBoundary 用途 确保预读需要鉴权，且不授权模型调用、不接受审核上下文、不返回正文。
// 参数 t 为合成原件测试上下文。
// 返回值 无，权限绕过、隐式审核或正文泄露时失败。
func TestPrepareBoundary(t *testing.T) {
	token := strings.Repeat("p", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		auth, version, extra string
		status               int
	}{
		{"invalid", "", "", 401},
		{token, "wrong", "", 409},
		{token, "", `"authorizeText":true,`, 400},
		{token, "", `"authorizeImages":true,`, 400},
		{token, "", `"unit":{"code":"123"},`, 400},
		{token, "", `"resumeKey":"0123456789abcdef0123456789abcdef",`, 400},
		{token, "", `"visualRecheck":{"attachmentId":"form","location":"位置"},`, 400},
		{token, "", `"level":0,"authorizeText":false,"authorizeImages":false,`, 200},
		{token, "", "", 200},
	} {
		req := syntheticRequest(t, tc.auth, tc.extra)
		req.URL.Path = "/v1/prepare"
		req.Header.Set("X-Reviewer-Revision", tc.version)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Fatalf("期望 %d，收到 %d", tc.status, resp.Code)
		}
		if resp.Code == 200 && strings.TrimSpace(resp.Body.String()) != `{"prepared":true}` {
			t.Fatalf("只应返回预读结果")
		}
	}
}

type digestOnlyReader struct {
	source *bytes.Reader
	read   int64
}

// ReadAt 用途 在摘要计算完成后拒绝再次读取，以核实预读确实命中主审解析缓存。
// 参数 p 为读取缓冲区，off 为本次读取起点。
// 返回值 已提供的原件字节数和读取错误。
func (r *digestOnlyReader) ReadAt(p []byte, off int64) (int, error) {
	if off != r.read || off >= r.source.Size() {
		return 0, io.ErrUnexpectedEOF
	}
	n, err := r.source.ReadAt(p, off)
	r.read += int64(n)
	return n, err
}

// TestPrepareReusesRead 用途 验证坏件不声称已准备，合格材料可复用同一解析并完整审核。
// 参数 t 为包含独立原件的测试上下文。
// 返回值 无，未命中解析缓存或预读改变审核结果时失败。
func TestPrepareReusesRead(t *testing.T) {
	token := strings.Repeat("p", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	word := caseDirectoryAuditWord(t, "预读缓存专用", "1", "1", "26052")
	for _, tc := range []struct {
		data   []byte
		status int
	}{
		{[]byte("无效文档"), 400},
		{word, 200},
	} {
		req := directoryRequest(t, "/v1/prepare", token, "", "", tc.data)
		if err := req.ParseMultipartForm(4 << 20); err != nil {
			t.Fatal(err)
		}
		req.MultipartForm.Value["manifest"] = []string{`{"attachments":[{"id":"form","kind":"filing_form"}]}`}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Fatalf("期望 %d，收到 %d", tc.status, resp.Code)
		}
	}
	source := &digestOnlyReader{source: bytes.NewReader(word)}
	model := &filingaudit.ModelClient{}
	lines, err := model.ParsePreparedReviewMaterial(t.Context(), "同内容.docx", source, int64(len(word)), nil, nil)
	if err != nil || len(lines) == 0 || source.read != int64(len(word)) {
		t.Fatal("预读未复用正文解析")
	}
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, directoryRequest(t, "/v1/audits", token, "", "", word))
	var result Output
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &result) != nil ||
		len(result.Checks) != 12 || result.Mode != "local" || result.Calls != 0 {
		t.Fatal("预读后无法执行正常本地审核")
	}
}

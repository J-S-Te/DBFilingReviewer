package review

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/material"
)

type uploadField struct{ name, value string }
type uploadFile struct {
	name, filename, mediaType string
	data                      []byte
}

func extractionFixtureDOCX(t *testing.T) []byte {
	t.Helper()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	document := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>网络安全等级保护备案表（2025年版）</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>表一 单位基本情况</w:t></w:r></w:p>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>01 单位名称</w:t></w:r></w:p></w:tc>` +
		`<w:tc><w:p><w:r><w:t>青禾测试医院</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
		`<w:p><w:r><w:t>表二 定级对象情况</w:t></w:r></w:p>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>01 定级对象名称</w:t></w:r></w:p></w:tc>` +
		`<w:tc><w:p><w:r><w:t>青禾预约服务系统</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>05 服务对象</w:t></w:r></w:p></w:tc>` +
		`<w:tc><w:p><w:r><w:t>□1 单位内部人员 ☑3 两者均包括</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
		`</w:body></w:document>`
	if _, err := io.WriteString(w, document); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func extractionUpload(t *testing.T, fields []uploadField, files []uploadFile) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for _, field := range fields {
		if err := w.WriteField(field.name, field.value); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range files {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", `form-data; name="`+file.name+`"; filename="`+file.filename+`"`)
		if file.mediaType != "" {
			header.Set("Content-Type", file.mediaType)
		}
		part, err := w.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(file.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, v1.ExtractionPath, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func signedExtractionUpload(t *testing.T, token, params string, files []uploadFile) *http.Request {
	t.Helper()
	req := extractionUpload(t, []uploadField{{name: "request", value: params}}, files)
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

func extractionParams(kind string) string {
	return `{"contractVersion":"extraction.v1","materialKind":"` + kind + `","formatScope":"docx_2025","objectHints":[{"ref":"object:1","name":"青禾预约服务系统"}]}`
}

func newExtractionHandler(t *testing.T) (http.Handler, string) {
	t.Helper()
	token := strings.Repeat("e", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	return handler, token
}

func TestExtractionHTTPAuthAndReadOnlyResponse(t *testing.T) {
	handler, token := newExtractionHandler(t)
	data := extractionFixtureDOCX(t)
	for name, req := range map[string]*http.Request{
		"missing": signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", data: data}}),
		"wrong":   signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", data: data}}),
	} {
		if name == "missing" {
			req.Header.Del("Authorization")
		} else {
			req.Header.Set("Authorization", "Bearer "+strings.Repeat("x", 32))
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s 凭据应拒绝: %d", name, res.Code)
		}
	}
	get := httptest.NewRequest(http.MethodGet, v1.ExtractionPath, nil)
	get.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, get)
	if res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 应被方法门禁拒绝: %d", res.Code)
	}
	stale := signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", data: data}})
	stale.Header.Set("X-Reviewer-Revision", "another-build")
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, stale)
	if res.Code != http.StatusConflict {
		t.Fatalf("错误版本应在读取原件前拒绝: %d", res.Code)
	}

	var first string
	for attempt := 0; attempt < 2; attempt++ {
		req := signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", mediaType: "application/octet-stream", data: data}})
		res = httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("有效取证失败: HTTP %d %s", res.Code, res.Body.String())
		}
		first = res.Body.String()
		if attempt == 0 {
			continue
		}
		if res.Body.String() != first {
			t.Fatal("相同原件重复请求应得到相同无状态结果")
		}
	}
	for _, forbidden := range []string{"authorizeText", "authorizeImages", "reviewProfile", "resumeKey",
		"conclusions", "comprehensive", "coverage", "issues", "checks", "audit", "attachmentId", "fileName"} {
		if strings.Contains(first, forbidden) {
			t.Errorf("只读取证响应不得透传审核字段 %q: %s", forbidden, first)
		}
	}
	var result v1.ExtractionResponse
	if err := json.Unmarshal([]byte(first), &result); err != nil {
		t.Fatal(err)
	}
	if result.ContractVersion != v1.ExtractionContract || result.Status != v1.ExtractionExtracted || len(result.Items) != 3 {
		t.Fatalf("响应契约不符合预期: %+v", result)
	}
	for _, item := range result.Items {
		if item.Evidence[0].Precision != "cell" || item.Ownership.ObjectHintRef != "object:1" && item.Source.Semantic != "unit_name" {
			t.Errorf("取证定位或线索不符合预期: %+v", item)
		}
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(first), &raw); err != nil {
		t.Fatal(err)
	}
	for key := range raw {
		if !slices.Contains([]string{"contractVersion", "materialKind", "formatScope", "status", "items", "unsupportedReasons"}, key) {
			t.Errorf("响应出现未声明顶层字段 %s", key)
		}
	}
}

func TestExtractionHTTPRejectsInvalidRequestBoundaries(t *testing.T) {
	handler, token := newExtractionHandler(t)
	data := extractionFixtureDOCX(t)
	validFile := uploadFile{name: "original", filename: "form.docx", data: data}
	tooMany := make([]string, 0, v1.MaxExtractionHints+1)
	for i := 0; i <= v1.MaxExtractionHints; i++ {
		tooMany = append(tooMany, `{"ref":"h`+string(rune('A'+i))+`"}`)
	}
	tooManyParams := `{"contractVersion":"extraction.v1","materialKind":"filing_form","formatScope":"docx_2025","objectHints":[` + strings.Join(tooMany, ",") + `]}`
	cases := []struct {
		name    string
		request *http.Request
		code    int
		failed  bool
	}{
		{"unknown audit-like field", signedExtractionUpload(t, token, `{"contractVersion":"extraction.v1","materialKind":"filing_form","formatScope":"docx_2025","authorizeText":true}`, []uploadFile{validFile}), 400, false},
		{"trailing json", signedExtractionUpload(t, token, extractionParams("filing_form")+`{}`, []uploadFile{validFile}), 400, false},
		{"wrong contract", signedExtractionUpload(t, token, strings.Replace(extractionParams("filing_form"), "extraction.v1", "extraction.v2", 1), []uploadFile{validFile}), 400, false},
		{"wrong kind", signedExtractionUpload(t, token, extractionParams("audit_report"), []uploadFile{validFile}), 400, false},
		{"wrong scope", signedExtractionUpload(t, token, strings.Replace(extractionParams("filing_form"), "docx_2025", "pdf", 1), []uploadFile{validFile}), 400, false},
		{"duplicate hint ref", signedExtractionUpload(t, token, `{"contractVersion":"extraction.v1","materialKind":"filing_form","formatScope":"docx_2025","objectHints":[{"ref":"a"},{"ref":"a"}]}`, []uploadFile{validFile}), 400, false},
		{"too many hints", signedExtractionUpload(t, token, tooManyParams, []uploadFile{validFile}), 400, false},
		{"params too large", signedExtractionUpload(t, token, extractionParams("filing_form")+strings.Repeat(" ", v1.MaxExtractionParamsBytes), []uploadFile{validFile}), 400, false},
		{"missing params", signedExtractionUpload(t, token, "", []uploadFile{validFile}), 400, false},
		{"missing request field", extractionUpload(t, nil, []uploadFile{validFile}), 400, false},
		{"extra value field", extractionUpload(t, []uploadField{{name: "request", value: extractionParams("filing_form")}, {name: "extra", value: "x"}}, []uploadFile{validFile}), 400, false},
		{"extra file", extractionUpload(t, []uploadField{{name: "request", value: extractionParams("filing_form")}}, []uploadFile{validFile, {name: "extra", filename: "x.docx", data: data}}), 400, false},
		{"two originals", extractionUpload(t, []uploadField{{name: "request", value: extractionParams("filing_form")}}, []uploadFile{validFile, {name: "original", filename: "second.docx", data: data}}), 400, false},
		{"legacy doc extension", signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.doc", data: data}}), 400, false},
		{"text media type", signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", mediaType: "text/plain", data: data}}), 400, false},
		{"empty file", signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", data: nil}}), 400, false},
		{"malformed docx is structured failure", signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", data: []byte("not a zip")}}), 200, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.request.Header.Get("Authorization") == "" {
				tc.request.Header.Set("Authorization", "Bearer "+token)
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, tc.request)
			if res.Code != tc.code {
				t.Fatalf("期望 HTTP %d 实际 %d: %s", tc.code, res.Code, res.Body.String())
			}
			if tc.failed {
				var result v1.ExtractionResponse
				if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Status != v1.ExtractionFailed || len(result.Items) != 0 ||
					!slices.Equal(result.UnsupportedReasons, []string{"document_unreadable"}) {
					t.Fatalf("损坏原件应返回无候选的结构化 failed: %+v", result)
				}
			}
		})
	}
	badBody := httptest.NewRequest(http.MethodPost, v1.ExtractionPath, strings.NewReader("not multipart"))
	badBody.Header.Set("Authorization", "Bearer "+token)
	badBody.Header.Set("Content-Type", "text/plain")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, badBody)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("非 multipart 请求应拒绝: %d", res.Code)
	}
	large := bytes.Repeat([]byte{'a'}, v1.MaxDocumentBytes+1)
	oversized := signedExtractionUpload(t, token, extractionParams("filing_form"), []uploadFile{{name: "original", filename: "form.docx", data: large}})
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, oversized)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("超过 20 MiB 的单件原件应拒绝: %d", res.Code)
	}
}

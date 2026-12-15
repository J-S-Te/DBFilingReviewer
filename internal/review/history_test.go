package review

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// TestDirectoryHistoryBoundary 用途 验证历史取证只处理获授权的同单位原件并且不调用模型。
// 参数 t 为 HTTP 鉴权和多对象历史统计的测试上下文。
// 返回值 无。
func TestDirectoryHistoryBoundary(t *testing.T) {
	token := strings.Repeat("h", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	const code = "91330802MA1000001W"
	const path = "/v1/directory-history"
	prior := caseDirectoryAuditWord(t, code, "2", "2", "25001", "25002")
	for _, tc := range []struct {
		code, extra, bearer, expectedVersion string
		status                               int
	}{
		{code, "", "wrong", "", 401},
		{code, "", token, "older-revision", 409},
		{"", "", token, "", 400},
		{code, `"authorizeText":true,`, token, "", 400},
		{code, `"level":2,`, token, "", 400},
		{"91330803MA1000002C", "", token, "", 200},
		{code, "", token, "", 200},
	} {
		req := directoryRequest(t, path, tc.bearer, tc.code, tc.extra, prior)
		req.Header.Set("X-Reviewer-Revision", tc.expectedVersion)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != tc.status {
			t.Fatalf("期望 %d，收到 %d，%s", tc.status, response.Code, response.Body.String())
		}
		if tc.status != 200 {
			continue
		}
		var result struct {
			ApprovedObjects []string
			Verified        bool
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if tc.code != code {
			if result.Verified || len(result.ApprovedObjects) != 0 {
				t.Fatal("不得使用外单位的对象编号")
			}
			continue
		}
		if !result.Verified || !slices.Equal(result.ApprovedObjects, []string{"25001", "25002"}) {
			t.Fatalf("同一批准件应识别两个对象，实际 %+v", result)
		}
		current := caseDirectoryAuditWord(t, code, "1", "3", "26001")
		directory := fmt.Sprintf(`"directory":{"%s":{"approvedObjects":["%s","%s"],"historyComplete":true}},`, code, result.ApprovedObjects[0], result.ApprovedObjects[1])
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, directoryRequest(t, "/v1/audits", token, code, directory, current))
		var output Output
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &output) != nil || output.Coverage == nil {
			t.Fatal("应能读取本次的批次结论")
		}
		if !slices.ContainsFunc(output.Coverage.Subchecks, func(item filingaudit.AuditSubcheck) bool {
			return item.Key == "filing_directory_approved_objects" && item.Status == "checked" &&
				strings.Contains(item.Message, "历史对象 2 个") && len(item.Evidence) == 2
		}) {
			t.Fatal("应以同一批准件的两个历史对象核对当前累计对象数，并保留两处原文")
		}
	}
}

// directoryRequest 用途 构造一份已授权历史或当前备案表的审核请求。
// 参数 t 为测试上下文，path 为目标接口，token 为服务凭据，code 为受信代码，extra 为额外字段，data 为原件。
// 返回值 包含备案表的 multipart 请求。
func directoryRequest(t *testing.T, path, token, code, extra string, data []byte) *http.Request {
	t.Helper()
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	manifest := fmt.Sprintf(`{%s"unit":{"code":"%s"},"attachments":[{"id":"form","kind":"filing_form"}]}`, extra, code)
	if err := writer.WriteField("manifest", manifest); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("form", "备案表.docx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buffer)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

// caseDirectoryAuditWord 用途 生成含表一总数和独立表二编号的合成 Word 原件。
// 参数 t、code、current、total、ids 为测试上下文、名录代码、本次及累计数量和对象编号。
// 返回值 可交由正式附件存储和 Word 解析器读取的 DOCX 字节。
func caseDirectoryAuditWord(t *testing.T, code, current, total string, ids ...string) []byte {
	t.Helper()
	var body strings.Builder
	body.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	const cell = `<w:tc><w:p><w:r><w:t>%s</w:t></w:r></w:p></w:tc>`
	body.WriteString(`<w:p><w:r><w:t>表一 单位基本情况</w:t></w:r></w:p><w:tbl>`)
	for _, row := range [][]string{
		{"01", "单位名称", "测试单位"}, {"02", "统一社会信用代码", code},
		{"14", "本次备案的定级对象数量", current}, {"15", "定级对象总数（含本次备案）", total},
	} {
		body.WriteString("<w:tr>")
		for _, text := range row {
			fmt.Fprintf(&body, cell, text)
		}
		body.WriteString("</w:tr>")
	}
	body.WriteString("</w:tbl>")
	for _, id := range ids {
		body.WriteString(`<w:p><w:r><w:t>表二 定级对象情况</w:t></w:r></w:p><w:tbl><w:tr>`)
		for _, text := range []string{"02", "定级对象编号", id} {
			fmt.Fprintf(&body, cell, text)
		}
		body.WriteString("</w:tr></w:tbl>")
	}
	body.WriteString("</w:body></w:document>")
	var output bytes.Buffer
	archive := zip.NewWriter(&output)
	part, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(body.String())); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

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

// TestCorrectionBoundary 用途 验证只接收有权限且两轮原件绑定正确的复审，并从真实 Word 取证。
// 参数 t 为使用合成文件和无外部模型处理器的测试环境。
// 返回值 无，出现漏鉴权、错配或引用不实则失败。
func TestCorrectionBoundary(t *testing.T) {
	token := strings.Repeat("r", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []struct {
		auth, old string
		images    bool
		code      int
	}{
		{"", "a", false, 401}, {token, "c", false, 400}, {token, "a", true, 400}, {token, "a", false, 200},
	} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		meta := map[string]any{"attachments": []map[string]string{{"id": "a", "kind": "classification_report"}, {"id": "b", "kind": "classification_report"}}, "authorizeImages": spec.images}
		raw, _ := json.Marshal(meta)
		if err := w.WriteField("manifest", string(raw)); err != nil {
			t.Fatal(err)
		}
		part, err := w.CreateFormFile("prior", "prior.json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(part).Encode(map[string]any{"beforeIds": []string{spec.old}, "afterIds": []string{"b"}, "requirements": []any{map[string]string{"target": "办理方式", "requirement": "改为线上办理"}}}); err != nil {
			t.Fatal(err)
		}
		for id, method := range map[string]string{"a": "电话办理", "b": "线上办理"} {
			dst, err := w.CreateFormFile(id, id+".docx")
			if err != nil {
				t.Fatal(err)
			}
			z := zip.NewWriter(dst)
			p, err := z.Create("word/document.xml")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(p, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>办理方式：`+method+`</w:t></w:r></w:p></w:body></w:document>`); err != nil {
				t.Fatal(err)
			}
			if err = z.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/corrections", &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+spec.auth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != spec.code {
			t.Fatalf("期望%d，实际%d，%s", spec.code, rec.Code, rec.Body.String())
		}
		if spec.code == 200 {
			var data struct {
				Mode           string
				Items, Changes []json.RawMessage
			}
			if json.Unmarshal(rec.Body.Bytes(), &data) != nil || data.Mode != "local" || len(data.Items) == 0 || len(data.Changes) == 0 || !strings.Contains(string(data.Changes[0]), "电话办理") || !strings.Contains(string(data.Changes[0]), "线上办理") {
				t.Fatalf("缺少两轮真实原文 %s", rec.Body.String())
			}
		}
	}
}

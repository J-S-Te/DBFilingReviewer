package review

import (
	"net/http/httptest"
	"strings"
	"testing"

	"dbfilingreviewer/internal/material"
)

// TestPDFPermissionPreservesWord 用途 验证新增解析授权不改变原有 Word 审核。
// 参数 t 为本地合成请求的测试上下文。
// 返回值 无，Word 未正常完成或授权组合被误放行时失败。
func TestPDFPermissionPreservesWord(t *testing.T) {
	token := strings.Repeat("a", 32)
	reader, err := material.New("")
	if err != nil {
		t.Fatal(err)
	}
	h, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for fields, want := range map[string]int{
		`"authorizePDF":true,"authorizeOCR":true,`: 200,
		`"authorizeOCR":true,`:                     400,
	} {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, syntheticRequest(t, token, fields))
		if res.Code != want || want == 200 && !strings.Contains(res.Body.String(), "定级时间") {
			t.Errorf("Word 请求 %s 得到 %d，期望 %d 且保留日期核对", fields, res.Code, want)
		}
	}
}

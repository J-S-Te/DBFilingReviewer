package review

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dbfilingreviewer/internal/material"
)

// TestReleaseIdentity 用途 验证发布探针和审核应答标识相同的构建，且不泄漏凭据。
// 参数 t 为隔离审核服务的测试上下文。
// 返回值 无。
func TestReleaseIdentity(t *testing.T) {
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("a", 32)
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	probe := httptest.NewRecorder()
	handler.ServeHTTP(probe, httptest.NewRequest(http.MethodGet, "/version", nil))
	var v struct{ Revision, APIVersion, Service string }
	if probe.Code != 200 || json.Unmarshal(probe.Body.Bytes(), &v) != nil || v.Service != "DBFilingReviewer" || v.Revision == "" || v.APIVersion != "v1" || strings.Contains(probe.Body.String(), token) {
		t.Fatal("发布版本探针无效", probe.Code)
	}
	wrong := syntheticRequest(t, token, `"authorizeText":true,`)
	wrong.Header.Set("X-Reviewer-Revision", "stale")
	rejected := httptest.NewRecorder()
	handler.ServeHTTP(rejected, wrong)
	if rejected.Code != http.StatusConflict {
		t.Fatal("旧路由应在读取材料前被拒绝", rejected.Code)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, syntheticRequest(t, token, ""))
	if response.Code != 200 || response.Header().Get("X-Reviewer-Revision") != v.Revision {
		t.Fatal("审核响应与探针版本不一致")
	}
}

package review

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestTraceRestore 用途 检查旧语义摘要的复原、访问控制和无效输入，不连接任何模型。
// 参数 t 为独立回环请求测试上下文。
// 返回值 无，鉴权绕过、回显脱敏正文或恢复失败时测试失败。
func TestTraceRestore(t *testing.T) {
	token := strings.Repeat("t", 32)
	restore := traceRestoreHandler(token, make(chan struct{}, 1))
	wire := `{"semanticBundle":"A","objectId":"O0011223344556677","sources":[{"sourceId":"Ssample1"}],
 "checkpoints":[{"RuleID":"responsible_entity","CheckpointID":"report_builder","Mode":"AI_SEMANTIC","Bundle":"A"}]}`
	payload, err := json.Marshal(map[string]any{
		"Trace": map[string]string{"callId": "trace"},
		"Content": map[string]any{"request": []map[string]string{{"role": "user", "text": wire}},
			"response": `{"passed_codes":["report_builder"]}`},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key, body string
		code      int
	}{
		{"", string(payload), 401}, {token, "{} {}", 400}, {token, "{}", 204}, {token, string(payload), 200},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/trace-restore", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+tc.key)
		rec := httptest.NewRecorder()
		restore(rec, req)
		body := rec.Body.String()
		if rec.Code != tc.code || strings.Contains(body, "Ssample1") || rec.Code == 200 && !strings.Contains(body, "report_builder") {
			t.Fatalf("历史摘要状态错误或回显原文，状态 %d", rec.Code)
		}
	}
}

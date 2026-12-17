package filingaudit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRelationMalformedReplyRetriedOnce 用途 跨章关系响应不是 JSON 时同轮仅做一次格式补审并保留技术限制。
// 参数 t 为回环模型测试上下文。
// 返回值 无，未限制重试次数、未保留限制或错误把缺口当通过时失败。
func TestRelationMalformedReplyRetriedOnce(t *testing.T) {
	reportDoc := Document{Kind: report, AttachmentID: "r", FileName: "申报.docx", Lines: wordLines([]string{
		"R03 承载业务情况", "只提供内部考勤服务。", "R04 承载数据情况", "承载外部用户交易记录。",
	})}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop", "message": map[string]any{"content": "{\"reviews\": ["},
		}}})
	}))
	defer server.Close()
	client := newDeepSeek(defaultDeepSeekConfig(), "fixture")
	client.endpoint = server.URL
	validations, reasons := []string{}, []string{}
	ctx := WithUsageObserver(WithModelRequestGate(t.Context(), func(context.Context, int64) error { return nil }),
		func(_ context.Context, usage Usage) {
			if usage.Validation != "" {
				validations = append(validations, usage.Validation)
			}
			if usage.Trace != nil && usage.Trace.ValidationReason != "" {
				reasons = append(reasons, usage.Trace.ValidationReason)
			}
		})
	out := ComprehensiveReview{}
	client.reviewRelations(ctx, []semanticObject{{id: "scope", documents: []Document{reportDoc}}}, &out, nil)
	if calls != 2 {
		t.Fatalf("格式失败后应在同轮补审一次，实际发出 %d 次请求", calls)
	}
	if !out.RelationRetryable || len(out.Limitations) == 0 || len(out.Items) != 0 {
		t.Fatalf("无法解析的关系应保留技术限制并保持可续审：%+v", out)
	}
	if !strings.Contains(strings.Join(out.Limitations, " "), "跨章复核未完成") {
		t.Fatalf("应显示具体的格式失败限制，得到 %v", out.Limitations)
	}
	if !strings.Contains(strings.Join(validations, ","), "invalid") ||
		!strings.Contains(strings.Join(reasons, ","), "JSON 语法错误") {
		t.Fatalf("格式失败应记录 invalid 与脱敏原因，得到 %v / %v", validations, reasons)
	}
}

// TestDecodeRelationReplyFenced 用途 验证跨章关系解码容忍代码围栏并校验字段类型。
// 参数 t 为测试上下文。
// 返回值 无。
func TestDecodeRelationReplyFenced(t *testing.T) {
	raw := []byte("```json\n{\"reviews\":[]}\n```")
	reply, err := decodeRelationReply(raw)
	if err != nil || len(reply.Reviews) != 0 {
		t.Fatalf("带围栏的空回执应可解码：%v %+v", err, reply)
	}
	if _, err := decodeRelationReply([]byte("{\"reviews\": {}}")); err == nil {
		t.Fatal("reviews 不是数组时应报类型错误")
	}
}

package review

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/material"
)

// TestComprehensiveAPI 用途 验证全面审核独立于保护等级，离线时仍保留硬缺陷及未执行说明。
// 参数 t 为合成 Word 接口测试上下文。
// 返回值 无。
func TestComprehensiveAPI(t *testing.T) {
	token := strings.Repeat("f", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		extra string
		code  int
	}{
		{"", 200}, {`"reviewProfile":"unknown",`, 400}, {`"reviewProfile":"comprehensive",`, 200},
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, syntheticRequest(t, token, tc.extra))
		if res.Code != tc.code {
			t.Fatalf("%s: %d %s", tc.extra, res.Code, res.Body.String())
		}
		if tc.code != 200 {
			continue
		}
		var out Output
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Coverage == nil || !reflect.DeepEqual(out.Comprehensive, out.Coverage.Comprehensive) {
			t.Fatal("全面审核回执与终审快照不一致")
		}
		var snapshot v1.Snapshot
		if err := json.Unmarshal(res.Body.Bytes(), &snapshot); err != nil {
			t.Fatal(err)
		}
		summary := snapshot.Coverage.ExecutiveSummary
		if summary == nil || summary.RiskLevel != "high_risk" || len(summary.TopFocus) == 0 {
			t.Fatalf("包含定级时间缺陷的回包缺少高风险摘要和重点，审核模式 %q", tc.extra)
		}
		first := summary.TopFocus[0]
		if first.EvidenceRef == nil || !slices.ContainsFunc(snapshot.Coverage.Conclusions, func(c v1.Conclusion) bool {
			return c.ID == first.ConclusionID && c.Conclusion == "defect" &&
				slices.ContainsFunc(c.Evidence, func(ref v1.Evidence) bool {
					return ref.AttachmentID == first.EvidenceRef.AttachmentID && ref.Location == first.EvidenceRef.Location
				})
		}) {
			t.Fatalf("审核重点没有指向同批缺陷及出处，审核模式 %q", tc.extra)
		}
		if tc.extra == "" && out.Comprehensive != nil {
			t.Fatal("默认审核意外增加模型范围")
		}
		if detail := out.Comprehensive; tc.extra != "" && (detail == nil || !detail.Published ||
			detail.Status != "partial" || len(detail.Limitations) == 0 || detail.Reviewed == 0) {
			t.Fatal("离线全面审核缺少逐项信息或未覆盖说明")
		}
		found := false
		for _, c := range out.Coverage.Conclusions {
			if c.Conclusion == "defect" && strings.Contains(c.Reason, "定级时间") && len(c.Evidence) > 0 {
				found = true
			}
		}
		if !found || out.Calls != 0 || len(out.Checks) != 12 {
			t.Fatal("硬缺陷被过滤或未经授权调用模型")
		}
	}
}

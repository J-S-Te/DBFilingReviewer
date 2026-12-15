package review

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// TestPlatformStream 用途 通过真实路由验证平台首版与终审、同案历史和旧版 JSON 的兼容性。
// 参数 t 为脱机合成材料测试上下文。
// 返回值 无，阶段缺失、终态重复、版本混用或来源不可追踪时报错。
func TestPlatformStream(t *testing.T) {
	token := strings.Repeat("n", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	var prior []byte
	for i := range 2 {
		req := syntheticRequest(t, token, `"reviewProfile":"comprehensive",`)
		req.Header.Set("Accept", "application/x-ndjson")
		if i == 1 {
			if err := req.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			req.MultipartForm.Value["prior"] = []string{string(prior)}
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/x-ndjson" || !rec.Flushed {
			t.Fatalf("缺少流式回执 %d %s", rec.Code, rec.Header().Get("Content-Type"))
		}
		dec := json.NewDecoder(rec.Body)
		var stages []string
		var initial, final bool
		for {
			var ev struct {
				Version     int
				Type, Stage string
				Coverage    *filingaudit.Coverage
				Result      *Output
			}
			if err := dec.Decode(&ev); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			if ev.Version != 1 || final {
				t.Fatal("事件版本错误或终审后仍有事件")
			}
			switch ev.Type {
			case "progress":
				stages = append(stages, ev.Stage)
			case "initial":
				initial = ev.Coverage != nil && len(ev.Coverage.Subchecks) > 0
			case "result":
				if !initial || ev.Result == nil || ev.Result.Coverage == nil || len(ev.Result.Checks) != 12 || ev.Result.Mode != "local" || ev.Result.Calls != 0 {
					t.Fatal("首版或终审丢失")
				}
				if i == 1 && ev.Result.Coverage.ConclusionDiff == nil {
					t.Fatal("未核历史")
				}
				prior, err = json.Marshal(map[string]any{"coverage": ev.Result.Coverage})
				if err != nil {
					t.Fatal(err)
				}
				final = true
			default:
				t.Fatalf("无授权的本地审核出现意外事件 %q", ev.Type)
			}
		}
		if !final || len(stages) == 0 || stages[0] != "materials" {
			t.Fatalf("缺少阶段或终态 %v", stages)
		}
	}
}

// TestPlatformProfile 用途 校验版本与授权能力仅提供给受信平台。
// 参数 t 为回环测试上下文。
// 返回值 无，未鉴权可见、配置泄漏或能力值不符时失败。
func TestPlatformProfile(t *testing.T) {
	token := strings.Repeat("t", 32)
	reader, err := material.New("")
	if err != nil {
		t.Fatal(err)
	}
	h, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, valid := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/v1/profile", nil)
		if valid {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if !valid {
			if rec.Code != 401 {
				t.Fatalf("未拦截未授权请求 %d", rec.Code)
			}
			continue
		}
		var got struct {
			Revision, Profile          string
			TextEnabled, ImagesEnabled bool
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Profile != filingaudit.RuleProfile() || got.Revision != revision || got.TextEnabled || got.ImagesEnabled || bytes.Contains(rec.Body.Bytes(), []byte(token)) {
			t.Fatal("服务身份和能力错误")
		}
	}
}

// TestPriorAndRecheckBoundary 用途 验证损坏历史或单图补审授权缺失时不触发整批重审。
// 参数 t 为合成原件测试上下文。
// 返回值 无，非法请求未被拒绝时失败。
func TestPriorAndRecheckBoundary(t *testing.T) {
	token := strings.Repeat("n", 32)
	reader, err := material.New("")
	if err != nil {
		t.Fatal(err)
	}
	h, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		extra string
		prior []string
	}{
		{"", []string{"bad"}},
		{"", []string{`{"coverage":{}}`, `{"coverage":{}}`}},
		{`"visualRecheck":{"attachmentId":"form","location":"位置"},`, nil},
		{`"authorizeText":true,"authorizeImages":true,"visualRecheck":{"attachmentId":"form","location":"位置"},`, nil},
	} {
		req := syntheticRequest(t, token, tc.extra)
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		req.MultipartForm.Value["prior"] = tc.prior
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Errorf("错误请求返回 %d", rec.Code)
		}
	}
}

// TestEmptyAuditStream 用途 验证无主材料的批次保留明确缺口，旧 JSON 接口继续拒绝空清单。
// 参数 t 为无外部依赖的请求测试上下文。
// 返回值 无，空批次被判完整、发生计费或旧版边界变化时失败。
func TestEmptyAuditStream(t *testing.T) {
	token := strings.Repeat("n", 32)
	reader, err := material.New("")
	if err != nil {
		t.Fatal(err)
	}
	h, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, accept := range []string{"application/json", "application/x-ndjson"} {
		req := syntheticRequest(t, token, "")
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		clear(req.MultipartForm.File)
		req.MultipartForm.Value["manifest"] = []string{`{"attachments":[],"reviewProfile":"comprehensive"}`}
		req.Header.Set("Accept", accept)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if accept == "application/json" {
			if rec.Code != 400 {
				t.Fatal("旧接口不应接收空清单")
			}
			continue
		}
		if rec.Code != 200 {
			t.Fatalf("流式请求未返回材料缺口 %d", rec.Code)
		}
		dec := json.NewDecoder(rec.Body)
		var final *Output
		for dec.More() {
			var event auditEvent
			if err := dec.Decode(&event); err != nil {
				t.Fatal(err)
			}
			if event.Type == "result" {
				final = event.Result
			}
		}
		if final == nil || final.Mode != "local" || len(final.Checks) != 12 || final.Comprehensive == nil || final.Comprehensive.Status == "" || final.Calls != 0 || final.Coverage == nil ||
			final.Coverage.Status != "partial" || !slices.ContainsFunc(final.Coverage.Gaps, func(g filingaudit.CoverageGap) bool {
			return g.Kind == filingaudit.GapKindUnreadable && strings.Contains(g.Reason, "备案表")
		}) {
			t.Fatal("缺少具体材料缺口")
		}
	}
}

type brokenResponse struct {
	*httptest.ResponseRecorder
}

// Write 用途 模拟平台在接收阶段事件时已断开连接。
// 参数 data 为即将写出的事件。
// 返回值 零字节和连接失败。
func (w brokenResponse) Write(data []byte) (int, error) {
	return 0, io.ErrClosedPipe
}

// TestEventStreamInterruption 用途 验证断连触发撤销，后续任何结果都不会再次写入。
// 参数 t 为模拟客户端断连的测试上下文。
// 返回值 无，连接失败未撤销、发送多次终态时失败。
func TestEventStreamInterruption(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &auditStream{writer: brokenResponse{httptest.NewRecorder()}, cancel: cancel}
	if s.progress("materials", nil, 1) == nil || ctx.Err() == nil {
		t.Fatal("断连未中止审核")
	}
	if s.send(auditEvent{Type: "result"}) == nil {
		t.Fatal("断连后重新写入")
	}
}

// TestEventStreamUsage 用途 验证并发流式回执完整、诊断轨迹可用，明细受服务配置控制。
// 参数 t 为模拟同批多次推理完成的测试上下文。
// 返回值 无，计量缺失、结果提前完成或关闭明细时意外携带正文则失败。
func TestEventStreamUsage(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		rec := httptest.NewRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		stream := &auditStream{writer: rec, cancel: cancel, includeContent: enabled}
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				u := filingaudit.Usage{HTTPStatus: 200, Trace: &filingaudit.ModelCallTrace{
					CallID: "trace", RuleIDs: []string{"assets"}, ReadyUnixMS: 52,
				}, Content: &filingaudit.ModelCallContent{Response: "已脱敏的测试明细"}}
				stream.sendUsage(u, nil)
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			t.Fatal("并行回执写入失败")
		}
		cancel()
		dec := json.NewDecoder(rec.Body)
		for range 12 {
			var e auditEvent
			if err := dec.Decode(&e); err != nil {
				t.Fatal(err)
			}
			if e.Type != "usage" || e.Usage == nil || e.Usage.Trace == nil || e.Usage.Trace.ReadyUnixMS != 52 ||
				(e.Content != nil) != enabled {
				t.Fatalf("明细开关或计量轨迹错误 %t", enabled)
			}
		}
	}
}

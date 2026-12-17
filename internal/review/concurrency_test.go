package review

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"dbfilingreviewer/internal/material"
)

// TestReviewConcurrencyFromEnv 用途 校验默认 4、范围 1~16 以及非法值拒绝；兼容未设置环境变量的启动。
func TestReviewConcurrencyFromEnv(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{"", 4, false}, {"1", 1, false}, {"4", 4, false}, {"16", 16, false},
		{"0", 0, true}, {"17", 0, true}, {"-1", 0, true}, {"abc", 0, true}, {"1.5", 0, true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv("REVIEW_MAX_CONCURRENCY", tc.raw)
			got, err := reviewConcurrencyFromEnv()
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("REVIEW_MAX_CONCURRENCY=%q -> %d/%v，期望 %d/%v", tc.raw, got, err, tc.want, tc.wantErr)
			}
		})
	}
}

type signalReadCloser struct {
	reader io.Reader
	once   sync.Once
	read   chan struct{}
}

func (s *signalReadCloser) Read(p []byte) (int, error) {
	s.once.Do(func() { close(s.read) })
	return s.reader.Read(p)
}
func (s *signalReadCloser) Close() error { return nil }

// TestReviewMaxConcurrencyAdmission 用途 通过真实 HTTP 入口验证 REVIEW_MAX_CONCURRENCY=1 时
// 第二个请求收到 429；第一请求释放后恢复准入。调用方必须是已认证请求。
func TestReviewMaxConcurrencyAdmission(t *testing.T) {
	t.Setenv("REVIEW_MAX_CONCURRENCY", "1")
	t.Setenv("REVIEW_REDIS_URL", "")
	const token = "0123456789abcdef0123456789abcdef"
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	started := make(chan struct{})
	body := &signalReadCloser{reader: pr, read: started}
	first := httptest.NewRequest(http.MethodPost, "/v1/trace-restore", body)
	first.Header.Set("Authorization", "Bearer "+token)
	firstRes := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(firstRes, first)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("第一请求未取得准入并进入 handler")
	}
	second := httptest.NewRequest(http.MethodPost, "/v1/trace-restore", strings.NewReader("{}"))
	second.Header.Set("Authorization", "Bearer "+token)
	secondRes := httptest.NewRecorder()
	handler.ServeHTTP(secondRes, second)
	if secondRes.Code != http.StatusTooManyRequests {
		t.Fatalf("达到 REVIEW_MAX_CONCURRENCY=1 时应 429，实际 %d", secondRes.Code)
	}
	_ = pw.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("第一请求未在输入关闭后退出")
	}
	third := httptest.NewRequest(http.MethodPost, "/v1/trace-restore", strings.NewReader("{}"))
	third.Header.Set("Authorization", "Bearer "+token)
	thirdRes := httptest.NewRecorder()
	handler.ServeHTTP(thirdRes, third)
	if thirdRes.Code == http.StatusTooManyRequests {
		t.Fatal("释放准入后仍 429")
	}
}

// TestReviewInvalidConcurrencyFailsStartup 用途 验证非法 REVIEW_MAX_CONCURRENCY 在创建 Handler 时拒绝启动。
func TestReviewInvalidConcurrencyFailsStartup(t *testing.T) {
	t.Setenv("REVIEW_MAX_CONCURRENCY", "17")
	t.Setenv("REVIEW_REDIS_URL", "")
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Handler(strings.Repeat("t", 32), reader, nil); err == nil {
		t.Fatal("越界的 REVIEW_MAX_CONCURRENCY 应拒绝创建 Handler")
	}
}

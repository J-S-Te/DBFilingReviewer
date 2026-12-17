package review

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dbfilingreviewer/internal/material"
)

// TestResumeSharedDirKeyAcrossInstancesHTTP409 用途 回归两个 HTTP handler 共享 REVIEW_CACHE_DIR 时，
// 第一个持有 resumeKey 的占用锁期间，第二个不同实例请求返回 409，且不回显键。
func TestResumeSharedDirKeyAcrossInstancesHTTP409(t *testing.T) {
	dir := t.TempDir()
	const token = "0123456789abcdef0123456789abcdef"
	const key = "0123456789abcdef0123456789abcdef"
	reader, err := material.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	first := testDiskCache(t, dir)
	second := testDiskCache(t, dir)
	hold, status := first.Acquire(t.Context(), key, [32]byte{1})
	if status != 0 {
		t.Fatal(status)
	}
	defer first.Release(t.Context(), hold)
	handler, err := handlerWithResumes(token, reader, nil, second, 4)
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, syntheticRequest(t, token, `"resumeKey":"`+key+`",`))
	if res.Code != http.StatusConflict || strings.Contains(res.Body.String(), key) {
		t.Fatalf("共享目录跨实例占用应 409，实际 %d %q", res.Code, res.Body.String())
	}
}

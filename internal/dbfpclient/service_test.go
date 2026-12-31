package dbfpclient

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 用途 隔离进程外环境变量，始终使用测试服务地址及假令牌。
// 参数 t 用于恢复环境，endpoint 是本地测试入口。
// 返回值 无。
func configure(t *testing.T, endpoint string) {
	t.Helper()
	t.Setenv("DBFP_ENABLED", "true")
	t.Setenv("DBFP_ENDPOINT", endpoint)
	t.Setenv("DBFP_TOKEN", "test-secret")
	t.Setenv("DBFP_TIMEOUT", "")
	t.Setenv("DBFP_MAX_CONCURRENCY", "")
}

// TestFromEnv 用途 未设置开关时默认开启并加载; 显式关闭时不加载; 开启时拒绝错误配置及不安全地址。
// 参数 t 记录测试失败。
// 返回值 无。
func TestFromEnv(t *testing.T) {
	configure(t, "https://127.0.0.1:18449/v1/parse")
	for _, flag := range []string{"", "true"} {
		t.Setenv("DBFP_ENABLED", flag)
		if s, err := FromEnv(); err != nil || s == nil || s.Profile() == "" {
			t.Fatalf("未设置或开启时应默认启用解析服务: %v", err)
		}
	}
	t.Setenv("DBFP_ENABLED", "false")
	if s, err := FromEnv(); s != nil || err != nil || s.Profile() != "" {
		t.Fatal("显式关闭时不应初始化服务", err)
	}
	t.Setenv("DBFP_ENABLED", "")
	t.Setenv("DBFP_ENDPOINT", "")
	if s, err := FromEnv(); s != nil || err == nil {
		t.Fatal("默认开启但缺少端点时应拒绝启动")
	}

	for _, tc := range []struct{ key, value string }{
		{"DBFP_ENDPOINT", ""},
		{"DBFP_ENDPOINT", "http://example.invalid/v1/parse"},
		{"DBFP_ENDPOINT", "https://test-secret@example.invalid/v1/parse"},
		{"DBFP_ENDPOINT", "https://example.invalid/v1/parse?token=test-secret"},
		{"DBFP_ENDPOINT", "https://example.invalid/v1/parse#fragment"},
		{"DBFP_ENDPOINT", "/v1/parse"},
		{"DBFP_ENDPOINT", "https://127.0.0.1:99999/v1/parse"},
		{"DBFP_ENDPOINT", "https://127.0.0.1:/v1/parse"},
		{"DBFP_ENABLED", "invalid"},
		{"DBFP_TOKEN", ""},
		{"DBFP_TOKEN", "Bearer test-secret"},
		{"DBFP_MAX_CONCURRENCY", "0"},
		{"DBFP_MAX_CONCURRENCY", "-2"},
		{"DBFP_TIMEOUT", "0s"},
		{"DBFP_TIMEOUT", "bad"},
	} {
		configure(t, "https://127.0.0.1:18449/v1/parse")
		t.Setenv(tc.key, tc.value)
		if s, err := FromEnv(); s != nil || err == nil || strings.Contains(err.Error(), "test-secret") {
			t.Error("配置错误未拒绝或暴露密钥", tc.key)
		}
	}
}

// TestProfile 用途 分开不同解析端点，轮换令牌不改变档案或暴露凭据。
// 参数 t 记录测试失败。
// 返回值 无。
func TestProfile(t *testing.T) {
	configure(t, "https://127.0.0.1:18449/v1/parse")
	first, err := FromEnv()
	if err != nil || first.Profile() == "" || strings.Contains(first.Profile(), "test-secret") {
		t.Fatal("未获取可复用的安全档案", err)
	}
	t.Setenv("DBFP_TOKEN", "rotated")
	second, err := FromEnv()
	if err != nil || first.Profile() != second.Profile() {
		t.Fatal("令牌不应参与档案", err)
	}
	t.Setenv("DBFP_ENDPOINT", "https://172.17.0.1:18449/v1/parse")
	other, err := FromEnv()
	if err != nil || first.Profile() == other.Profile() {
		t.Fatal("不同端点使用了相同档案", err)
	}
}

// TestQueueDeadline 用途 并发已满时排队请求能按上下文退出且未上传。
// 参数 t 记录测试失败。
// 返回值 无。
func TestQueueDeadline(t *testing.T) {
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
		w.WriteHeader(429)
	}))
	defer server.Close()
	defer close(release)
	configure(t, server.URL+"/v1/parse")
	t.Setenv("DBFP_MAX_CONCURRENCY", "1")
	s, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.Parse(first, authorized, strings.NewReader("pdf"), 3)
		done <- err
	}()
	select {
	case <-arrived:
	case <-time.After(3 * time.Second):
		t.Fatal("首个请求未到达本地服务器")
	}
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	_, err = s.Parse(ctx, authorized, strings.NewReader("pdf"), 3)
	if !errors.Is(err, context.DeadlineExceeded) || len(arrived) != 0 {
		t.Error("排队时未响应超时或发生了重复上传", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Error("请求未随上层取消", err)
	}
}

// TestServiceTimeout 用途 配置的服务时限能中止正在等待回包的请求。
// 参数 t 记录测试失败。
// 返回值 无。
func TestServiceTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer server.Close()
	defer close(release)
	configure(t, server.URL+"/v1/parse")
	t.Setenv("DBFP_TIMEOUT", "50ms")
	s, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err = s.Parse(ctx, authorized, strings.NewReader("pdf"), 3)
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Error("未使用服务自身的时限", err)
	}
}

// TestUntrustedCertificate 用途 专用证书之外的 TLS 服务器无法取得授权头或原件。
// 参数 t 记录测试失败。
// 返回值 无。
func TestUntrustedCertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("服务证书未通过校验却收到了原件")
	}))
	defer server.Close()
	configure(t, server.URL+"/v1/parse")
	s, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Parse(t.Context(), authorized, strings.NewReader("pdf"), 3)
	if err == nil || strings.Contains(err.Error(), "test-secret") ||
		strings.Contains(err.Error(), server.URL) {
		t.Error("证书错误未受控处理")
	}
}

// TestServiceTrust 用途 离线核验交接证书在两种部署入口的主机名和独立信任链。
// 参数 t 记录测试失败。
// 返回值 无。
func TestServiceTrust(t *testing.T) {
	c := NewService("https://127.0.0.1:18449/v1/parse", "test")
	transport, ok := c.transport.(*http.Transport)
	if !ok || transport.TLSClientConfig == nil || transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("未启用专用服务证书验证")
	}
	roots := transport.TLSClientConfig.RootCAs
	block, _ := pem.Decode(certificate)
	if roots == nil || block == nil {
		t.Fatal("缺少独立信任池或嵌入证书")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"127.0.0.1", "172.17.0.1"} {
		_, err := cert.Verify(x509.VerifyOptions{
			Roots:       roots,
			DNSName:     host,
			CurrentTime: cert.NotBefore.Add(time.Minute),
		})
		if err != nil {
			t.Fatal("交接证书不能验证预期部署入口", err)
		}
	}
}

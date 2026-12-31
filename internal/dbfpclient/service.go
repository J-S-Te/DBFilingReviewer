package dbfpclient

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

//go:embed dbfp-47.crt
var certificate []byte

// NewService 用途 为本客户端单独信任解析服务证书，仍核对主机及有效期。
// 参数 endpoint 是服务完整地址，token 是后端提供的原始令牌。
// 返回值 可复用客户端，证书无效时返回无法发起请求的零值。
func NewService(endpoint, token string) Client {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certificate) {
		return Client{}
	}
	return Client{Endpoint: endpoint, Token: token, transport: &http.Transport{
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		DisableKeepAlives: true,
	}}
}

// Service 的调用方共享同一实例的并发额度，时限覆盖排队、上传与回包校验。
type Service struct {
	client  Client
	timeout time.Duration
	slots   chan struct{}
}

// FromEnv 用途 读取解析服务地址、令牌与资源预算；未设置 DBFP_ENABLED 时默认开启。
// 参数 无。
// 返回值 显式关闭时返回 nil、nil；开启时必须提供有效配置，否则返回不含配置原值的错误。
func FromEnv() (*Service, error) {
	enabled := true
	if flag := strings.TrimSpace(os.Getenv("DBFP_ENABLED")); flag != "" {
		value, err := strconv.ParseBool(flag)
		if err != nil {
			return nil, errors.New("DBFP_ENABLED 须为布尔值")
		}
		enabled = value
	}
	if !enabled {
		return nil, nil
	}
	var err error

	if _, err := knownGroups(); err != nil {
		return nil, err
	}
	client := NewService(os.Getenv("DBFP_ENDPOINT"), os.Getenv("DBFP_TOKEN"))
	if !validEndpoint(client.Endpoint) || !validToken(client.Token) {
		return nil, errors.New("DBFP_ENDPOINT 或 DBFP_TOKEN 无效")
	}
	timeout := 5 * time.Minute
	if value := strings.TrimSpace(os.Getenv("DBFP_TIMEOUT")); value != "" {
		timeout, err = time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return nil, errors.New("DBFP_TIMEOUT 须为正时长")
		}
	}
	count := 2
	if value := strings.TrimSpace(os.Getenv("DBFP_MAX_CONCURRENCY")); value != "" {
		count, err = strconv.Atoi(value)
		if err != nil || count < 1 {
			return nil, errors.New("DBFP_MAX_CONCURRENCY 须为正整数")
		}
	}
	return &Service{client: client, timeout: timeout, slots: make(chan struct{}, count)}, nil
}

// Profile 用途 隔离不同版本和端点的续审结果，不读取令牌。
// 参数 无。
// 返回值 带协议版本前缀的端点摘要，服务关闭时为空串。
func (s *Service) Profile() string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf("dbfp-v1-%x", sha256.Sum256([]byte(s.client.Endpoint)))
}

// Parse 用途 限制并行提交数量，在调用方和服务的共同预算内解析单份 PDF。
// 参数 ctx 为办件上下文，in 提供来源和授权，src 为原件，size 是字节数。
// 返回值 验源后的文档或驳回回执，超时、取消或校验失败时返回错误。
func (s *Service) Parse(ctx context.Context, in Input, src io.ReaderAt, size int64) (Result, error) {
	if s == nil || s.slots == nil {
		return Result{}, errors.New("DBFP 服务未启用")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	return s.client.Parse(ctx, in, src, size)
}

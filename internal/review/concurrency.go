package review

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

const (
	// DefaultReviewMaxConcurrency 是未设置 REVIEW_MAX_CONCURRENCY 时的 HTTP 审核准入上限。
	DefaultReviewMaxConcurrency = 4
	MaxReviewConcurrency        = 16
)

// reviewConcurrencyFromEnv 用途 解析 REVIEW_MAX_CONCURRENCY，保持未设置时默认 4 与既有单机启动方式兼容。
// 参数 无，值来自进程环境。
// 返回值 1..16 的准入上限或明确的范围错误。
func reviewConcurrencyFromEnv() (int, error) {
	raw := strings.TrimSpace(os.Getenv("REVIEW_MAX_CONCURRENCY"))
	if raw == "" {
		return DefaultReviewMaxConcurrency, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > MaxReviewConcurrency {
		return 0, errors.New("REVIEW_MAX_CONCURRENCY 只接受 1–16 的整数")
	}
	return value, nil
}

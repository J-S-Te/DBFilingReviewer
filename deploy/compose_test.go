package deploy

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestLANServiceBoundary 用途 保证独立审核只发布到回环地址，配置只读且服务卷跨版本保留。
// 参数 t 为无需 Docker 守护进程、模型或业务数据的配置测试上下文。
// 返回值 无，服务暴露、身份硬编码或工作卷不可用时失败。
func TestLANServiceBoundary(t *testing.T) {
	raw, err := os.ReadFile("compose.lan.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Services map[string]struct {
			Environment map[string]string
			Ports       []string
			User        string
			ReadOnly    bool `yaml:"read_only"`
			Healthcheck struct{ Test []string }
			Volumes     []struct {
				Type, Source, Target string
				ReadOnly             bool `yaml:"read_only"`
				Bind                 struct {
					Create *bool `yaml:"create_host_path"`
				}
			}
		}
		Volumes  map[string]struct{ Name string }
		Networks map[string]struct{ Name string }
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	s := spec.Services["reviewer"]
	if s.Environment["FILING_AUDIT_POLICY_JSON"] != "${FILING_AUDIT_POLICY_JSON:-}" {
		t.Fatal("未透传可选审核规则策略")
	}
	if !s.ReadOnly || s.User != "65532:65532" ||
		!slices.Equal(s.Ports, []string{"127.0.0.1:18446:18446"}) ||
		spec.Networks["default"].Name != "filing-review-lan" {
		t.Fatal("服务必须以非特权账户运行，仅在专用网络和宿主回环地址可访问")
	}
	env := s.Environment
	if !strings.HasPrefix(env["REVIEW_SERVICE_TOKEN"], "${REVIEW_SERVICE_TOKEN:?") ||
		env["REVIEW_AUDIT_CALL_CONTENT"] != "${REVIEW_AUDIT_CALL_CONTENT:-false}" {
		t.Fatal("服务密钥必须显式注入，默认关闭调用内容")
	}
	if env["REVIEW_MAX_CONCURRENCY"] != "${REVIEW_MAX_CONCURRENCY:-4}" ||
		env["REVIEW_REDIS_URL"] != "${REVIEW_REDIS_URL:-}" ||
		env["REVIEW_RULES_DICT_PATH"] != "${REVIEW_RULES_DICT_PATH:-}" {
		t.Fatal("并发上限默认 4 且 Redis/规则词典保持可选，未设置时不得引入外部依赖")
	}
	if env["DBFP_ENABLED"] != "${DBFP_ENABLED:-true}" ||
		env["DBFP_ENDPOINT"] != "${DBFP_ENDPOINT:-}" ||
		env["DBFP_TOKEN"] != "${DBFP_TOKEN:-}" {
		t.Fatal("PDF 解析默认开启，端点与令牌由部署环境注入，显式 DBFP_ENABLED=false 才关闭")
	}
	if !slices.Contains(s.Healthcheck.Test, "http://127.0.0.1:18446/readyz") {
		t.Fatal("容器应检查本实例就绪状态，不触发模型")
	}
	var cache, config bool
	for _, volume := range s.Volumes {
		if volume.Type == "volume" && !volume.ReadOnly &&
			strings.HasPrefix(env["REVIEW_CACHE_DIR"], volume.Target+"/") &&
			spec.Volumes[volume.Source].Name != "" {
			cache = true
		}
		if volume.Type == "bind" && volume.ReadOnly &&
			volume.Bind.Create != nil && !*volume.Bind.Create &&
			strings.HasPrefix(env["REVIEW_MODEL_CONFIG"], volume.Target+"/") {
			config = true
		}
	}
	if !cache || !config {
		t.Fatal("需要跨版持久化工作卷和预先存在的只读配置目录")
	}
}

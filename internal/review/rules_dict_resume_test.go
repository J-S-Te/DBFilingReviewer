package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// TestRulesDictDigestChangesResumeScope 用途 验证同一 resumeKey 同一附件在规则词典变化后
// 不会误用旧回执范围：词典 SHA-256 摘要进入 resumeScope 的配置指纹。
func TestRulesDictDigestChangesResumeScope(t *testing.T) {
	t.Cleanup(func() {
		if err := filingaudit.SetActiveRulesDict(filingaudit.DefaultRulesDict()); err != nil {
			t.Errorf("恢复默认规则词典失败: %v", err)
		}
	})
	req := syntheticRequest(t, strings.Repeat("r", 32), "")
	if err := req.ParseMultipartForm(4 << 20); err != nil {
		t.Fatal(err)
	}
	in, err := manifest(req)
	if err != nil {
		t.Fatal(err)
	}
	base, err := resumeScope(req, in, "local")
	if err != nil {
		t.Fatal(err)
	}
	dict, err := filingaudit.LoadRulesDictYAML([]byte("thresholds:\n  max_citations_per_card: 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := filingaudit.SetActiveRulesDict(dict); err != nil {
		t.Fatal(err)
	}
	changed, err := resumeScope(req, in, "local")
	if err != nil {
		t.Fatal(err)
	}
	if base == changed {
		t.Fatal("规则词典变化后 resumeScope 未变化，续审缓存会错误复用旧范围")
	}
}

// TestHandlerAppliesRulesDictionaryEnv 用途 验证 HTTP Handler 构建时读取 REVIEW_RULES_DICT_PATH，
// 无需调用方另行加载即可使用外部词典；非法文件会阻止 Handler 构建。
func TestHandlerAppliesRulesDictionaryEnv(t *testing.T) {
	t.Cleanup(func() {
		if err := filingaudit.SetActiveRulesDict(filingaudit.DefaultRulesDict()); err != nil {
			t.Errorf("恢复默认规则词典失败: %v", err)
		}
	})
	path := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(path, []byte("thresholds:\n  max_citations_per_card: 2\n  text_prefilter_threshold: 0.77\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REVIEW_RULES_DICT_PATH", path)
	t.Setenv("REVIEW_MAX_CONCURRENCY", "4")
	t.Setenv("REVIEW_REDIS_URL", "")
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Handler(strings.Repeat("r", 32), reader, nil); err != nil {
		t.Fatal(err)
	}
	if got := filingaudit.ActiveRulesDict().Thresholds; got.MaxCitationsPerCard != 2 || got.TextPrefilterThreshold != 0.77 {
		t.Fatalf("Handler 启动未应用 REVIEW_RULES_DICT_PATH: %+v", got)
	}
	if err := os.WriteFile(path, []byte("thresholds:\n  citation_lookup_threshold: 1.2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Handler(strings.Repeat("r", 32), reader, nil); err == nil {
		t.Fatal("越界阈值应阻止 Handler 构建")
	}
}

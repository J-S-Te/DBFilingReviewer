package filingaudit

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func restoreDefaultRulesDict(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if err := SetActiveRulesDict(DefaultRulesDict()); err != nil {
			t.Errorf("恢复默认规则词典失败: %v", err)
		}
	})
}

func writeRulesDictFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRulesDictDefaultEmbeddedLoad 用途 验证内嵌默认词典含全部已抽离规则并预编译归一化索引。
func TestRulesDictDefaultEmbeddedLoad(t *testing.T) {
	restoreDefaultRulesDict(t)
	dict := DefaultRulesDict()
	if dict == nil || ActiveRulesDict() == nil {
		t.Fatal("默认词典未加载")
	}
	if dict.Thresholds.MaxCitationsPerCard != 4 || dict.Thresholds.TextPrefilterThreshold != 0.85 ||
		dict.Thresholds.CitationLookupThreshold != 0.90 || DefaultPrefilterThreshold() != 0.85 {
		t.Fatalf("默认阈值不符: %+v", dict.Thresholds)
	}
	group := dict.TopologySynonymsFor(" waf ")
	if len(group) == 0 || group[0] != "Web应用防护" || !slices.Contains(group, "Web防火墙") {
		t.Fatalf("默认拓扑设备同义词缺失: %v", group)
	}
	if got := dict.CanonicalTopologyName("ＷＡＦ"); got != "Web应用防护" {
		t.Fatalf("全半角/大小写归一化失败: %q", got)
	}
	if len(dict.aliasToCanonical) == 0 || dict.CanonicalTopologyName("未登记设备") != "" {
		t.Fatal("未预编译 O(1) 反查索引")
	}
	if got := dict.CanonicalTerm("移动公共服务区"); got != "移动公众服务区" {
		t.Fatalf("区域异写归一化失败: %q", got)
	}
	if got := normalizeProtectionSubject("社会秩序和公众利益"); got != "社会秩序公共利益" {
		t.Fatalf("术语异写归一化失败: %q", got)
	}
	if !templateInstructionText("填写说明：根据数据量级在适合的量级处填写") ||
		templateInstructionText("本系统部署在业务区") {
		t.Fatal("模板说明过滤前缀未生效")
	}
	if !targetAssetNamesMatch("下一代防火墙", "边界防火墙") || !targetAssetNamesMatch("运维堡垒机", "堡垒机") {
		t.Fatal("默认设备同义词匹配失效")
	}
	if got := dict.CorrectTechnicalTypos("采用laaS"); got != "采用IaaS" {
		t.Fatalf("技术缩写错字改正失败: %q", got)
	}
	if got, ok := dict.TechnicalCorrection("laaS"); !ok || got != "IaaS" {
		t.Fatalf("认读技术缩写错字失败: %q %v", got, ok)
	}
	if _, err := hex.DecodeString(dict.digest); err != nil || len(dict.digest) != 64 ||
		dict.digest != RulesDictDigest() {
		t.Fatalf("默认词典 SHA-256 摘要无效: %q", dict.digest)
	}
}

// TestRulesDictExternalEnvOverrideAndNewSynonym 用途 验证 REVIEW_RULES_DICT_PATH 覆盖阈值/术语/前缀，
// 并且只改 YAML 新增行业设备同义词就能让现有匹配函数通过，同时自动改变配置指纹。
func TestRulesDictExternalEnvOverrideAndNewSynonym(t *testing.T) {
	restoreDefaultRulesDict(t)
	if targetAssetNamesMatch("数据库审计", "数据库审计平台") {
		t.Fatal("测试前该新同义词不应已有默认匹配")
	}
	baseRule := RuleProfile()
	baseModel := newDeepSeek(DeepSeekConfig{Model: "rules-dict-test", TimeoutSeconds: 30}, "k").Profile()
	baseDigest := RulesDictDigest()
	path := writeRulesDictFile(t, `
version: 1
topology_synonyms:
  - ["数据库审计", "数据库审计系统", "数据库审计平台"]
  - ["防火墙", "下一代防火墙", "边界防火墙", "边界防护墙"]
term_variants:
  - canonical: "生产管理区"
    variants: ["生产管理区域"]
technical_typos:
  PaaSS: "PaaS"
template_instruction_prefixes:
  - "仅内部填写"
thresholds:
  max_citations_per_card: 2
  text_prefilter_threshold: 0.91
  citation_lookup_threshold: 0.93
`)
	t.Setenv("REVIEW_RULES_DICT_PATH", path)
	if err := ApplyRulesDictFromEnv(); err != nil {
		t.Fatal(err)
	}
	dict := ActiveRulesDict()
	if dict.Thresholds != (RuleThresholds{2, 0.91, 0.93}) || DefaultPrefilterThreshold() != 0.91 {
		t.Fatalf("外部阈值未覆盖: %+v", dict.Thresholds)
	}
	if !targetAssetNamesMatch("数据库审计", "数据库审计平台") ||
		!targetAssetNamesMatch("WAF", "Web应用防护") || !targetAssetNamesMatch("边界防护墙", "防火墙") {
		t.Fatal("外部新增/覆盖设备同义词未生效或丢失内置组")
	}
	if got := dict.CanonicalTerm("移动生产管理区域"); got != "移动生产管理区" {
		t.Fatalf("外部术语异写未生效: %q", got)
	}
	if !templateInstructionText("仅内部填写：新前缀") || !templateInstructionText("填表说明") {
		t.Fatal("外部说明前缀未追加或丢失内置前缀")
	}
	if got := dict.CorrectTechnicalTypos("PaaSS"); got != "PaaS" {
		t.Fatalf("外部技术错字未生效: %q", got)
	}
	if dict.digest == baseDigest || RuleProfile() == baseRule || newDeepSeek(DeepSeekConfig{Model: "rules-dict-test", TimeoutSeconds: 30}, "k").Profile() == baseModel {
		t.Fatal("外部词典变化未进入规则/模型配置指纹")
	}
}

// TestRulesDictConfiguredLimitsAndThresholds 用途 验证发布卡片引用上限和预筛阈值使用加载后的词典值。
func TestRulesDictConfiguredLimitsAndThresholds(t *testing.T) {
	restoreDefaultRulesDict(t)
	dict, err := LoadRulesDictYAML([]byte("thresholds:\n  max_citations_per_card: 2\n  text_prefilter_threshold: 0.7\n  citation_lookup_threshold: 0.8\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := SetActiveRulesDict(dict); err != nil {
		t.Fatal(err)
	}
	var evidence []Evidence
	for _, quote := range []string{"引用一", "引用二", "引用三"} {
		evidence = append(evidence, Evidence{AttachmentID: "a", FileName: "报告.docx", Location: "第 1 段", Quote: quote})
	}
	preview := buildConclusionCitationPreview(AuditConclusion{ID: "card", Evidence: evidence}, conclusionSourceIndex{})
	if preview == nil || len(preview.Evidence) != 2 {
		t.Fatalf("发布卡片引用上限未读取词典: %+v", preview)
	}
	if DefaultPrefilterThreshold() != 0.7 || dict.Thresholds.CitationLookupThreshold != 0.8 {
		t.Fatal("预筛/回查阈值未读取词典")
	}
}

// TestRulesDictRejectsInvalidYAMLAndThresholds 用途 验证非法 YAML、未知字段及越界阈值在加载/启动阶段报错，
// 失败加载不会替换当前生效词典。
func TestRulesDictRejectsInvalidYAMLAndThresholds(t *testing.T) {
	restoreDefaultRulesDict(t)
	before := RulesDictDigest()
	for _, raw := range []string{
		"thresholds: [",
		"thresholds:\n  max_citations_per_card: 0\n",
		"thresholds:\n  max_citations_per_card: 21\n",
		"thresholds:\n  text_prefilter_threshold: 0\n",
		"thresholds:\n  text_prefilter_threshold: 1.1\n",
		"thresholds:\n  citation_lookup_threshold: -0.1\n",
		"thresholds:\n  text_prefilter_threshold: .nan\n",
		"thresholds:\n  unknown_threshold: 0.9\n",
		"version: 99\n",
		"topology_synonyms:\n  - [\"只有一项\"]\n",
	} {
		if _, err := LoadRulesDictYAML([]byte(raw)); err == nil {
			t.Errorf("非法规则词典未报错: %q", raw)
		}
	}
	path := writeRulesDictFile(t, "thresholds:\n  text_prefilter_threshold: 1.5\n")
	t.Setenv("REVIEW_RULES_DICT_PATH", path)
	if err := ApplyRulesDictFromEnv(); err == nil {
		t.Fatal("越界阈值应让启动加载失败")
	}
	if RulesDictDigest() != before {
		t.Fatal("失败加载改变了当前生效词典")
	}
}

// TestRulesDictConfiguredTechnicalTypoNormalization 用途 验证表格选项归一化也读取词典中的技术缩写错字。
func TestRulesDictConfiguredTechnicalTypoNormalization(t *testing.T) {
	restoreDefaultRulesDict(t)
	dict, err := LoadRulesDictYAML([]byte("technical_typos:\n  laaS: IaaS\n  laaZ: IaaS\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := SetActiveRulesDict(dict); err != nil {
		t.Fatal(err)
	}
	if got := normalizedBranchChoice("laaS"); got != "iaas" {
		t.Fatalf("错字 laaS 应规范为 IaaS: %q", got)
	}
	if got := normalizedBranchChoice("基础设施即服务laaZ"); got != "iaas" {
		t.Fatalf("标准选项长名的技术缩写错字未归一: %q", got)
	}
	if got := normalizedBranchChoice("采用laaZ服务"); got != "采用iaas服务" {
		t.Fatalf("表格选项内的技术缩写错字未归一: %q", got)
	}
}

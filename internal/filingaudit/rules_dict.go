package filingaudit

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"gopkg.in/yaml.v3"
)

//go:embed policy/default_rules_dict.yaml
var defaultRulesDictYAML []byte

const (
	currentRulesDictVersion = 1
	maxRuleDictCitationSize = 20
)

// RuleThresholds 保存来自规则词典的关键业务阈值，修改后进入审核配置指纹。
type RuleThresholds struct {
	MaxCitationsPerCard     int     `yaml:"max_citations_per_card" json:"max_citations_per_card"`
	TextPrefilterThreshold  float64 `yaml:"text_prefilter_threshold" json:"text_prefilter_threshold"`
	CitationLookupThreshold float64 `yaml:"citation_lookup_threshold" json:"citation_lookup_threshold"`
}

// RuleTermVariant 用途 表示一组区域或术语的规范写法与异写写法。
type RuleTermVariant struct {
	Canonical string   `yaml:"canonical" json:"canonical"`
	Variants  []string `yaml:"variants" json:"variants"`
}

// RulesDict 是不可变的规则词典快照。规范化索引在加载时一次建立，运行期只读。
type RulesDict struct {
	Version                     int               `json:"version"`
	TopologySynonyms            [][]string        `json:"topologySynonyms"`
	TermVariants                []RuleTermVariant `json:"termVariants"`
	TechnicalTypos              map[string]string `json:"technicalTypos"`
	TemplateInstructionPrefixes []string          `json:"templateInstructionPrefixes"`
	Thresholds                  RuleThresholds    `json:"thresholds"`

	digest               string
	aliasToCanonical     map[string]string
	synonymGroupByKey    map[string]int
	termAliasToCanonical map[string]string
	termReplacer         *strings.Replacer
	technicalReplacer    *strings.Replacer
	technicalAliases     map[string]string
}

type rulesDictValues struct {
	Version                     int               `yaml:"version"`
	TopologySynonyms            [][]string        `yaml:"topology_synonyms"`
	TermVariants                []RuleTermVariant `yaml:"term_variants"`
	TechnicalTypos              map[string]string `yaml:"technical_typos"`
	TemplateInstructionPrefixes []string          `yaml:"template_instruction_prefixes"`
	Thresholds                  RuleThresholds    `yaml:"thresholds"`
}

type rulesThresholdsPatch struct {
	MaxCitationsPerCard     *int     `yaml:"max_citations_per_card"`
	TextPrefilterThreshold  *float64 `yaml:"text_prefilter_threshold"`
	CitationLookupThreshold *float64 `yaml:"citation_lookup_threshold"`
}

type rulesDictPatch struct {
	Version                     *int                  `yaml:"version"`
	TopologySynonyms            *[][]string           `yaml:"topology_synonyms"`
	TermVariants                *[]RuleTermVariant    `yaml:"term_variants"`
	TechnicalTypos              *map[string]string    `yaml:"technical_typos"`
	TemplateInstructionPrefixes *[]string             `yaml:"template_instruction_prefixes"`
	Thresholds                  *rulesThresholdsPatch `yaml:"thresholds"`
}

var (
	activeRulesDict       atomic.Pointer[RulesDict]
	defaultRulesDictOnce  sync.Once
	defaultRulesDictCache *RulesDict
	defaultRulesDictErr   error
)

// ActiveRulesDict 用途 返回本进程当前生效的只读规则词典，O(1) 取得加载时建好的索引。
func ActiveRulesDict() *RulesDict { return activeRulesDict.Load() }

// RulesDictDigest 用途 返回当前生效词典的 SHA-256 十六进制摘要，用于配置指纹和续审范围。
func RulesDictDigest() string {
	if dict := ActiveRulesDict(); dict != nil {
		return dict.digest
	}
	return ""
}

// DefaultRulesDict 用途 返回内嵌默认规则词典；未设置外部配置时服务只使用该不可变快照。
func DefaultRulesDict() *RulesDict {
	defaultRulesDictOnce.Do(func() {
		var values rulesDictValues
		if err := decodeRulesYAML(defaultRulesDictYAML, &values); err != nil {
			defaultRulesDictErr = fmt.Errorf("解析内置规则词典失败: %w", err)
			return
		}
		defaultRulesDictCache, defaultRulesDictErr = compileRulesDict(values)
	})
	if defaultRulesDictErr != nil {
		panic(defaultRulesDictErr)
	}
	return defaultRulesDictCache
}

func init() {
	activeRulesDict.Store(DefaultRulesDict())
}

// LoadRulesDictYAML 用途 以内嵌词典为底叠加外部 YAML 覆盖；未给字段继承内置值。
// 参数 raw 为单个 YAML 文档；同义词/异写按规范名替换或追加，阈值按字段覆盖。
// 返回值 预编译的不可变词典；YAML 非法、未知字段、空名称或越界阈值时返回错误。
func LoadRulesDictYAML(raw []byte) (*RulesDict, error) {
	base, err := builtinRulesValues()
	if err != nil {
		return nil, err
	}
	values, err := applyRulesDictYAML(base, raw)
	if err != nil {
		return nil, err
	}
	return compileRulesDict(values)
}

// LoadRulesDictFile 用途 从部署端 YAML 文件加载外部覆盖；文件不可读与内容非法均报错。
func LoadRulesDictFile(path string) (*RulesDict, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取规则词典失败: %w", err)
	}
	return LoadRulesDictYAML(raw)
}

// SetActiveRulesDict 用途 切换本进程生效的只读词典；仅供启动加载与测试使用。
// 参数 dict 为加载器返回的完整词典，nil 会被拒绝。
func SetActiveRulesDict(dict *RulesDict) error {
	if dict == nil || dict.digest == "" {
		return errors.New("规则词典不能为空")
	}
	activeRulesDict.Store(dict)
	return nil
}

// ApplyRulesDictFromEnvIfConfigured 用途 供 HTTP Handler 等入口按已设置的 REVIEW_RULES_DICT_PATH 刷新词典。
// 未设置时不改变已生效词典，避免调用方显式 SetActiveRulesDict 后被悄然复位。
func ApplyRulesDictFromEnvIfConfigured() error {
	if strings.TrimSpace(os.Getenv("REVIEW_RULES_DICT_PATH")) == "" {
		return nil
	}
	return ApplyRulesDictFromEnv()
}

// ApplyRulesDictFromEnv 用途 在服务启动时应用 REVIEW_RULES_DICT_PATH；未设置时恢复默认词典。
// 返回值 文件读取、YAML 解析或阈值校验错误，让进程启动失败而不是静默使用错误规则。
func ApplyRulesDictFromEnv() error {
	path := strings.TrimSpace(os.Getenv("REVIEW_RULES_DICT_PATH"))
	if path == "" {
		return SetActiveRulesDict(DefaultRulesDict())
	}
	dict, err := LoadRulesDictFile(path)
	if err != nil {
		return err
	}
	return SetActiveRulesDict(dict)
}

func builtinRulesValues() (rulesDictValues, error) {
	var values rulesDictValues
	if err := decodeRulesYAML(defaultRulesDictYAML, &values); err != nil {
		return values, fmt.Errorf("解析内置规则词典失败: %w", err)
	}
	return values, nil
}

func decodeRulesYAML(raw []byte, target any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("只允许一个 YAML 文档")
		}
		return err
	}
	return nil
}

func applyRulesDictYAML(base rulesDictValues, raw []byte) (rulesDictValues, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return base, nil
	}
	var patch rulesDictPatch
	if err := decodeRulesYAML(raw, &patch); err != nil {
		return base, fmt.Errorf("解析外部规则词典失败: %w", err)
	}
	if patch.Version != nil && *patch.Version != currentRulesDictVersion {
		return base, fmt.Errorf("规则词典 version 只支持 %d", currentRulesDictVersion)
	}
	out := base
	if patch.TopologySynonyms != nil {
		out.TopologySynonyms = mergeSynonymGroups(base.TopologySynonyms, *patch.TopologySynonyms)
	}
	if patch.TermVariants != nil {
		out.TermVariants = mergeTermVariants(base.TermVariants, *patch.TermVariants)
	}
	if patch.TechnicalTypos != nil {
		out.TechnicalTypos = cloneStringMap(base.TechnicalTypos)
		for wrong, correct := range *patch.TechnicalTypos {
			out.TechnicalTypos[wrong] = correct
		}
	}
	if patch.TemplateInstructionPrefixes != nil {
		out.TemplateInstructionPrefixes = append([]string(nil), base.TemplateInstructionPrefixes...)
		for _, prefix := range *patch.TemplateInstructionPrefixes {
			prefix = strings.TrimSpace(prefix)
			if prefix == "" {
				return base, errors.New("模板说明过滤前缀不能为空")
			}
			if !slices.Contains(out.TemplateInstructionPrefixes, prefix) {
				out.TemplateInstructionPrefixes = append(out.TemplateInstructionPrefixes, prefix)
			}
		}
	}
	if patch.Thresholds != nil {
		if patch.Thresholds.MaxCitationsPerCard != nil {
			out.Thresholds.MaxCitationsPerCard = *patch.Thresholds.MaxCitationsPerCard
		}
		if patch.Thresholds.TextPrefilterThreshold != nil {
			out.Thresholds.TextPrefilterThreshold = *patch.Thresholds.TextPrefilterThreshold
		}
		if patch.Thresholds.CitationLookupThreshold != nil {
			out.Thresholds.CitationLookupThreshold = *patch.Thresholds.CitationLookupThreshold
		}
	}
	return out, nil
}

func mergeSynonymGroups(base, extra [][]string) [][]string {
	out := cloneStringGroups(base)
	index := make(map[string]int, len(out))
	for i, group := range out {
		if len(group) > 0 {
			index[topologyLabelKey(group[0])] = i
		}
	}
	for _, group := range cloneStringGroups(extra) {
		if len(group) == 0 {
			continue
		}
		key := topologyLabelKey(group[0])
		if i, ok := index[key]; ok {
			out[i] = group
		} else {
			index[key] = len(out)
			out = append(out, group)
		}
	}
	return out
}

func mergeTermVariants(base, extra []RuleTermVariant) []RuleTermVariant {
	out := append([]RuleTermVariant(nil), base...)
	index := make(map[string]int, len(out))
	for i, group := range out {
		index[comparable(group.Canonical)] = i
	}
	for _, group := range extra {
		key := comparable(group.Canonical)
		if i, ok := index[key]; ok {
			out[i] = group
		} else {
			index[key] = len(out)
			out = append(out, group)
		}
	}
	return out
}

func cloneStringGroups(groups [][]string) [][]string {
	out := make([][]string, len(groups))
	for i := range groups {
		out[i] = append([]string(nil), groups[i]...)
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func compileRulesDict(values rulesDictValues) (*RulesDict, error) {
	values.Version = currentRulesDictVersion
	if err := validateRulesThresholds(values.Thresholds); err != nil {
		return nil, err
	}
	dict := &RulesDict{
		Version:                     values.Version,
		TopologySynonyms:            cloneStringGroups(values.TopologySynonyms),
		TermVariants:                append([]RuleTermVariant(nil), values.TermVariants...),
		TechnicalTypos:              cloneStringMap(values.TechnicalTypos),
		TemplateInstructionPrefixes: append([]string(nil), values.TemplateInstructionPrefixes...),
		Thresholds:                  values.Thresholds,
		aliasToCanonical:            make(map[string]string, len(values.TopologySynonyms)),
		synonymGroupByKey:           make(map[string]int, len(values.TopologySynonyms)),
		termAliasToCanonical:        make(map[string]string),
		technicalAliases:            make(map[string]string),
	}
	for i, group := range values.TopologySynonyms {
		if len(group) < 2 {
			return nil, fmt.Errorf("规则词典 topology_synonyms 第 %d 组至少包含两个写法", i+1)
		}
		canonical := strings.TrimSpace(group[0])
		if canonical == "" {
			return nil, fmt.Errorf("规则词典 topology_synonyms 第 %d 组缺少规范名称", i+1)
		}
		for _, alias := range group {
			key := topologyLabelKey(alias)
			if key == "" {
				return nil, fmt.Errorf("规则词典 topology_synonyms 第 %d 组包含空别名", i+1)
			}
			if earlier, exists := dict.aliasToCanonical[key]; exists && earlier != canonical {
				return nil, fmt.Errorf("规则词典拓扑别名冲突: %q", alias)
			}
			dict.aliasToCanonical[key] = canonical
			dict.synonymGroupByKey[key] = i
		}
	}

	var termPairs []string
	for i, group := range values.TermVariants {
		canonical := strings.TrimSpace(group.Canonical)
		canonicalKey := comparable(canonical)
		if canonicalKey == "" || len(group.Variants) == 0 {
			return nil, fmt.Errorf("规则词典 term_variants 第 %d 组缺少规范写法或异写写法", i+1)
		}
		if existing, ok := dict.termAliasToCanonical[canonicalKey]; ok && existing != canonicalKey {
			return nil, fmt.Errorf("规则词典术语规范写法冲突: %q", canonical)
		}
		dict.termAliasToCanonical[canonicalKey] = canonicalKey
		for _, variant := range group.Variants {
			key := comparable(variant)
			if key == "" || key == canonicalKey {
				return nil, fmt.Errorf("规则词典 term_variants 第 %d 组含空或与规范写法相同的异写", i+1)
			}
			if existing, ok := dict.termAliasToCanonical[key]; ok && existing != canonicalKey {
				return nil, fmt.Errorf("规则词典术语异写冲突: %q", variant)
			}
			dict.termAliasToCanonical[key] = canonicalKey
			termPairs = append(termPairs, key, canonicalKey)
		}
	}
	if len(termPairs) > 0 {
		dict.termReplacer = strings.NewReplacer(sortReplacerPairs(termPairs)...)
	}

	var technicalPairs []string
	for wrong, correct := range values.TechnicalTypos {
		key, corrected := topologyLabelKey(wrong), strings.TrimSpace(correct)
		if key == "" || corrected == "" || topologyLabelKey(corrected) == key {
			return nil, fmt.Errorf("规则词典 technical_typos 含无效条目 %q", wrong)
		}
		if existing, ok := dict.technicalAliases[key]; ok && existing != corrected {
			return nil, fmt.Errorf("规则词典技术错字冲突: %q", wrong)
		}
		dict.TechnicalTypos[wrong] = corrected
		dict.technicalAliases[key] = corrected
		technicalPairs = append(technicalPairs, wrong, corrected)
	}
	if len(technicalPairs) > 0 {
		dict.technicalReplacer = strings.NewReplacer(sortReplacerPairs(technicalPairs)...)
	}
	for _, prefix := range dict.TemplateInstructionPrefixes {
		if strings.TrimSpace(prefix) == "" {
			return nil, errors.New("规则词典 template_instruction_prefixes 不能为空")
		}
	}

	raw, err := json.Marshal(dict)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	dict.digest = hex.EncodeToString(sum[:])
	return dict, nil
}

func sortReplacerPairs(pairs []string) []string {
	type entry struct{ old, new string }
	entries := make([]entry, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		entries = append(entries, entry{pairs[i], pairs[i+1]})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if len(entries[i].old) != len(entries[j].old) {
			return len(entries[i].old) > len(entries[j].old)
		}
		return entries[i].old < entries[j].old
	})
	result := make([]string, 0, len(pairs))
	for _, item := range entries {
		result = append(result, item.old, item.new)
	}
	return result
}

func validateRulesThresholds(t RuleThresholds) error {
	if t.MaxCitationsPerCard < 1 || t.MaxCitationsPerCard > maxRuleDictCitationSize {
		return fmt.Errorf("规则词典 thresholds.max_citations_per_card 只接受 1–%d", maxRuleDictCitationSize)
	}
	for name, value := range map[string]float64{
		"thresholds.text_prefilter_threshold":  t.TextPrefilterThreshold,
		"thresholds.citation_lookup_threshold": t.CitationLookupThreshold,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > 1 {
			return fmt.Errorf("规则词典 %s 只接受 (0, 1] 的阈值", name)
		}
	}
	return nil
}

// TopologySynonymsFor 用途 以 O(1) 归一化反查取得设备名的完整同义词组。
// 参数 name 为图像或报告里的设备称呼；忽略大小写、全半角与空白。
// 返回值 含规范名称的同义组副本，未登记时为空。
func (d *RulesDict) TopologySynonymsFor(name string) []string {
	if d == nil {
		return nil
	}
	if index, ok := d.synonymGroupByKey[topologyLabelKey(name)]; ok {
		return append([]string(nil), d.TopologySynonyms[index]...)
	}
	return nil
}

// CanonicalTopologyName 用途 返回归一化后设备名对应的规范名称。
// 参数 name 为原始设备称谓，返回空表示未登记同义词。
func (d *RulesDict) CanonicalTopologyName(name string) string {
	if d == nil {
		return ""
	}
	return d.aliasToCanonical[topologyLabelKey(name)]
}

// CanonicalTerm 用途 通过预编译的异写别名与替换器统一区域/术语写法。
// 参数 text 为已抓取的区域名或论证客体文本，返回忽略大小写和空白后的规范文本。
func (d *RulesDict) CanonicalTerm(text string) string {
	key := comparable(text)
	if d == nil {
		return key
	}
	if canonical, ok := d.termAliasToCanonical[key]; ok {
		return canonical
	}
	if d.termReplacer != nil {
		return d.termReplacer.Replace(key)
	}
	return key
}

// TemplateInstructionText 用途 判断文本是否为模板说明/示例提示，避免把印刷提示当成实填值。
func (d *RulesDict) TemplateInstructionText(text string) bool {
	if d == nil {
		return false
	}
	return containsOne(text, d.TemplateInstructionPrefixes)
}

// CorrectTechnicalTypos 用途 按词典把常见技术缩写错字替换为规范写法。
// 参数 text 为原始文字；仅为纠错提示和表格选项归一化服务，不修改证据原文。
func (d *RulesDict) CorrectTechnicalTypos(text string) string {
	if d == nil || d.technicalReplacer == nil {
		return text
	}
	return d.technicalReplacer.Replace(text)
}

// TechnicalCorrection 用途 按忽略大小写/空白的键查询一个技术错字的规范改正词。
func (d *RulesDict) TechnicalCorrection(wrong string) (string, bool) {
	if d == nil {
		return "", false
	}
	correct, ok := d.technicalAliases[topologyLabelKey(wrong)]
	return correct, ok
}

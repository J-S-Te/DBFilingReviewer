package filingaudit

import (
	"fmt"
	"slices"
	"strings"
)

// reviewIssueLedger 是终审结论的统一发布台账。
// 所有来源的子项、综合审核和文字质量意见先形成同一组问题；归纳与待核去向只在此处完成，
// 发布层不再按业务特例另加合并函数。对外仍使用 AuditConclusion 结构，兼容既有 JSON 契约。
type reviewIssueLedger struct {
	items []AuditConclusion
}

func newReviewIssueLedger(items []AuditConclusion) *reviewIssueLedger {
	out := slices.Clone(items)
	for i := range out {
		out[i].Evidence = slices.Clone(out[i].Evidence)
		out[i].ReviewLocations = slices.Clone(out[i].ReviewLocations)
		out[i].Sources = slices.Clone(out[i].Sources)
		out[i].RuleIDs = slices.Clone(out[i].RuleIDs)
	}
	return &reviewIssueLedger{items: out}
}

// consolidateRepeated 用途 在一个入口内归纳所有重复审核问题：待核按同因同检查点，质量意见按同文案同引文。
// 参数 无，使用台账中的终审结论。
// 返回值 无，原地替换台账条目。
func (ledger *reviewIssueLedger) consolidateRepeated() {
	ledger.mergeBusinessReviews()
	result := make([]AuditConclusion, 0, len(ledger.items))
	titles := make(map[int][]string)
	for _, item := range ledger.items {
		switch {
		case groupablePendingConclusion(item):
			match := -1
			for index := range result {
				if groupablePendingConclusion(result[index]) && repeatedPendingConclusionMatch(result[index], item) {
					match = index
					break
				}
			}
			if match >= 0 {
				mergeRepeatedConclusion(&result[match], item, false)
				titles[match] = append(titles[match], item.Title)
				continue
			}
			result = append(result, item)
			titles[len(result)-1] = []string{item.Title}
		case item.Quality:
			key := repeatedQualityConclusionKey(item)
			match := -1
			if key != "" {
				for index := range result {
					if result[index].Quality && repeatedQualityConclusionKey(result[index]) == key {
						match = index
						break
					}
				}
			}
			if match >= 0 {
				mergeRepeatedConclusion(&result[match], item, true)
				continue
			}
			result = append(result, item)
		default:
			result = append(result, item)
		}
	}
	for index, groupTitles := range titles {
		if len(groupTitles) > 1 {
			result[index].Title = groupedPendingConclusionTitle(groupTitles)
		}
	}
	ledger.items = result
}

// mergeBusinessReviews 用途 归并同一事实的业务待核，已确认的定级问题保留原判和原始标识。
// 参数 无，读取当前台账，人工结论、历史项和证据不同的事项保持独立。
// 返回值 无，先固定本地检查依据，来源顺序不影响匹配。
func (ledger *reviewIssueLedger) mergeBusinessReviews() {
	var merged []bool
	for i := range ledger.items {
		prior := &ledger.items[i]
		if !isReasoningCheck(prior.CheckKey) || prior.CarriedOver ||
			prior.Conclusion != "pending" && prior.Conclusion != "defect" {
			continue
		}
		check := AuditSubcheck{Key: prior.CheckKey, Evidence: prior.Evidence}
		for j, item := range ledger.items {
			if i == j || merged != nil && merged[j] || isBusinessCheck(item.CheckKey) ||
				item.CarriedOver || item.Conflict != "" || item.Conclusion != "pending" && item.Conclusion != "defect" ||
				(!slices.Contains(item.Sources, "AI") && !slices.Contains(item.Sources, "全面审核")) ||
				slices.Contains(item.Sources, "human") || !repeatsBusinessCheck(check, item.Reason, item.Evidence) {
				continue
			}
			if prior.Conclusion == "pending" && item.Conclusion == "defect" {
				if !strings.HasPrefix(check.Key, impactReviewPrefix) {
					continue
				}
				mergeRepeatedConclusion(&item, *prior, false)
				*prior = item
			} else {
				mergeRepeatedConclusion(prior, item, false)
			}
			if merged == nil {
				merged = make([]bool, len(ledger.items))
			}
			merged[j] = true
		}
	}
	if merged != nil {
		out := ledger.items[:0]
		for i, item := range ledger.items {
			if !merged[i] {
				out = append(out, item)
			}
		}
		ledger.items = out
	}
}

// mergeRepeatedConclusion 用途 将同一问题的新来源并入首个结论，保留首个 ID 和证据定位。
// 参数 prior 为已保留结论，item 为同事实新结论；carriedOver 允许传递历史复核标记。
// 返回值 无。
func mergeRepeatedConclusion(prior *AuditConclusion, item AuditConclusion, carriedOver bool) {
	if prior.Blocker == "" {
		prior.Blocker = item.Blocker
	}
	if carriedOver {
		prior.CarriedOver = prior.CarriedOver || item.CarriedOver
	}
	mergeConclusionSources(prior, item)
	for _, source := range item.Sources {
		if !slices.Contains(prior.Sources, source) {
			prior.Sources = append(prior.Sources, source)
		}
	}
	for _, rule := range item.RuleIDs {
		if !slices.Contains(prior.RuleIDs, rule) {
			prior.RuleIDs = append(prior.RuleIDs, rule)
		}
	}
}

// routePendingKinds 用途 从覆盖缺口账本派生每张 pending 卡唯一的去向；未登记缺口的待核不冒充技术故障。
// 参数 gaps 为已经分类的覆盖缺口。
// 返回值 无。只有 coverage.gaps 明确为 technical 的键才产生 technical；其余未登记缺口的待核为 material。
func (ledger *reviewIssueLedger) routePendingKinds(gaps []CoverageGap) {
	type scope struct{ rule, check, key string }
	priority := map[string]int{"material": 1, "external": 2, "technical": 3}
	kinds := make(map[scope]string, len(gaps))
	for _, gap := range gaps {
		if gap.ScopeOnly || gap.SubcheckKey == "" || gap.SubcheckScopeKey == "" {
			continue
		}
		key := scope{gap.SubcheckRuleID, gap.SubcheckKey, gap.SubcheckScopeKey}
		if priority[gap.ReviewKind] > priority[kinds[key]] {
			kinds[key] = gap.ReviewKind
		}
	}
	for i := range ledger.items {
		card := &ledger.items[i]
		card.ReviewKind = ""
		card.ReviewCategory = ""
		if card.Conclusion != "pending" {
			continue
		}
		for _, rule := range card.RuleIDs {
			kind := kinds[scope{rule, card.CheckKey, card.ScopeKey}]
			if priority[kind] > priority[card.ReviewKind] {
				card.ReviewKind = kind
			}
		}
		if card.ReviewKind == "" {
			// 没有技术缺口登记，不能把普通待核（如缺少可配对日期）显示成模型执行失败。
			card.ReviewKind = "material"
		}
		if card.routineManual(gaps) {
			card.ReviewCategory = routineManualCategory
		}
	}
}

// ValidateReviewIssueLedger 用途 发布后校验台账不变量，把曾经靠人工发现的同类问题变成门禁。
// 参数 coverage 为终审覆盖结果。
// 返回值 不变量违反说明；空切片表示通过。只读，不修改输入。
func ValidateReviewIssueLedger(coverage *Coverage) []string {
	if coverage == nil {
		return []string{"coverage is nil"}
	}
	var problems []string
	ledger := newReviewIssueLedger(coverage.Conclusions)
	before := len(ledger.items)
	ledger.consolidateRepeated()
	if len(ledger.items) != before {
		problems = append(problems, fmt.Sprintf("终审台账仍有 %d 条可归纳的重复问题", before-len(ledger.items)))
	}
	if coverage.Quality != nil {
		qualityCards := 0
		for _, item := range coverage.Conclusions {
			if item.Quality && item.Conclusion != "defect" {
				qualityCards++
			}
		}
		if qualityCards > len(coverage.Quality.Findings) {
			problems = append(problems, fmt.Sprintf("质量卡 %d 张多于质量意见 %d 条", qualityCards, len(coverage.Quality.Findings)))
		}
	}
	technicalGaps := make(map[string][]string)
	for _, gap := range coverage.Gaps {
		if gap.ReviewKind == "technical" && gap.SubcheckKey != "" && gap.SubcheckScopeKey != "" {
			technicalGaps[gap.SubcheckKey+"\x00"+gap.SubcheckScopeKey] = append(technicalGaps[gap.SubcheckKey+"\x00"+gap.SubcheckScopeKey], gap.SubcheckRuleID)
		}
	}
	for _, item := range coverage.Conclusions {
		if item.Conclusion != "pending" || item.ReviewKind == "" {
			continue
		}
		if item.ReviewKind == "technical" {
			rules := technicalGaps[item.CheckKey+"\x00"+item.ScopeKey]
			if len(rules) == 0 || !slices.ContainsFunc(item.RuleIDs, func(rule string) bool { return slices.Contains(rules, rule) }) {
				problems = append(problems, fmt.Sprintf("待核结论 %q 标为 technical，但没有同检查点/范围的技术缺口", item.Title))
			}
		}
	}
	return problems
}

// repeatedQualityConclusionKey 用途 用质量标题、结论、原文意见和实际引文判定是否同一处文字问题。
// 参数 item 为一条终审结论。
// 返回值 仅质量意见可归纳时返回规范键；不同错词即使共用“错词”这类泛化意见也不会误并。
func repeatedQualityConclusionKey(item AuditConclusion) string {
	if !item.Quality || item.Conclusion == "" || strings.TrimSpace(item.Reason) == "" {
		return ""
	}
	quotes := make([]string, 0, len(item.Evidence))
	for _, ref := range item.Evidence {
		if quote := auditConclusionTextKey(ref.Quote); quote != "" {
			quotes = append(quotes, quote)
		}
	}
	slices.Sort(quotes)
	quotes = slices.Compact(quotes)
	if len(quotes) == 0 {
		return ""
	}
	return strings.Join([]string{item.Domain, item.Title, item.Conclusion,
		auditConclusionTextKey(item.Reason), strings.Join(quotes, "\x01")}, "\x00")
}

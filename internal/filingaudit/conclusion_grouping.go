package filingaudit

import (
	"fmt"
	"slices"
	"strings"
)

// groupRepeatedPendingConclusions 用途 将同对象、同检查点、同原因且证据相交的待核结论归纳为一张卡。
// 参数 items 为已绑定的所有终审结论，通常来自综合审核发布之后。
// 返回值 保留首个结论及其 ID，合并其余结论的证据、来源和规则编号，并用同类数量改写标题。
func groupRepeatedPendingConclusions(items []AuditConclusion) []AuditConclusion {
	result := make([]AuditConclusion, 0, len(items))
	titles := make(map[int][]string)
	for _, item := range items {
		if !groupablePendingConclusion(item) {
			result = append(result, item)
			continue
		}
		match := -1
		for index := range result {
			if repeatedPendingConclusionMatch(result[index], item) {
				match = index
				break
			}
		}
		if match < 0 {
			result = append(result, item)
			titles[len(result)-1] = []string{item.Title}
			continue
		}
		prior := &result[match]
		if prior.Blocker == "" {
			prior.Blocker = item.Blocker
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
		titles[match] = append(titles[match], item.Title)
	}
	for index, groupTitles := range titles {
		if len(groupTitles) > 1 {
			result[index].Title = groupedPendingConclusionTitle(groupTitles)
		}
	}
	return result
}

// groupablePendingConclusion 用途 限定只有未完成、范围明确、未带其他冲突的检查点结论才参加同因归纳。
// 参数 item 为一条终审结论。
// 返回值 可参加归纳时为真，质量意见、携带结论和占位项保持在原位置。
func groupablePendingConclusion(item AuditConclusion) bool {
	return item.Conclusion == "pending" && item.CheckKey != "" && item.ScopeKey != "" &&
		strings.TrimSpace(item.Reason) != "" && !item.Quality && !item.CarriedOver &&
		!item.placeholder && item.Conflict == "" && item.Blocker != "object"
}

// repeatedPendingConclusionMatch 用途 判断两条待核结论是否属于同一待核问题的不同分项。
// 参数 prior 为已保留的结论，item 为新的候选结论。
// 返回值 同域、同检查点、同对象范围、同原因且存在同一原件位置的证据交集时为真。
func repeatedPendingConclusionMatch(prior, item AuditConclusion) bool {
	if prior.Domain != item.Domain || prior.CheckKey != item.CheckKey || prior.ScopeKey != item.ScopeKey {
		return false
	}
	if conclusionScopesConflict(prior, item) || differentConclusionCardFacts(prior, item) {
		return false
	}
	if auditConclusionTextKey(prior.Reason) != auditConclusionTextKey(item.Reason) {
		return false
	}
	if prior.owner != "" && item.owner != "" && prior.owner != item.owner {
		return false
	}
	if prior.checkpointScope != "" && item.checkpointScope != "" && prior.checkpointScope != item.checkpointScope {
		return false
	}
	if len(prior.Evidence) < 2 || len(item.Evidence) < 2 {
		return false
	}
	return auditConclusionEvidenceOverlap(prior.Evidence, item.Evidence) ||
		auditConclusionSameLocation(prior.Evidence, item.Evidence)
}

// groupedPendingConclusionTitle 用途 用同组标题的公共前缀生成可读的同类待核标题。
// 参数 titles 为同组原始标题。
// 返回值 带同类数量的标题；无公共分隔前缀时退回通用标题。
func groupedPendingConclusionTitle(titles []string) string {
	if len(titles) == 0 {
		return ""
	}
	prefix := titles[0]
	for _, title := range titles[1:] {
		prefix = runePrefix(prefix, title)
	}
	if index := strings.LastIndex(prefix, " · "); index >= 0 {
		prefix = prefix[:index+3]
	} else {
		prefix = ""
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return fmt.Sprintf("%d 项同类待核", len(titles))
	}
	return prefix + " " + fmt.Sprintf("%d 项同类待核", len(titles))
}

// runePrefix 用途 求两个标题的公共前缀而不截断多字节字符。
// 参数 left、right 为两个标题。
// 返回值 共同前缀。
func runePrefix(left, right string) string {
	a, b := []rune(left), []rune(right)
	limit := min(len(a), len(b))
	for index := 0; index < limit; index++ {
		if a[index] != b[index] {
			return string(a[:index])
		}
	}
	return string(a[:limit])
}

// groupRepeatedQualityConclusions 用途 将同一质量意见在多个原件位置的重复表述归纳为一张待核卡。
// 参数 items 为已绑定原件坐标的终审结论。
// 返回值 保留首个质量意见的 ID，合并同文案、同证据引文的质量结论。
func groupRepeatedQualityConclusions(items []AuditConclusion) []AuditConclusion {
	result := make([]AuditConclusion, 0, len(items))
	groups := make(map[string]int)
	for _, item := range items {
		key := repeatedQualityConclusionKey(item)
		if key == "" {
			result = append(result, item)
			continue
		}
		if index, ok := groups[key]; ok {
			prior := &result[index]
			if prior.Blocker == "" {
				prior.Blocker = item.Blocker
			}
			prior.CarriedOver = prior.CarriedOver || item.CarriedOver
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
			continue
		}
		groups[key] = len(result)
		result = append(result, item)
	}
	return result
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

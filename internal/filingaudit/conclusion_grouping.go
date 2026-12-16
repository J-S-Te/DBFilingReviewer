package filingaudit

import (
	"fmt"
	"strings"
)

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

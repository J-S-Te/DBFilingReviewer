package filingaudit

import (
	"slices"
	"strings"
)

// genericReceiptPlaceholderReason 用途 识别没有给出具体事实的通用“未收到回执”提示。
// 参数 reason 为待核卡的原因文本。
// 返回值 属于通用占位提示时为真，不把指向具体字段和日期的待核误当占位。
func genericReceiptPlaceholderReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "请核对原件是否明确记载本检查项所需内容。",
		"请查验原件中本检查项的填写情况。",
		"请核对原件中本项的实填内容；目前无法确认引用位置或字段对应关系。",
		"已登记审核职责，尚未收到可验证的检查点回执":
		return true
	}
	return false
}

// consolidatePlaceholderPending 用途 把同规则同检查点的通用占位待核并入已有具体待核卡。
// 参数 items 为终审前的统一结论。
// 返回值 删除可由同检查点具体待核解释的占位，并把其证据与来源并入保留卡。
func consolidatePlaceholderPending(items []AuditConclusion) []AuditConclusion {
	targets := make(map[[2]string][]int)
	for index, item := range items {
		if item.Conclusion != "pending" || item.CheckKey == "" || genericReceiptPlaceholderReason(item.Reason) {
			continue
		}
		key := [2]string{auditConclusionRule(item), item.CheckKey}
		targets[key] = append(targets[key], index)
	}
	if len(targets) == 0 {
		return items
	}
	hidden := make([]bool, len(items))
	for index := range items {
		item := items[index]
		if item.Conclusion != "pending" || item.CheckKey == "" || !genericReceiptPlaceholderReason(item.Reason) {
			continue
		}
		candidates := targets[[2]string{auditConclusionRule(item), item.CheckKey}]
		var matches []int
		for _, target := range candidates {
			if target == index || differentConclusionCardFacts(items[target], item) {
				continue
			}
			if items[target].owner != "" && item.owner != "" && items[target].owner != item.owner {
				continue
			}
			matches = append(matches, target)
		}
		if len(matches) != 1 {
			continue
		}
		mergeConclusionSources(&items[matches[0]], item)
		hidden[index] = true
	}
	if !slices.Contains(hidden, true) {
		return items
	}
	kept := items[:0]
	for index, item := range items {
		if !hidden[index] {
			kept = append(kept, item)
		}
	}
	return kept
}

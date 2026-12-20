package filingaudit

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	correctionGoal     = regexp.MustCompile(`(?:改为|改成|调整为|更正为|修改为|缩短至|延长至|变更为|更新为|变更至|调整至|替换为)([^，,；;。！？]+)[。！]?$`)
	correctionAddition = regexp.MustCompile(`(?:增加|新增|补充|补齐|补上|缺少|缺失|缺乏)([^，,；;。！？]+)`)
	correctionCount    = regexp.MustCompile(`(?:这|等)?[二两三四五六七八九十0-9]+(?:种|项|个)(?:[^，,、和及与或并]{0,6})$`)
	correctionList     = regexp.MustCompile(`[、及和与]`)
)

// correctionTerms 用途 从明确的并列补充要求中提取独立目标，保留否定和选择关系的不确定性。
// 参数 text 是本地退回要求或历史意见。
// 返回值 可以逐一核对的并列目标，不完整或含选择、排除条件时返回空。
func correctionTerms(text string) []string {
	if containsAny(text, "无需", "不要", "禁止", "不得", "不应", "不再", "至少一个", "或", "任选", "任一", "除非") {
		return nil
	}
	matches := correctionAddition.FindAllStringSubmatch(text, 2)
	if len(matches) != 1 {
		return nil
	}
	list := correctionList.Split(correctionCount.ReplaceAllString(matches[0][1], ""), -1)
	if len(list) < 2 || len(list) > 8 {
		return nil
	}
	for i, v := range list {
		v = strings.Trim(v, " 。“”「」")
		if len([]rune(v)) < 2 || len([]rune(v)) > 30 || slices.Contains(list[:i], v) {
			return nil
		}
		list[i] = v
	}
	return list
}

// correctionBrief 用途 压缩展示用引文，完整原文留在附件依据里。
// 参数 text 为本地原件或意见片段。
// 返回值 不截断字符的有限长度摘录。
func correctionBrief(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > 44 {
		return string(runes[:43]) + "…"
	}
	return text
}

// correctionLocations 用途 摘要中分别指出核验通过和仍有问题的原件位置。
// 参数 rows 为对齐原文，ids 为同类检查结果的位置，按原引用排序。
// 返回值 首处可定位的原文和多处时的数量。
func correctionLocations(rows []CorrectionRow, ids []int) string {
	q := rows[ids[0]].After
	text := q.Location + "「" + correctionBrief(q.Quote) + "」"
	if len(ids) > 1 {
		text += "等" + strconv.Itoa(len(ids)) + "处"
	}
	return text
}

// correctionDelta 用途 在一组完整的前后原文中定位真实变化，突出长句差异。
// 参数 old 为上轮内容，now 为本轮内容。
// 返回值 可复核的前后摘要。
func correctionDelta(old, now string) string {
	old = strings.Join(strings.Fields(old), " ")
	now = strings.Join(strings.Fields(now), " ")
	if strings.Join(strings.Fields(old), "") == strings.Join(strings.Fields(now), "") {
		return "两版均为「" + correctionBrief(now) + "」"
	}
	if correctionBrief(old) == correctionBrief(now) {
		l, r := []rune(old), []rune(now)
		start := 0
		for start < len(l) && start < len(r) && l[start] == r[start] {
			start++
		}
		start = max(0, start-10)
		old, now = "…"+string(l[start:]), "…"+string(r[start:])
	}
	return "「" + correctionBrief(old) + "」改为「" + correctionBrief(now) + "」"
}

// correctionExcerpt 用途 为逐项说明选出一处可对照的变化。
// 参数 item 为带有原文的复审意见。
// 返回值 优先返回变化处，两版相同时显示原值，缺侧时为空。
func correctionExcerpt(item CorrectionItem) string {
	if len(item.Before) == 0 || len(item.Before) != len(item.After) {
		return ""
	}
	for i, q := range item.After {
		if strings.Join(strings.Fields(q.Quote), "") != strings.Join(strings.Fields(item.Before[i].Quote), "") {
			return correctionDelta(item.Before[i].Quote, q.Quote)
		}
	}
	return correctionDelta(item.Before[0].Quote, item.After[0].Quote)
}

// correctionPartialReason 用途 仅在前后原文能逐项证明新增与缺少时给出剩余清单。
// 参数 text 为要求，item 为带位置的复审核验结果。
// 返回值 具体的新增项与未见项，不能证明时为空。
func correctionPartialReason(text string, item CorrectionItem) string {
	if len(item.Before) != 1 || len(item.After) != 1 {
		return ""
	}
	old, now := item.Before[0].Quote, item.After[0].Quote
	if containsAny(now, "不支持", "未提供", "未开通", "不含", "未包含", "不允许", "取消", "暂不", "禁止") {
		return ""
	}
	var added, missing []string
	for _, term := range correctionTerms(text) {
		if !strings.Contains(now, term) {
			missing = append(missing, term)
		} else if !strings.Contains(old, term) {
			added = append(added, term)
		}
	}
	if len(added) == 0 || len(missing) == 0 {
		return ""
	}
	return "已增加" + strings.Join(added, "、") + "，仍缺少" + strings.Join(missing, "、") + "。"
}

// describeCorrection 用途 统一退回要求和历史意见的判定说明，使用真实引文及受控状态。
// 参数 item 是待补充说明的判定，text 是原始要求或问题。
// 返回值 无，保留原始证据和标题。
func describeCorrection(item *CorrectionItem, text string) {
	if item.Status == "unverified" {
		if item.ReviewKind == "pending" && item.Source == "requirement" {
			return
		}
		if item.ReviewKind == "" {
			item.ReviewKind = "pending"
		}
		switch item.ReviewKind {
		case "missing_evidence":
			item.Reason = "缺少可对应的两版原文，无法判断该项是否已修改。"
		case "ambiguous":
			item.Reason = "原文对应多处候选位置，无法唯一确定同一对象。"
		case "technical":
			item.Reason = "该项核验未取得有效结果，无法判定修改情况。"
		case "routine_manual":
			item.Reason = "该项需要线下凭证，材料文字变化不能证明已核实。"
		case "external":
			item.Reason = "该项缺少对应的名录或台账记录，材料本身无法证实。"
		case "pending":
			if delta := correctionExcerpt(*item); delta != "" {
				item.Reason = delta + "，现有依据不足以确认满足要求。"
			}
		}
		return
	}
	item.ReviewKind = ""
	delta := correctionExcerpt(*item)
	if delta == "" {
		return
	}
	switch item.Status {
	case "resolved":
		item.Reason = delta + "，已满足要求。"
	case "partial":
		item.Reason = correctionPartialReason(text, *item)
		if item.Reason == "" {
			item.Reason = delta + "，仅部分满足「" + correctionBrief(text) + "」。"
		}
	case "unresolved":
		if goal := correctionGoal.FindStringSubmatch(text); goal != nil {
			item.Reason = delta + "，未改为「" + correctionBrief(goal[1]) + "」。"
		} else {
			item.Reason = delta + "，未满足「" + correctionBrief(text) + "」。"
		}
	}
}

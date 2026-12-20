package filingaudit

import (
	"regexp"
	"slices"
	"strings"
)

// correctionPendingKind 用途 对缺少实证、需外查、常规人工、执行异常和暂不能定性的历史记录分流。
// 参数 p 为已定位的上轮问题，item 为两轮原文。
// 返回值 只用于待核展示，不能授予批量确认权限。
func correctionPendingKind(p correctionFinding, item CorrectionItem) string {
	issue := p.issue
	if IsIncompleteRuleMessage(issue.Message) || issue.Status == "pending" && auditConclusionBlocker(issue.Message) == "execution" {
		return "technical"
	}
	if issue.Status == "pending" {
		card := AuditConclusion{Conclusion: "pending", ReviewKind: "material", RuleIDs: []string{issue.RuleID}, CheckKey: issue.CheckKey}
		if card.routineManual(nil) {
			return routineManualCategory
		}
		if strings.HasPrefix(issue.CheckKey, "filing_directory_") || containsAny(issue.Message, "名录", "台账", "历史备案范围") {
			return "external"
		}
	}
	if p.ambiguous {
		return "ambiguous"
	}
	if !p.complete || len(item.Before) == 0 || len(item.Before) != len(item.After) {
		return "missing_evidence"
	}
	return "pending"
}

// unchangedDefect 用途 只有上轮明确缺陷的全部直接证据仍唯一且未改变时，才可直接认定未解决。
// 参数 p 为旧问题，rows 是两版对照，after 是新版位置索引。
// 返回值 证据缺失、部分变化、执行占位及单纯待核均返回假。
func unchangedDefect(p correctionFinding, rows []CorrectionRow, after correctionIndex) bool {
	issue := p.issue
	if !p.complete || len(p.indices) == 0 || issue.Status != "confirmed" ||
		(issue.Kind != "defect" && issue.Kind != "cross_defect") || IsIncompleteRuleMessage(issue.Message) {
		return false
	}
	for _, id := range p.indices {
		row := rows[id]
		if row.Change != "unchanged" || !correctionEvidencePair(row) {
			return false
		}
		q := row.After
		if row.Kind == "field" && len(p.indices) == 1 {
			if goal := correctionGoal.FindStringSubmatch(issue.Message); goal != nil {
				status, _, _ := correctionReplacement("改为"+goal[1], row, "")
				if status == "resolved" {
					return false
				}
			}
		}
		if len(after[correctionLocationKey(q.AttachmentID, q.FileName, q.Location)]) != 1 {
			return false
		}
	}
	return true
}

var correctionAllTerms = regexp.MustCompile(`^(?:必须|需要|应当|需|应)?(?:同时|全部|均)(?:提供|补齐|具备|支持|包含|增加)[两二三四五六七八九十0-9]+(?:种|项|个)[\p{L}]{0,4}$`)

// sameCorrectionTarget 用途 仅归并同一栏中等价的明确修改目标，不按段落相同推定同一问题。
// 参数 requirement 为完整的退回标题，message 为历史原题，row 为两边唯一对齐的原文。
// 返回值 明确指向同一要求时为真，出现额外条件时保留独立判定。
func sameCorrectionTarget(requirement, message string, row CorrectionRow) bool {
	label := correctionFieldName(row.Label)
	target, goal, ok := strings.Cut(requirement, " · ")
	if !ok || label == "" || correctionInstruction.MatchString(message) {
		return false
	}
	clean := func(v string) string { return strings.Trim(strings.Join(strings.Fields(v), ""), "。") }
	goal, message = clean(goal), clean(message)
	if goal != "" && goal == message {
		return true
	}
	if row.Kind != "field" || correctionFieldName(target) != label || !strings.HasPrefix(message, label) {
		return false
	}
	prior := strings.TrimPrefix(message, label)
	if containsAny(goal+prior, "不得", "禁止", "无需", "不要", "不应", "不允许", "取消", "除非", "并且", "同时还", "且需", "另需", "或者", "；", ";") {
		return false
	}
	value := strings.TrimPrefix(clean(row.Before.Quote), label)
	value = strings.TrimLeft(value, "：:")
	a, b := correctionGoal.FindStringSubmatch(goal), correctionGoal.FindStringSubmatch(prior)
	if a != nil && b != nil && a[1] == b[1] && strings.TrimSpace(a[1]) != "" {
		// 目标相同但涉及另一个限制条件时，不能让本项的通过替代另一个条件。
		left := strings.TrimPrefix(strings.TrimSuffix(goal, a[0]), "请")
		right := strings.TrimRight(strings.TrimSuffix(prior, b[0]), "，,应需须要")
		return (left == "" || left == label || left == "将"+value) &&
			(right == "" || right == "为"+value || right == "限定在"+value || right == value)
	}
	x, y := correctionTerms(goal), correctionTerms(prior)
	if len(x) == 0 || !slices.Equal(x, y) {
		return false
	}
	// 只接受列举全部缺项且没有其他独立义务的补充要求。
	if !strings.HasPrefix(prior, "缺少") && !strings.HasPrefix(prior, "缺失") {
		return false
	}
	if strings.ContainsAny(prior, "，,") {
		_, suffix, _ := strings.Cut(strings.ReplaceAll(prior, ",", "，"), "，")
		if !correctionAllTerms.MatchString(suffix) {
			return false
		}
	}
	if strings.ContainsAny(goal, "，,") {
		prefix, tail, _ := strings.Cut(strings.ReplaceAll(goal, ",", "，"), "，")
		if value == "" || (prefix != "在"+value+"以外" && prefix != "在"+value+"之外") ||
			strings.ContainsAny(tail, "，,") {
			return false
		}
	}
	return true
}

// matchingRequirement 用途 同一事项复用已核验的退回结论，保留历史标题和原始顺序。
// 参数 p 为历史记录，rows 为对齐行，requirements 为当前退回清单的判定。
// 返回值 唯一匹配的退回要求编号，从 1 起，零表示独立处理。
func matchingRequirement(p correctionFinding, rows []CorrectionRow, requirements []CorrectionItem) int {
	if !p.complete || len(p.indices) != 1 || p.issue.Status != "confirmed" ||
		(p.issue.Kind != "defect" && p.issue.Kind != "cross_defect") || IsIncompleteRuleMessage(p.issue.Message) ||
		(p.issue.Source != "human" && p.issue.Source != "deepseek") {
		return 0
	}
	row := rows[p.indices[0]]
	if !correctionEvidencePair(row) {
		return 0
	}
	match := 0
	for i, req := range requirements {
		if len(req.Before) != 1 || len(req.After) != 1 ||
			req.Before[0] != *row.Before || req.After[0] != *row.After ||
			!sameCorrectionTarget(req.Title, p.issue.Message, row) {
			continue
		}
		if match != 0 {
			return 0
		}
		match = i + 1
	}
	return match
}

// correctionRepeat 标识同一对象、条件和具体行的重复历史缺陷，排除各次入库的随机编号。
type correctionRepeat struct {
	row                       int
	identity, subject, place  string
	source, kind, occurrence  string
	message, expected, actual string
	wrong, correct            string
}

// repeatedCorrection 用途 仅复用已唯一定位、同一检查点同一原题的单行历史缺陷。
// 参数 seen 记录已处理的首项，index 是历史下标，p 是当前记录，rows 是两版原件。
// 返回值 最早历史记录的下标，无可靠重复时为当前下标。
func repeatedCorrection(seen map[correctionRepeat]int, index int, p correctionFinding, rows []CorrectionRow) int {
	a := p.issue
	if !p.complete || len(p.indices) != 1 || a.Status != "confirmed" || a.Message == "" ||
		(a.Kind != "defect" && a.Kind != "cross_defect") || !correctionEvidencePair(rows[p.indices[0]]) {
		return index
	}
	key := correctionRepeat{row: p.indices[0], identity: correctionIdentity(a), subject: a.Subject, place: a.Place,
		source: a.Source, kind: a.Kind, occurrence: a.OccurrenceKey, message: strings.TrimSpace(a.Message),
		expected: a.Expected, actual: a.Actual, wrong: a.Wrong, correct: a.Correct}
	if first, ok := seen[key]; ok {
		return first
	}
	seen[key] = index
	return index
}

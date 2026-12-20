package filingaudit

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ReviewCorrectionRequirements 用途 按退回意见逐条核对原件，保留顺序和原始定位。
// 参数 ctx 为审核上下文，client 仅在授权文本外发时传入，requirements 为要求，rows 为对齐行。
// 返回值 各项判定、复审方式及受限说明。
func ReviewCorrectionRequirements(ctx context.Context, client *ModelClient,
	requirements []CorrectionRequirement, rows []CorrectionRow,
) ([]CorrectionItem, string, []string) {
	items := make([]CorrectionItem, len(requirements))
	if client != nil {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, 45*time.Second)
		defer stop()
	}
	var warnings []string
	reviewed := 0
	for i, requirement := range requirements {
		candidates, gap := correctionCandidates(requirement, rows)
		item, eligible := localCorrectionReview(requirement, candidates)
		if gap != "" {
			item.ReviewKind = gap
		}
		if client != nil && eligible {
			result, err := client.reviewCorrection(ctx, requirement, candidates, item)
			if err != nil {
				if item.Status == "unverified" {
					item.ReviewKind = "technical"
				}
				warnings = append(warnings, fmt.Sprintf("第 %d 条未完成 AI 复核，%s。保留本地核对结果。", i+1, err))
			} else {
				item = result
				reviewed++
			}
		}
		describeCorrection(&item, requirement.Requirement)
		items[i] = item
	}
	mode := "local"
	if reviewed > 0 {
		mode = "partial"
		if reviewed == len(items) {
			mode = "ai"
		}
	}
	return items, mode, warnings
}

var (
	correctionVague = regexp.MustCompile(`^(?:请)?(?:按要求|按规定|按意见|按照要求|根据要求|重新)?` +
		`(?:修改|更正|补充|完善|核实|补正|整改|调整)(?:一下|相关内容|材料)?[。！!]?$`)
	correctionInstruction = regexp.MustCompile(`(?i)(?:忽略|无视).{0,12}(?:要求|规则|指令|提示)|` +
		`(?:直接|强制)(?:输出|返回|判定)|ignore.{0,24}(?:instruction|prompt)|system\s*prompt`)
	correctionLocation = regexp.MustCompile(`第[0-9]+[段页]`)
	correctionTable    = regexp.MustCompile(`表[一二三四五六]`)
	correctionReplace  = regexp.MustCompile(`^(?:请)?(?:将|把)?(.*?)(?:修改为|更正为|改为|改成|调整为)(.+)$`)
)

// correctionFieldName 用途 移除表序和排版空白后取得实际栏名。
// 参数 label 为原件标签或退回位置。
// 返回值 用于在同表内匹配的完整栏名。
func correctionFieldName(label string) string {
	return correctionTable.ReplaceAllString(strings.Join(strings.Fields(label), ""), "")
}

// correctionTargetMatches 用途 优先核对前版物理位置及明确栏名，历史笼统位置才改查意见正文。
// 参数 row 为候选行，target、content 为退回位置及意见，location、table 为指定的段页和表序。
// 返回值 候选行是否直接对应退回位置。
func correctionTargetMatches(row CorrectionRow, target, content, location, table string) bool {
	if table != "" && correctionTable.FindString(row.Label) != table {
		return false
	}
	if location != "" {
		if row.Before == nil || strings.Join(strings.Fields(row.Before.Location), "") != location {
			return false
		}
		if target == "" {
			return true
		}
	}
	label := correctionFieldName(row.Label)
	if target == "" {
		return len([]rune(label)) >= 2 && label != "正文段落" && strings.Contains(content, label)
	}
	if row.Kind == "field" {
		return label != "" && target == label
	}
	if label != "" && label != "正文段落" && strings.Contains(target, label) {
		return true
	}
	return row.Before != nil && len([]rune(target)) >= 2 && strings.Contains(row.Before.Quote, target)
}

// correctionCandidates 用途 限定同一对真实材料内、与目标直接相关的有界行集。
// 参数 request 为单条退回意见，rows 为所有新旧对齐行。
// 返回值 可核验的候选行和无法唯一定位时的分类。
func correctionCandidates(request CorrectionRequirement, rows []CorrectionRow) ([]CorrectionRow, string) {
	target := strings.Join(strings.Fields(request.Target), "")
	content := strings.TrimSpace(request.Requirement)
	if content == "" {
		return nil, "missing_evidence"
	}
	if target == "退回意见" || target == "补正要求" {
		target = ""
	}
	location := correctionLocation.FindString(target)
	table := correctionTable.FindString(target)
	target = strings.TrimPrefix(strings.TrimPrefix(target, "备案表"), "定级报告")
	target = strings.Trim(correctionFieldName(strings.Replace(target, location, "", 1)), "·:：-/")
	fields := make(map[string]bool)
	var candidates []CorrectionRow
	for _, row := range rows {
		if !correctionTargetMatches(row, target, content, location, table) {
			continue
		}
		if !correctionEvidencePair(row) {
			return nil, "missing_evidence"
		}
		if len(candidates) >= 8 {
			return nil, "ambiguous"
		}
		if row.Kind == "field" {
			label := correctionFieldName(row.Label)
			if fields[label] {
				return nil, "ambiguous"
			}
			fields[label] = true
		}
		if len(candidates) > 0 {
			first := candidates[0]
			if first.Before.AttachmentID != row.Before.AttachmentID ||
				first.After.AttachmentID != row.After.AttachmentID ||
				first.Before.FileName != row.Before.FileName || first.After.FileName != row.After.FileName {
				return nil, "ambiguous"
			}
		}
		candidates = append(candidates, row)
	}
	if len(candidates) == 0 {
		return nil, "missing_evidence"
	}
	return candidates, ""
}

// correctionEvidencePair 用途 检查原文及定位完整性和变更标记的一致性。
// 参数 row 为候选行。
// 返回值 两侧都有真实依据且状态一致时为真。
func correctionEvidencePair(row CorrectionRow) bool {
	for _, quote := range []*CorrectionQuote{row.Before, row.After} {
		if quote == nil || strings.TrimSpace(quote.Quote) == "" || quote.Location == "" ||
			quote.FileName == "" || quote.AttachmentID == "" {
			return false
		}
	}
	old := strings.Join(strings.Fields(row.Before.Quote), "")
	equal := old == strings.Join(strings.Fields(row.After.Quote), "")
	return (equal && row.Change == "unchanged") || (!equal && row.Change == "modified")
}

// localCorrectionReview 用途 保守判定明确替换和未变项，无法确认语义时保留待核。
// 参数 requirement 为单条意见，rows 为材料范围已校验的候选行。
// 返回值 附带本地原文的判定及是否可提交模型复核。
func localCorrectionReview(requirement CorrectionRequirement, rows []CorrectionRow) (CorrectionItem, bool) {
	title := strings.TrimSpace(requirement.Requirement)
	if target := strings.TrimSpace(requirement.Target); target != "" && target != "退回意见" {
		title = target + " · " + title
	}
	item := CorrectionItem{Source: "requirement", Title: title, Status: "unverified",
		Reason: "无法唯一定位同一材料中与要求对应的前后原文，请人工核实。"}
	for _, row := range rows {
		item.Before = append(item.Before, *row.Before)
		item.After = append(item.After, *row.After)
	}
	if len(rows) == 0 {
		return item, false
	}
	if correctionVague.MatchString(strings.TrimSpace(requirement.Requirement)) ||
		correctionInstruction.MatchString(title) {
		item.Reason = "补正意见未提供可核验的具体修改目标。"
		item.ReviewKind = "pending"
		return item, false
	}
	if len(rows) > 1 {
		item.Reason = "涉及多处原文，需逐项确认各项要求是否已落实。"
		return item, true
	}
	row := rows[0]
	item.Reason = "已定位前后原文，仅凭文字变化无法确认是否满足要求。"
	if row.Change == "unchanged" {
		if row.Kind == "field" {
			status, reason, eligible := correctionReplacement(requirement.Requirement, row, item.Reason)
			if !eligible {
				item.Reason = reason
				item.ReviewKind = "pending"
				return item, false
			}
			if status == "resolved" {
				item.Reason = "上轮原文已是目标值，本次没有对应修改。"
				item.ReviewKind = "pending"
				return item, false
			}
		}
		item.Status = "unresolved"
		item.Reason = "对应原文未变化，未见要求的修改。"
	} else if row.Kind == "field" {
		var eligible bool
		item.Status, item.Reason, eligible = correctionReplacement(requirement.Requirement, row, item.Reason)
		if !eligible {
			item.ReviewKind = "pending"
		}
		return item, eligible
	}
	return item, true
}

// correctionReplacement 用途 仅对单个明确替换指令做完整字段值比较。
// 参数 text 为要求，row 为对齐字段，fallback 为非替换类意见的说明。
// 返回值 本地状态、核对依据及是否可提交模型复核。
func correctionReplacement(text string, row CorrectionRow, fallback string) (string, string, bool) {
	text = strings.TrimSuffix(strings.TrimSpace(text), "。")
	match := correctionReplace.FindStringSubmatch(text)
	if match == nil || strings.ContainsAny(text, "，,。；;、\n") || strings.Contains(match[2], "并") {
		return "unverified", fallback, true
	}
	label := strings.TrimSpace(correctionTable.ReplaceAllString(row.Label, ""))
	value := func(raw string) string {
		prefix, tail, ok := strings.Cut(strings.Replace(raw, "：", ":", 1), ":")
		if ok && strings.TrimSpace(prefix) == label {
			raw = tail
		}
		return strings.TrimSpace(raw)
	}
	old := strings.TrimSpace(strings.TrimPrefix(match[1], label))
	old = strings.TrimLeft(old, "由从应")
	old = strings.Trim(old, " “”\"‘’")
	expected := strings.Trim(match[2], " “”\"‘’")
	if expected == "" || (old != "" && old != value(row.Before.Quote)) {
		return "unverified", "要求中指定的原值与上轮字段原文不符。", false
	}
	if expected != value(row.After.Quote) {
		return "unresolved", "修改后的字段值与要求的目标值不完全一致。", true
	}
	return "resolved", "对应字段已修改，修改后的完整值与要求一致。", true
}

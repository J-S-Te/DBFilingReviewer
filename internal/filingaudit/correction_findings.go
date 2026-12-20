package filingaudit

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// 以原件位置索引，避免在多对象材料中按相同的文字串联两个问题。
type correctionPoint struct{ id, file, location string }
type correctionIndex map[correctionPoint][]int
type correctionFinding struct {
	issue    Issue
	indices  []int
	complete bool
}

// correctionLocationKey 用途 对齐原件定位中不同来源的空格，不改变实际展示位置。
// 参数 id 为原始附件，file 为完整成员名称，location 是页码或段落位置。
// 返回值 带附件和成员边界的定位键。
func correctionLocationKey(id, file, location string) correctionPoint {
	return correctionPoint{id, file, strings.Join(strings.Fields(location), "")}
}

// correctionIndices 用途 分别索引两个版本中可回查的原文位置。
// 参数 rows 为对齐后的原文，before 指定读取旧版。
// 返回值 同一原件位置到所有相关行号的映射。
func correctionIndices(rows []CorrectionRow, before bool) correctionIndex {
	result := correctionIndex{}
	for i, row := range rows {
		q := row.After
		if before {
			q = row.Before
		}
		if q != nil {
			k := correctionLocationKey(q.AttachmentID, q.FileName, q.Location)
			result[k] = append(result[k], i)
		}
	}
	return result
}

// locateCorrection 用途 仅接受能在原位置找到且不歧义的引文，不采信模型自由生成的位置。
// 参数 refs 为问题证据，index 是所在版本索引，rows 为完整对齐结果，before 表示旧版。
// 返回值 去重的原文行号及每个引用能否逐个验证。
func locateCorrection(refs []Evidence, index correctionIndex, rows []CorrectionRow, before bool) ([]int, bool) {
	var result []int
	complete := len(refs) > 0
	for _, ref := range refs {
		candidates := index[correctionLocationKey(ref.AttachmentID, ref.FileName, ref.Location)]
		found := -1
		for _, id := range candidates {
			q := rows[id].After
			if before {
				q = rows[id].Before
			}
			if strings.TrimSpace(ref.Quote) == "" || !strings.Contains(q.Quote, strings.TrimSpace(ref.Quote)) {
				continue
			}
			if found != -1 {
				found = -1
				break
			}
			found = id
		}
		if found < 0 {
			complete = false
			continue
		}
		if !slices.Contains(result, found) {
			result = append(result, found)
		}
	}
	return result, complete
}

// correctionIdentity 用途 以规则和检查点约束候选范围，不把文件名和段落移动当成新增。
// 参数 issue 是单条机器或人工问题。
// 返回值 可供再次按证据匹配的业务标识。
func correctionIdentity(issue Issue) string {
	key := issue.CheckKey
	if key == "" {
		key = issue.Field
	}
	if key == "" {
		key = issue.Code
	}
	if key == "" {
		key = issue.Message
	}
	return issue.RuleID + "\x00" + key
}

// correctionFindingCandidates 用途 将实际问题关联到对齐行并忽略已经通过的检查。
// 参数 issues 是该版有效意见，index 是原文位置索引，rows 是两版对齐行，before 指定版本。
// 返回值 遵从原发布顺序的候选项。
func correctionFindingCandidates(issues []Issue, index correctionIndex, rows []CorrectionRow, before bool) []correctionFinding {
	var list []correctionFinding
	for _, issue := range issues {
		if issue.Status != "confirmed" && issue.Status != "pending" {
			continue
		}
		refs := issue.Evidence
		// 人工补录只存位置。仅在同一附件、成员和原文位置对应唯一一行时还原引文。
		if before && issue.Source == "human" {
			refs = slices.Clone(refs)
			for i, e := range refs {
				hits := index[correctionLocationKey(e.AttachmentID, e.FileName, e.Location)]
				if e.Quote == "" && len(hits) == 1 {
					refs[i].Quote = rows[hits[0]].Before.Quote
				}
			}
		}
		indices, ok := locateCorrection(refs, index, rows, before)
		list = append(list, correctionFinding{issue, indices, ok})
	}
	return list
}

// correctionPass 用途 要求新版本同一检查点、同一处原文唯一核验通过且没有对应缺口。
// 参数 old 是原问题，id 为证据行号，coverage 为本轮覆盖，index 与 rows 定位新原文。
// 返回值 指定修改处能否单独证明结清。
func correctionPass(old Issue, id int, coverage *Coverage, index correctionIndex, rows []CorrectionRow) bool {
	if coverage == nil || rows[id].Change != "modified" || rows[id].After == nil {
		return false
	}
	key := old.CheckKey
	if key == "" {
		key = old.Field
	}
	for _, c := range coverage.Subchecks {
		if c.RuleID != old.RuleID || c.Key != key || c.Status != "checked" {
			continue
		}
		ids, ok := locateCorrection(c.Evidence, index, rows, false)
		if ok && slices.Contains(ids, id) && coverage.CheckpointVerified(c.RuleID, c.Key, c.Evidence, true) {
			return true
		}
	}
	return false
}

// correctionProof 用途 从对齐行取原件中真实的新旧文字，缺侧留空。
// 参数 item 为返回的问题，rows 为对齐结果，ids 为要展示的行。
// 返回值 无，直接补充该问题的原文。
func correctionProof(item *CorrectionItem, rows []CorrectionRow, ids []int) {
	for _, id := range ids {
		if q := rows[id].Before; q != nil {
			item.Before = append(item.Before, *q)
		}
		if q := rows[id].After; q != nil {
			item.After = append(item.After, *q)
		}
	}
}

// ReviewCorrectionFindings 用途 先复核本轮规则，再对有明确双侧原文的人工或语义缺陷补充文字复核。
// 参数 ctx 是审核上下文，client 为空表示无授权，rows 为对齐数据，old、current 为两轮问题，coverage 为本轮覆盖。
// 返回值 逐项复核结果及本次未完成的模型核验说明。
func ReviewCorrectionFindings(ctx context.Context, client *ModelClient, rows []CorrectionRow, old, current []Issue, coverage *Coverage) ([]CorrectionItem, []string) {
	items := CompareCorrectionFindings(rows, old, current, coverage)
	if client == nil {
		return items, nil
	}
	ctx, stop := context.WithTimeout(ctx, 45*time.Second)
	defer stop()
	var gaps []string
	previous := correctionFindingCandidates(old, correctionIndices(rows, true), rows, true)
	for i, p := range previous {
		if items[i].Status != "unverified" || !p.complete || len(p.indices) == 0 || len(p.indices) > 8 ||
			p.issue.Status != "confirmed" || (p.issue.Source != "human" && p.issue.Source != "deepseek") {
			continue
		}
		if slices.ContainsFunc(current, func(n Issue) bool { return correctionIdentity(p.issue) == correctionIdentity(n) }) {
			continue
		}
		var selected []CorrectionRow
		for _, id := range p.indices {
			row := rows[id]
			if !correctionEvidencePair(row) || row.Change != "modified" {
				break
			}
			if len(selected) > 0 && (row.Before.AttachmentID != selected[0].Before.AttachmentID ||
				row.Before.FileName != selected[0].Before.FileName || row.After.AttachmentID != selected[0].After.AttachmentID ||
				row.After.FileName != selected[0].After.FileName) {
				break
			}
			selected = append(selected, row)
		}
		if len(selected) != len(p.indices) {
			continue
		}
		if ctx.Err() != nil {
			gaps = append(gaps, "旧问题的文字复核已超时，保留本地核对结果。")
			break
		}
		request := CorrectionRequirement{Target: "上轮缺陷", Requirement: "核验以下问题是否消除：" + p.issue.Message}
		result, err := client.reviewCorrection(ctx, request, selected, items[i])
		if err != nil {
			gaps = append(gaps, fmt.Sprintf("上轮第 %d 项未完成 AI 复核，%s。", i+1, err))
		} else {
			items[i] = result
		}
	}
	return items, gaps
}

// CompareCorrectionFindings 用途 对比每个旧问题和新增发现。缺失、未覆盖和身份不明不算解决。
// 参数 rows 是两版对齐原文，old、current 为两轮问题，coverage 为本轮核验回执。
// 返回值 带有逐项判定、原因及原文定位的复审意见。
func CompareCorrectionFindings(rows []CorrectionRow, old, current []Issue, coverage *Coverage) []CorrectionItem {
	before, after := correctionIndices(rows, true), correctionIndices(rows, false)
	previous := correctionFindingCandidates(old, before, rows, true)
	next := correctionFindingCandidates(current, after, rows, false)
	byKey := map[string][]int{}
	for i, n := range next {
		key := correctionIdentity(n.issue)
		byKey[key] = append(byKey[key], i)
	}
	used := make([]bool, len(next))
	ambiguous := make([]bool, len(next))
	var items []CorrectionItem
	for _, p := range previous {
		matches := map[int]bool{}
		uncertain := !p.complete
		for _, i := range byKey[correctionIdentity(p.issue)] {
			n := next[i]
			if !n.complete || !p.complete {
				ambiguous[i] = true
				uncertain = true
			}
			for _, id := range p.indices {
				if slices.Contains(n.indices, id) {
					matches[id] = true
					used[i] = true
				}
			}
		}
		passed := 0
		for _, id := range p.indices {
			if !matches[id] && correctionPass(p.issue, id, coverage, after, rows) {
				passed++
			}
		}
		item := CorrectionItem{Source: "issue", Title: p.issue.Message, Status: "unverified", Reason: "本轮缺少对应原文或同一检查点的通过记录。"}
		switch {
		case passed > 0 && passed == len(p.indices) && !uncertain:
			item.Status, item.Reason = "resolved", "原文已修改，对应检查点全部核验通过。"
		case passed > 0 && len(matches) > 0 && !uncertain:
			item.Status, item.Reason = "partial", "部分修改已核验通过，其他位置仍有同一问题。"
		case len(matches) > 0:
			item.Status, item.Reason = "unresolved", "本轮在相同内容处再次检出此问题。"
		}
		correctionProof(&item, rows, p.indices)
		items = append(items, item)
	}
	for i, n := range next {
		if used[i] || n.issue.Status != "confirmed" {
			continue
		}
		item := CorrectionItem{Source: "issue", Title: n.issue.Message, Status: "unverified", Reason: "本轮出现疑点，原文依据不足以判定是否新增。"}
		if !ambiguous[i] && n.complete && slices.ContainsFunc(n.indices, func(id int) bool {
			return rows[id].Change == "modified" || rows[id].Change == "added"
		}) {
			item.Status, item.Reason = "introduced", "在本轮新增或修改的内容中检出上轮未记录的问题。"
		}
		correctionProof(&item, rows, n.indices)
		items = append(items, item)
	}
	return items
}

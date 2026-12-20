package filingaudit

import (
	"fmt"
	"strings"
)

// AlignCorrectionDocuments 用途 按原件定位比较补正前后的字段和段落。
// 参数 before、after 分别为原批次和补正批次已解析的材料。
// 返回值 包含未变项的原文对照及无法可靠比较的原因。
func AlignCorrectionDocuments(before, after []Document) (rows []CorrectionRow, warnings []string) {
	if len(before) == 0 || len(after) == 0 {
		return nil, []string{"缺少补正前或补正后的材料，无法逐项比对"}
	}
	if len(before) > 64 || len(after) > 64 {
		return nil, []string{"材料数量超出逐项比对容量"}
	}
	read := func(docs []Document, side string) []correctionSource {
		budget := 4 << 20
		sources := make([]correctionSource, len(docs))
		for i, doc := range docs {
			sources[i] = readCorrectionSource(doc, &budget)
			if gap := sources[i].gap; gap != "" {
				warnings = append(warnings, side+"《"+doc.FileName+"》"+gap)
			}
		}
		return sources
	}
	left, right := read(before, "补正前"), read(after, "补正后")
	used := make([]bool, len(right))
	budget := 4 << 20
	for i, source := range left {
		j := source.counterpart(right)
		if j < 0 || right[j].counterpart(left) != i {
			warnings = append(warnings, "补正前《"+source.doc.FileName+"》缺少唯一对应的新材料")
			continue
		}
		used[j] = true
		if len(source.parts) == 0 || len(right[j].parts) == 0 {
			continue
		}
		deltas, gaps := compareCorrectionSources(source, right[j], &budget)
		rows = append(rows, deltas...)
		warnings = append(warnings, gaps...)
	}
	for j, source := range right {
		if !used[j] {
			warnings = append(warnings, "补正后《"+source.doc.FileName+"》缺少唯一对应的旧材料")
		}
	}
	return rows, warnings
}

// counterpart 用途 在材料类别和对象相容的范围内选择唯一对应的附件成员。
// 参数 candidates 为另一批次材料。
// 返回值 证据最强的唯一材料下标，候选缺失或并列时返回负数。
func (s correctionSource) counterpart(candidates []correctionSource) int {
	best, index := 0, -1
	for i, other := range candidates {
		if s.doc.Kind != other.doc.Kind || s.doc.ScopeID != "" && other.doc.ScopeID != "" &&
			s.doc.ScopeID != other.doc.ScopeID {
			continue
		}
		score := 1
		if s.doc.objectID != "" && other.doc.objectID != "" {
			if s.doc.objectID != other.doc.objectID {
				continue
			}
			score += 32
		}
		switch {
		case s.number != "" && other.number != "" && s.number == other.number:
			score += 16
			if s.name != "" && s.name == other.name {
				score += 8
			}
		case s.name != "" && other.name != "" && s.name == other.name:
			score += 8
		case s.name != "" && other.name != "" || s.number != "" && other.number != "":
			continue
		}
		// 包名可能随批次变化，成员的相对路径比同名文件的末级名称更可靠。
		_, member, archived := strings.Cut(s.doc.FileName, " / ")
		_, peer, alsoArchived := strings.Cut(other.doc.FileName, " / ")
		if s.doc.FileName == other.doc.FileName {
			score += 4
		} else if archived && alsoArchived && member == peer {
			score += 2
		}
		if score > best {
			best, index = score, i
		} else if score == best {
			index = -1
		}
	}
	return index
}

type correctionCluster struct {
	left, right []*CorrectionQuote
}

// compareCorrectionSources 用途 按首次出现的顺序比对独立的对象、章节和字段。
// 参数 old、current 为已核对归属的两份原件，budget 为全批次剩余近似比较容量。
// 返回值 双边及单边原文和未能唯一关联的缺口。
func compareCorrectionSources(old, current correctionSource, budget *int) ([]CorrectionRow, []string) {
	groups := map[correctionGroup]*correctionCluster{}
	var order []correctionGroup
	for side, parts := range [][]correctionPart{old.parts, current.parts} {
		for i := range parts {
			part := &parts[i]
			group := groups[part.group]
			if group == nil {
				group = &correctionCluster{}
				groups[part.group] = group
				order = append(order, part.group)
			}
			if side == 0 {
				group.left = append(group.left, &part.ref)
			} else {
				group.right = append(group.right, &part.ref)
			}
		}
	}

	var rows []CorrectionRow
	gaps := 0
	for _, key := range order {
		cluster := groups[key]
		deltas, gap := cluster.compare(key, budget, old.gap == "" && current.gap == "")
		rows = append(rows, deltas...)
		if gap {
			gaps++
		}
	}
	if gaps > 0 {
		return rows, []string{fmt.Sprintf("《%s》有 %d 组字段或段落缺少唯一对应依据，请核对原件", old.doc.FileName, gaps)}
	}
	return rows, nil
}

// compare 用途 先匹配完整相同的原文，再对剩余的非重复字段或相似段落作双向核对。
// 参数 key 为原文分组，budget 为近似比对容量，complete 表示两份原文均完整。
// 返回值 已确认的变化或未变原文，以及是否存在覆盖缺口。
func (c correctionCluster) compare(key correctionGroup, budget *int, complete bool) ([]CorrectionRow, bool) {
	kind, label := "field", key.label
	if label == "" {
		kind, label = "paragraph", key.section
		if label == "" {
			label = "正文段落"
		}
	}
	if key.table != 0 {
		label = filingTableLabels[key.table] + " " + label
	}
	var rows []CorrectionRow
	add := func(change string, before, after *CorrectionQuote) {
		rows = append(rows, CorrectionRow{Kind: kind, Label: label, Change: change, Before: before, After: after})
	}

	left, right, ambiguous := c.matchExact(add)
	if kind == "field" && ambiguous {
		return nil, true
	}
	if len(left) == 0 && len(right) == 0 {
		return rows, ambiguous
	}
	if !complete {
		return rows, true
	}
	if kind == "field" && len(left) > 0 && len(right) > 0 {
		if len(left) != 1 || len(right) != 1 {
			return rows, true
		}
		add("modified", left[0], right[0])
		return rows, false
	}
	matched := alignCorrectionParagraphs(left, right, budget, add)
	return rows, ambiguous || !matched
}

// matchExact 用途 优先匹配移位但未改写的原文，重复内容数量变化时不猜测具体位置。
// 参数 add 为接收原文对照的函数。
// 返回值 两侧剩余片段和重复出现次数不一致的标记。
func (c correctionCluster) matchExact(add func(string, *CorrectionQuote, *CorrectionQuote)) (
	left, right []*CorrectionQuote, ambiguous bool,
) {
	counts := make(map[string]int)
	for _, ref := range c.left {
		counts[ref.Quote]++
	}
	byText := make(map[string][]*CorrectionQuote)
	for _, ref := range c.right {
		if counts[ref.Quote] == 0 {
			right = append(right, ref)
			continue
		}
		byText[ref.Quote] = append(byText[ref.Quote], ref)
	}
	for _, ref := range c.left {
		peers := byText[ref.Quote]
		switch {
		case len(peers) == 0:
			left = append(left, ref)
		case len(peers) != counts[ref.Quote]:
			ambiguous = true
		default:
			add("unchanged", ref, peers[0])
			counts[ref.Quote]--
			byText[ref.Quote] = peers[1:]
		}
	}
	return left, right, ambiguous
}

type correctionChoice struct {
	index      int
	best, next float64
}

// consider 用途 记录候选与次优项的相似度，用于拒绝难以区分的关联。
// 参数 index 为候选下标，score 为同一范围内两段文字的相似度。
// 返回值 无。
func (c *correctionChoice) consider(index int, score float64) {
	if score > c.best {
		c.best, c.next, c.index = score, c.best, index
	} else {
		c.next = max(c.next, score)
	}
}

// alignCorrectionParagraphs 用途 仅在段落双向唯一且显著相似时认作改写。
// 参数 left、right 为两侧剩余原文，budget 为比对容量，add 接收可确认的变化。
// 返回值 是否已完整判别，歧义或预算不足时为假。
func alignCorrectionParagraphs(left, right []*CorrectionQuote, budget *int,
	add func(string, *CorrectionQuote, *CorrectionQuote),
) bool {
	old, current := make([]correctionChoice, len(left)), make([]correctionChoice, len(right))
	for i, a := range left {
		for j, b := range right {
			*budget -= 256 + len(a.Quote) + len(b.Quote)
			if *budget < 0 {
				return false
			}
			score := SentenceSimilarity(a.Quote, b.Quote)
			// 相似度预筛允许两条空语义句相等，定位原文不能以此建立对应。
			if score == 1 && normalizePrefilterText(a.Quote) == "" {
				continue
			}
			old[i].consider(j, score)
			current[j].consider(i, score)
		}
	}
	complete := true
	for i, choice := range old {
		if choice.best < 0.5 {
			add("removed", left[i], nil)
			continue
		}
		reverse := current[choice.index]
		if reverse.index != i || choice.best-choice.next < 0.1 || reverse.best-reverse.next < 0.1 {
			complete = false
			continue
		}
		add("modified", left[i], right[choice.index])
	}
	for j, choice := range current {
		if choice.best < 0.5 {
			add("added", nil, right[j])
		} else if old[choice.index].index != j {
			complete = false
		}
	}
	return complete
}

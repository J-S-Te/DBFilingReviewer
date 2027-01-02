package main

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/review"
)

type location struct {
	Page  int    `json:"page"`
	Label string `json:"label"`
}

type documentPair struct {
	WordID     string           `json:"wordId"`
	WordScope  string           `json:"wordScope,omitempty"`
	PDFID      string           `json:"pdfId"`
	PDFScope   string           `json:"pdfScope,omitempty"`
	PageLabels []string         `json:"pageLabels"`
	Positions  map[int]location `json:"positions"`
}

type plan struct {
	Documents []documentPair `json:"documents"`
	Keys      []string       `json:"keys,omitempty"`
}

// 下标从 1 开始，报告只引用回执中的序号，不复制原件、文件名或审核意见。
type difference struct {
	Kind         string `json:"kind"`
	Key          string `json:"key,omitempty"`
	Word         int    `json:"word,omitempty"`
	PDF          int    `json:"pdf,omitempty"`
	CheckChanged bool   `json:"checkChanged,omitempty"`
}

type summary struct {
	Cards     int   `json:"cards"`
	Technical int   `json:"technical"`
	Seals     int   `json:"seals"`
	Gaps      int   `json:"gaps"`
	Calls     int64 `json:"modelCalls"`
}

type report struct {
	Status      string       `json:"status"`
	Word        summary      `json:"word"`
	PDF         summary      `json:"pdf"`
	Checks      int          `json:"matchedChecks"`
	Matched     int          `json:"matched"`
	Locations   int          `json:"verifiedLocations"`
	Differences []difference `json:"differences"`
	Limitations []string     `json:"limitations,omitempty"`
}

var safeKey = regexp.MustCompile("^[a-z][a-z0-9_]{0,95}$")

type attachment struct{ id, scope string }

// compare 用途 仅对照同源快照，不执行任何解析或审核。
// 参数 word、pdf 为两批终态输出，p 为按原件标注的对应关系和可选检查范围。
// 返回值 差异与未核实项，配对不唯一或快照不合法时返回错误。
func compare(word, pdf review.Output, p plan) (report, error) {
	r := report{Differences: []difference{}}
	if word.Coverage == nil || pdf.Coverage == nil || len(word.Coverage.PDFParses) != 0 || len(p.Documents) == 0 {
		return r, errors.New("需要 Word 与 PDF 的独立终态快照及非空附件映射")
	}
	w, d := map[attachment]int{}, map[attachment]int{}
	for i, pair := range p.Documents {
		left, right := attachment{pair.WordID, pair.WordScope}, attachment{pair.PDFID, pair.PDFScope}
		if strings.TrimSpace(left.id) == "" || strings.TrimSpace(right.id) == "" || w[left] != 0 || d[right] != 0 {
			return r, fmt.Errorf("第 %d 组附件标识为空或对应范围重复", i+1)
		}
		w[left], d[right] = i+1, i+1
	}
	if err := r.checkReceipts(pdf, d); err != nil {
		return report{}, err
	}
	if word.Mode != pdf.Mode {
		r.limit("modeMismatch")
	}
	a, err := r.index(word, p, w, false)
	if err != nil {
		return report{}, err
	}
	b, err := r.index(pdf, p, d, true)
	if err != nil {
		return report{}, err
	}
	r.match(a, b, p)
	r.checkCoverage(word.Coverage.Subchecks, pdf.Coverage.Subchecks)
	for _, key := range p.Keys {
		if !slices.ContainsFunc(a, func(c card) bool { return c.key == key }) && !slices.ContainsFunc(b, func(c card) bool { return c.key == key }) {
			r.limit("missingExpectedCard")
		}
	}
	for i, d := range r.Differences {
		if !safeKey.MatchString(d.Key) {
			r.Differences[i].Key = ""
		}
	}
	r.Status = "consistent"
	if r.Word.Cards+r.PDF.Cards == 0 {
		r.limit("noComparableCards")
	}
	if len(r.Limitations) > 0 {
		r.Status = "incomplete"
	}
	if len(r.Differences) > 0 {
		r.Status = "different"
	}
	return r, nil
}

// limit 用途 同一执行缺口只记录一次，不混入材料问题。
// 参数 kind 为固定的未验证原因标识。
// 返回值 无。
func (r *report) limit(kind string) {
	if !slices.Contains(r.Limitations, kind) {
		r.Limitations = append(r.Limitations, kind)
	}
}

// checkReceipts 用途 逐个核对验源后的解析范围，识别失败、重复和缺失。
// 参数 pdf 为解析侧快照，docs 为按附件及分段标识索引的标注。
// 返回值 包含未映射原件时返回错误。
func (r *report) checkReceipts(pdf review.Output, docs map[attachment]int) error {
	seen := map[int]bool{}
	for i, item := range pdf.Coverage.PDFParses {
		id := docs[attachment{item.AttachmentID, item.ScopeID}]
		if id == 0 {
			return fmt.Errorf("第 %d 条 PDF 回执缺少唯一的附件映射", i+1)
		}
		if seen[id] {
			r.Differences = append(r.Differences, difference{Kind: "duplicateParse", PDF: i + 1})
		}
		seen[id] = true
		if item.Status != "parsed" || item.Coverage != "CLOSED" || item.Incomplete {
			r.limit("pdfNotClosed")
		}
	}
	if len(seen) != len(docs) {
		r.limit("missingParse")
	}
	return nil
}

type citation struct {
	document  int
	text      string
	page      int
	paragraph int
	block     string
}

type card struct {
	index                               int
	key, identity, topic, state, reason string
	refs                                []citation
}

// index 用途 仅索引正式问题卡，分离技术待核和只适用 PDF 的签章。
// 参数 out 为终态输出，p 为标注，docs 为同源附件索引，pdf 表示右侧快照。
// 返回值 保留原序号的业务问题及来源错误。
func (r *report) index(out review.Output, p plan, docs map[attachment]int, pdf bool) ([]card, error) {
	side, stats := "word", &r.Word
	if pdf {
		side, stats = "pdf", &r.PDF
	}
	cov := out.Coverage
	stats.Calls, stats.Gaps = out.Calls, len(cov.Gaps)
	if out.TimedOut || out.SavedProgress || out.Retryable || out.Mode != "local" && out.Mode != "model" ||
		cov.Status != "complete" || len(cov.Gaps)+len(cov.ReadGaps)+len(cov.ContractGaps) > 0 {
		r.limit(side + "Incomplete")
	}

	var cards []card
	seen := map[string]bool{}
	for i, c := range cov.Conclusions {
		if c.Conclusion == "" {
			return nil, fmt.Errorf("%s 第 %d 条缺少结论类别", side, i+1)
		}
		if len(c.RuleIDs) == 1 && c.RuleIDs[0] == "seals" {
			stats.Seals++
			continue
		}
		if c.ReviewKind == "technical" {
			stats.Technical++
			r.limit(side + "Technical")
			continue
		}
		if len(p.Keys) > 0 && !slices.Contains(p.Keys, c.CheckKey) {
			continue
		}
		item, err := r.identify(c, p, docs, pdf)
		if err != nil {
			return nil, fmt.Errorf("%s 第 %d 条结论 %w", side, i+1, err)
		}
		item.index = i + 1
		// 同段不同引文及不同表行独立保留。重复卡不再计作另一侧的漏报。
		fingerprint := fmt.Sprintf("%q|%q|%#v", item.identity, item.reason, item.refs)
		if seen[fingerprint] {
			diff := difference{Kind: "duplicateCard", Key: item.key, Word: i + 1}
			if pdf {
				diff.Word, diff.PDF = 0, i+1
			}
			r.Differences = append(r.Differences, diff)
			continue
		}
		seen[fingerprint] = true
		cards = append(cards, item)
	}
	stats.Cards = len(cards)
	return cards, nil
}

// checkCoverage 用途 对照共享子项的执行状态，范围键只在原格式内用于查重。
// 参数 word、pdf 为双方子项，电子稿不适用的签章单独统计。
// 返回值 无，每组差异只计一次，不拼接到正式问题数量。
func (r *report) checkCoverage(word, pdf []filingaudit.AuditSubcheck) {
	type group struct{ rule, key string }
	groups := map[group][2][]string{}
	var order []group
	for side, list := range [][]filingaudit.AuditSubcheck{word, pdf} {
		seen := map[[3]string]bool{}
		for i, c := range list {
			id := [3]string{c.RuleID, c.Key, c.ScopeKey}
			if c.Status == "execution_failed" {
				r.limit("checkFailed")
			}
			if c.ScopeKey == "" {
				r.limit("missingCheckScope")
			} else if seen[id] {
				d := difference{Kind: "duplicateCheck", Key: c.Key, Word: i + 1}
				if side == 1 {
					d.Word, d.PDF = 0, i+1
				}
				r.Differences = append(r.Differences, d)
				continue
			}
			seen[id] = true
			if c.RuleID == "seals" {
				continue
			}
			k := group{c.RuleID, c.Key}
			counts, exists := groups[k]
			if !exists {
				order = append(order, k)
			}
			counts[side] = append(counts[side], c.Status)
			groups[k] = counts
		}
	}
	for _, k := range order {
		state := groups[k]
		slices.Sort(state[0])
		slices.Sort(state[1])
		if slices.Equal(state[0], state[1]) {
			r.Checks += len(state[0])
		} else {
			// 只有一个子项且同键已有业务差异时，直接附注，不再生成第二条。
			if max(len(state[0]), len(state[1])) == 1 && r.markCheckChange(k.key) {
				continue
			}
			r.Differences = append(r.Differences, difference{Kind: "checkChanged", Key: k.key})
		}
	}
}

// markCheckChange 用途 为唯一对应的卡片差异附注子项变化。
// 参数 key 为刚对比的检查点标识。
// 返回值 唯一对应且已附注时为真，多处实填不做猜测。
func (r *report) markCheckChange(key string) bool {
	var matched *difference
	for i, d := range r.Differences {
		if d.Key != key || key == "" {
			continue
		}
		switch d.Kind {
		case "wordOnly", "pdfOnly", "evidenceChanged", "conclusionChanged":
			if matched != nil {
				return false
			}
			matched = &r.Differences[i]
		}
	}
	if matched == nil {
		return false
	}
	matched.CheckChanged = true
	return true
}

// identify 用途 按检查点、规则、成组附件和实际引文对齐，保留每条证据的位置。
// 参数 c 为正式结论，p 为段页标注，docs 为附件索引，pdf 指定取证格式。
// 返回值 不依赖结论 ID 和原件顺序的卡片，含未绑定证据时返回错误。
func (r *report) identify(c filingaudit.AuditConclusion, p plan, docs map[attachment]int, pdf bool) (card, error) {
	rules := slices.Clone(c.RuleIDs)
	slices.Sort(rules)
	item := card{key: c.CheckKey, state: fmt.Sprintf("%q", []string{c.Conclusion, c.ReviewKind, c.ReviewCategory}),
		reason: strings.Join(strings.Fields(c.Reason), "")}
	for _, ref := range c.Evidence {
		id := docs[attachment{ref.AttachmentID, ref.ScopeID}]
		if id == 0 {
			return card{}, errors.New("证据未绑定同源附件")
		}
		e := citation{document: id, text: strings.Join(strings.Fields(ref.Quote), ""),
			paragraph: ref.WordAnchor.Paragraph, page: ref.PDFAnchor.Page, block: ref.Location}
		if !ref.HasDirectQuote() {
			r.limit("unverifiedQuote")
		}
		if !pdf {
			if e.paragraph < 1 || e.page != 0 {
				r.limit("wordAnchorMissing")
			}
			e.page = p.Documents[id-1].Positions[e.paragraph].Page
		} else if e.page < 1 || e.paragraph != 0 {
			r.limit("pdfAnchorMissing")
		}
		item.refs = append(item.refs, e)
	}
	slices.SortFunc(item.refs, func(a, b citation) int {
		return cmp.Or(cmp.Compare(a.document, b.document), cmp.Compare(a.text, b.text),
			cmp.Compare(a.page, b.page), cmp.Compare(a.paragraph, b.paragraph), cmp.Compare(a.block, b.block))
	})
	var identity strings.Builder
	fmt.Fprintf(&identity, "%q|%q|%q", c.Domain, c.CheckKey, rules)
	if c.CheckKey != "" && len(item.refs) > 0 {
		var sources []int
		for _, ref := range item.refs {
			sources = append(sources, ref.document)
		}
		item.topic = fmt.Sprintf("%s|%v", identity.String(), slices.Compact(sources))
	}
	if len(item.refs) == 0 {
		r.limit("noDirectEvidence")
		var targets []string
		for _, loc := range c.ReviewLocations {
			if loc.AttachmentID == "" {
				r.limit("missingReviewSource")
				continue
			}
			id := docs[attachment{loc.AttachmentID, loc.ScopeID}]
			if id == 0 {
				return card{}, errors.New("待核范围未绑定同源附件")
			}
			targets = append(targets, fmt.Sprintf("%d:%q", id, strings.Join(strings.Fields(loc.Label), "")))
		}
		if len(targets) == 0 {
			fmt.Fprintf(&identity, "|%q", item.reason)
		} else {
			slices.Sort(targets)
			fmt.Fprintf(&identity, "|%q", targets)
		}
	}
	for _, ref := range item.refs {
		fmt.Fprintf(&identity, "|%d:%q", ref.document, ref.text)
	}
	item.identity = identity.String()
	return item, nil
}

// match 用途 先配对原句相同的结论，再对唯一剩余的同一检查点标记证据变化。
// 参数 left、right 为两侧去重问题，p 为原件页码标注。
// 返回值 无，保留双边序号，避免将一次识别偏差重复算作一漏一增。
func (r *report) match(left, right []card, p plan) {
	byEvidence := make(map[string][]card)
	for _, b := range right {
		byEvidence[b.identity] = append(byEvidence[b.identity], b)
	}
	matched := map[int]bool{}
	used := map[int]bool{}
	// 先保留同页同判定的精确配对，避免前一行的变更抢走下一行的回执。
	for _, exact := range []bool{true, false} {
		for _, a := range left {
			if matched[a.index] {
				continue
			}
			for _, b := range byEvidence[a.identity] {
				if used[b.index] {
					continue
				}
				if exact && (a.state != b.state || a.reason != b.reason || !samePages(a, b)) {
					continue
				}
				matched[a.index], used[b.index] = true, true
				r.compareCard(a, b, p)
				break
			}
		}
	}
	wordOnly := unmatchedTopics(left, matched)
	pdfOnly := unmatchedTopics(right, used)
	for _, a := range left {
		if matched[a.index] {
			continue
		}
		if a.topic != "" && len(wordOnly[a.topic]) == 1 && len(pdfOnly[a.topic]) == 1 {
			b := pdfOnly[a.topic][0]
			used[b.index] = true
			r.Differences = append(r.Differences, difference{Kind: "evidenceChanged", Key: a.key, Word: a.index, PDF: b.index})
			continue
		}
		r.Differences = append(r.Differences, difference{Kind: "wordOnly", Key: a.key, Word: a.index})
	}
	for _, b := range right {
		if !used[b.index] {
			r.Differences = append(r.Differences, difference{Kind: "pdfOnly", Key: b.key, PDF: b.index})
		}
	}
}

// samePages 用途 区分同一检查点在不同页引用的同文内容。
// 参数 a 为已映射预期页的 Word 卡，b 为对应 PDF 候选。
// 返回值 双方全部引用所在页相同时为真。
func samePages(a, b card) bool {
	return slices.EqualFunc(a.refs, b.refs, func(x, y citation) bool { return x.page == y.page })
}

// unmatchedTopics 用途 按检查点及同源附件分组未命中卡片，避免多对象间猜测配对。
// 参数 items 为一侧卡片，used 为已匹配序号。
// 返回值 各组剩余判断。
func unmatchedTopics(items []card, used map[int]bool) map[string][]card {
	out := map[string][]card{}
	for _, c := range items {
		if !used[c.index] {
			out[c.topic] = append(out[c.topic], c)
		}
	}
	return out
}

// compareCard 用途 独立核对判定、原句、物理页和平台观测到的逻辑页标签。
// 参数 a、b 为同一检查及依据的两条结论，p 为人工位置标注。
// 返回值 无，同卡同类偏差只报告一次。
func (r *report) compareCard(a, b card, p plan) {
	record := func(kind string) {
		r.Differences = append(r.Differences, difference{Kind: kind, Key: a.key, Word: a.index, PDF: b.index})
	}
	if a.state != b.state {
		record("conclusionChanged")
	} else if a.reason != b.reason {
		record("reasonChanged")
	} else {
		r.Matched++
	}
	mismatch := ""
	for i, x := range a.refs {
		doc := p.Documents[x.document-1]
		pos, ok := doc.Positions[x.paragraph]
		page := b.refs[i].page
		switch {
		case !ok || pos.Page < 1:
			r.limit("missingPosition")
		case page != pos.Page:
			mismatch = "pageMismatch"
		case len(doc.PageLabels) == 0:
			r.limit("missingPageLabels")
		case page > len(doc.PageLabels):
			mismatch = "pageMismatch"
		case doc.PageLabels[page-1] != pos.Label:
			if mismatch == "" {
				mismatch = "labelMismatch"
			}
		default:
			r.Locations++
		}
	}
	if mismatch != "" {
		record(mismatch)
	}
}

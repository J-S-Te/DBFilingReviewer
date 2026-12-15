package review

import (
	"encoding/json"
	"slices"

	"dbfilingreviewer/internal/filingaudit"
)

type receiptFact struct {
	kind, id, attachment, name, scope, location string
}

// completedCount 用途 从验收回执计算去重进度，仅供判断重试有无新增核验。
// 参数 无，允许未请求续审时传空接收者。
// 返回值 同一原件同一位置的规则计一次，确认依据再计一次，质量和跨章按独立窗口计量。
func (s *auditReceipts) completedCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	facts := make(map[receiptFact]int)
	for _, raw := range s.data {
		var batch filingaudit.BatchResult
		if err := json.Unmarshal(raw, &batch); err != nil {
			s.failure = errResumeStorage
			return 0
		}
		for _, check := range batch.Checks {
			countCheck(facts, check)
		}
		if batch.Quality != nil {
			for id := range batch.Quality.CompletedWindows {
				facts[receiptFact{kind: "quality", id: id}] = 1
			}
		}
		if batch.Relations != nil {
			for id := range batch.Relations.RelationWindows {
				facts[receiptFact{kind: "relations", id: id}] = 1
			}
		}
	}
	total := 0
	for _, value := range facts {
		total += value
	}
	return total
}

// countCheck 用途 汇总已验收的规则事实，排除未执行占位和缺少依据的通过项。
// 参数 facts 是本案按位置去重的进度，check 为当前已持久化的规则回执。
// 返回值 无，对同一位置只保留已达到的最高确认程度。
func countCheck(facts map[receiptFact]int, check filingaudit.Result) {
	if check.RuleID == "" || filingaudit.IsIncompleteRuleMessage(check.Message) ||
		check.Status != "manual" && len(check.Evidence) == 0 {
		return
	}
	key := receiptFact{kind: "check", id: check.RuleID}
	if len(check.Evidence) != 0 {
		first := check.Evidence[0]
		key.attachment, key.name = first.AttachmentID, first.FileName
		key.scope, key.location = first.ScopeID, first.Location
	}
	verified := check.Status != "manual" || slices.ContainsFunc(check.Evidence, func(ref filingaudit.Evidence) bool {
		return ref.Kind == "image" && ref.Quote != ""
	})
	if verified {
		facts[key] = 2
	} else if facts[key] == 0 {
		facts[key] = 1
	}
}

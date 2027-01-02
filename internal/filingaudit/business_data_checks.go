package filingaudit

import (
	"slices"
	"strings"
)

const businessDataPrefix = "business_use_"

type businessDataSheet struct {
	sheet filingTableSheet
	name  Evidence
}

// businessDataSheets 用途 将唯一实填名称关联到表六，重名和无法定位的格子不用于比对。
// 参数 sheets 为已绑定到本对象的物理表六。
// 返回值 以完整数据名称为键的可比表单，重名项不含证据。
func businessDataSheets(sheets []filingTableSheet) map[string]businessDataSheet {
	index := make(map[string]businessDataSheet, len(sheets))
	for _, sheet := range sheets {
		ref := extensionField(sheet, "F6.01", "name", "数据名称")
		if !ref.HasDirectQuote() || !branchActualValue(ref.Quote) || strings.ContainsAny(ref.Quote, "、，,；;\n") {
			continue
		}
		if _, seen := index[ref.Quote]; seen {
			index[ref.Quote] = businessDataSheet{}
			continue
		}
		index[ref.Quote] = businessDataSheet{sheet, ref}
	}
	return index
}

// planBusinessChecks 用途 同一对象只读取一次报告和表二，独立报告不借用未绑定表单。
// 参数 policy 为策略，docs 为原件，batch 为唯一匹配对象，plans 为字段及关联核验结果。
// 返回值 启用的业务检查新增的缺陷及待核事项。
func planBusinessChecks(policy AuditPolicy, docs []Document, batch []filingBatchObject,
	plans ...[]AuditSubcheck,
) []AuditSubcheck {
	var prior, servicePrior []*AuditSubcheck
	for _, checks := range plans {
		for i := range checks {
			check := &checks[i]
			if check.Status != "issue_found" && check.Status != "insufficient_evidence" {
				continue
			}
			switch check.Key {
			case filingFormBranchPrefix + "personal_selection", "value_personal", crossDataFlowKey:
				prior = append(prior, check)
			case "relation_audience", crossNewTechKey, "form_report_mobile_application":
				servicePrior = append(servicePrior, check)
			}
		}
	}
	var plan []AuditSubcheck
	seen := map[materialKey]bool{}
	var copies impactIndex
	if policy.BusinessContextChecks {
		copies = make(impactIndex)
	}
	review := func(doc Document, object *filingBatchObject) {
		var data *businessDataFacts
		var context *businessContext
		if policy.BusinessDataChecks {
			data = &businessDataFacts{}
		}
		if policy.BusinessContextChecks {
			context = &businessContext{report: doc}
		}
		var impact *impactReview
		if doc.Kind == report {
			seen[doc.materialKey()] = true
			if policy.ImpactReasoningChecks {
				impact = &impactReview{}
			}
			readBusinessReport(doc, data, context, impact)
		}
		var sheets []filingTableSheet
		if object != nil && (data != nil || context != nil) {
			sheets = object.sheets[6]
			sheet := object.primary
			ref := extensionField(sheet, "F2.04", "description", "承载业务情况", "业务描述", "承载业务描述")
			ref.Quote = maskPersonalData(ref.Quote)
			if data != nil && ref.Location != "" {
				data.read(*sheet.doc, ref, false)
			}
			if context != nil {
				context.readForm(sheet, ref)
			}
		}
		if data != nil {
			plan = append(plan, data.checks(doc, sheets, prior)...)
		}
		var notices []AuditSubcheck
		if context != nil {
			notices = context.checks(servicePrior, copies)
			plan = append(plan, notices...)
		}
		if impact != nil {
			plan = append(plan, impact.checks(doc, notices)...)
		}
	}
	for i := range batch {
		object := &batch[i]
		var doc Document
		if len(object.reports) == 1 && !hasAmbiguousObjectNumbers(object.reports) {
			doc = object.reports[0]
		}
		review(doc, object)
	}
	for _, doc := range docs {
		if doc.Kind != report || doc.UnreadableReason != "" || seen[doc.materialKey()] || hasAmbiguousObjectNumbers([]Document{doc}) {
			continue
		}
		review(doc, nil)
	}
	return plan
}

// checks 用途 同一声明的同类问题只给一次反馈，原有规则已处理的同一行为不再另报。
// 参数 doc 为声明所在的报告，sheets 为同对象的表六，prior 为已核的业务字段。
// 返回值 按原件位置区分的缺陷或待核，确证矛盾优先。
func (f *businessDataFacts) checks(doc Document, sheets []filingTableSheet, prior []*AuditSubcheck) []AuditSubcheck {
	if len(f.actions) == 0 {
		return nil
	}
	index := businessDataSheets(sheets)
	var out []AuditSubcheck
	for _, action := range f.actions {
		data := index[action.name]
		if action.covered(data, prior) {
			continue
		}
		check := action.compareSheet(data)
		if check.Key == "" {
			check = action.compareReport(doc, f)
		}
		if check.Key == "" {
			continue
		}
		pos := slices.IndexFunc(out, func(old AuditSubcheck) bool { return old.Key == check.Key && old.ScopeKey == check.ScopeKey })
		if pos < 0 {
			out = append(out, check)
		} else if check.Status == "issue_found" && out[pos].Status != "issue_found" {
			out[pos] = check
		}
	}
	return out
}

// covered 用途 核实原有表六或数据流转回执是否已处理同一动作或同名表的同一勾选。
// 参数 data 为唯一对应的数据表，prior 为前序本地检查。
// 返回值 已有同一整改事项时为真，其他表或其他方向仍单独审核。
func (a businessDataAction) covered(data businessDataSheet, prior []*AuditSubcheck) bool {
	if a.key != "personal" && a.key != "flow" {
		return false
	}
	for _, check := range prior {
		if (a.key == "flow") != (check.Key == crossDataFlowKey) {
			continue
		}
		sameSheet := a.key == "personal" && data.name.Location != "" &&
			check.ScopeKey == fieldSubcheckScope(*data.sheet.doc, data.sheet.group.first)
		if sameSheet && check.Key == "value_personal" {
			return true
		}
		for _, ref := range check.Evidence {
			if sameBusinessQuote(ref, a.ref) || sameSheet && sameBusinessQuote(ref, data.name) {
				return true
			}
		}
	}
	return false
}

// compareSheet 用途 对照同名表六的实选项，缺项、歧义和不同数据名交给原有规则。
// 参数 data 为与本次动作中的数据名称一致的表六。
// 返回值 可确定的矛盾或需要复核的来源，未命中时为空。
func (a businessDataAction) compareSheet(data businessDataSheet) AuditSubcheck {
	if data.name.Location == "" {
		return AuditSubcheck{}
	}
	sheet := data.sheet
	var claim Evidence
	var title, message string
	switch a.key {
	case "personal":
		claim = extensionField(sheet, "F6.06", "choice", "个人信息涉及情况")
		if !exclusiveSelection(claim, "不涉及", "不涉及个人信息") {
			return AuditSubcheck{}
		}
		title, message = "个人信息处理范围", "业务中实际处理“"+a.field+"”，同名数据的表六 06 却勾选不涉及。请核对处理范围。"
	case "source":
		claim = extensionField(sheet, "F6.09", "choice", "数据来源")
		if !exclusiveSelection(claim, "自行采集", "本单位自行采集", "自主采集") {
			return AuditSubcheck{}
		}
		title, message = "数据来源核实", "业务中从其他系统取得数据，表六 09 只选自行采集。请核实来源系统是否仅转送本单位采集的数据。"
	case "flow":
		claim = extensionField(sheet, "F6.11", "choice", "与其他数据处理者的交互情况", "与其他数据处理者交互情况")
		if !a.external || !exclusiveSelection(claim, "无交互") {
			return AuditSubcheck{}
		}
		title, message = "对外数据交互", "业务中实际向外部提供本项数据，表六 11 却勾选无交互。请核对接收方和交互情况。"
	case "storage":
		claim = extensionField(sheet, "F6.12", "jurisdiction", "数据存储位置", "存储位置")
		if !slices.Contains([]string{"不落地存储", "不在本地保存", "不在本地存储"}, claim.Quote) {
			return AuditSubcheck{}
		}
		title, message = "本地数据存储", "同一数据在业务中写入本地，表六 12 却声明不落地。请核对实际存储位置。"
	default:
		return AuditSubcheck{}
	}
	claim, ok := carriedValueAnchor(*sheet.doc, claim)
	if !ok {
		return AuditSubcheck{}
	}
	name, ok := carriedValueAnchor(*sheet.doc, data.name)
	if !ok {
		return AuditSubcheck{}
	}
	return extensionNotice(sheet, businessDataPrefix+a.key, title, message, a.key != "source", claim, name, a.ref)
}

// compareReport 用途 将实际动作与当前系统的全范围声明对照，间接线索只提示复核。
// 参数 doc 为声明所属原件，facts 为本对象已定位的声明。
// 返回值 含两侧原文的检查结果，缺少同范围声明时为空。
func (a businessDataAction) compareReport(doc Document, facts *businessDataFacts) AuditSubcheck {
	key := a.key
	var claim Evidence
	var title, message string
	defect := true
	switch key {
	case "inventory":
		claim, title, defect = facts.logs, "业务记录与数据清单", false
		message = "业务描述中有具体业务记录，承载数据却仅列日志。请核实记录是否由本系统处理，或由其他系统保存。"
	case "personal":
		if a.collected && facts.noCollection.Location != "" {
			claim, title = facts.noCollection, "个人信息采集范围"
			message = "业务中明确采集“" + a.field + "”，报告却声明不采集个人信息。请核对实际采集范围。"
			break
		}
		for _, d := range facts.denials {
			if d.denied&a.class != 0 {
				claim, title = d.source, "个人信息处理范围"
				message = "业务中实际处理“" + a.field + "”，报告却声明“" + d.field + "”。请核对个人信息处理范围，查询和存储应分别说明。"
				break
			}
		}
	case "source":
		claim, title, defect = facts.own, "数据来源核实", false
		message = "业务中从其他系统取得数据，报告却称全部自行采集。请核实来源系统是否仅转送本单位自行采集的数据。"
	case "flow":
		if a.external && facts.noExchange.Location != "" {
			claim, title = facts.noExchange, "对外数据交互"
			message = "业务中实际向外部提供数据，与报告声明无对外数据交互相反。请核对接收方和提供的数据。"
		} else {
			claim, title = facts.receive, "数据传输方向"
			message = "业务中有发送数据的操作，与报告中只接收数据的声明相反。请核对数据传输方向。"
		}
	case "storage":
		claim, title = facts.noStorage, "本地数据存储"
		message = "业务明确将数据写入本地，报告却声明数据不落地。请核对实际存储位置。"
	case "history":
		key, claim, title, defect = "storage", facts.noHistory, "历史记录查询", false
		message = "业务支持查询本地历史记录，报告却声明不保留历史业务数据。请核实历史记录的来源及保存方式。"
	}
	if claim.Location == "" || claim == a.ref {
		return AuditSubcheck{}
	}
	return businessNotice(doc, claim.Location, businessDataPrefix+key, title, message, defect, claim, a.ref)
}

// sameBusinessQuote 用途 只认同原件同位置的同一引文，避免同页不同事实相互覆盖。
// 参数 first、second 为两份审核回执引用的原文。
// 返回值 身份、实际位置和引文均吻合时为真。
func sameBusinessQuote(first, second Evidence) bool {
	return first.Location != "" && first.Location == second.Location && first.materialKey() == second.materialKey() &&
		first.Quote != "" && strings.Trim(first.Quote, " 。；;") == strings.Trim(second.Quote, " 。；;")
}

// isReasoningCheck 用途 确认使用全部原文来归并反馈的业务和定级论证检查。
// 参数 key 为审核检查标识。
// 返回值 业务合理性或定级论证检查返回真。
func isReasoningCheck(key string) bool {
	return strings.HasPrefix(key, businessContextPrefix) || strings.HasPrefix(key, impactReviewPrefix)
}

// isBusinessCheck 用途 仅识别共用同一事实与定位规则的业务增量检查。
// 参数 key 为审核矩阵中的检查标识。
// 返回值 属于业务数据、业务合理性或定级论证核验时为真。
func isBusinessCheck(key string) bool {
	return strings.HasPrefix(key, businessDataPrefix) || isReasoningCheck(key)
}

// repeatsBusinessCheck 用途 按整改主题和双侧原文核对本地与语义结果，保留仅同页或同段的独立事项。
// 参数 local 为本地检查，message、refs 为另一路反馈和引文。
// 返回值 另一发现的全部依据均为相同事实时为真。
func repeatsBusinessCheck(local AuditSubcheck, message string, refs []Evidence) bool {
	if !isBusinessCheck(local.Key) || len(local.Evidence) == 0 || len(refs) == 0 {
		return false
	}
	if local.Key != businessContextPrefix+"placeholder" && (len(refs) < 2 || len(local.Evidence) < 2) {
		return false
	}
	var terms []string
	switch strings.TrimPrefix(strings.TrimPrefix(local.Key, businessDataPrefix), businessContextPrefix) {
	case "personal":
		terms = []string{"个人信息", "个人数据", "敏感信息"}
	case "flow":
		terms = []string{"数据交互", "流转", "数据交换", "对外提供", "传输方向", "回传"}
	case "source":
		terms = []string{"数据来源", "自行采集"}
	case "inventory":
		terms = []string{"承载数据", "数据清单", "日志"}
	case "storage":
		terms = []string{"落地", "本地存储", "存储位置", "历史记录"}
	case "users":
		terms = []string{"注册用户", "用户总数", "用户规模"}
	case "records":
		terms = []string{"用户档案", "独立档案"}
	case "retention":
		terms = []string{"留存", "保存年限", "月新增", "永久保存"}
	case "volume":
		terms = []string{"日均", "全年办理", "年业务量"}
	case "access":
		terms = []string{"内网", "专网", "登录", "直接访问", "使用人员", "服务对象", "移动办理"}
	case "dependency":
		terms = []string{"统一认证", "身份认证", "外部依赖", "依赖外部"}
	case "placeholder":
		terms = []string{"占位", "模板", "填写提示"}
	case "mismatch":
		terms = []string{"项目名称", "系统名称", "定级对象名称"}
	case "impact", "copied":
		terms = []string{"影响分析", "套用", "照搬", "业务后果"}
	case impactReviewPrefix + "business_subject", impactReviewPrefix + "service_subject":
		terms = []string{"侵害客体", "受损客体", "受影响客体", "受害客体"}
	case impactReviewPrefix + "business_degree", impactReviewPrefix + "service_degree":
		terms = []string{"侵害程度", "损害程度", "危害程度"}
	case impactReviewPrefix + "business_basis", impactReviewPrefix + "service_basis":
		terms = []string{"具体后果", "损害后果", "定级依据", "论证不足", "混用"}
	case impactReviewPrefix + "reuse":
		terms = []string{"照搬", "相同", "重复", "雷同"}
	default:
		return false
	}
	if !containsOne(message, terms) {
		return false
	}
	if isReasoningCheck(local.Key) {
		// 覆盖缺口可能附带一条无引文的位置。只比较双方的实际原句，顺序无关。
		for _, e := range local.Evidence {
			if e.HasDirectQuote() && !slices.ContainsFunc(refs, func(ref Evidence) bool { return sameBusinessQuote(e, ref) }) {
				return false
			}
		}
		for _, ref := range refs {
			if !slices.ContainsFunc(local.Evidence, func(e Evidence) bool { return sameBusinessQuote(e, ref) }) {
				return false
			}
		}
		return true
	}
	// 表六还有名称引文，必须同时命中实际动作和相反声明，名称本身不能替代任一侧。
	evidence := local.Evidence
	foundFirst, foundLast := false, false
	for _, ref := range refs {
		if !slices.ContainsFunc(evidence, func(e Evidence) bool { return sameBusinessQuote(e, ref) }) {
			return false
		}
		foundFirst = foundFirst || sameBusinessQuote(evidence[0], ref)
		foundLast = foundLast || sameBusinessQuote(evidence[len(evidence)-1], ref)
	}
	return foundFirst && foundLast
}

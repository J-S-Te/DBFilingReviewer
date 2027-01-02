package filingaudit

import (
	"regexp"
	"slices"
	"strings"
)

const currentSystemPrefix = `^(?:(?:本|该)(?:定级对象|系统|平台)(?:的)?)?`

var (
	internalAudience      = regexp.MustCompile(currentSystemPrefix + `(?:服务对象(?:仅)?(?:为|是|[：:])|(?:仅|只)面向)(?:本)?(?:单位)?内部(?:人员|用户|工作人员)(?:提供服务)?$`)
	externalAudience      = regexp.MustCompile(currentSystemPrefix + `(?:服务对象(?:为|是|[：:])|面向|仅面向)(?:社会公众|公众用户)(?:提供服务|开放)?$`)
	nationwide            = regexp.MustCompile(currentSystemPrefix + `(?:地理)?(?:服务范围|服务覆盖范围)(?:为|是|[：:]|覆盖)全国(?:各地)?$`)
	localOnly             = regexp.MustCompile(currentSystemPrefix + `(?:地理)?服务范围(?:仅限于|仅限|仅为)(?:本地市|本市|市内)$`)
	subsystemReport       = regexp.MustCompile(currentSystemPrefix + `(?:是|为|属于)[\p{Han}A-Za-z0-9]{1,45}的(?:分系统|子系统)$`)
	independentReport     = regexp.MustCompile(currentSystemPrefix + `(?:为|是)独立系统[，,]?(?:不是|非|不属于)(?:任何)?分系统$`)
	cloudOnly             = regexp.MustCompile(currentSystemPrefix + `(?:全部|仅|完全)部署(?:在|于)(?:云上|[\p{Han}A-Za-z0-9]{0,30}云平台)$`)
	cloudName             = regexp.MustCompile(currentSystemPrefix + `(?:使用的)?云平台名称(?:为|是|[：:])([\p{Han}A-Za-z0-9_.-]{2,45})$`)
	jurisdictionStatement = regexp.MustCompile(`^(?:的)?(?:数据)?(?:全部|均|仅)存储(?:在|于)(?:中国)?(境外|境内)$`)
	recordStatement       = regexp.MustCompile(`^(?:包含|涉及|含有|存储|其中)?个人信息(?:数量|条数)?(?:为|共|[：:])?\s*[0-9]+(?:\.[0-9]+)?\s*万条$`)
)

// reportRelationChecks 用途 在同对象且定级日期无已知冲突时比对服务、部署、系统关系和数据。
// 参数 object 为已匹配表单，platform 为客户平台实填值，other 为唯一匹配的报告。
// 返回值 附带双边原文的增量回执，范围不明时不生成确定性问题。
func reportRelationChecks(object filingBatchObject, platform Evidence, other Document) []AuditSubcheck {
	clauses := batchReportClauses(other)
	if other.ParsedPDF != nil {
		uncertain := map[string]bool{}
		for _, line := range other.Lines {
			if line.PDFUncertain {
				uncertain[line.Location] = true
			}
		}
		clauses = slices.DeleteFunc(clauses, func(c batchReportClause) bool { return uncertain[c.ref.Location] })
	}
	plan := serviceRelationChecks(object.primary, clauses)
	plan = append(plan, systemRelationChecks(object.primary, platform, clauses)...)
	names := make([]Evidence, len(object.sheets[6]))
	counts := make(map[string]int)
	for i, sheet := range object.sheets[6] {
		names[i] = extensionField(sheet, "F6.01", "name", "数据名称")
		counts[comparable(names[i].Quote)]++
	}
	for i, sheet := range object.sheets[6] {
		if counts[comparable(names[i].Quote)] == 1 {
			plan = append(plan, dataRelationChecks(sheet, names[i], clauses)...)
		}
	}
	return plan
}

// reportOpposite 用途 限定同口径章节中具有唯一明确方向的实际表述。
// 参数 clauses 为报告正文分句，sections 为可比章节，positive、negative 为相反方向的事实匹配式。
// 返回值 正向或反向标记和证据，两者并存或都没有时为空。
func reportOpposite(clauses []batchReportClause, sections []string, positive, negative *regexp.Regexp) (int, Evidence) {
	a := firstBatchClause(clauses, sections, positive)
	b := firstBatchClause(clauses, sections, negative)
	switch {
	case a.text != "" && b.text == "":
		return 1, a.ref
	case b.text != "" && a.text == "":
		return -1, b.ref
	}
	return 0, Evidence{}
}

// exclusiveSelection 用途 判断唯一勾选项的实际文字，避免把模板和多选当成排他性声明。
// 参数 ref 为原格，options 为可接受的完整名称。
// 返回值 仅一个勾选且对应完整名称时为真。
func exclusiveSelection(ref Evidence, options ...string) bool {
	selections := conditionalSelectedOption.FindAllString(ref.Quote, 2)
	if len(selections) != 1 {
		return false
	}
	value := strings.TrimLeft(comparable(selections[0]), "☑☒✓✔√0123456789")
	return slices.Contains(options, value)
}

// serviceAudience 用途 统一识别表二服务对象实际勾选的内部人员范围。
// 参数 sheet 为本对象表二。
// 返回值 服务对象格原文和是否仅勾选内部人员。
func serviceAudience(sheet filingTableSheet) (Evidence, bool) {
	ref := extensionField(sheet, "F2.05", "audience", "服务对象", "网络服务对象")
	return ref, exclusiveSelection(ref, "单位内部人员", "本单位内部人员", "仅单位内部人员", "仅本单位内部人员", "内部人员")
}

// serviceRelationChecks 用途 只比较明确互斥的服务对象与覆盖范围。
// 参数 sheet 为表二，clauses 为同对象报告正文。
// 返回值 可由双方实填直接核实的差异，职业细分和服务子集不参与判断。
func serviceRelationChecks(sheet filingTableSheet, clauses []batchReportClause) []AuditSubcheck {
	var plan []AuditSubcheck
	sections := []string{"R03", "R10"}
	audience, internal := serviceAudience(sheet)
	direction, ref := reportOpposite(clauses, sections, externalAudience, internalAudience)
	if direction == 1 && internal ||
		direction == -1 && exclusiveSelection(audience, "社会公众", "仅社会公众") {
		plan = append(plan, extensionNotice(sheet, "relation_audience", "服务对象比对",
			"表二 05 和定级报告对内部人员、社会公众的服务对象描述不一致，请统一服务对象范围。", true, audience, ref))
	}
	scope := extensionField(sheet, "F2.05", "scope", "地理服务范围", "服务范围")
	direction, ref = reportOpposite(clauses, sections, nationwide, localOnly)
	if direction == 1 && exclusiveSelection(scope, "本地市", "本市", "仅本地市", "市内") ||
		direction == -1 && exclusiveSelection(scope, "全国") {
		plan = append(plan, extensionNotice(sheet, "relation_scope", "地理服务范围比对",
			"表二 05 与定级报告对服务范围的描述不一致，一处仅限本市，另一处覆盖全国。", true, scope, ref))
	}
	return plan
}

// systemRelationChecks 用途 对照报告中的分系统归属、排他性部署声明和云平台名称。
// 参数 sheet 为表二，platform 为表四客户平台实填，clauses 为同对象报告正文。
// 返回值 确定性矛盾以及可能为平台别称的待核项。
func systemRelationChecks(sheet filingTableSheet, platform Evidence, clauses []batchReportClause) []AuditSubcheck {
	var plan []AuditSubcheck
	parent := extensionField(sheet, "F2.09", "choice", "是否为分系统", "是否分系统")
	direction, ref := reportOpposite(clauses, []string{"R02", "R03"}, subsystemReport, independentReport)
	choice := technologyChoice(parent.Quote)
	if direction == 1 && choice == "no" || direction == -1 && choice == "yes" {
		plan = append(plan, extensionNotice(sheet, "relation_parent", "分系统归属比对",
			"表二 09 与定级报告对当前对象是否为分系统的表述相反。", true, parent, ref))
	}
	deployment := extensionField(sheet, "F2.06", "deployment", "部署范围")
	direction, ref = reportOpposite(clauses, []string{"R02"}, cloudOnly, exclusiveLocal)
	if direction == 1 && exclusiveLocal.MatchString(deployment.Quote) || direction == -1 && cloudOnly.MatchString(deployment.Quote) {
		plan = append(plan, extensionNotice(sheet, "relation_deployment", "系统部署位置比对",
			"表二 06 与报告的部署描述相反，一处写明全部本地部署，另一处写明全部云上部署。", true, deployment, ref))
	}
	if !platform.HasDirectQuote() {
		return plan
	}
	for _, clause := range clauses {
		match := cloudName.FindStringSubmatch(clause.text)
		if clause.section == "R02" && match != nil && !samePlatform(match[1], platform.Quote) {
			plan = append(plan, extensionNotice(sheet, "relation_platform", "云平台名称比对",
				"表四云服务客户平台名称与报告中的云平台名称不同，请核实是否为同一平台、别称或多云部署。", false, platform, clause.ref))
			break
		}
	}
	return plan
}

// dataRelationChecks 用途 在报告 R04 中按表六实填分类名称精确关联数据，排除备份和其他分类。
// 参数 sheet 为当前表六，name 为同对象唯一的分类名称，clauses 为同一对象的报告正文。
// 返回值 境内外存储的确定矛盾或需核实统计口径的个人信息数量差异。
func dataRelationChecks(sheet filingTableSheet, name Evidence, clauses []batchReportClause) []AuditSubcheck {
	if !name.HasDirectQuote() || strings.ContainsAny(name.Quote, "、,，;；\n") || !branchActualValue(name.Quote) {
		return nil
	}
	var facts []batchReportClause
	for _, clause := range clauses {
		if clause.section != "R04" || !strings.HasPrefix(clause.text, name.Quote) {
			continue
		}
		clause.text = strings.TrimLeft(strings.TrimPrefix(clause.text, name.Quote), " ：:，,")
		facts = append(facts, clause)
	}
	storage := extensionField(sheet, "F6.12", "jurisdiction", "数据存储位置", "存储位置")
	var plan []AuditSubcheck
	var jurisdiction string
	var ref Evidence
	for _, fact := range facts {
		match := jurisdictionStatement.FindStringSubmatch(fact.text)
		if match == nil {
			continue
		}
		if jurisdiction != "" && jurisdiction != match[1] {
			jurisdiction = ""
			break
		}
		jurisdiction, ref = match[1], fact.ref
	}
	stated := ""
	if match := jurisdictionStatement.FindStringSubmatch(storage.Quote); match != nil {
		stated = match[1]
	} else if exclusiveSelection(storage, "境内", "中国境内") {
		stated = "境内"
	} else if exclusiveSelection(storage, "境外", "中国境外") {
		stated = "境外"
	}
	if jurisdiction != "" && stated != "" && stated != jurisdiction {
		plan = append(plan, extensionNotice(sheet, "relation_jurisdiction", "数据存储地域比对",
			"同一数据在表六 12 与报告 R04 中的境内外存储声明相反，请核实实际存储地域。", true, name, storage, ref))
	}
	return append(plan, recordRelationChecks(sheet, name, facts)...)
}

// recordRelationChecks 用途 比对具名数据的个人信息万条数，不以数据总容量或人数替代。
// 参数 sheet 为表六，name 为当前分类名称，facts 为该分类的报告分句。
// 返回值 数值不同仅建议核实，统计时点或保留周期可能不同。
func recordRelationChecks(sheet filingTableSheet, name Evidence, facts []batchReportClause) []AuditSubcheck {
	total := extensionField(sheet, "F6.07", "personalCount", "数据总量", "数据总量万条")
	count, known := personalRecordAmount(total.Quote)
	if !known || pdfChoiceUncertain(*sheet.doc, sheet.group, "F6.07", "personalUnit") {
		return nil
	}
	for _, fact := range facts {
		if !recordStatement.MatchString(plainFilingDigits(fact.text)) {
			continue
		}
		amount, ok := personalRecordAmount(fact.text)
		if ok && count != amount {
			return []AuditSubcheck{extensionNotice(sheet, "relation_records", "个人信息条数比对",
				"同一类数据在表六 07 和报告 R04 的个人信息条数不同，请核实统计时点、范围及保留周期。", false, name, total, fact.ref)}
		}
	}
	return nil
}

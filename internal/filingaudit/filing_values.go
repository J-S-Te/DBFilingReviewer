package filingaudit

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	regionQuantity = regexp.MustCompile(`(?:跨省|跨地市)[（(：: _]*([0-9]+)[）) _]*(?:个|省|地市)`)
	ipv4Value      = regexp.MustCompile(`^([0-9]{1,3}(?:\.[0-9]{1,3}){3})(?:/([0-9]{1,3}))?$`)
	portValue      = regexp.MustCompile(`(?i)^(?:(?:https?|ftps?|tcp|udp|ssh|sftp|smtp|dns|tls|端口)[ \t:/：=]*)?([0-9]{1,10})(?:\s*[-~至]\s*([0-9]{1,10}))?(?:/(?:tcp|udp))?$`)
	volumeValue    = regexp.MustCompile(`(?i)(?:^|[\s,，；;:：总量约])([0-9]+(?:\.[0-9]+)?)\s*([KMGT])B\b`)
	groupedAmount  = regexp.MustCompile(`[0-9][，,][0-9]`)
	personalAmount = regexp.MustCompile(`(?i)^(?:其中|包含|涉及|含有|存储)?(?:个人信息(?:数量|条数)?[为共:：\s_]*)?([0-9]+(?:\.[0-9]+)?)[\s_]*万条[。]?$`)
)

// extensionField 用途 仅从当前物理表的唯一可读栏位提取扩展核验所需原文。
// 参数 sheet 为所属表，group、key 为字段契约，labels 为允许的表头。
// 返回值 带真实位置的实填引文，候选不唯一或读数不可靠时为空。
func extensionField(sheet filingTableSheet, group, key string, labels ...string) Evidence {
	doc := *sheet.doc
	cell, ok := findFilingConditionCell(sheet.group, labels...)
	if !ok || pdfChoiceUncertain(doc, sheet.group, group, key) ||
		!filingConditionCellReadable(doc, cell.value) || !filled(cell.value.Text) {
		return Evidence{}
	}
	ref := filingCellEvidence(doc, cell.value)
	if ref.Location == "" || !ref.HasDirectQuote() || !strings.Contains(cell.value.Text, ref.Quote) {
		return Evidence{}
	}
	return ref
}

// extensionNotice 用途 在目标表范围内独立登记有原文支持的矛盾或业务待核。
// 参数 sheet 为主表，key、title、message 为检查标识和提示，defect 表示证据足以判错，refs 为双方依据。
// 返回值 保留原有实填检查的新增回执。
func extensionNotice(sheet filingTableSheet, key, title, message string,
	defect bool, refs ...Evidence,
) AuditSubcheck {
	return businessNotice(*sheet.doc, sheet.group.first, key, title, message, defect, refs...)
}

// businessNotice 用途 为表单或定级报告生成一项带原文依据的本地业务核验。
// 参数 doc、location 为主原件与登记位置，key、title、message 为规则标识及反馈，defect 为是否确证，refs 为双方原文。
// 返回值 按原件范围登记的缺陷或待核回执。
func businessNotice(doc Document, location, key, title, message string, defect bool, refs ...Evidence) AuditSubcheck {
	out := evaluation{Evidence: refs}
	if defect {
		out.Failed = []string{message}
	} else {
		out.Manual = []string{message}
	}
	check := plannedFieldSubcheck(doc, codeCheckpointKeys[key], key, title, out)
	setFieldOccurrence(&check, doc, location)
	if defect && check.Status == "issue_found" {
		check.finding = reviewFinding{Kind: "defect", Field: key, CheckKey: key, AuditScope: check.ScopeKey, Place: title}
		for _, ref := range refs[1:] {
			if separateMaterialSources(refs[0], ref) {
				check.finding.Kind = "cross_defect"
				break
			}
		}
	}
	return check
}

// filingValueChecks 用途 对同一张备案表中已有实填的数量、格式和依赖关系进行增量核验。
// 参数 doc 为原件，group 为当前表二或表六。
// 返回值 仅含需要处理的提示，未读清的前提留给现有覆盖检查。
func filingValueChecks(doc Document, group filingSubcheckRows) []AuditSubcheck {
	sheet := filingTableSheet{doc: &doc, group: group}
	if group.table.number == 6 {
		return dataValueChecks(sheet)
	}
	plan := regionValueChecks(sheet)
	nature := extensionField(sheet, "F2.06", "nature", "网络性质")
	if selectedFilingConditionOption(nature.Quote, "互联网") != "" {
		plan = append(plan, networkValueChecks(sheet, nature)...)
	}
	parent := extensionField(sheet, "F2.09", "choice", "是否分系统", "是否为分系统")
	if technologyChoice(parent.Quote) != "no" {
		return plan
	}
	refs := []Evidence{parent}
	for _, ref := range []Evidence{
		extensionField(sheet, "F2.10", "name", "上级系统名称"),
		extensionField(sheet, "F2.11", "name", "上级系统所属单位", "上级系统所属单位名称"),
	} {
		if !slices.Contains([]string{"", "无", "不适用", "不涉及", "暂无", "不详", "未填写", "否"}, comparable(ref.Quote)) {
			refs = append(refs, ref)
		}
	}
	if len(refs) > 1 {
		plan = append(plan, extensionNotice(sheet, "value_parent", "表二分系统关系",
			"表二 09 选了否，仍填写了上级系统或所属单位，请核实分系统关系。", false, refs...))
	}
	return plan
}

// regionValueChecks 用途 区分跨区数量为零与仅一处的情况，不把选项序号当成数量。
// 参数 sheet 为表二实填范围。
// 返回值 零值矛盾或单一地区的核实提示。
func regionValueChecks(sheet filingTableSheet) []AuditSubcheck {
	scope := extensionField(sheet, "F2.05", "scope", "地理服务范围", "服务范围")
	var plan []AuditSubcheck
	for _, spec := range []struct{ label, field, key string }{
		{"跨省", "provinces", "value_province"}, {"跨地市", "cities", "value_city"},
	} {
		option := selectedFilingConditionOption(scope.Quote, spec.label)
		matches := regionQuantity.FindAllStringSubmatch(plainFilingDigits(option), 2)
		if len(matches) != 1 || !strings.HasPrefix(matches[0][0], spec.label) ||
			pdfChoiceUncertain(*sheet.doc, sheet.group, "F2.05", spec.field) {
			continue
		}
		count, err := strconv.Atoi(matches[0][1])
		if err != nil || count > 1 {
			continue
		}
		message := "表二 05 勾选" + spec.label + "，但对应数量为 0，与所选范围矛盾。"
		if count == 1 {
			message = "表二 05 勾选" + spec.label + "，但数量仅为 1，请核实服务范围和计数口径。"
		}
		plan = append(plan, extensionNotice(sheet, spec.key, "表二"+spec.label+"数量核对", message, count == 0, scope))
	}
	return plan
}

// networkValueChecks 用途 只对互联网选项对应的地址和端口判断确定的数值错误。
// 参数 sheet、nature 为表二和网络性质原文。
// 返回值 地址或端口存在越界时各一项提示。
func networkValueChecks(sheet filingTableSheet, nature Evidence) []AuditSubcheck {
	var plan []AuditSubcheck
	ip := extensionField(sheet, "F2.06", "sourceIp", "源站ip地址范围", "源站ip范围", "源站ip地址")
	for _, piece := range strings.FieldsFunc(plainFilingDigits(ip.Quote), func(r rune) bool {
		return strings.ContainsRune(" ,，、;；\n~-至～", r)
	}) {
		match := ipv4Value.FindStringSubmatch(piece)
		if match == nil {
			continue
		}
		invalid := slices.ContainsFunc(strings.Split(match[1], "."), func(s string) bool {
			v, _ := strconv.Atoi(s)
			return v > 255
		})
		mask, _ := strconv.Atoi(match[2])
		if invalid || mask > 32 {
			plan = append(plan, extensionNotice(sheet, "value_ip", "表二源站 IP 格式",
				"表二 06 源站 IPv4 地址分段超出 0–255 或前缀长度超出 0–32，请核对地址范围。", true, nature, ip))
			break
		}
	}
	port := extensionField(sheet, "F2.06", "port", "主要协议端口", "主要协议/端口",
		"主要协议／端口", "主要协议、端口", "协议及端口", "主要协议及端口", "端口", "主要端口")
	if invalidFilingPort(port.Quote) {
		plan = append(plan, extensionNotice(sheet, "value_port", "表二端口范围",
			"表二 06 端口超出 1–65535 或端口区间起止倒置，请核对协议和端口。", true, nature, port))
	}
	return plan
}

// invalidFilingPort 用途 核对明确端口和端口区间，跳过协议版本等含义不明的数字。
// 参数 text 为端口或主要协议及端口值格。
// 返回值 至少一个可确认的端口越界或范围倒置时为真。
func invalidFilingPort(text string) bool {
	for _, piece := range strings.FieldsFunc(plainFilingDigits(text), func(r rune) bool { return strings.ContainsRune(",，、;；\n", r) }) {
		match := portValue.FindStringSubmatch(strings.TrimSpace(piece))
		if match == nil {
			continue
		}
		start, _ := strconv.ParseUint(match[1], 10, 64)
		end, _ := strconv.ParseUint(match[2], 10, 64)
		if start == 0 || start > 65535 || match[2] != "" && (end < start || end > 65535) {
			return true
		}
	}
	return false
}

// personalRecordAmount 用途 读取明确的个人信息万条栏，排除其他业务记录和不唯一数字。
// 参数 text 为表六总量原文。
// 返回值 精确到万条的数值及是否读清。
func personalRecordAmount(text string) (float64, bool) {
	text = plainFilingDigits(strings.TrimSpace(text))
	if capacity := volumeValue.FindStringIndex(text); capacity != nil && capacity[0] == 0 {
		text = strings.TrimLeft(text[capacity[1]:], "，,、;； \t\n")
	}
	match := personalAmount.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	return value, err == nil
}

// filingCapacity 用途 仅比较同一计量维度的容量，排除混合单位及区间。
// 参数 text 为表六 07 或 08 原文。
// 返回值 以 GB 为基准的十进制容量及是否可确定。
func filingCapacity(text string) (float64, bool) {
	matches := volumeValue.FindAllStringSubmatch(plainFilingDigits(text), 2)
	if len(matches) != 1 || strings.ContainsAny(text, "~～至-") || groupedAmount.MatchString(plainFilingDigits(text)) {
		return 0, false
	}
	amount, err := strconv.ParseFloat(matches[0][1], 64)
	scale := map[string]float64{"K": 1e-6, "M": 1e-3, "G": 1, "T": 1000}
	return amount * scale[strings.ToUpper(matches[0][2])], err == nil
}

// dataValueChecks 用途 核实同一分类单元的个人信息数量与月增量异常。
// 参数 sheet 为当前表六。
// 返回值 不涉及却填有个人信息的矛盾、增长量超过存量的人工核实提示。
func dataValueChecks(sheet filingTableSheet) []AuditSubcheck {
	var plan []AuditSubcheck
	doc, group := *sheet.doc, sheet.group
	total := extensionField(sheet, "F6.07", "volume", "数据总量", "数据总量万条")
	choice := extensionField(sheet, "F6.06", "choice", "个人信息涉及情况")
	count, known := personalRecordAmount(total.Quote)
	if known && count > 0 && len(conditionalSelectedOption.FindAllString(choice.Quote, -1)) == 1 &&
		selectedFilingConditionOption(choice.Quote, "不涉及") != "" &&
		!pdfChoiceUncertain(doc, group, "F6.07", "personalCount") && !pdfChoiceUncertain(doc, group, "F6.07", "personalUnit") {
		plan = append(plan, extensionNotice(sheet, "value_personal", "表六个人信息条数",
			"同张表六 06 勾选不涉及个人信息，07 却填有非零个人信息条数，请核实两栏。", true, choice, total))
	}
	growth := extensionField(sheet, "F6.08", "amount", "数据月增长量", "月增长量")
	stock, hasStock := filingCapacity(total.Quote)
	monthly, hasMonthly := filingCapacity(growth.Quote)
	if hasStock && hasMonthly && monthly > stock &&
		!pdfChoiceUncertain(doc, group, "F6.07", "unit") &&
		!pdfChoiceUncertain(doc, group, "F6.08", "unit") {
		plan = append(plan, extensionNotice(sheet, "value_growth", "表六月增长量与存量",
			"表六 08 月增长量超过 07 在库存量，请核实统计周期、单位和数据保留时间。", false, total, growth))
	}
	return plan
}

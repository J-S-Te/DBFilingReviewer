package filingaudit

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// filingRelationChecks 用途 按一一对应的对象增量核对实填分布、表间关系及双方原文。
// 参数 inventory 为物理表清单，population 为表一声明，batch 为已绑定的表二对象。
// 返回值 仅返回存在具体矛盾或可复核差异的关联项。
func filingRelationChecks(inventory filingTableInventory, population filingDeclaredPopulation,
	batch []filingBatchObject,
) []AuditSubcheck {
	plan := gradeDistributionChecks(inventory, population, batch)
	for _, object := range batch {
		plan = append(plan, supervisorChecks(object)...)
		plan = append(plan, technologyChecks(object)...)
		platform := customerPlatform(object)
		plan = append(plan, hostingChecks(object, platform)...)
		if len(object.reports) != 1 {
			continue
		}
		plan = append(plan, reportRelationChecks(object, platform, object.reports[0])...)
	}
	return plan
}

// uniqueRelationObjects 用途 统一排除表二重复、单位混杂和身份冲突的关联候选。
// 参数 inventory 为物理表清单，batch 为与表二绑定的对象。
// 返回值 有可读唯一身份的对象，不改变原清单。
func uniqueRelationObjects(inventory filingTableInventory, batch []filingBatchObject) []filingBatchObject {
	if inventory.multipleUnits || len(batch) == 0 {
		return nil
	}
	numbers := make(map[string]int)
	for _, sheet := range inventory.sheets[2] {
		numbers[sheet.object.number]++
	}
	objects := slices.DeleteFunc(slices.Clone(batch), func(object filingBatchObject) bool {
		number := object.identity.id.number
		return len(object.sheets[2]) != 1 || number != "" && numbers[number] != 1 ||
			!relationIdentityReadable(object.primary)
	})
	// 旧的人工线索保留宽松配对。增量核验只在副本上保留可用于确定性比对的报告。
	for i := range objects {
		if !exactRelationReport(objects[i]) {
			objects[i].reports = nil
		}
	}
	return objects
}

// exactRelationReport 用途 只接受与表二编号或名称一致且无已知日期冲突的唯一报告。
// 参数 object 为身份可读且不重复的表二对象。
// 返回值 是否可用于确定性关联。
func exactRelationReport(object filingBatchObject) bool {
	if len(object.reports) != 1 {
		return false
	}
	other := object.reports[0]
	id, left := filingInventoryReportObject(other), object.identity.id
	matches := left.name != "" && left.name == id.name || left.number != "" && left.number == id.number
	return matches && compatibleFilingBranchObjects(left, id) && !interconnectionDifferentPeriod(*object.primary.doc, other)
}

// relationIdentityReadable 用途 排除同一表二中未决的对象标识或不可读原件。
// 参数 sheet 为绑定对象的物理表二。
// 返回值 能作为增量关联依据时为真。
func relationIdentityReadable(sheet filingTableSheet) bool {
	return sheet.doc.UnreadableReason == "" &&
		!pdfChoiceUncertain(*sheet.doc, sheet.group, "F2.01", "name") &&
		!pdfChoiceUncertain(*sheet.doc, sheet.group, "F2.02", "number") &&
		!pdfChoiceUncertain(*sheet.doc, sheet.group, "F2.02", "digit")
}

// relationGrade 用途 只从同对象唯一的表三读取实选等级，排除报告和数量推算。
// 参数 object 为已确认的表二对象。
// 返回值 二至五级数值及证据，无法确认时返回零和空证据。
func relationGrade(object filingBatchObject) (int, Evidence) {
	if len(object.sheets[3]) != 1 {
		return 0, Evidence{}
	}
	sheet := object.sheets[3][0]
	if pdfChoiceUncertain(*sheet.doc, sheet.group, "F3.03", "level") {
		return 0, Evidence{}
	}
	part := filingTableProtectionParts(*sheet.doc, sheet.group)[2]
	grade, ref := part.grade()
	if len(grade) != 1 || grade < "2" || grade > "5" || !locatedFilingCountEvidence(ref) {
		return 0, Evidence{}
	}
	return int(grade[0] - '0'), ref
}

// gradeDistributionChecks 用途 在本次总数一致且每个对象都能唯一确定等级时复算各级分布。
// 参数 inventory、population、batch 分别为物理表清单、声明分布、对象清单。
// 返回值 不一致时一条汇总提示，缺件、重复或身份歧义时交给原有清点规则。
func gradeDistributionChecks(inventory filingTableInventory, population filingDeclaredPopulation,
	batch []filingBatchObject,
) []AuditSubcheck {
	if !population.gradesRead || population.total != len(batch) || len(inventory.sheets[2]) != len(batch) ||
		len(inventory.sheets[3]) != len(batch) || len(inventory.sheets[1]) != 1 {
		return nil
	}
	first := inventory.sheets[1][0]
	for _, key := range []string{"total", "count", "level"} {
		if pdfChoiceUncertain(*first.doc, first.group, "F1.14", key) {
			return nil
		}
	}
	var actual [6]int
	refs := slices.Clone(population.refs)
	for _, object := range batch {
		grade, ref := relationGrade(object)
		if grade == 0 {
			return nil
		}
		actual[grade]++
		refs = append(refs, object.identity.id.evidence...)
		refs = append(refs, ref)
	}
	var differences []string
	for grade := 2; grade <= 5; grade++ {
		if population.byGrade[grade] != actual[grade] {
			differences = append(differences, fmt.Sprintf("%d 级填报 %d 个、实选 %d 个", grade, population.byGrade[grade], actual[grade]))
		}
	}
	if len(differences) == 0 {
		return nil
	}
	message := "表一 14 与对应表三 03 的等级分布不一致，" + strings.Join(differences, "，") + "。"
	return []AuditSubcheck{extensionNotice(first, "relation_grades", "本次备案等级分布", message, true, refs...)}
}

// supervisorChecks 用途 对照同一三级及以上对象的主管部门和指导文件声明。
// 参数 object 为关联后的表单对象。
// 返回值 部门与文件的关系需人工核实时返回双方原文，不推断上传或审批状态。
func supervisorChecks(object filingBatchObject) []AuditSubcheck {
	grade, gradeRef := relationGrade(object)
	if grade < 3 || len(object.sheets[5]) != 1 {
		return nil
	}
	third, fifth := object.sheets[3][0], object.sheets[5][0]
	department := extensionField(third, "F3.07", "choice", "是否有上级行业主管部门",
		"有无上级行业主管部门", "是否有主管部门", "上级行业主管部门")
	if selectedFilingConditionOption(department.Quote, "无") == "" && technologyChoice(department.Quote) != "no" {
		return nil
	}
	if len(conditionalSelectedOption.FindAllString(department.Quote, -1)) > 1 {
		return nil
	}
	status, choice, _ := filingChecklistInputs(*fifth.doc, fifth.group, filingBranchMaterialRows[5])
	if choice != "yes" || len(status.Evidence) == 0 {
		return nil
	}
	refs := append([]Evidence{gradeRef, department}, status.Evidence...)
	return []AuditSubcheck{extensionNotice(third, "relation_supervisor", "主管部门和指导定级文件",
		"表三 07 填无上级行业主管部门，表五 06 却声明有指导定级文件，请确认发文部门和适用事项。", false, refs...)}
}

var actualMiniProgram = regexp.MustCompile(`^(?:微信|支付宝)小程序(?:服务|应用|端|$|[，,。；;])`)
var inactiveTechnology = regexp.MustCompile(`旧系统|原系统|曾经?|过去|历史|未开通|尚未|已停用|已下线|未上线|不支持|不提供|取消|拟(?:开通|提供|上线)`)

// technologyChecks 用途 比对表二中已使用的技术与同对象表四明确否定的场景。
// 参数 object 为已绑定的表二和候选技术表。
// 返回值 每个对象最多一条待核，并附实际业务描述和适用分区的原格。
func technologyChecks(object filingBatchObject) []AuditSubcheck {
	if len(object.sheets[4]) != 1 {
		return nil
	}
	fourth := object.sheets[4][0]
	business := extensionField(object.primary, "F2.04", "description", "承载业务情况", "业务描述", "承载业务描述")
	selected := extensionField(object.primary, "F2.03", "technology", "定级对象类型", "采用技术")
	var refs []Evidence
	var tech []string
	for _, field := range filingBranchTechnology {
		adoption := extensionField(fourth, "F4."+field.key, "adopted", strings.Split(field.labels, "|")...)
		if technologyChoice(adoption.Quote) != "no" {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(strings.Split(field.labels, "|")[0], "是否采用"), "技术")
		fact := business
		if selectedFilingConditionOption(selected.Quote, name) != "" {
			fact = selected
		} else if batchSpeculation.MatchString(business.Quote) || batchExample.MatchString(business.Quote) ||
			inactiveTechnology.MatchString(business.Quote) ||
			!(batchTechUse[field.key].MatchString(business.Quote) || field.key == "mobile" && actualMiniProgram.MatchString(business.Quote)) {
			continue
		}
		refs = append(refs, fact, adoption)
		tech = append(tech, name)
	}
	if len(refs) == 0 {
		return nil
	}
	return []AuditSubcheck{extensionNotice(object.primary, "relation_technology", "承载业务与技术采用",
		"表二提及"+strings.Join(tech, "、")+"，表四相应区域填否，请核实是否属于本系统当前使用的技术。", false, refs...)}
}

// customerPlatform 用途 只从表四明确的云服务客户区域提取平台名称。
// 参数 object 为已有归属的对象。
// 返回值 唯一云平台原文，未知、分区有歧义或平台未提供时为空。
func customerPlatform(object filingBatchObject) Evidence {
	if len(object.sheets[4]) != 1 {
		return Evidence{}
	}
	sheet := object.sheets[4][0]
	adopt := extensionField(sheet, "F4.cloud", "adopted", strings.Split(filingCloudAdoptionLabels, "|")...)
	if technologyChoice(adopt.Quote) != "yes" || pdfChoiceUncertain(*sheet.doc, sheet.group, "F4.customer", "platform") {
		return Evidence{}
	}
	role := extensionField(sheet, "F4.cloud", "role", "责任主体类型", "云计算责任主体类型", "云服务角色")
	if !exclusiveSelection(role, "云服务客户", "客户") {
		return Evidence{}
	}
	input := filingTechnologyFieldInput(*sheet.doc, sheet.group.rows, filingBranchField{"cloud_customer_platform", "云平台名称|平台名称", ""})
	if !input.known || len(input.evidence) != 1 || !branchActualValue(input.text) {
		return Evidence{}
	}
	ref := input.evidence[0]
	if !strings.Contains(ref.Quote, input.text) {
		return Evidence{}
	}
	ref.Quote = input.text
	return ref
}

var exclusiveLocal = regexp.MustCompile(`^(?:(?:本|该)系统)?(?:全部|仅|只|完全)(?:独立)?部署(?:在|于)(?:本?单位)?(?:内部|本地|自建)机房[。.]?$`)
var exclusiveStorage = regexp.MustCompile(`^(?:数据)?(?:全部|仅)存储(?:在|于)([\p{Han}a-zA-Z0-9_-]{1,35}云(?:平台)?)[。.]?$`)

// hostingChecks 用途 对照本地独立部署、客户平台及数据实际存储用途。
// 参数 object 为表单对象，platform 为表四客户平台实填原文。
// 返回值 只对实填的存储地点差异提示核实，云客户身份本身不证明实际部署地点。
func hostingChecks(object filingBatchObject, platform Evidence) []AuditSubcheck {
	if !platform.HasDirectQuote() {
		return nil
	}
	deployment := extensionField(object.primary, "F2.06", "deployment", "部署范围")
	refs := []Evidence{platform}
	local := exclusiveLocal.MatchString(deployment.Quote)
	for _, sheet := range object.sheets[6] {
		store := extensionField(sheet, "F6.12", "platform", "数据存储位置", "存储位置")
		match := exclusiveStorage.FindStringSubmatch(store.Quote)
		if match != nil && (local || !samePlatform(match[1], platform.Quote)) {
			refs = append(refs, store)
		}
	}
	if len(refs) == 1 {
		return nil
	}
	if local {
		refs = append(refs, deployment)
	}
	return []AuditSubcheck{extensionNotice(object.primary, "relation_hosting", "部署与存储平台",
		"表四客户平台与本地部署或数据存储说明存在差异，请核实系统部署、数据存储和备份分别使用的平台。", false, refs...)}
}

// samePlatform 用途 忽略平台名称的通用后缀和排版差异。
// 参数 left、right 为需核对的两处实填名称。
// 返回值 规范化名称一致时为真。
func samePlatform(left, right string) bool {
	return strings.TrimSuffix(comparable(left), "平台") == strings.TrimSuffix(comparable(right), "平台")
}

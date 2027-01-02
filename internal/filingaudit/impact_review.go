package filingaudit

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// 矩阵、分项等级、数据分级下限和最终定级仍由既有核验负责。
const impactReviewPrefix = "impact_review_"

type impactReview struct {
	business, service impactPart
}

type impactPart struct {
	subject, degree       Evidence
	target, damage        string
	effects               []Evidence
	general               Evidence
	ambiguous, incomplete bool
}

var (
	impactExcluded = regexp.MustCompile(`示例|样例|例如|举例|说明文字|填写说明|填表说明|模板|历史定级|上次定级|此前|拟定|建议|优先考虑|待确定|□|☐`)
	impactDenied   = regexp.MustCompile(`(?:不|未)(?:会|再|曾|足以)?(?:造成|构成|导致|引发|涉及|属于|发生|出现|产生)|避免|防止|杜绝|并非|不至于|不可能|不存在|没有造成|无重大经济损失|无需`)
	impactGeneric  = regexp.MustCompile(
		`^(?:(?:业务信息|系统服务)(?:遭到|受到|被)破坏时[，,]?)?(?:会|将|可能|可能会)?` +
			`(?:(?:对|影响|侵害)(?:公民、法人和其他组织的合法权益|社会秩序[、和及与]公[共众]利益|国家安全))?` +
			`(?:(?:侵害程度|损害程度|危害程度)(?:为|是|[：:])|造成|构成|属于|判定为|确定为)?` +
			`(?:(?:一般|特别严重|严重)(?:的)?(?:损害|影响|后果)|影响(?:十分|非常)?严重)?$`)
	impactPublic = regexp.MustCompile(`(?:全(?:市|省|县|国|区)|大范围).{0,8}(?:公共服务|政务服务|公共交通|医疗服务)` +
		`.{0,8}(?:中断|瘫痪|停摆|停办)`)
	impactLimited = regexp.MustCompile(`(?:仅限于?|只涉及|仅涉及|仅影响)(?:本单位|本部门|单位内)(?:的)?(?:少量|少数|个别)` +
		`(?:内部)?(?:员工|工作人员|人员)(?:的个人信息)?$`)
	impactWide       = regexp.MustCompile(`(?:大面积|大范围|全市|全省|全国).{0,10}(?:瘫痪|停摆)|(?:造成|引发|导致|产生|带来)重大经济损失`)
	impactBrief      = regexp.MustCompile(`(?:短时间|短期|短时|几分钟|数分钟)内(?:即可|可以|可|能)?恢复`)
	impactUnaffected = regexp.MustCompile(`不(?:会)?影响(?:正常业务|业务正常|正常办理|核心业务)|业务(?:办理)?不受影响`)
	informationHarm  = regexp.MustCompile(`(?:信息|数据|资料|记录|档案|隐私|病历|账号|密码)(?:遭到|发生|被|遭|的)?` +
		`(?:泄露|泄漏|丢失|篡改|窃取|损毁|损坏|伪造|删除|破坏)|(?:泄露|泄漏|篡改|窃取|伪造).{0,8}(?:信息|数据|档案|隐私)`)
	serviceHarm = regexp.MustCompile(`(?:系统|网络|服务|平台|业务|网站|应用)(?:服务)?(?:发生|出现|长时间|大面积)?` +
		`(?:中断|宕机|瘫痪|停止|停摆|不可用|无法访问|无法运行|无法使用)|(?:无法|不能)(?:正常|在线|继续)?(?:办理|访问|登录|使用|申报|受理)`)
)

// read 用途 在共用的报告遍历中按两组真实章节收集客体、程度及损害后果。
// 参数 doc 为原件，section 为章节码，line 为当前段落，example 表示位于示例范围。
// 返回值 无，缺口、矩阵和无法回查的文字均不能充当材料缺项的依据。
func (r *impactReview) read(doc Document, section string, line Line, example bool) {
	p := &r.business
	if section == "R11" || section == "R12" {
		p = &r.service
	}
	text := fieldText(line.Text)
	if text == "" {
		return
	}
	if line.Location == "" || line.PDFUncertain || line.Structure != nil && line.Structure.Table != 0 ||
		example || impactExcluded.MatchString(text) || otherPeriodGrade.MatchString(text) {
		p.incomplete = true
		return
	}
	for _, part := range splitDataList(text, "。；;\n") {
		raw := strings.TrimSpace(part)
		if raw == "" {
			continue
		}
		if impactDenied.MatchString(raw) || strings.HasPrefix(raw, "假设") {
			p.incomplete = true
			continue
		}
		subjectSection := section == "R07" || section == "R11"
		for _, fragment := range impactFragments(raw, subjectSection) {
			quote := maskPersonalData(strings.TrimSpace(fragment))
			ref, ok := semanticOriginalAnchor(doc, doc.evidenceAt(line.Location, quote))
			if !ok {
				p.incomplete = true
				continue
			}
			p.observe(ref, subjectSection)
		}
	}
}

// impactFragments 用途 分开同一句的明确声明与后果，保留仅说明受损前提的完整模板句。
// 参数 raw 为连续原句，subjectSection 表示当前是客体章节。
// 返回值 可独立回查的原文片段，不拆分恢复时间与业务影响等相互限定的条件。
func impactFragments(raw string, subjectSection bool) []string {
	clauses := splitDataList(raw, "，,")
	for i, clause := range clauses {
		text := strings.TrimSpace(clause)
		if subjectSection && causalReportedSubject.MatchString(text) ||
			!subjectSection && degreePhrase.MatchString(text) && impactGeneric.MatchString(text) {
			if i == 0 || i == 1 && (strings.HasSuffix(clauses[0], "破坏时") || strings.HasSuffix(clauses[0], "受损时")) {
				return clauses[i:]
			}
		}
	}
	return []string{raw}
}

// observe 用途 只按明确的正文声明确定客体和程度，普通后果中提及他人不改变选定客体。
// 参数 ref 为可追溯原句，subjectSection 表示是否属于客体章节。
// 返回值 无，多客体、相反取值或说明不确定时不做合理性推断。
func (p *impactPart) observe(ref Evidence, subjectSection bool) {
	text := strings.Join(strings.Fields(ref.Quote), "")
	if subjectSection && (causalReportedSubject.MatchString(text) || protectionSubjectIndex(text) >= 0) {
		values := matchProtectionSubjects(text, 0)
		if len(values) == 0 && strings.HasSuffix(text, "国家安全") {
			values = []levelCriterion{{index: 2}}
		}
		if len(values) != 1 || values[0].index != 2 && strings.Contains(text, "国家安全") {
			p.ambiguous = true
			return
		}
		target := protectionSubjects[values[0].index]
		if p.target != "" && p.target != target {
			p.ambiguous = true
		}
		p.target, p.subject = target, ref
		if !strings.ContainsAny(text, "，,") && !relationEffect(text) &&
			!informationHarm.MatchString(text) && !serviceHarm.MatchString(text) {
			return
		}
	}
	if !subjectSection {
		for _, subject := range matchProtectionSubjects(text, 0) {
			if p.target != "" && p.target != protectionSubjects[subject.index] {
				p.ambiguous = true
				return
			}
		}
		if degree := degreePhrase.FindString(text); degree != "" {
			if len(degreePhrase.FindAllString(text, 2)) != 1 || p.damage != "" && p.damage != degree ||
				!degreeDeclaration.MatchString(text) && text != degree {
				p.ambiguous = true
				return
			}
			p.damage, p.degree = degree, ref
		}
	}
	if impactGeneric.MatchString(text) && (causalSubjectText.MatchString(text) || causalDegreeText.MatchString(text) || strings.Contains(text, "严重")) {
		if !subjectSection && p.general.Location == "" {
			p.general = ref
		}
		return
	}
	p.effects = append(p.effects, ref)
}

// checks 用途 对实填的两类论证各核一次，照搬同一句后果优先合并为一项。
// 参数 doc 为当前报告，prior 为同一对象已发布的业务范围与模板问题。
// 返回值 绑定本报告原文的本地待核事项，不改变原等级或既有矩阵结论。
func (r *impactReview) checks(doc Document, prior []AuditSubcheck) []AuditSubcheck {
	if r.business.target == "" && r.service.target == "" {
		return nil
	}
	complete := len(doc.ParseGaps) == 0 && (doc.ParsedPDF == nil && !IsPDFSealMaterial(doc.FileName) || completePDFRange(doc))
	fields := reportedLevelFields(doc)
	if names, _ := valuesFor(fields["system"], comparable); len(names) > 1 {
		return nil
	}
	if complete && r.repeatedEffect() {
		refs := slices.Concat(r.business.effects, r.service.effects)
		if !coveredImpact(prior, refs...) {
			return []AuditSubcheck{businessNotice(doc, refs[0].Location, impactReviewPrefix+"reuse",
				"两类定级依据重复", "业务信息与系统服务写出了完全相同的具体后果，请分别核实信息受损和服务中断的实际影响。", false, refs...)}
		}
	}
	var plan []AuditSubcheck
	for i, p := range []*impactPart{&r.business, &r.service} {
		if p.ambiguous || p.incomplete || p.target == "" {
			continue
		}
		key, reason, refs := p.concern(i == 0, complete)
		if key == "" || key == "basis" && coveredImpact(prior, refs...) {
			continue
		}
		name, prefix := "业务信息", "business_"
		if i == 1 {
			name, prefix = "系统服务", "service_"
		}
		if key == "basis" && len(p.effects) == 0 {
			field := [2]string{"business_level", "system_level"}[i]
			grade, ref := uniqueSemanticCoreValue(doc, fields[field], levelValue)
			if grade == "3" || grade == "4" || grade == "5" {
				refs = append(refs, ref)
				reason = "仅概括了客体或侵害程度，请核实支撑" + protectionGradeLabel(grade) + "的具体后果。"
			}
		}
		plan = append(plan, businessNotice(doc, refs[0].Location, impactReviewPrefix+prefix+key,
			name+"定级依据", name+"受损分析中，"+reason, false, refs...))
	}
	return plan
}

// coveredImpact 用途 复用同一段原文已定位的跨项目照搬或范围冲突。
// 参数 prior 为本对象在 2.3.2 的回执，refs 为当前待比对的论证原文。
// 返回值 具体后果已作为同一模板问题的证据时为真。
func coveredImpact(prior []AuditSubcheck, refs ...Evidence) bool {
	for _, check := range prior {
		if check.Key != businessContextPrefix+"impact" && check.Key != businessContextPrefix+"copied" {
			continue
		}
		for _, ref := range refs {
			if slices.ContainsFunc(check.Evidence, func(e Evidence) bool { return sameBusinessQuote(ref, e) }) {
				return true
			}
		}
	}
	return false
}

// repeatedEffect 用途 核对同一报告两个分项是否只有同一段具体业务后果。
// 参数 无。
// 返回值 两项均有实际声明、具体业务场景和足够长的相同后果时为真。
func (r *impactReview) repeatedEffect() bool {
	for _, p := range []*impactPart{&r.business, &r.service} {
		if p.ambiguous || p.incomplete || len(p.effects) == 0 || p.target == "" || p.damage == "" {
			return false
		}
	}
	if !slices.EqualFunc(r.business.effects, r.service.effects, func(a, b Evidence) bool {
		return a.Location != b.Location && comparable(a.Quote) == comparable(b.Quote)
	}) {
		return false
	}
	// 不能只因某个常见后果相同就判定整段套用。
	size := 0
	specific := false
	for _, effect := range r.business.effects {
		size += utf8.RuneCountInString(comparable(effect.Quote))
		if concreteLoss.MatchString(effect.Quote) && relationEffect(effect.Quote) {
			specific = true
		}
	}
	return size >= 24 && specific
}

// concern 用途 按实际后果与客体、程度、分项职责的关系选择最具体的一条反馈。
// 参数 business 表示当前为业务信息，complete 表示当前材料可用于核对完整性。
// 返回值 检查标识、复核原因和原件依据，证据不足时均为空。
func (p *impactPart) concern(business, complete bool) (string, string, []Evidence) {
	var info, service Evidence
	for _, effect := range p.effects {
		text := effect.Quote
		switch {
		case p.target == protectionSubjects[0] && impactPublic.MatchString(text):
			return "subject", "列明的客体为合法权益，后果还涉及大范围公共服务中断，请核实受侵害客体。", []Evidence{p.subject, effect}
		case p.target == protectionSubjects[2] && impactLimited.MatchString(text) && complete:
			return "subject", "客体涉及国家安全等范围，后果却限定在少量内部人员，请核实受侵害客体及依据。", []Evidence{p.subject, effect}
		case p.damage == protectionDegrees[0] && impactWide.MatchString(text):
			return "degree", "正文写明一般损害，同时描述大范围瘫痪或重大经济损失，请核实侵害程度。", []Evidence{p.degree, effect}
		case p.damage == protectionDegrees[2] && impactBrief.MatchString(text) && impactUnaffected.MatchString(text):
			return "degree", "正文写明特别严重损害，同时说明可短时恢复且不影响业务，请核实侵害程度。", []Evidence{p.degree, effect}
		}
		if informationHarm.MatchString(text) {
			info = effect
		}
		if serviceHarm.MatchString(text) {
			service = effect
		}
	}
	if !complete || p.general.Location == "" {
		return "", "", nil
	}
	switch {
	case len(p.effects) == 0:
		return "basis", "只有客体或损害程度的概括表述，请核实具体后果及其对定级结论的支撑。", []Evidence{p.subject, p.general}
	case business && info.Location == "" && service.Location != "":
		return "basis", "描述的是系统服务中断，请核实业务信息泄露、篡改或丢失的具体后果。", []Evidence{p.subject, service}
	case !business && service.Location == "" && info.Location != "":
		return "basis", "描述的是业务信息受损，请核实系统服务中断对实际业务的影响。", []Evidence{p.subject, info}
	}
	return "", "", nil
}

package filingaudit

import (
	"regexp"
	"slices"
	"strings"
)

const businessContextPrefix = "business_context_"

type businessContext struct {
	report   Document
	form     *filingTableSheet
	scale    businessScale
	access   serviceAccess
	template reportTemplate
	plan     []AuditSubcheck
}

// contextSection 用途 限定除承载业务与数据外还要读取的报告章节。
// 参数 section 为已解析的报告章节编号。
// 返回值 仅责任主体、构成、业务信息、系统服务及两段影响分析参与。
func contextSection(section string) bool {
	switch section {
	case "R01", "R02", "R06", "R08", "R10", "R12":
		return true
	}
	return false
}

// readForm 用途 读取已唯一绑定表二的业务描述及服务对象实选。
// 参数 sheet 为当前表二，source 为与数据核验共用的业务描述。
// 返回值 无，原件未可靠定位时不作为比对依据。
func (c *businessContext) readForm(sheet filingTableSheet, source Evidence) {
	c.form = &sheet
	if source.Location != "" {
		c.read(*sheet.doc, "F2.04", source)
	}
	if c.access.direct.Location == "" || c.access.staff.Location != "" {
		return
	}
	if ref, internal := serviceAudience(sheet); internal {
		if anchored, ok := carriedValueAnchor(*sheet.doc, ref); ok {
			c.access.staff = anchored
		}
	}
}

var contextSkip = regexp.MustCompile(`示范|举例|填表说明|模板说明|脱敏|已隐去|匿名化|引用|摘自|[“”"《》]`)
var formerContext = regexp.MustCompile(`规划|拟|原有系统|曾用于|此前|原先|历史上|过去|改造前|升级前|上线前|已取消|原本|以往`)
var contextSignal = regexp.MustCompile(
	`[0-9]|用户|人员|内部|内网|专网|公众|群众|居民|市民|外部|网关|代理|门户|转发|代办|` +
		`清理|迁移|删除|清除|转存|销毁|归档后移出|永久|服务范围|覆盖范围|负责|承载|用于|提供|` +
		`实现|支持|仅|只|定级对象|备案对象|[xXＸ×]{2}|某某|填写|填入`)

// read 用途 从实际段落提取同一对象的可复核陈述，影响分析不会反向充当实际操作。
// 参数 doc 为原件，section 为字段或章节，source 为有物理位置的正文。
// 返回值 无，跳过示例、脱敏、规划和无法定位的引文。
func (c *businessContext) read(doc Document, section string, source Evidence) {
	if contextSkip.MatchString(source.Quote) || privacyExample.MatchString(source.Quote) {
		return
	}
	impact := section == "R08" || section == "R12"
	for _, part := range splitDataList(source.Quote, "。；;\n") {
		text := strings.TrimSpace(part)
		if text == "" || formerContext.MatchString(text) ||
			!impact && (dataExcluded.MatchString(text) || !contextSignal.MatchString(text)) {
			continue
		}
		ref := source
		ref.Quote = text
		ref, ok := semanticOriginalAnchor(doc, ref)
		if !ok {
			continue
		}
		if section != "F2.04" {
			c.template.read(section, text, ref)
		}
		if impact || section == "R01" {
			continue
		}
		if section == "F2.04" || section == "R03" || section == "R04" || section == "R06" {
			c.scale.read(section, text, ref)
		}
		if section == "F2.04" || section == "R02" || section == "R03" || section == "R10" {
			c.access.read(text, ref)
		}
	}
}

// checks 用途 使用同一对象的原文进行本地比较，只发布新增事项。
// 参数 prior 为已有核验，copies 为本批不同对象的报告影响分析索引。
// 返回值 当前对象的新增回执，证据不足以比较时为空。
func (c *businessContext) checks(prior []*AuditSubcheck, copies impactIndex) []AuditSubcheck {
	c.scale.check(c)
	c.access.check(c, prior)
	if c.report.Kind == report {
		c.template.check(c, copies)
	}
	return c.plan
}

// notice 用途 依据首条引文绑定物理表或报告，同一对象同一问题只登记一次。
// 参数 key、title、message 为检查标识和反馈，defect 表示确证，refs 为直接引文。
// 返回值 无，回执保留各自的原件位置。
func (c *businessContext) notice(key, title, message string, defect bool, refs ...Evidence) {
	key = businessContextPrefix + key
	if slices.ContainsFunc(c.plan, func(item AuditSubcheck) bool { return item.Key == key }) {
		return
	}
	if c.form != nil && refs[0].materialKey() == c.form.doc.materialKey() {
		c.plan = append(c.plan, extensionNotice(*c.form, key, title, message, defect, refs...))
	} else {
		c.plan = append(c.plan, businessNotice(c.report, refs[0].Location, key, title, message, defect, refs...))
	}
}

type serviceAccess struct {
	staff, private, direct, internet, mobile Evidence
	independent, requiresAuth                Evidence
	gateway                                  bool
}

const publicOperator = `^(?:社会公众|公众(?:用户)?|群众|居民|市民)(?:可以|可|能够|能|自行)?`

var (
	staffOnly = regexp.MustCompile(`^(?:本系统|该系统|本平台|整个系统|系统服务对象)` +
		`(?:仅供|仅限于?|只供|仅面向|仅为)(?:本)?(?:单位)?(?:内部)?(?:人员|工作人员|员工|用户)` +
		`(?:使用|登录|访问|提供服务)?$`)
	privateOnly = regexp.MustCompile(`^(?:本系统|本平台|该系统|整个系统)(?:仅|只)(?:允许|能|可|限)?` +
		`(?:通过|在|经由)?(?:本)?(?:单位)?(?:内部)?(?:专网|内网)(?:进行)?(?:登录|访问|接入|使用)$`)
	directLogin = regexp.MustCompile(publicOperator + `((?:通过|经由|使用|从)(?:互联网|公网))?` +
		`(?:自行|直接)?(?:注册(?:账号|账户)?(?:并|后)?)?(?:登录|访问|使用)(?:本|该)(?:系统|平台)` +
		`(?:在线|进行)?(?:办理业务|办事|申报|查询)?$`)
	directRegistration = regexp.MustCompile(publicOperator + `(?:直接|自行)?在(?:本|该)(?:系统|平台)注册(?:账号|账户)$`)
	mobileUse          = regexp.MustCompile(publicOperator + `(?:直接)?(?:通过|使用)(?:微信|支付宝)?` +
		`(?:小程序|公众号)(?:直接|在线|自助|线上)?(?:办理|申报|申请|查询|缴费|预约)`)
	alternativeEntry = regexp.MustCompile(`(?:外部|对外|统一|互联网)门户|(?:通过|经由|经|使用|部署|设置|接入)` +
		`.{0,8}(?:网关|代理)|(?:网关|门户|代理).{0,6}(?:转发|转送|中转|代办)|前置机|窗口代办`)
	noExternal = regexp.MustCompile(`^(?:本系统|本平台|该系统)(?:运行|登录)?(?:不依赖|无需依赖)` +
		`(?:于)?(?:任何|其他)?外部(?:系统|平台)$`)
	mandatoryAuth = regexp.MustCompile(`^(?:本系统|本平台|该系统)(?:用户)?(?:必须|须|只能)(?:通过|经由|依赖)` +
		`外部统一(?:身份)?认证(?:系统|平台)(?:认证|验证)?(?:才能|方可|才可)?(?:登录|访问)$`)
)

// read 用途 区分排他性限制、公众直接登录、移动办理及有说明的中转。
// 参数 text 为当前服务陈述，ref 为原文证据。
// 返回值 无，不根据互联设备、后台运维或受影响人群推测直接访问。
func (s *serviceAccess) read(text string, ref Evidence) {
	if alternativeEntry.MatchString(text) {
		s.gateway = true
	}
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == '，' || r == ',' }) {
		part = strings.TrimSpace(part)
		ref.Quote = part
		switch {
		case staffOnly.MatchString(part) && internalServiceOnly.MatchString(part), internalAudience.MatchString(part):
			s.staff = ref
		case privateOnly.MatchString(part):
			s.private = ref
		case directRegistration.MatchString(part):
			s.direct = ref
		case mobileUse.MatchString(part):
			s.mobile = ref
		case noExternal.MatchString(part):
			s.independent = ref
		case mandatoryAuth.MatchString(part):
			s.requiresAuth = ref
		default:
			if match := directLogin.FindStringSubmatch(part); match != nil {
				s.direct = ref
				if match[1] != "" {
					s.internet = ref
				}
			}
		}
	}
}

// check 用途 只核对现有互联、移动技术和服务对象核验未覆盖的实际使用方式。
// 参数 c 为本对象，prior 为之前已发现的字段问题。
// 返回值 无，明确排他条件与实际使用相反时才列缺陷。
func (s *serviceAccess) check(c *businessContext, prior []*AuditSubcheck) {
	if s.independent.Location != "" && s.requiresAuth.Location != "" {
		c.notice("dependency", "外部认证依赖", "一处声明不依赖外部系统，另一处要求通过外部统一认证平台才能登录，请核对实际登录依赖。", true, s.independent, s.requiresAuth)
	}
	if s.direct.Location == "" && s.mobile.Location == "" || s.staff.Location == "" && s.private.Location == "" {
		return
	}
	for _, old := range prior {
		if old.Key == "relation_audience" {
			if c.form != nil && old.Status == "issue_found" && old.ScopeKey == fieldSubcheckScope(*c.form.doc, c.form.group.first) && s.staff.Location != "" {
				return
			}
			continue
		}
		if s.direct.Location == "" && slices.ContainsFunc(old.Evidence, func(e Evidence) bool { return sameBusinessQuote(e, s.mobile) }) {
			return
		}
	}
	switch {
	case s.staff.Location != "" && s.direct.Location != "":
		c.notice("access", "实际使用人员", "材料限定内部人员使用，但同时写明公众可直接注册、登录或使用本系统，请核对实际使用人员。", true, s.staff, s.direct)
	case s.private.Location != "" && s.internet.Location != "" && !s.gateway:
		c.notice("access", "实际登录网络", "系统仅限内网或专网访问，但公众可经互联网直接进入本系统，请核对登录网络。", true, s.private, s.internet)
	case s.mobile.Location != "" && !s.gateway && s.private.Location != "":
		c.notice("access", "移动办理入口", "系统仅限内网或专网访问，同时写有公众通过移动端办理业务，请核实外部入口及转接方式。", false, s.private, s.mobile)
	}
}

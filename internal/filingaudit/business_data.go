package filingaudit

import (
	"regexp"
	"strings"
)

// 只采信当前系统的实际动作和明确限定范围的声明，行业、系统名和未读到的内容不作反证。
const (
	dataTerm = `(?:信息|数据|明细|记录|结果|名单)`
	dataLog  = `(?:系统|运行|操作|访问|审计|安全|设备)日志`
)

var (
	dataActor    = regexp.MustCompile(`^(?:本|该)(?:系统|平台|定级对象)(?:的)?`)
	dataActivity = regexp.MustCompile(
		`^(?:实际|已|日常|日常业务中|每天|每日|定期|实时|仅|只|直接|在线|通过接口|加密|以加密方式)*` +
			`(?:负责)?(?:采集|获取|收集|处理|查询|查验|读取|核验|记录|维护|管理|存储|保存|留存|使用|登记)`)
	dataRegistration = regexp.MustCompile(`^(?:用户|会员|居民|患者|学生)(?:通过|使用|输入)手机号码?(?:进行)?注册(?:账号|账户)?$`)
	dataExcluded     = regexp.MustCompile(
		`例如|比如|样例|示例|填写说明|若|如果|假设|计划|拟(?:于|将|由|在|采用|接入|保存|使用)|将来|未来|曾经|` +
			`原系统|已停止|已停用|已下线|模拟|测试数据|是否|应当|建议|禁止|不再|尚未|待上线|[?？]`)
	dataIndirect = regexp.MustCompile(
		`联系人|填表人|负责人|第三方核验|核验结果|认证结果|汇总统计|模板示例|字段(?:说明|定义|示例|格式)|` +
			`(?:使用|通过|委托|调用|由)第三方|无需|不得|不予|禁止|不必|仅作示例`)
	dataLimited = regexp.MustCompile(
		`^(?:承载|存储|保存|处理)?的?(?:数据|数据类别|承载数据)?(?:仅|只)` +
			`(?:包含|包括|有|为|存储|保存|处理|承载|涉及)` + dataLog + `(?:(?:和|及|、)` + dataLog + `)*$`)
	dataLogOnly        = regexp.MustCompile(`^` + dataLog + `$`)
	dataBusinessRecord = regexp.MustCompile(
		`(?:学籍档案|学生档案|学籍信息|工资明细|工资发放记录|薪资明细|工资记录|挂号记录|预约记录|` +
			`诊疗记录|患者病历|就诊记录|审批记录|订单明细|交易记录|缴费记录|支付记录|人脸特征|指纹模板)$`)
	dataLocalSave = regexp.MustCompile(
		`^(?:实际|每日|每天|定期|自动|实时)?(?:将|把)([\p{Han}A-Za-z0-9]{0,24}(?:数据|信息|记录|明细|结果|档案|病历))` +
			`(?:写入|保存到|存入|保存至|存储在|存储于|写入到|存储到)(?:本地|本机|本系统)(?:业务)?(?:数据库|主库|数据库中|硬盘|服务器|文件系统)$`)
	dataLocalHistory = regexp.MustCompile(`^(?:提供|支持|可)?(?:查询|检索|导出)(?:本地|本机)(?:历年|历史|多年)(?:业务)?(?:记录|数据|明细)$`)
	dataNoStorage    = regexp.MustCompile(
		`^(?:全部|所有|任何)?(?:业务)?数据(?:全部|均|完全)?(?:不落地(?:存储|保存)?|不在本地(?:保存|存储)|不做本地存储)$`)
	dataNoHistory = regexp.MustCompile(`^(?:不保存|不存储|不保留|不留存)(?:任何)?历史(?:业务)?(?:记录|数据|明细)$`)
	dataInbound   = regexp.MustCompile(
		`^(?:每天|每日|定期|实时|通过接口)?从[\p{Han}A-Za-z0-9]{1,22}(?:系统|平台|部门|单位|公司)` +
			`(?:获取|接收|导入|同步|调用|拉取)([\p{Han}A-Za-z0-9]{0,20}` + dataTerm + `)$`)
	dataOutbound = regexp.MustCompile(
		`^(?:每天|每日|定期|实时|自动|通过接口)?(?:向|给)([\p{Han}A-Za-z0-9]{1,22}(?:系统|平台|部门|单位|公司|机构|企业|中心)|第三方)` +
			`(?:发送|传输|推送|共享|提供|回传|反馈|同步|上报)([\p{Han}A-Za-z0-9]{0,20}` + dataTerm + `)$`)
	dataOnlyOwn     = regexp.MustCompile(`^(?:所有|全部)?(?:业务)?数据(?:来源)?(?:均|全|全部|仅)?(?:由|为|是)?(?:本单位|本系统)(?:自行|自主|直接)采集$`)
	dataNoOutbound  = regexp.MustCompile(`^(?:不发生|不涉及|不存在|无|没有|不进行)(?:任何)?(?:对外|外部|与第三方的?)(?:数据)?(?:交互|交换|共享|传输|流转)$`)
	dataReceiveOnly = regexp.MustCompile(`^(?:仅|只)(?:允许|能|可)?(?:单向)?(?:接收|接入)(?:外部)?数据(?:[，,]不(?:对外)?发送数据)?$`)
)

type businessDataAction struct {
	key, name           string
	ref                 Evidence
	class               personalClass
	field               string
	external, collected bool
}

type businessDataFacts struct {
	actions                            []businessDataAction
	denials                            []personalFact
	logs, own, receive, noExchange     Evidence
	noStorage, noHistory, noCollection Evidence
}

// readBusinessReport 用途 按启用的检查一次读取报告正文，跳过示例、矩阵和未决读数。
// 参数 doc 为定级报告，data、context、impact 分别收集数据、业务与定级论证事实，未启用时为空。
// 返回值 无，仅分发对应章节的可定位原句。
func readBusinessReport(doc Document, data *businessDataFacts, context *businessContext, impact *impactReview) {
	example := ""
	for i, section := range semanticSectionCodes(doc) {
		business := section == "R03" || section == "R04"
		useContext := context != nil && (business || contextSection(section))
		useImpact := impact != nil && (section == "R07" || section == "R08" || section == "R11" || section == "R12")
		if !business && !useContext && !useImpact {
			continue
		}
		line := doc.Lines[i]
		text := fieldText(line.Text)
		heading := semanticReportHeading(text) != ""
		if example != section || heading {
			example = ""
		}
		if batchExample.MatchString(text) {
			example = section
		}
		if context != nil && line.PDFUncertain && (section == "R01" || section == "R02") &&
			containsOne(text, []string{"定级责任单位", "定级对象名称", "定级对象编号", "系统名称", "系统编号"}) {
			context.template.identityUncertain = true
		}
		if useImpact && !heading && line.Matrix == nil {
			impact.read(doc, section, line, example != "")
		}
		if !business && !useContext || example != "" || line.Location == "" ||
			line.PDFUncertain || line.Matrix != nil || heading {
			continue
		}
		source := doc.evidenceAt(line.Location, maskPersonalData(text))
		if business && data != nil {
			data.read(doc, source, section == "R04")
		}
		if useContext {
			context.read(doc, section, source)
		}
	}
}

// read 用途 拆分同一段内的业务动作与声明，保留可回查的原句。
// 参数 doc、source 为原件及段落或格子，declarations 表示当前是否属于数据声明章节。
// 返回值 无，仅在能定位到原文时登记事实。
func (f *businessDataFacts) read(doc Document, source Evidence, declarations bool) {
	for _, sentence := range splitDataList(source.Quote, "。；;\n") {
		text := strings.TrimSpace(sentence)
		if text == "" || dataExcluded.MatchString(text) || privacyExample.MatchString(text) {
			continue
		}
		prefix := dataActor.FindString(text)
		body := strings.TrimPrefix(text, prefix)
		// 只取实际执行的动作，不能把后半句的“不保存”解释为“不查询”。
		first, _, _ := strings.Cut(strings.ReplaceAll(body, ",", "，"), "，")
		if prefix == "" && !dataActivity.MatchString(first) && !dataInbound.MatchString(first) &&
			!dataOutbound.MatchString(first) && !dataRegistration.MatchString(first) && !dataLocalSave.MatchString(first) && !dataLocalHistory.MatchString(first) {
			continue
		}
		ref := source
		ref.Quote = text
		ref, ok := semanticOriginalAnchor(doc, ref)
		if !ok {
			continue
		}
		if declarations && prefix != "" {
			f.declare(body, ref)
		}
		f.observe(first, ref)
	}
}

// declare 用途 只登记全系统的排他声明，不把模块、单项数据或不存储当作否定处理。
// 参数 body 为去掉系统主语的完整声明，ref 为原文。
// 返回值 无。
func (f *businessDataFacts) declare(body string, ref Evidence) {
	switch {
	case body == "不采集个人信息" || body == "不收集个人信息":
		f.noCollection = ref
	case dataLimited.MatchString(body) || onlyCountedLog(body):
		f.logs = ref
	case dataOnlyOwn.MatchString(body):
		f.own = ref
	case dataNoOutbound.MatchString(body):
		f.noExchange = ref
	case dataReceiveOnly.MatchString(body):
		f.receive = ref
	case dataNoStorage.MatchString(body):
		f.noStorage = ref
	case dataNoHistory.MatchString(body):
		f.noHistory = ref
	default:
		if denial := personalDenialFact(body, ref); denial.denied != 0 {
			f.denials = append(f.denials, denial)
		}
	}
}

// onlyCountedLog 用途 复用报告合计数和分类清单，只接受明确完整的一类日志。
// 参数 body 为当前系统的承载数据声明。
// 返回值 总数和实际列举均仅指一种日志时为真。
func onlyCountedLog(body string) bool {
	match := filingDataCount.FindStringSubmatch(body)
	if match == nil || !dataLogOnly.MatchString(match[4]) {
		return false
	}
	n, ok := topologyPrintedCount(comparable(match[2]))
	return ok && n == 1
}

// observe 用途 识别直接处理的字段、明确存储与数据传输方向。
// 参数 text 为当前系统实际动作，ref 为含主语的原文。
// 返回值 无，沿用表六的个人信息字段分类和匿名化边界。
func (f *businessDataFacts) observe(text string, ref Evidence) {
	if privacyNegative.MatchString(text) || dataIndirect.MatchString(text) {
		return
	}
	verb := dataActivity.FindString(text)
	if verb != "" || dataRegistration.MatchString(text) {
		data := strings.TrimPrefix(text, verb)
		if dataBusinessRecord.MatchString(data) && !privacyAnonymous.MatchString(data) {
			f.actions = append(f.actions, businessDataAction{key: "inventory", name: data, ref: ref})
		}
		if fact := personalInformation(text); fact.class != 0 {
			name, _, _ := strings.Cut(data, "中的")
			collected := strings.HasSuffix(verb, "采集") || strings.HasSuffix(verb, "收集")
			f.actions = append(f.actions, businessDataAction{key: "personal", name: name,
				ref: ref, class: fact.class, field: fact.field, collected: collected})
		}
	}
	if match := dataInbound.FindStringSubmatch(text); match != nil {
		f.actions = append(f.actions, businessDataAction{key: "source", name: match[1], ref: ref})
	}
	if match := dataOutbound.FindStringSubmatch(text); match != nil {
		external := containsOne(match[1], []string{"第三方", "外部", "外单位", "其他单位", "另一单位"})
		f.actions = append(f.actions, businessDataAction{key: "flow", name: match[2], ref: ref, external: external})
	}
	if match := dataLocalSave.FindStringSubmatch(text); match != nil {
		f.actions = append(f.actions, businessDataAction{key: "storage", name: match[1], ref: ref})
	}
	if dataLocalHistory.MatchString(text) {
		f.actions = append(f.actions, businessDataAction{key: "history", ref: ref})
	}
}

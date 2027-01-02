package filingaudit

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	templateResidue = regexp.MustCompile(
		`^(?:(?:本次)?(?:定级对象(?:名称)?|系统名称|本系统名称|单位名称|(?:定级)?责任单位(?:名称)?|` +
			`业务描述|承载业务(?:情况)?|系统服务(?:描述)?|影响分析)(?:为|是|[：:]))?` +
			`(?:(?:[xXＸ×]{2,}|某某)(?:系统|平台|单位)(?:$|[，,]|负责|提供|用于|主要|是|为|的)|` +
			`[（(]?请(?:根据|按|结合)?(?:本单位|本系统)?实际情况(?:填写|填入)|请在此处填写)`)
	explicitSubject = regexp.MustCompile(`^(?:本次|此次)(?:定级|备案)对象(?:名称)?(?:为|是|[：:])` +
		`([\p{Han}a-zA-Z0-9]{2,45}(?:系统|平台))(?:$|[，,])`)
	specificBusiness = regexp.MustCompile(`^(?:本|该)(?:系统|平台)(?:主要)?(?:负责|承载|用于|提供|实现|支持).{4,80}$`)
	concreteLoss     = regexp.MustCompile(`挂号|就医|医疗费用|报销|订单|支付|学籍|入学|招生|转学|工资|薪资|退税|社保|` +
		`参保|缴费|贷款|发票|审批|办证|补贴|补偿款|结算|处方|病历|诊疗`)
	impactDisagreement = []struct {
		scope, consequence *regexp.Regexp
		message            string
	}{
		{regexp.MustCompile(`^(?:本系统|本平台)(?:仅|只)(?:用于|负责|提供)(?:学生)?学籍(?:信息|档案)?管理$`),
			regexp.MustCompile(`患者.{0,12}(?:挂号|就诊|就医|诊疗)`), "业务仅限学籍管理，影响分析却涉及患者挂号或就诊，请核实是否沿用了其他系统的描述。"},
		{regexp.MustCompile(`^(?:本系统|本平台)(?:仅|只)(?:用于|负责|提供|支持)线下(?:窗口)?(?:办理|受理|审批)(?:业务)?$`),
			regexp.MustCompile(`(?:本商城|购物商城|商城用户).{0,15}(?:下单|订单|购物|购买)`), "业务仅限线下办理，影响分析却涉及商城购物，请核实受影响的实际业务。"},
		{localOnly, regexp.MustCompile(`(?:本系统|本平台).{0,16}全国(?:范围内的?)?(?:用户|居民|群众|公众).{0,12}(?:无法|不能|中断)`),
			"服务范围限本市，影响分析却写到全国用户，请核实直接服务的地域范围。"},
	}
)

type reportTemplate struct {
	identityUncertain          bool
	residue, subject, business Evidence
	name                       string
	limits                     []Evidence
	impacts                    []batchReportClause
}

// read 用途 在实填正文辨认模板提示、当前对象名称和明确服务范围。
// 参数 section 为报告章节，text 为当前语句，ref 为原文定位。
// 返回值 无，影响分析与实际业务分开记录。
func (t *reportTemplate) read(section, text string, ref Evidence) {
	if templateResidue.MatchString(text) {
		if t.residue.Location == "" {
			t.residue = ref
		}
		return
	}
	if section == "R08" || section == "R12" {
		if !containsOne(text, []string{"不涉及", "不影响", "不会影响", "不会导致", "不会造成", "并非", "无关", "排除", "不包括", "不包含", "无直接影响"}) {
			t.impacts = append(t.impacts, batchReportClause{section, text, ref})
		}
		return
	}
	if section != "R03" && section != "R10" {
		return
	}
	if m := explicitSubject.FindStringSubmatch(text); m != nil && !strings.Contains(m[1], "子系统") {
		t.name, t.subject = m[1], ref
	}
	if section == "R03" && specificBusiness.MatchString(text) && concreteLoss.MatchString(text) && t.business.Location == "" {
		t.business = ref
	}
	for i, pair := range impactDisagreement {
		if pair.scope.MatchString(text) {
			if t.limits == nil {
				t.limits = make([]Evidence, len(impactDisagreement))
			}
			t.limits[i] = ref
		}
	}
}

// check 用途 将模板线索限制为待核事项，名称须排除显式简称和已有末尾缺字核验。
// 参数 c 为当前对象，copies 为已核对的本批影响分析。
// 返回值 无，不据此改变定级结论。
func (t *reportTemplate) check(c *businessContext, copies impactIndex) {
	if t.residue.Location != "" {
		c.notice("placeholder", "报告正文模板残留", "正文仍有占位名称或填写提示，请核实是否需要替换为本对象的实际内容。", false, t.residue)
	}
	if t.name != "" && !t.identityUncertain {
		doc := c.report
		full, ref := uniqueSemanticCoreValue(doc, reportedLevelFields(doc)["system"], dateObjectName)
		actual := dateObjectName(t.name)
		if full != "" && NormalizeObjectCoreName(full) != NormalizeObjectCoreName(actual) &&
			!reportObjectSuffixOmitted(actual, strings.TrimSuffix(full, "系统")) &&
			!declaresReportObjectAlias(doc.Lines, full, actual) {
			c.notice("mismatch", "正文定级对象名称", "正文明确写出的本次定级对象与报告名称不同，请核对是否沿用了其他项目名称。", false, ref, t.subject)
		}
	}
	for _, impact := range t.impacts {
		for i, ref := range t.limits {
			pair := impactDisagreement[i]
			if ref.Location != "" && pair.consequence.MatchString(impact.text) {
				c.notice("impact", "业务范围与影响分析", pair.message, false, ref, impact.ref)
				return
			}
		}
		if !t.identityUncertain && t.business.Location != "" && copies.compare(c, impact, t.business) {
			return
		}
	}
}

type impactSource struct {
	doc              Document
	id               filingBranchObject
	business, impact Evidence
	reported         bool
}
type impactIndex map[string][]impactSource

// compare 用途 在同单位不同对象间核对完全相同的长段具体业务后果。
// 参数 c 为当前报告，impact 为影响分析原句，business 为明确的业务陈述。
// 返回值 已归并到同一重复事项时为真，不同单位和通用损害措辞不报。
func (index impactIndex) compare(c *businessContext, impact batchReportClause, business Evidence) bool {
	raw := impact.text
	if utf8.RuneCountInString(raw) < 40 || !concreteLoss.MatchString(raw) ||
		!containsOne(raw, []string{"导致", "造成", "引发", "使得"}) {
		return false
	}
	doc := c.report
	id := filingInventoryReportObject(doc)
	if id.name == "" || id.number == "" {
		return false
	}
	key := impact.section + ":" + strings.Join(strings.Fields(raw), "")
	for i := range index[key] {
		old := &index[key][i]
		if old.id.name == id.name || old.id.number == id.number || !semanticSameUnit(old.doc, doc) ||
			!separateMaterialSources(old.impact, impact.ref) {
			continue
		}
		priorTerms := concreteLoss.FindAllString(old.business.Quote, -1)
		if slices.ContainsFunc(concreteLoss.FindAllString(business.Quote, -1), func(term string) bool { return slices.Contains(priorTerms, term) }) {
			continue
		}
		if !old.reported {
			c.notice("copied", "不同对象的影响分析", "同一单位两个对象的业务不同，但具体业务后果整段相同，请分别核实实际影响。", false, impact.ref, business, old.business, old.impact)
			old.reported = true
		}
		return true
	}
	index[key] = append(index[key], impactSource{doc: doc, id: id, business: business, impact: impact.ref})
	return false
}

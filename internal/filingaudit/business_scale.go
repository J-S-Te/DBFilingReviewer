package filingaudit

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 条数和人数须能精确还原为整数。限定长度也使年、月乘算不超出 int64。
const scaleNumber = `([0-9]{1,9}(?:\.[0-9]{1,4}万|万)?)`

const userScope = `^(?:目前|当前)?(?:本系统|全系统|本平台)(?:目前|当前)?`

var (
	userTotal = regexp.MustCompile(userScope +
		`(?:共有|共计|现有|有)?注册用户(?:总数|数量)?(?:共计|共|为|[：:])?` + scaleNumber + `(?:人|名)$`)
	userCountFirst = regexp.MustCompile(userScope + `(?:共有|现有|有)` + scaleNumber + `名?注册用户$`)
	userSubset     = regexp.MustCompile(`^其中[，,]?[\p{Han}A-Za-z0-9]{0,18}子系统(?:共有|现有|有)?` +
		`(?:独立|去重后)注册用户(?:数|总数)?(?:为|共|[：:])?` + scaleNumber + `(?:人|名)$`)
	profilePerUser = regexp.MustCompile(`^(?:所有|全部|每位|每名)注册用户(?:均|都)?` +
		`(?:有|拥有|建立了)(?:一份|自己的)?独立(?:用户)?档案$`)
	profileStock   = regexp.MustCompile(`^(?:本系统|本平台)(?:现有|共有|有|仅有)用户档案(?:共|为)?` + scaleNumber + `份$`)
	runningYears   = regexp.MustCompile(`^(?:本系统|本平台)(?:已)?(?:连续|持续)?运行([1-9][0-9]?)年$`)
	monthlyRecords = regexp.MustCompile(`^(?:本系统)?业务记录(?:自上线以来)?每月(?:均|固定)?新增` +
		scaleNumber + `条[，,](?:全部|均|所有业务记录均)永久保存$`)
	recordStock = regexp.MustCompile(`^(?:本系统)?(?:目前|当前)?(?:共有|现有|仅有|共保存)业务记录(?:共|为)?` +
		scaleNumber + `条$`)
	transactionVolume = regexp.MustCompile(`^(?:本系统)?((?:19|20)[0-9]{2})年(?:本系统)?` +
		`(日均|每日|全年)(?:共|累计)?办理` + scaleNumber + `(笔|件)(?:业务)?$`)
	scaleUnclear = regexp.MustCompile(`截至|历史|曾有|累计注册|约|大概|预计|峰值|工作日|人次|上限|不足|超过|` +
		`[0-9]{4}年|去年|今年|上年|上月`)
)

type scaleFact struct {
	n        int64
	ref      Evidence
	conflict bool
}

// record 用途 按原文精确换算万数，同一口径多次出现不同值时不取其一。
// 参数 raw 为已匹配的数值，ref 为原句。
// 返回值 无，结果存入该项事实。
func (f *scaleFact) record(raw string, ref Evidence) {
	if base, ok := strings.CutSuffix(raw, "万"); ok {
		whole, fraction, _ := strings.Cut(base, ".")
		raw = whole + fraction + strings.Repeat("0", 4-len(fraction))
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || f.ref.Location != "" && n != f.n {
		f.conflict = true
		return
	}
	f.n, f.ref = n, ref
}

// known 用途 限定可比较数量必须有唯一读数。
// 参数 无。
// 返回值 原件有位置且不存在同口径冲突时为真。
func (f scaleFact) known() bool {
	return f.ref.Location != "" && !f.conflict
}

type yearlyVolume struct {
	year          int
	unit          string
	daily, annual scaleFact
}

type businessScale struct {
	users, subset, profiles scaleFact
	years, monthly, records scaleFact
	perUser                 Evidence
	pruning                 bool
	volumes                 []yearlyVolume
}

// read 用途 只登记明确描述全系统、所属子系统或特定业务记录的数量。
// 参数 section 为事实所属章节，text 为完整语句，ref 为原件依据。
// 返回值 无，不转换人次、访问量、容量或估算值。
func (s *businessScale) read(section, text string, ref Evidence) {
	business := section == "R03" || section == "F2.04"
	if containsOne(text, []string{"清理", "迁移", "删除", "清除", "销毁", "转存", "归档后移出"}) {
		s.pruning = true
	}
	if groupedAmount.MatchString(text) {
		return
	}
	if business && strings.Contains(text, "年") && strings.Contains(text, "办理") {
		year := ""
		for _, clause := range splitDataList(text, "，,") {
			ref.Quote = strings.TrimSpace(clause)
			value := ref.Quote
			if year != "" && strings.HasPrefix(value, "全年") {
				value = year + "年" + value
			}
			m := transactionVolume.FindStringSubmatch(value)
			if m == nil {
				break
			}
			year = m[1]
			s.readVolume(m, ref)
		}
		return
	}
	if scaleUnclear.MatchString(text) {
		return
	}
	if m := monthlyRecords.FindStringSubmatch(text); m != nil {
		s.monthly.record(m[1], ref)
		return
	}
	for _, clause := range splitDataList(text, "，,") {
		ref.Quote = strings.TrimSpace(clause)
		s.readCount(business, ref)
	}
}

// readCount 用途 识别当前语句中的人数、运行年限和记录存量。
// 参数 business 标识业务类字段，ref 为直接引文。
// 返回值 无，只将数字与同一子句中的对象绑定。
func (s *businessScale) readCount(business bool, ref Evidence) {
	clause := ref.Quote
	if !business {
		if m := profileStock.FindStringSubmatch(clause); m != nil {
			s.profiles.record(m[1], ref)
		}
		if m := recordStock.FindStringSubmatch(clause); m != nil {
			s.records.record(m[1], ref)
		}
		return
	}
	if profilePerUser.MatchString(clause) {
		s.perUser = ref
	}
	for _, field := range []struct {
		pattern *regexp.Regexp
		fact    *scaleFact
	}{
		{userTotal, &s.users}, {userCountFirst, &s.users}, {userSubset, &s.subset}, {runningYears, &s.years},
	} {
		if m := field.pattern.FindStringSubmatch(clause); m != nil {
			field.fact.record(m[1], ref)
			break
		}
	}
}

// readVolume 用途 按业务年度与计量单位分别登记日均和全年办理量。
// 参数 match 为年份、周期、办理量、单位的命中结果，ref 为原句。
// 返回值 无，按原件顺序保留年度，避免多年度结果随机变化。
func (s *businessScale) readVolume(match []string, ref Evidence) {
	year, _ := strconv.Atoi(match[1])
	index := 0
	for index < len(s.volumes) && (s.volumes[index].year != year || s.volumes[index].unit != match[4]) {
		index++
	}
	if index == len(s.volumes) {
		s.volumes = append(s.volumes, yearlyVolume{year: year, unit: match[4]})
	}
	v := &s.volumes[index]
	if match[2] == "全年" {
		v.annual.record(match[3], ref)
	} else {
		v.daily.record(match[3], ref)
	}
}

// check 用途 在明确的同一统计口径内核对业务规模和数据规模。
// 参数 c 为当前对象的回执收集器。
// 返回值 无，只有独立注册用户子集超过总数可直接判错，留存及日均折算只提示复核。
func (s *businessScale) check(c *businessContext) {
	if s.users.known() && s.subset.known() && s.subset.n > s.users.n {
		c.notice("users", "注册用户总数与子集", "子系统的独立注册用户数超过全系统注册用户总数，请核对两处统计。", true, s.users.ref, s.subset.ref)
	}
	if s.users.known() && s.profiles.known() && s.perUser.Location != "" && s.users.n > s.profiles.n && !s.pruning {
		refs := []Evidence{s.users.ref}
		if !sameBusinessQuote(s.users.ref, s.perUser) {
			refs = append(refs, s.perUser)
		}
		c.notice("records", "注册用户与独立档案", "材料写明每位注册用户都有独立档案，但用户档案少于注册人数，请核实统计范围。", false, append(refs, s.profiles.ref)...)
	}
	if !s.pruning && s.years.known() && s.monthly.known() && s.records.known() && s.years.n*12*s.monthly.n > s.records.n {
		c.notice("retention", "业务记录留存规模", "按运行年限和每月新增量估算，永久保存的业务记录超过现有总量，请核实新增量适用时间和留存范围。", false, s.monthly.ref, s.years.ref, s.records.ref)
	}
	for _, v := range s.volumes {
		if !v.daily.known() || !v.annual.known() {
			continue
		}
		days := int64(time.Date(v.year, 12, 31, 0, 0, 0, 0, time.UTC).YearDay())
		// 日均按整数取整时允许每日至多相差一个计量单位。
		diff := v.daily.n*days - v.annual.n
		if diff > days || diff < -days {
			c.notice("volume", "日均与全年办理量", "同年同单位的日均办理量按自然日折算与全年办理量不一致，请核实是否按工作日统计。", false, v.daily.ref, v.annual.ref)
			break
		}
	}
}

package filingaudit

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// 关系与原检查点分开编号，二次复核不能替代首轮回执。
type reviewRelation struct {
	Key     string `json:"key"`
	Subject string `json:"subject"`
	Left    string `json:"leftSection"`
	Right   string `json:"rightSection"`
}

var businessConsequence = reviewRelation{"business_consequence", "业务影响与受损后果", "R06", "R08"}
var serviceConsequence = reviewRelation{"service_consequence", "服务范围与中断后果", "R10", "R12"}

var reviewRelations = []reviewRelation{
	businessConsequence,
	serviceConsequence,
	{"business_interest", "业务受侵害客体与损害程度", "R07", "R08"},
	{"service_interest", "服务受侵害客体与损害程度", "R11", "R12"},
	{"business_data", "业务功能与承载数据", "R03", "R04"},
	{"deployment_storage", "部署环境与主存储地点", "R02", "R04"},
	{"responsibility", "责任主体与安全分工", "R01", "R05"},
	{"service_boundary", "系统边界与服务对象", "R02", "R03"},
	{"business_grade", "业务信息等级与最终结论", "R09", "R14"},
	{"service_grade", "系统服务等级与最终结论", "R13", "R14"},
}

type relationSource struct {
	SourceID string `json:"sourceId"`
	Section  string `json:"section"`
	Text     string `json:"text"`
	ref      Evidence
}
type relationWindow struct {
	Sources      []relationSource `json:"sources"`
	Pairs        []reviewRelation `json:"pairs"`
	incomplete   map[string]bool
	accepted     map[reviewRelation][]relationSource
	nonRetryable map[string]bool
}

//go:embed prompts/relation_prompt.txt
var relationPrompt string

// sections 用途 限定同一关系中可提供指定事实的报告章节。
// 参数 primary 为该事实默认取证章节。
// 返回值 依次给出默认章节和可补充该事实的章节。
func (pair reviewRelation) sections(primary string) []string {
	switch {
	case pair.Key == "service_consequence" && primary == "R10":
		return []string{primary, "R03"}
	case pair.Key == "service_consequence" && primary == "R12":
		return []string{primary, "R11"}
	case pair.Key == "business_consequence" && primary == "R08":
		return []string{primary, "R07"}
	default:
		return []string{primary}
	}
}

var relationAudience = regexp.MustCompile(
	`服务对象(?:为|是|包括|[：:])[^，,；;。！？\s]{2,}|` +
		`(?:面向|仅供|仅限)[^，,；;。！？]{0,28}(?:公众|群众|人员|用户|员工|居民|市民|单位|部门|机构|企业|客户|师生|学生|教师)|` +
		`(?:向|为)[^，,；;。！？]{2,28}提供[^，,；;。！？]{0,20}服务`)

// relationDeclaredAudience 用途 核验报告中的实际服务对象，排除空白占位说明。
// 参数 text 为当前服务对象原句。
// 返回值 有明确服务对象时为真。
func relationDeclaredAudience(text string) bool {
	audience := relationAudience.FindString(strings.Join(strings.Fields(text), ""))
	return filled(audience) && !containsOne(audience, []string{"待确认", "待定", "未明确", "未填写", "请填写"})
}

// 受损条件本身不能让后续的客体或程度描述被识别为具体后果。
var relationDamageCondition = regexp.MustCompile(
	`(?:(?:系统服务|系统|服务)(?:发生|出现)?中断|业务信息(?:被|发生)?(?:泄露|丢失|篡改|破坏))(时|后|将|会|可能|导致|造成|影响|对|[，,。]|$)`)

// rejection 用途 限定原文取证章节并校验实填引文能否承担对应的事实角色。
// 参数 primary 为默认章节，section 为来源章节，text 为待送审原文或实际引文。
// 返回值 不可采用的原因，通过时为空。
func (pair reviewRelation) rejection(primary, section, text string) string {
	allowed := pair.sections(primary)
	if !slices.Contains(allowed, section) {
		return "引自" + section + "，应取自" + strings.Join(allowed, "或")
	}
	if section == "R03" && primary == "R10" && !relationDeclaredAudience(text) {
		return "R03 引文未明确服务对象"
	}
	switch {
	case pair == businessConsequence || pair == serviceConsequence:
		if primary == pair.Right && !relationEffect(text) {
			return section + " 引文未说明具体后果"
		}
	case pair.Key == "business_interest" || pair.Key == "service_interest":
		if primary == pair.Left && !relationSubject.MatchString(protectionNegatedClaim.ReplaceAllString(text, "")) {
			return section + " 引文未说明受侵害客体"
		}
		if primary == pair.Right && !degreePhrase.MatchString(protectionNegatedClaim.ReplaceAllString(text, "")) {
			return section + " 引文未说明损害程度"
		}
	}
	return ""
}

// sideSources 用途 在单侧预算内选取非因果关系的指定章节正文。
// 参数 primary 为指定章节，sections 为本对象报告原文，out 记录未覆盖范围。
// 返回值 可用于本侧取证的已定位原文。
func (pair reviewRelation) sideSources(primary string, sections map[string][]relationSource,
	out *ComprehensiveReview,
) []relationSource {
	var chosen []relationSource
	used := 0
	for _, src := range sections[primary] {
		n := utf8.RuneCountInString(src.Text)
		if used+n > maxQualityWindowChars/2 {
			out.limit(pair.Subject + "的" + primary + "有正文超出窗口，该部分未复核。")
			continue
		}
		chosen = append(chosen, src)
		used += n
	}
	if len(sections[primary]) == 0 {
		out.limit(pair.Subject + "缺少可定位的实填正文（" + primary + "）。")
	}
	return chosen
}

// relationWindows 用途 用同一报告的实填片段组装跨章问题，限制单窗字数，保留原文边界。
// 参数 object 为已辨识对象，out 接收范围限制，focus 为首轮待核位置。
// 返回值 按关系优先次序分组的有界请求，原文锚点仅供本地验证。
func (d *ModelClient) relationWindows(object semanticObject, out *ComprehensiveReview, focus map[materialKey]map[string]bool) []relationWindow {
	var windows []relationWindow
	for _, doc := range object.documents {
		if doc.Kind != report || doc.UnreadableReason != "" {
			continue
		}
		sections := make(map[string][]relationSource)
		for _, src := range d.semanticSources(doc, object.id) {
			p := src.Prompt
			if p.Metadata == nil || p.Metadata.ObjectID != object.id || src.Ref.Kind != "" || !hasPhysicalReviewLocation(src.Ref) || utf8.RuneCountInString(p.Text) < 4 || causalExampleText.MatchString(p.Text) {
				continue
			}
			section := p.Metadata.SectionCode
			if len(section) != 3 || section[0] != 'R' || (semanticReportHeading(p.Text) != "" && !strings.ContainsAny(p.Text, "：:。，；")) {
				continue
			}
			sections[section] = append(sections[section], relationSource{p.ID, section, p.Text, src.Ref})
		}
		if audience, ok := d.relationFormAudience(object); ok {
			sections["F02"] = []relationSource{audience}
		}
		priority := make(map[string]bool)
		for code, sources := range sections {
			for _, src := range sources {
				if focus[src.ref.materialKey()][src.ref.Location] {
					priority[code] = true
					break
				}
			}
		}
		out.RelationTotal += len(reviewRelations)
		pairs := slices.Clone(reviewRelations)
		slices.SortStableFunc(pairs, func(a, b reviewRelation) int {
			left := priority[a.Left] || priority[a.Right]
			right := priority[b.Left] || priority[b.Right]
			if left == right {
				return 0
			}
			if left {
				return -1
			}
			return 1
		})
		var window relationWindow
		seen := map[string]bool{}
		size := 0
		for _, pair := range pairs {
			chosen, partial := pair.sources(sections, out)
			if len(chosen) == 0 {
				continue
			}
			next := 0
			for _, src := range chosen {
				if !seen[src.SourceID] {
					next += utf8.RuneCountInString(src.Text)
				}
			}
			if size+next > maxQualityWindowChars {
				windows = append(windows, window)
				window = relationWindow{}
				clear(seen)
				size = 0
			}
			if partial {
				if window.incomplete == nil {
					window.incomplete = make(map[string]bool)
				}
				window.incomplete[pair.Key] = true
			}
			window.Pairs = append(window.Pairs, pair)
			for _, src := range chosen {
				if !seen[src.SourceID] {
					seen[src.SourceID] = true
					window.Sources = append(window.Sources, src)
					size += utf8.RuneCountInString(src.Text)
				}
			}
		}
		if len(window.Pairs) > 0 {
			windows = append(windows, window)
		}
	}
	return windows
}

// relationFocus 用途 标记首轮尚未核实的材料位置，保持续审窗口排序与首轮一致。
// 参数 first 为当前版本首轮覆盖记录，缺失时使用默认关系顺序。
// 返回值 按材料和原文位置分组的优先复核索引。
func relationFocus(first *Coverage) map[materialKey]map[string]bool {
	focus := make(map[materialKey]map[string]bool)
	if first != nil {
		for _, check := range first.Subchecks {
			if check.Status == "not_applicable" || check.Status == "checked" && !check.partial {
				continue
			}
			for _, ref := range check.Evidence {
				key := ref.materialKey()
				if focus[key] == nil {
					focus[key] = make(map[string]bool)
				}
				focus[key][ref.Location] = true
			}
		}
	}
	return focus
}

// reviewRelations 用途 在单轮预算内复核有双边来源的跨章关系，逐窗保留已验收明细。
// 参数 ctx 携带同案预算，objects 是已分离对象，out 接收复核结果。
// 参数 first 为首轮记录，previous 为可选的上次跨章检查点。
// 返回值 无，只有未完成的模型窗口会留下续审索引。
func (d *ModelClient) reviewRelations(ctx context.Context, objects []semanticObject, out *ComprehensiveReview,
	first *Coverage, previous ...*ComprehensiveReview,
) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var prior *ComprehensiveReview
	if len(previous) == 1 {
		prior = previous[0]
	}
	plans := d.planRelationReview(objects, out, first, prior)
	queue := slices.Clone(plans)
	// 未获本轮名额的窗口下轮优先，避免反复失败的前几窗永久占满请求额度。
	slices.SortStableFunc(queue, func(a, b *relationWindowPlan) int { return cmp.Compare(a.rounds, b.rounds) })
	remaining := 4
	for _, plan := range queue {
		missing := plan.window.missingPairs(plan.items)
		if len(missing.Pairs) == 0 {
			continue
		}
		if remaining == 0 || ctx.Err() != nil {
			plan.current.limit(missing.subjects() + " · 跨章复核达到请求或时间上限，本组未查。")
			continue
		}
		remaining--
		plan.rounds++
		plan.failures = d.requestRelationWindow(ctx, plan.owner, missing, &plan.current, false)
	}
	// 首轮优先，补审不增加原有四次请求上限和十五秒总时限。
	for _, plan := range queue {
		if remaining == 0 || ctx.Err() != nil {
			break
		}
		if len(plan.failures) == 0 {
			continue
		}
		remaining--
		d.retryCitations(ctx, plan)
	}
	out.RelationWindows = make(map[string]RelationWindowReceipt)
	for _, plan := range plans {
		plan.appendTo(out)
	}
	if !out.RelationRetryable {
		out.RelationWindows = nil
	}
}

// requestRelationWindow 用途 请求一组尚未验收的关系，沿用跨章调用的时限、追踪与预算门禁。
// 参数 ctx 为本轮上下文，owner 为对象标识，window 为待查窗口，out 接收本次明细及限制。
// 参数 retry 表示只为首轮未能定位的引文补审。
// 返回值 允许在剩余预算内补审的分项及其限制原因。
func (d *ModelClient) requestRelationWindow(ctx context.Context, owner string, window relationWindow,
	out *ComprehensiveReview, retry bool,
) (failures []relationQuoteFailure) {
	prompt := relationPrompt
	if retry {
		prompt += "\n本次仅补审所列关系。上次引文无法唯一定位，请从对应来源逐字复制连续原句，保留数字、否定词、标点和勾选状态。重复出现时补足上下文。只返回一个可解析的 JSON 对象，顶层仅含 reviews 数组，不要 Markdown 代码围栏或解释文字。"
	}
	scope := window.subjects() + " · "
	payload, err := json.Marshal(window)
	if err != nil {
		out.limit(scope + "跨章证据无法编码。")
		return
	}
	wire, err := stageCompletion(completionInput{
		Model: d.config.Model, ReasoningEffort: qualityDefaultReasoningEffort, MaxTokens: 4096,
		Messages: []aiMessage{
			{Role: "system", Content: prompt},
			{Role: "user", Content: string(payload)},
		},
		ResponseFormat: map[string]string{"type": "json_object"},
	}, d.config.QualityRequest)
	if err != nil {
		out.limit(scope + "无法构造二次核验请求。")
		return
	}
	call, stop := context.WithTimeout(ctx, 12*time.Second)
	parseReason := ""
	raw, err := d.complete(withUsageCallKind(withUsageStage(call, ReviewingMaterials), "comprehensive"), wire,
		func(raw []byte) (bool, error) {
			if _, parseErr := decodeRelationReply(raw); parseErr != nil {
				parseReason = relationReplyFailureReason(parseErr)
				return false, relationValidationFailure(parseReason)
			}
			return false, nil
		})
	stop()
	if err != nil {
		reason := ModelFailureMessage(err)
		switch {
		case errors.Is(err, ErrModelCallBudget), errors.Is(err, ErrModelTokenBudget):
			reason = "已达到本案模型调用或用量上限"
		case errors.Is(err, errModelRequestRejected):
			reason = "模型服务拒绝请求"
		case reason == "":
			reason = "未取得有效回执"
		}
		if parseReason != "" {
			reason += "（" + parseReason + "）"
		}
		limit := scope + "跨章复核未完成，" + reason + "。"
		out.limit(limit)
		if errors.Is(err, modelInvalid) {
			return window.relationFormatFailures(limit)
		}
		return
	}
	return window.verify(owner, raw, out)
}

// quote 用途 校验同侧完整连续引文，展示短句独立截取。
// 参数 pair 为待核关系，primary 为默认章节，citation 为回执来源编号与片段。
// 返回值 引文实际出处和拒绝原因，核验通过时原因为空。
func (w relationWindow) quote(pair reviewRelation, primary string,
	citation aiCitation,
) (relationSource, string) {
	text := strings.TrimSpace(citation.Quote)
	if utf8.RuneCountInString(text) < 4 {
		return relationSource{}, primary + " 引文缺失或不足4字"
	}
	if qualityPrivacyPlaceholder.MatchString(text) {
		return relationSource{}, primary + " 引文含脱敏占位符"
	}
	for _, src := range w.Sources {
		if src.SourceID != citation.SourceID {
			continue
		}
		if !strings.Contains(src.Text, text) {
			return relationSource{}, src.Section + " 引文与送审原文不符"
		}
		if reason := pair.rejection(primary, src.Section, text); reason != "" {
			return relationSource{}, reason
		}
		src.ref.Quote = text
		src.ref.HighlightSnippet = boundedEvidenceQuote(text, 25)
		return src, ""
	}
	return relationSource{}, primary + " 引用来源不在本轮送审范围"
}

// relationReply 保存跨章关系回执。JSON 顶层只接受 reviews 数组。
type relationReply struct {
	Reviews []relationReceipt
}

// decodeRelationReply 用途 解码跨章关系回包，容忍 BOM、Markdown 代码围栏和裸引号，仍要求完整关系结构。
// 参数 raw 为模型返回的正文。
// 返回值 可验证的回执结构；无法解析时返回 JSON 解码错误。
func decodeRelationReply(raw []byte) (relationReply, error) {
	var reply relationReply
	cleaned := compactReplyJSON(raw)
	err := json.Unmarshal(cleaned, &reply)
	if err == nil {
		return reply, nil
	}
	if _, malformed := err.(*json.SyntaxError); malformed {
		if json.Unmarshal(repairCompactStrings(cleaned), &reply) == nil {
			return reply, nil
		}
	}
	if start := bytes.IndexByte(cleaned, '{'); start > 0 {
		var scanned relationReply
		if json.NewDecoder(bytes.NewReader(cleaned[start:])).Decode(&scanned) == nil {
			return scanned, nil
		}
	}
	return relationReply{}, err
}

// relationReplyFailureReason 用途 把关系回包解码错误归为固定可公开的分类，不输出模型原文。
// 参数 err 为 json 解码器返回的错误。
// 返回值 简短中文原因。
func relationReplyFailureReason(err error) string {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return "JSON 语法错误"
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return "字段 " + typeErr.Field + " 类型不符"
	}
	return "不是可用的 JSON 回执"
}

// relationValidationFailure 保存跨章关系回包的脱敏校验子类，供调用计量读取。
type relationValidationFailure string

// Error 用途 把关系格式失败归入模型回包无效，不向用户暴露原文。
// 参数 无。
// 返回值 固定模型格式错误文字。
func (failure relationValidationFailure) Error() string { return modelInvalid.Error() }

// Unwrap 用途 保留模型格式纠错和上层错误识别语义。
// 参数 无。
// 返回值 通用模型格式校验错误。
func (failure relationValidationFailure) Unwrap() error { return modelInvalid }

// relationFormatFailures 用途 为无法解析的同一窗口全部关系登记格式失败，供本轮一次格式补审。
// 参数 reason 为本轮已登记的公开限制原文。
// 返回值 覆盖窗口全部关系的失败项。
func (w relationWindow) relationFormatFailures(reason string) []relationQuoteFailure {
	failures := make([]relationQuoteFailure, 0, len(w.Pairs))
	for _, pair := range w.Pairs {
		failures = append(failures, relationQuoteFailure{pair: pair, reason: reason})
	}
	return failures
}

// verify 用途 分项核对回执的归属、唯一性和双边原文，复用同一窗口已经验收的证据。
// 参数 owner 为对象标识，raw 为模型正文，out 接收已绑定的关系和未完成原因。
// 返回值 仅含完整窗口内可重新请求的引文定位失败项。
func (w relationWindow) verify(owner string, raw []byte, out *ComprehensiveReview) (failures []relationQuoteFailure) {
	reply, parseErr := decodeRelationReply(raw)
	if parseErr != nil {
		reason := w.subjects() + " · 跨章复核响应无法解析（" + relationReplyFailureReason(parseErr) + "）。"
		out.limit(reason)
		return w.relationFormatFailures(reason)
	}
	quoteErrors := w.restoreQuotes(reply.Reviews)
	accepted := w.accepted
	if accepted == nil {
		accepted = make(map[reviewRelation][]relationSource)
	}
	for _, pair := range w.verificationOrder() {
		r, unique := uniqueRelationReceipt(reply.Reviews, pair.Key)
		if pair == serviceConsequence {
			if chain := w.publicAccessEvidence(); len(chain) != 0 {
				message := "报告限定内部使用，后文涉及公众直接在线操作。"
				if len(chain) == 3 {
					message = "表二 05 仅勾选内部人员，报告描述工作人员使用服务，中断后果又涉及公众在线操作。"
				}
				message = strings.TrimSuffix(message, "。") + "，现有引文无法核实公众入口属于本系统还是关联平台。"
				out.Items = append(out.Items, pair.item(owner, "pending", message, chain))
				continue
			}
		}
		if !unique {
			out.limit(pair.Subject + "缺少唯一复核回执。")
			continue
		}
		if why := quoteErrors[pair.Key]; why != "" {
			reason := pair.Subject + "未完成复核，" + why + "。"
			out.limit(reason)
			if !w.incomplete[pair.Key] {
				failures = append(failures, relationQuoteFailure{pair, reason})
			}
			continue
		}
		r = w.alignImpact(pair, r, reply.Reviews)
		chain, reason := w.evidenceChain(pair, r, accepted[pair.consequence()])
		if reason != "" {
			out.limit(pair.Subject + "未完成复核，" + reason + "。")
			continue
		}
		status := "pending"
		if r.Result == "consistent" {
			status = "checked"
			if pair == pair.consequence() && r.Basis == "impact" {
				accepted[pair] = chain
			}
		}
		message := pair.guidance(r)
		if pair == businessConsequence && status == "pending" && len(chain) == 2 {
			message, chain[1] = w.impactVerdict(pair, chain, message)
		}
		if pair.Key == "service_boundary" && !comparableBoundary(chain[0].ref.Quote, chain[1].ref.Quote) {
			access, count := w.boundaryAccess(pair, chain[1])
			if count == 0 {
				if prompt, refs := w.boundaryScopeReview(pair, r, chain); len(refs) > 0 {
					out.Items = append(out.Items, pair.item(owner, "pending", prompt, refs))
					continue
				}
				if w.nonRetryable != nil {
					w.nonRetryable[pair.Key] = true
				}
				out.limit(pair.Subject + "未完成复核，R02 与 R03 未提供同一口径的服务对象、接入限制或定级范围。")
				continue
			}
			chain[0], status = access, "pending"
			message = "R02 的接入用户与 R03 的服务对象采用不同分类，无法确定各类用户对应的入口和服务范围。"
			if count > 1 && (r.Result == "scope_difference" || r.Result == "consistent") {
				if refs := w.sharedAudience(chain[1]); len(refs) > 0 {
					chain = append(chain, refs...)
					status = "checked"
					message = "表二与报告的服务对象一致，接入渠道与服务人群按不同维度记载。"
				}
			}
		}
		if pair.Key == "deployment_storage" && processingOnly(chain[1].ref.Quote) {
			status = "pending"
			message = "R02 说明部署环境，R04 引文仅描述处理活动，无法据此确定主数据实际存放的机房或平台。"
		}
		out.Items = append(out.Items, pair.item(owner, status, message, chain))
	}
	return failures
}

// item 用途 将复核依据按实际来源顺序绑定到同一条可复核明细。
// 参数 owner 为所属对象，status 为核验状态，message 为说明，chain 为已核验的原件引文。
// 返回值 含实际章节及原段定位的复核明细。
func (pair reviewRelation) item(owner, status, message string, chain []relationSource) ComprehensiveItem {
	domain := "consistency"
	if slices.Contains([]string{"R08", "R12", "R14"}, pair.Right) {
		domain = "reasoning"
	}
	var refs []Evidence
	var facts []string
	for _, src := range chain {
		refs = append(refs, src.ref)
		facts = append(facts, src.Section+"「"+src.ref.Quote+"」")
	}
	return ComprehensiveItem{
		ObjectID: owner, Key: pair.Key, Domain: domain, Subject: pair.Subject,
		Status: status, Message: message + strings.Join(facts, " → "), Evidence: refs,
	}
}

// subjects 用途 列明未取得有效回执的实际检查范围。
// 参数 无。
// 返回值 本窗业务检查项名称，不含材料正文。
func (w relationWindow) subjects() string {
	names := make([]string, 0, len(w.Pairs))
	for _, pair := range w.Pairs {
		names = append(names, pair.Subject)
	}
	return strings.Join(names, "、")
}

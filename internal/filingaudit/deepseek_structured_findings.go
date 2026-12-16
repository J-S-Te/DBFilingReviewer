package filingaudit

import (
	_ "embed"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed prompts/structured_findings_prompt.txt
var structuredFindingsPrompt string

type aiFinding struct {
	FindingID            string `json:"findingId,omitempty"`
	FindingType          string `json:"type,omitempty"`
	CheckKey             string `json:"checkKey,omitempty"`
	Expected             string `json:"expected,omitempty"`
	Actual               string `json:"actual,omitempty"`
	Wrong                string `json:"wrong,omitempty"`
	Correct              string `json:"correct,omitempty"`
	Location             string `json:"location,omitempty"`
	terminal             bool
	Kind                 string       `json:"kind"`
	Field                string       `json:"field"`
	Code                 string       `json:"code,omitempty"`
	Subject              string       `json:"subject,omitempty"`
	Place                string       `json:"place,omitempty"`
	Text                 string       `json:"text"`
	DiagramAssetName     string       `json:"diagramAssetName,omitempty"`
	DescriptionAssetName string       `json:"descriptionAssetName,omitempty"`
	Evidence             []aiCitation `json:"evidence,omitempty"`
}

type reviewFinding struct {
	CheckKey             string     `json:"checkKey,omitempty"`
	FindingType          string     `json:"findingType,omitempty"`
	Expected             string     `json:"expected,omitempty"`
	Actual               string     `json:"actual,omitempty"`
	Wrong                string     `json:"wrong,omitempty"`
	Correct              string     `json:"correct,omitempty"`
	Location             string     `json:"location,omitempty"`
	AuditScope           string     `json:"auditScope,omitempty"`
	TerminalIdentity     string     `json:"terminalIdentity,omitempty"`
	Kind                 string     `json:"kind"`
	Field                string     `json:"field,omitempty"`
	Code                 string     `json:"code,omitempty"`
	Subject              string     `json:"subject,omitempty"`
	Place                string     `json:"place,omitempty"`
	Text                 string     `json:"text"`
	Source               string     `json:"source,omitempty"`
	ForRule              string     `json:"forRule,omitempty"`
	DiagramAssetName     string     `json:"diagramAssetName,omitempty"`
	DescriptionAssetName string     `json:"descriptionAssetName,omitempty"`
	Evidence             []Evidence `json:"evidence,omitempty"`
}

var structuredField = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var reportFindingRules = map[string]string{
	"R01": "responsible_entity", "R02": "assets", "R03": "business_description",
	"R04": "carried_data", "R05": "responsible_entity", "R06": "carried_data",
	"R07": "protection_level", "R08": "protection_level", "R09": "protection_level",
	"R10": "business_description", "R11": "protection_level", "R12": "protection_level",
	"R13": "protection_level", "R14": "protection_level",
}

// validCheckKeyPattern 是检查点标识的固定格式，避免每个模型条目重复编译正则。
var validCheckKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_.:-]{0,80}$`)

// validCheckKey 用途 校验检查点标识只含小写字段式字符，便于稳定归并。
// 参数 key 为模型返回的检查点标识。
// 返回值 格式合法时为真。
func validCheckKey(key string) bool {
	return validCheckKeyPattern.MatchString(key)
}

// normalizeStructuredFinding 用途 校验结构化发现的类型和必填值，并生成确定性文字。
// 参数 raw 为模型返回的单条发现。
// 返回值 用于展示的固定文字及格式错误。
func normalizeStructuredFinding(raw *aiFinding) (string, error) {
	raw.FindingType = strings.ToLower(strings.TrimSpace(raw.FindingType))
	raw.CheckKey = strings.TrimSpace(raw.CheckKey)
	raw.Expected = findingText(raw.Expected, 300)
	raw.Actual = findingText(raw.Actual, 300)
	raw.Wrong = findingText(raw.Wrong, 300)
	raw.Correct = findingText(raw.Correct, 300)
	raw.Location = findingText(raw.Location, 200)
	if raw.CheckKey != "" && !validCheckKey(raw.CheckKey) {
		return "", errors.New("检查点标识格式不正确")
	}
	if raw.FindingType == "" {
		return "", nil
	}
	subject := raw.Subject
	if subject == "" {
		subject = raw.Field
	}
	switch raw.FindingType {
	case "mismatch", "level_mismatch", "inconsistent":
		if raw.Expected == "" || raw.Actual == "" || subject == "" {
			return "", errors.New("不一致发现缺少对象、期望值或实际值")
		}
	case "typo":
		if raw.Wrong == "" || raw.Correct == "" || raw.Location == "" {
			return "", errors.New("错别词发现缺少错误词、正确词或位置")
		}
	case "missing":
		if raw.Field == "" || subject == "" {
			return "", errors.New("缺失发现缺少字段或对象")
		}
	default:
		return "", errors.New("未知的结构化发现类型")
	}
	if raw.Text != "" {
		return raw.Text, nil
	}
	switch raw.FindingType {
	case "mismatch":
		return subject + "不一致：应为“" + raw.Expected + "”，实为“" + raw.Actual + "”", nil
	case "level_mismatch":
		return subject + "不一致：应为“" + raw.Expected + "”，实为“" + raw.Actual + "”", nil
	case "inconsistent":
		return subject + "前后不一致：“" + raw.Expected + "”与“" + raw.Actual + "”", nil
	case "typo":
		return "错别词：“" + raw.Wrong + "”应为“" + raw.Correct + "”", nil
	case "missing":
		return "缺少" + subject + (func() string {
			if raw.Location == "" {
				return ""
			}
			return "（" + raw.Location + "）"
		})(), nil
	}
	return "", errors.New("无法生成结构化发现文字")
}

// verifiedFinding 用途 按所属规则和实际提供的独立引文核验一条模型发现。
// 参数 rule、raw、index 为正式规则、模型发现和本轮可用来源。
// 返回值 脱敏且经现有证据门禁校验的发现，以及是否应保留。
func verifiedFinding(rule string, raw aiFinding, index map[string]preparedSource) (verified reviewFinding, ok bool) {
	if raw.terminal {
		defer func() {
			if ok {
				verified.TerminalIdentity = terminalFindingIdentity(rule, raw.FindingID, verified)
			}
		}()
	}
	if !slices.Contains([]string{"defect", "cross_defect", "pending", "compare", "checked", "advisory"}, raw.Kind) {
		return reviewFinding{}, false
	}
	structuredText, structuredErr := normalizeStructuredFinding(&raw)
	if structuredErr != nil {
		return reviewFinding{}, false
	}
	if raw.Location != "" && raw.Place == "" {
		raw.Place = raw.Location
	}
	finding := reviewFinding{CheckKey: raw.CheckKey, FindingType: raw.FindingType,
		Expected: raw.Expected, Actual: raw.Actual, Wrong: raw.Wrong, Correct: raw.Correct,
		Location: raw.Location, Kind: raw.Kind, Field: strings.ToLower(strings.TrimSpace(raw.Field)),
		Code: strings.ToUpper(strings.TrimSpace(raw.Code)), Subject: findingText(raw.Subject, 160),
		Place: findingText(raw.Place, 200), Text: findingText(raw.Text, 800)}
	if finding.Text == "" {
		finding.Text = findingText(structuredText, 800)
	}
	if finding.Text == "" {
		return finding, false
	}
	if !structuredField.MatchString(finding.Field) {
		finding.Field = ""
	}
	if rule == "assets" && finding.Field == topologyAssetIdentityField {
		finding.DiagramAssetName = findingText(raw.DiagramAssetName, 160)
		finding.DescriptionAssetName = findingText(raw.DescriptionAssetName, 160)
	}
	if outdatedAuditReviewClaim(rule, finding.Field, finding.Code+" "+finding.Text,
		finding.Kind == "cross_defect" || finding.Kind == "compare") {
		return reviewFinding{}, false
	}
	if rule == SystemInformationRuleID || rule == UnitInformationRuleID || rule == "classification_date" {
		if owner := identityFindingRule(finding.Field); owner != "" && owner != rule {
			return reviewFinding{}, false
		}
		text, removed, hasFailure := scopeIdentityText(rule, finding.Text)
		if removed && (text == "" || !hasFailure && (finding.Kind == "defect" || finding.Kind == "cross_defect")) {
			return reviewFinding{}, false
		}
		finding.Text = text
	}
	if rule == "classification_date" && !reportDateFindingInScope(finding.Field, index) {
		return reviewFinding{}, false
	}
	if finding.Kind == "defect" && IsAdvisoryText(finding.Text) {
		// 实际空栏（未填/未勾选）属于硬性缺失，不能因为措辞含“建议”而降级。
		if !hasBlankEvidence(raw.Evidence) {
			finding.Kind = "pending"
		}
	}
	if finding.Code == "" {
		finding.Code = issueCode.FindString(finding.Text)
	}
	if finding.Code != "" && reportFindingRules[finding.Code] != rule &&
		!(finding.Code == "R03" && rule == carriedDataRuleID && finding.Field == dataCallFlowField) &&
		!(finding.Code == "R05" && rule == "responsible_person") &&
		!((finding.Code == "R14" || finding.Code == "R02") && rule == SystemInformationRuleID &&
			(finding.Field == reportConclusionNameField || finding.Field == "system_name" || claimsReportConclusionName(finding.Text))) &&
		!(finding.Code == "R01" && rule == UnitInformationRuleID && identityFindingRule(finding.Field) == rule) {
		finding.Kind, finding.Code = "pending", ""
	}
	status := "manual"
	message := finding.Text
	if finding.Kind == "defect" || finding.Kind == "cross_defect" {
		status = "fail"
		if finding.Code != "" && !strings.Contains(message, finding.Code) {
			message = finding.Code + " " + message
		}
	}
	citations, crossObject := filterReviewObjectCitations(finding.Subject, raw.Evidence, index)
	proof := verifyBaseAIItem(aiItem{RuleID: rule, Status: status, Message: message, Evidence: citations}, index)
	finding.Evidence = proof.Evidence
	if crossObject {
		// 任意越对象引用即判违约：丢弃证据并整体降为业务待核。
		finding.Kind = "pending"
		finding.Text = objectReviewMessage(finding.Text, crossObjectReviewNote)
		return finding, true
	}
	if filtered, dropped := scopeEvidenceByObject(finding.Subject, finding.Evidence, index); dropped {
		// 任意越对象引用即判违约：丢弃证据并降为业务待核。
		finding.Evidence = filtered
		finding.Kind = "pending"
		finding.Text = objectReviewMessage(finding.Text, crossObjectReviewNote)
		return finding, true
	}
	if kind := checkpointEvidenceKinds[finding.CheckKey]; kind != "" && kind != "causal" &&
		(finding.Kind == "cross_defect" || finding.Kind == "compare") &&
		(finding.Expected != "" || finding.Actual != "") &&
		!typedComparisonEvidence(kind, finding.Expected, finding.Actual, finding.Evidence) {
		finding.Kind, finding.Text = "pending", "请核对双方原件中可定位的实填值。"
		return finding, true
	}
	if rule == carriedDataRuleID && isCarriedDataPairField(finding.Field) {
		return verifyCarriedDataPairFinding(finding, index), true
	}
	if rule == "business_description" && isFilingServiceQuantityField(finding.Field) {
		// 已定位的实格由本地回执关闭，模型补查仍保留可定位的候选。
		finding.Kind = "pending"
		return finding, true
	}
	if _, applies := topologyScopeEvidence(finding); rule == "assets" && applies {
		finding.Evidence = topologyReportReferences(finding.Evidence, raw.Evidence, index)
	}
	if verified, ok := scopedFilingFinding(rule, finding, index); ok {
		return verified, true
	}
	if status == "fail" && finding.Code == "R13" && finding.Field == "service_matrix_visibility" &&
		!hasServiceMatrixSelection(citedProtectionSources(proof.Evidence, raw.Evidence, index)) {
		proof.Status = "manual"
	}
	if status == "fail" && proof.Status != "fail" {
		finding.Kind = "pending"
	}
	if finding.Kind == "cross_defect" {
		if rule == "business_description" && finding.Field == businessServiceScopeField {
			return verifyBusinessServiceScope(finding, index), true
		}
		if rule == "classification_date" {
			message, evidence := verifiedDateComparison(finding.Evidence, index, true)
			if message == "" {
				finding.Kind, finding.Text, finding.Evidence = "pending", dateComparisonPending, nil
			} else {
				finding.Text, finding.Evidence = message, evidence
			}
			return finding, true
		}
		if !crossFindingHasDifferentValues(rule, finding.Evidence) &&
			(rule != UnitInformationRuleID || !filingUnitAliasesConflict(finding.Evidence, index)) {
			finding.Kind = "pending"
		}
	}
	if status == "fail" && proof.Status == "fail" && proof.Message != message {
		finding.Text = proof.Message
	}
	return finding, true
}

// identityFindingRule 用途 指定明确的系统名称及单位信息发现所属的规则。
// 参数 field 为模型给出的交叉核验字段标识。
// 返回值 字段有明确归属时返回对应规则，其他字段留给原有核验流程。
func identityFindingRule(field string) string {
	switch field {
	case "system_name", "system", "object_name", reportConclusionNameField:
		return SystemInformationRuleID
	case "filing_unit_name", "unit_name", "filing_unit_credit_code", "credit_code", "district_code", "filing_affiliation",
		"unit_location", "unit_type", "filing_industry", "industry_type":
		return UnitInformationRuleID
	default:
		return ""
	}
}

// reportDateFindingInScope 用途 阻止只送审备案表时生成关于定级报告日期的事项。
// 参数 field 为结构化字段，index 为该次请求实际送出的原文来源。
// 返回值 未送报告且已确认送审的是备案表时，仅排除报告日期与双边日期字段。
func reportDateFindingInScope(field string, index map[string]preparedSource) bool {
	switch field {
	case "report_dates", crossDateFieldPrefix + "classification_date", crossDateFieldPrefix + "commission_date":
	default:
		return true
	}
	formIncluded := false
	for _, source := range index {
		switch source.Prompt.Category {
		case report:
			return true
		case form:
			formIncluded = true
		}
	}
	return !formIncluded
}

// findingText 用途 清理并限制模型发现中的单行字段。
// 参数 text、limit 为原始可见内容和最大字符数。
// 返回值 脱敏后的单行字段。
func findingText(text string, limit int) string {
	text = strings.Join(strings.Fields(maskPersonalData(text)), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}

// mergeReviewFindings 用途 在有共同事项和证据时归并同一发现。
// 参数 existing、incoming 为此前及本阶段已经核验的发现。
// 返回值 保持原顺序及不同核验点或原件坐标的独立发现，重复待核合并原文引文。
func mergeReviewFindings(existing, incoming []reviewFinding) []reviewFinding {
	merged := slices.Clone(existing)
	for _, finding := range incoming {
		exactTopologyFinding := finding.Code == "R02" || strings.HasPrefix(finding.Field, "topology_")
		place := normalizeIssuePosition(finding.Place)
		hasLocatedDefect := place != "" && (finding.Kind == "defect" || finding.Kind == "cross_defect")
		position := slices.IndexFunc(merged, func(other reviewFinding) bool {
			if finding.TerminalIdentity != "" || other.TerminalIdentity != "" {
				return finding.TerminalIdentity == other.TerminalIdentity
			}
			sameItem := finding.AuditScope == other.AuditScope && finding.ForRule == other.ForRule &&
				finding.Kind == other.Kind && finding.Code == other.Code && finding.Field == other.Field &&
				finding.Subject == other.Subject && place == normalizeIssuePosition(other.Place) &&
				compatibleIssueLabel(finding.CheckKey, other.CheckKey)
			if !sameItem {
				return false
			}
			sameText := auditIssueTextKey(finding.Text) == auditIssueTextKey(other.Text)
			if finding.Kind == "pending" || finding.Kind == "compare" {
				return sameText && (!sameTypedIssueEvidence(finding.Evidence, other.Evidence, false) ||
					sameTypedIssueEvidence(finding.Evidence, other.Evidence, true))
			}
			if sameText && sameTypedIssueEvidence(finding.Evidence, other.Evidence, true) {
				return true
			}
			return !exactTopologyFinding && hasLocatedDefect && finding.Field != "" &&
				len(finding.Evidence) > 0 && len(finding.Evidence) == len(other.Evidence) &&
				!slices.ContainsFunc(finding.Evidence, func(ref Evidence) bool {
					return !slices.Contains(other.Evidence, ref)
				})
		})
		if position < 0 {
			merged = append(merged, finding)
			continue
		}
		evidence := evaluation{Evidence: slices.Clone(merged[position].Evidence)}
		evidence.addEvidence(finding.Evidence...)
		merged[position].Evidence = evidence.Evidence
		if merged[position].CheckKey == "" {
			merged[position].CheckKey = finding.CheckKey
		}
		if len([]rune(finding.Text)) < len([]rune(merged[position].Text)) {
			merged[position].Text = finding.Text
		}
	}
	return merged
}

// sameIssueEvidenceLocations 用途 判断两组证据是否引用同一批原件位置。
// 参数 first、second 为两条问题的核验依据。
// 返回值 即使引用顺序或同位置的摘录不同，实际位置相同也为真。
func sameIssueEvidenceLocations(first, second []Evidence) bool {
	type sourceLocation struct {
		material materialKey
		location string
		region   string
	}
	locations := func(refs []Evidence) map[sourceLocation]bool {
		result := make(map[sourceLocation]bool)
		for _, ref := range refs {
			result[sourceLocation{ref.materialKey(), ref.Location, ref.VisualRegionID}] = true
		}
		return result
	}
	return maps.Equal(locations(first), locations(second))
}

// crossFindingHasDifferentValues 用途 排除不同字段、同值或单件证据形成跨材料差异。
// 参数 rule、refs 为当前规则和该发现独立引用的出处。
// 返回值 两份不同原件提供同口径的不同实填值时为真。
func crossFindingHasDifferentValues(rule string, refs []Evidence) bool {
	for i, ref := range refs {
		label, value := comparableReviewField(rule, ref.Quote)
		if label == "" || value == "" {
			continue
		}
		for _, prior := range refs[:i] {
			if !separateMaterialSources(prior, ref) {
				continue
			}
			otherLabel, otherValue := comparableReviewField(rule, prior.Quote)
			if label == otherLabel && otherValue != "" && value != otherValue {
				return true
			}
		}
	}
	return false
}

// filingUnitAliasesConflict 用途 对照备案单位和同一对象报告中的定级责任单位。
// 参数 refs 为已经逐字校验的引文，index 为用于核实对象归属的原件来源。
// 返回值 双方原件属于同一对象，且各自仅有一个明确而不同的单位名称时为真。
func filingUnitAliasesConflict(refs []Evidence, index map[string]preparedSource) bool {
	formDoc, reportDoc := uniqueFilingReportPair(citedFilingDocuments(index, refs))
	if formDoc == nil || reportDoc == nil || !sameDateComparisonObject(*formDoc, *reportDoc) {
		return false
	}
	formNames, reportNames := make(map[string]bool), make(map[string]bool)
	for _, ref := range refs {
		field, name := comparableReviewField(UnitInformationRuleID, ref.Quote)
		switch {
		case field == "filing_unit" && ref.materialKey() == formDoc.materialKey():
			formNames[name] = true
		case field == "classification_responsibility_unit" && ref.materialKey() == reportDoc.materialKey():
			reportNames[name] = true
		}
	}
	return len(formNames) == 1 && len(reportNames) == 1 && !maps.Equal(formNames, reportNames)
}

// comparableReviewField 用途 将跨材料引文的实际字段和值归一到可比较口径。
// 参数 rule、quote 为正式规则及模型已核验的原文引文。
// 返回值 字段和归一值，口径不明确时为空。
func comparableReviewField(rule, quote string) (string, string) {
	label, raw, hasColon := labeledCitation(quote)
	if !filled(raw) {
		return "", ""
	}
	switch rule {
	case SystemInformationRuleID, UnitInformationRuleID:
		owner, field := identityCitationField(label)
		if owner != rule {
			return "", ""
		}
		if field == "credit" {
			return field, filingCreditCodeValue(raw)
		}
		return field, comparable(raw)
	case "classification_date":
		for _, field := range []string{"classification_date", "commission_date"} {
			if slices.Contains(labels[field], label) {
				return field, dateValue(raw)
			}
		}
		return "", ""
	case "protection_level":
		if label == "最终安全保护等级" || label == "最终等级" {
			return "level", levelValue(raw)
		}
		for _, field := range []string{"level", "business_level", "system_level"} {
			if slices.Contains(labels[field], label) {
				return field, levelValue(raw)
			}
		}
		return "", ""
	case "object_number":
		if slices.Contains(labels["object"], label) {
			return "object", objectNumberValue(raw)
		}
	}
	if hasColon {
		return comparable(label), comparable(raw)
	}
	return "", ""
}

// labeledCitation 用途 从有字段标题的原文引文中分出标题和实填文本。
// 参数 quote 为本次模型返回的连续原文。
// 返回值 字段标题、实填内容及是否有明确冒号分隔。
func labeledCitation(quote string) (string, string, bool) {
	quote = headingPrefix.ReplaceAllString(strings.TrimSpace(quote), "")
	label, raw, hasColon := strings.Cut(strings.ReplaceAll(quote, "：", ":"), ":")
	if !hasColon {
		if boundary := strings.IndexFunc(quote, unicode.IsSpace); boundary >= 0 {
			label, raw = quote[:boundary], quote[boundary:]
		}
	}
	return strings.TrimSpace(label), strings.TrimSpace(raw), hasColon
}

// identityCitationField 用途 由原件的明确字段标题识别系统或单位取证归属。
// 参数 label 为保留角色称谓的字段标题。
// 返回值 本字段所属规则及可比较的口径，单位角色单独保留。
func identityCitationField(label string) (string, string) {
	switch {
	case slices.Contains(labels["system"], label):
		return SystemInformationRuleID, "system"
	case slices.Contains(labels["credit"], label):
		return UnitInformationRuleID, "credit"
	case label == "备案单位" || label == "备案单位名称":
		return UnitInformationRuleID, "filing_unit"
	case label == "定级责任单位" || label == "定级责任单位名称":
		return UnitInformationRuleID, "classification_responsibility_unit"
	case slices.Contains(labels["unit"], label) || slices.Contains(labels["district_code"], label) ||
		slices.Contains(labels["relation"], label) || slices.Contains([]string{
		"单位属地", "单位所在地", "单位类型", "行业类别",
	}, label):
		return UnitInformationRuleID, comparable(label)
	default:
		return "", ""
	}
}

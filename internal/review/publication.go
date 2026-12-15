package review

import "dbfilingreviewer/internal/filingaudit"

// Plan 用途 在语义调用前或回包后规划可独立结清的本地检查。
// 参数 docs 为材料、unit 为名录上下文。
// 返回值 生产确定性检查计划。
func Plan(docs []filingaudit.Document, unit filingaudit.Unit) []filingaudit.AuditSubcheck {
	plan := filingaudit.PlanAuditSubchecks(docs, unit)
	plan = append(plan, filingaudit.PlanLocalSealChecks(docs, unit)...)
	return plan
}

// Publish 用途 以生产证据门控公布本地或模型回执。
// 参数 docs、plan、checks、batch 为原件、本地计划、审核结果和覆盖账本。
// 参数 finished 表示模型合规阶段完成，level 为备案等级，locate 开启引文定位，blocked 记录已由本地处理的规则。
// 参数 comprehensive 指定是否合并逐项和跨章核对回执。
// 返回值 当前覆盖和统一终态结论。
func Publish(docs []filingaudit.Document, plan []filingaudit.AuditSubcheck, checks []filingaudit.Result,
	batch filingaudit.BatchResult, finished bool, level int, locate bool, blocked map[string]string,
	comprehensive bool,
) Output {
	var out Output
	out.publish(docs, plan, checks, batch, finished, level, locate, blocked, comprehensive, len(batch.Checks) > 0)
	return out
}

// publish 用途 先核实可独立保留的检查及其依据，再汇总卡片和数值。
// 参数 docs、plan、checks、batch 为原件、本地计划、检查项和批次回执。
// 参数 finished 为模型阶段完成情况，level 为保护等级，locate 启用引文定位。
// 参数 blocked 为确定性规则已处理的项目，comprehensive 控制全面核对范围，modelRan 标识模型是否已受托。
// 返回值 无，在汇总之前仅写入证据门禁已核实的检查和问题，供异常时单独留存。
func (out *Output) publish(docs []filingaudit.Document, plan []filingaudit.AuditSubcheck, checks []filingaudit.Result,
	batch filingaudit.BatchResult, finished bool, level int, locate bool, blocked map[string]string, comprehensive, modelRan bool,
) {
	var missing []filingaudit.Rule
	var hasModelEvidence bool
	if modelRan {
		checks, missing, hasModelEvidence = filingaudit.ModelRuleReceipts(checks)
	}
	filingaudit.AppendLocalTopologyEvidence(checks, docs)
	plan = append(plan, filingaudit.PlanInterconnectionSubchecks(docs, batch.TopologyObservations)...)
	var detail *filingaudit.ComprehensiveReview
	if comprehensive {
		var extra []filingaudit.AuditSubcheck
		detail, extra = filingaudit.PlanComprehensive(docs, batch)
		plan = append(plan, extra...)
	}
	filingaudit.ApplyProvenDateSubchecks(checks, plan, docs)
	filingaudit.PublishVerifiedPersonnel(checks, docs)
	filingaudit.ApplyProvenFieldSubchecks(checks, plan)
	filingaudit.ApplyDirectoryAuditReceipts(checks, plan)
	industry := filingaudit.AttachFilingIndustry(checks, docs, batch.IndustryType)
	// 单位信息仍展示本地识别结果，只有确有模型依据或完成了行业核验才允许平台写回。
	verifiedIndustry := finished && (len(missing) < len(checks) || batch.IndustryType != "")
	if !hasModelEvidence && !verifiedIndustry {
		industry = ""
	}
	checks = filingaudit.EnforceEvidenceBoundResults(checks)
	batch.SubcheckPlan = plan
	coverage := filingaudit.AuditCoverage(docs, batch, checks, finished)
	filingaudit.AttachSkippedRuleExecutions(coverage, blocked)
	checks = filingaudit.EnforceCoverageGapState(checks, coverage)
	filingaudit.AttachUnlocatedDefectGaps(checks, coverage, docs...)
	filingaudit.RecordUnexecutedModelRules(coverage, missing)
	filingaudit.PublishLocalSealChecks(checks, coverage, docs)
	filingaudit.ReconcileTerminalAuditSummary(checks, coverage, docs)
	filingaudit.EnforcePreparedCrossAnchors(checks, coverage, docs)
	issues := filingaudit.PublishTerminalAuditIssues(checks, coverage, docs)
	issues = filingaudit.ApplyTableApplicability(issues, level)
	if locate {
		issues, _ = filingaudit.PublishEvidenceLocations(docs, checks, coverage, issues)
	}
	filingaudit.AttachWordEvidenceAnchors(docs, checks, coverage, issues)
	filingaudit.AttachIssueSnapshots(checks, issues)
	out.Checks, out.Issues = checks, issues
	if detail != nil {
		detail.Publish(docs, coverage, issues, checks, level)
	} else {
		coverage.Conclusions = filingaudit.BuildAuditConclusionsWithResults(coverage, issues, checks, docs...)
	}
	out.IndustryType, out.Comprehensive, out.Coverage = industry, coverage.Comprehensive, coverage
}

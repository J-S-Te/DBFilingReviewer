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
	var missing []filingaudit.Rule
	if len(batch.Checks) != 0 {
		checks, missing, _ = filingaudit.ModelRuleReceipts(checks)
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
	if detail != nil {
		detail.Publish(docs, coverage, issues, checks, level)
	} else {
		coverage.Conclusions = filingaudit.BuildAuditConclusionsWithResults(coverage, issues, checks, docs...)
	}
	return Output{
		IndustryType: industry, Comprehensive: coverage.Comprehensive,
		Checks: checks, Coverage: coverage, Issues: issues,
	}
}

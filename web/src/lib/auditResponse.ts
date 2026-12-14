import type { FilingAuditCoverage, FilingAuditIssue, FilingRuleCheck } from './domain'

/** 宿主后端转交的单次审核快照，不包含服务凭据。 */
export interface AuditResponse {
  mode: 'local' | 'partial' | 'model'
  coverage: FilingAuditCoverage
  checks: FilingRuleCheck[]
  issues: FilingAuditIssue[] | null
  calls: number
  promptTokens: number
  completionTokens: number
}

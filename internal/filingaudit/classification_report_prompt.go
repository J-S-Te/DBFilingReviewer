package filingaudit

import _ "embed"

//go:embed prompts/filing_interconnection_comparison_rule.txt
var filingInterconnectionComparisonRule string

//go:embed prompts/classification_report_review_prompt.txt
var classificationReportReviewPrompt string

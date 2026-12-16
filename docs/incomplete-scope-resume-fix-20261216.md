# 语义包格式无效导致审核范围不完整（2026-12-16）

## 现场

批次 `d34ca483-ed50-4c25-864f-8211d40a9de8`（备案 `c59e0c62-b340-4b33-b48b-51889f1703ef`）状态 succeeded，但 `completedWithGaps=true`、`coverage.status=partial`：22 张终审卡片（明确缺陷 2、建议关注 2、材料待核 11、外部待查 2、技术未完成 5）。

- 语义包 D（protection_level）调用 `4TC4NOGOTDMYWDI444IXIF3BQF`：outcome success 但 validation invalid，5.75 秒，输入 10,085 / 输出 1,202 Token。
- 四个检查点 business_impact_subject、business_degree、service_impact_subject、service_degree 全部转 `model_incomplete`（第 59、59、87、89 段），`protection_level` 规则 `execution_failed`。
- 另有 1 条 `report_service_audience`（第 14 段）属语义回执不足的 `field_unverified`，共 5 条技术缺口。
- 质量窗 complete、跨章 7/10 一致、3 存疑、0 未完成；其余 A/B/C/E 语义包均 valid。模型原文未留存（REVIEW_AUDIT_CALL_CONTENT 关闭），无法判断坏在 JSON 截断还是语法。
- 该批次 `coverage.resumeEligible=false`：平台不显示“继续未完成的审核”。代码上 semantic 生产路径在 `reconcileSemanticJobs` 的 `modelFailure != ""` 分支吞掉了 `modelInvalid`，未写入 `batch.recoverableGap`；`runAudit` 的 `recordReviewFailure` 得到空错误，`retryable=false`。

## 修复

1. `internal/filingaudit/semantic_review.go`：`assessSemanticObject` 在 `reconcileSemanticJobs` 未返回致命错误时，用 `semanticRecoverableOutcomeError` 将可恢复的包错误（`IsRetryableReviewGap` 或超时）并入 `batch.recoverableGap`。`recordReviewFailure` 因此返回 true，`resumeEligible` / `retryable` 为 true；平台按现有循环自动补审，达到尝试上限后留给“继续未完成的审核”。
2. `internal/review/audit.go`：已有 `GapKindModelIncomplete` 具体缺口时，`recordReviewFailure` 不再追加一条无位置的“模型审核”泛化缺口，避免增加卡片噪音。
3. `internal/filingaudit/audit_conclusions.go`：为 protection_level 的四个共享标题检查点补充结论标题后缀（业务信息侵害客体论证 / 业务信息侵害程度 / 系统服务侵害客体论证 / 系统服务侵害程度）。

## 验证

- 新增 `TestSemanticBundleInvalidKeepsRetryableGap`（httptest 模型：D 包返回非 JSON，断言 `RecoverableReviewGap()` 含 `modelInvalid`）、`TestRecordReviewFailureKeepsSpecificModelGaps`、`TestProtectionLevelCardsCarryCheckpointTitles`。
- `go build ./...`、`go vet ./...`、`go test ./...` 全部通过；`scripts/hostcontract` 输出与平台 `view_gen.go` 保持一致。
- 本次改动不会改变 prompt 文本或协议字段；旧批次保持原回执不改写。

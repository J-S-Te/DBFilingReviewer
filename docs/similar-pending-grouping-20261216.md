# 同类待核归纳与 R04 分级主语对齐（2026-12-16）

## 现场

当报告清单中的类别带有括号说明，而分级说明只写主类名时，系统曾为同一个材料缺口生成 14 张待核卡。

这些卡片反复提示无法确认分级和主存储位置，即使报告中已有适用于全部类别的统一分级说明。

上一轮的 R04 修复让数据名称清单可识别，但仍有两个问题：

1. 合成示例中，清单写“物料信息（名称、规格）”，分级说明只写“物料信息”。`carriedGradeScope` 提取了主类名，但 `reportDeclaredCategoryGrade` 要求逐字匹配，导致整句分级说明失效。
2. 即使分级对齐后，`groupedDataPublications` 原来把 `publicationID(Evidence)` 当归纳键；带明细的最后一个受试项使用同一段中的分级原句，其余 13 个取的是同一段的清单原句，导致只归并 13 个，余下 1 个仍单独发卡。

## 修复

- `reportDeclaredCategoryGrade` 现返回“对齐后的完整类别名单”：R04 明确列出的带括号类别可用括号前的主类名唯一匹配（例如将“物料信息”对齐到“物料信息（名称、规格）”）；只有全部名单都明确列明才接受，歧义/重复仍拒绝。
- `reportCarriedGradeClause` 用对齐后的名单读取分级；若不在 R04 明确清单内，带“计划”等推测词的声明仍拒绝。
- `compareDetailedData` 选取报告侧分级引文时也接受主类名匹配，使最后一个类别的证据/引文与其他类别一致。
- `groupedDataPublications` 改为按“同对象、同检查点、同原因（规范化文本）、同一主证据锚点”归纳数据待核，合并所有成员证据；不再要求整批 evidence 完全一致，也不只限于主存储缺口。标题对主存储问题保持“N 类数据的主存储位置”，其他原因为“N 类数据同类待核”。
- 新增通用终审归纳 `groupRepeatedPendingConclusions`（在综合审核发布之后）：同一域、同一 CheckKey、同一 ScopeKey、同一规范化原因、无冲突事实且共享至少两处证据的 pending 结论合并为一张卡，保留首个 ID，合并 Evidence / ReviewLocations / Sources / RuleIDs，标题改为“公共标题前缀 + N 项同类待核”。不同对象、不同原因、证据无交集、质量意见、携带结论、占位项、对象阻断均不合并。
- 回归：
  - `TestReportR04NamedSubjectCategoriesAndGrade` 改用“统一分级时省略括号明细”合成样例，断言完整类别名、数据级别相符与 4 类数据一张主存储位置卡；
  - `TestGroupRepeatedPendingConclusionsBySharedCause` 覆盖通用归纳、原因不同不合并、无共同证据不合并；
  - 原有对象/表隔离测试继续通过（主证据锚点防止跨表六合并）。
- 以同一段落与 14 个类别名称模拟：`comprehensiveData` 14 条全部为“数据级别相符、主存储位置待核”，`groupedDataPublications` 输出 1 条“14 类数据的主存储位置”，带 4 条已验证证据。

## 验证

- go build/vet/test 全量及涉及包的 race/CI 验证；
- `scripts/hostcontract` 输出不变；`scripts/platformsync` 通过。
## 补充：文字质量跨材料重复也归纳为一张

同一错字同时出现在表单和报告中。系统曾为两个位置分别生成卡片，合并时应保留两个原文位置。

- 新增 `groupRepeatedQualityConclusions`：同 Domain、Title、Conclusion、规范化 Reason 及同一引文集合的 Quality 结论合并为一张；保留首个 ID，合并证据、复核位置、来源、规则编号。不同错词（即使通用意见同为“错词”）因引文不同保持独立。
- 在每个质量意见各自保留原件坐标的同时，最终审核卡只出现一次；证据仍含两处（或更多）文件位置。
- `TestQualityLocationAndIdentity` 已按新规则更新：四处同文案同类质量意见的终审卡统一为 1 张、带 4 条证据；同段不同错词仍为 2 张。
## 补充二：统一质量意见汇总与发布计数

终审卡片已将同一错字合为一项，`coverage.quality.findings` 仍记录 4 条意见，其中 2 条的内容和引文完全相同。若直接使用汇总结果计数，页面与导出就会出现差异。

修复：在 `mergeQualityFindings`（质量窗口汇总入口）按 Category/Type/Message/Wrong/Correct/Alternative 与实际引文集合归并同事实意见，合并其 Evidence 并保留 CarriedOver；跨窗口/跨原件的同一错字只保留一条质量 finding，证据包含全部位置。不同错词、不同意见仍分开。`groupRepeatedQualityConclusions` 保留作最终发布的兜底。

随之更新：`TestQualityLocationAndIdentity`（4 处相同错字由 `mergeQualityFindings` 归为 1 条并保留 4 处证据；不同错词仍 2 张）与 `TestQualityAcrossWindowLimit`（124 处同错字归 1 条、124 条证据完整保留）。

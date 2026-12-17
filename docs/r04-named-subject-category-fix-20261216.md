# R04 已列明数据名称却误报“未定位到”（2026-12-16）

## 复现条件

报告 R04 以系统名称开头，接着列出与数据表一致的类别清单。旧规则为 14 个类别分别提示未找到对应名称，且只附表单证据。

以下使用合成句子说明触发条件。
> 示例系统承载的数据主要包括物料信息、生产计划和工单记录。
> 物料信息、生产计划和工单记录采用同一分级。
清单中已有相应名称时，系统应引用双方原文。主存储位置缺少依据时，单独保留这一项待核。

## 根因（三处叠加）

1. `batchCategoryList` 的“数据主要包括：”正则只接受“本/该系统”等固定前缀，不接受“示例系统承载的数据主要包括：”这类以系统名称作主语的句子，所以清单没被 `batchReportCategories` 识别。
2. `batchReportClauses` 先用 `batchSpeculation` 过滤整句；数据名“生产计划”命中其中的“计划”二字，清单句被丢弃。
3. `reportCarriedGradeClause` 同样用 `batchSpeculation` 过滤，含“生产计划”的统一分级说明被丢弃；`reportFilingDataSections.addStatement` 还因“主要”命中 `filingDataOpenScope`，没有形成显式清单。

## 修复

- `filing_batch_objects.go`：`batchCategoryList` 增加具名系统前缀的“数据主要包括/包含/分为”分支；`batchReportCategories` 兼容三个捕获组。
- `batch_cross_checks.go`：在 R04 中，若句子命中明确的 `batchCategoryList`，即使含“计划”等推测词也不丢句；其他推测句仍过滤。
- `carried_data_classification.go`：`reportCarriedGradeClause` 对命中 `batchSpeculation` 的具名分级，只有在该名单每一项都已由本报告 R04 明确列明时才放行（`reportDeclaredCategoryGrade`）。因此“计划将所有类别统一调整为另一分级”仍被拒绝（已有与新增测试都覆盖）。
- 回归测试 `report_category_named_subject_test.go`：具名主语清单识别、含“生产计划”的统一分级识别、14 类误报消除并按共同地点缺口合并为“N 类数据的主存储位置”（合并卡必须带报告原文及位置）、带已声明清单的“计划将…”仍待核。

## 预期结果

- 14 张“未定位到数据名称”的误报消除；逐类结果变为“数据级别相符…报告 R04 未能唯一确认…主存储位置”，并按同根因合并成一张“14 类数据的主存储位置”待核卡。
- 归并后的卡片和数据一致性卡片均保留 R04 清单原句与对应位置。
- 报告仅提及处理活动时，不能推断主存储机房或平台。

需重新发起预审验证服务端结果。

# 审核问题统一台账（2026-12-16）

## 背景

此前同一问题分别存在于 Coverage.Subchecks / Gaps / Comprehensive.Items / Quality.Findings / Conclusions。各结构分别推 reviewKind、续审资格、查看原因和去重，问题只能被逐个症状修补：

- 数据类别按份去重、文字质量在质量汇总又合并、待核在终审再合并，规则互不一致；
- 质量意见在终审合并但 Quality.Findings 未合并，外露计数不一致；
- 没有技术缺口登记的待核被默认标为 technical，计数上有“技术未完成”，但覆盖账本/续审找不到对应依据。

## 本次改造

### 1. 单一终审台账入口

新增 internal/filingaudit/review_issue_ledger.go 的 reviewIssueLedger。所有来源的结论仍以兼容的 AuditConclusion 对外，但进入发布前的归纳只走：

  ledger := newReviewIssueLedger(result)
  ledger.consolidateRepeated()
  result = ledger.items

consolidateRepeated 同时处理：

- 同域、同检查点、同范围、同原因且证据相交的待核，合并证据/来源/规则并自动生成“N 项同类待核”标题；
- 同标题、同结论、同意见、同引文集合的质量意见，跨原件位置合并为一张卡。

原先的 groupRepeatedPendingConclusions、groupRepeatedQualityConclusions 已删除，不再保留按业务特例的并列入口。新类型只要满足上述结构化身份即自动进入同一归纳。

### 2. 待核去向只来自覆盖缺口账本

Coverage.routePendingCards 改为委托 reviewIssueLedger.routePendingKinds：

- 只有 coverage.gaps 中同对象范围、同规则、同检查点明确登记为 technical 的缺口，才把 pending 卡标为 technical；
- 其他没有技术缺口登记的 pending 一律 material，不再根据是否带证据或是否 unlocated 猜 technical，避免把普通业务待核显示成模型执行失败。
- 前端统计、查看原因、续审资格因此都能追到同一份缺口依据。

### 3. 发布后不变量门禁

ValidateReviewIssueLedger 检查：

- 发布前台账经 consolidateRepeated 不得再缩减（无残留可归纳重复问题）；
- 质量类卡数量不得多于质量意见数；
- 任何 technical pending 必须有同检查点/范围、同规则且 ReviewKind=technical 的 gap 支撑。

新增测试 review_issue_ledger_test.go 覆盖“无 gap 的 pending 不得标 technical”“有技术 gap 才可标 technical”“重复质量/待核经台账归并后全部不变量通过”。

## 边界

本轮先落最核心的统一发布层和派生规则：结论台账、归纳、pending 去向和门禁。对 Rule 的硬编码前提前移到业务配置/评估属于后续规则治理，本次不改规则语义；对外 JSON 字段与数量定义保持不变。
## 补充：发布边界统一清理模型提示前缀

所有内部检测仍可依赖“模型提示（待人工核对）：”标记（用于同源聚合、路由和语义结算）；在 buildAuditConclusions 的唯一发布出口统一调用 presentReviewReason，将其从最终 Reason 中去掉，其他检查点不再各写字符串替换。避免模型对话式措辞进入对外审核结论，同时不影响内部判定。

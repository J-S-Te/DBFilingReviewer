# 协议覆盖与缺口审计：回执 v22–v31、解析 v3 与全面审核

审计基线：main `3bafb9b`（2026-12-17 11:32 CST 的 HEAD）。审计范围：`README.md:78–121` 的“全面审核”“证据和待核的判读”条款，对照 `internal/filingaudit`、`internal/wordtext`、`internal/review` 的 `*_test.go` 与 `scripts/benchmark`。本审计为静态读测，未重跑测试，未运行任何带网络请求的评测。

口径：

- “HEAD 覆盖”只算已提交到 `3bafb9b` 的测试。审计时工作区同时有并发新增改动，见 §6、§7，未混入基线。
- 优先级：P0＝协议明确要求且 HEAD 完全无直测、回归会改变可裁决结论；P1＝重要路径只在存储/单元层覆盖或缺少 HTTP 层端到端；P2＝边界、负例、计量或展示细节。
- README 没有单独的 v25 条目；本文按 v31→v22 及同节未编号条款组织。

## 1. 五项核心条款（先看结论）

| 核心项 | 条款与 README 位置 | HEAD 覆盖现状（测试文件::测试名） | 缺口判断与建议测试名 |
|---|---|---|---|
| ① DOCX `<w:del>` 修订删除过滤 | 解析协议 v3，`README.md:109` | `internal/wordtext/docx_audit_revision_regression_test.go::TestAuditWordTracksVisibleContent`（`w:del` 段/run 与 `w:delText` 不进入正文）；`docx_table_revisions_test.go::TestDOCXDeletedTableContent`（删行、`cellDel` 格，正文/网格/图片/段号/预览定位一致）；`TestDOCXDirectTableDeletionOnly`（只认当前行格的直接删除）；`checkbox_test.go::TestDOCXKeepsCheckboxesInText`（删除修订中的 `w:sym`）。 | **已有，无 P0/P1。** 残余 P2：常驻表格单元格内的行内 `<w:del>`（以及实现同时过滤的 `w:moveFrom`）未单测；建议 `TestDOCXDeletedRunInsideKeptTableCell`。 |
| ② R05 主管人与表一 06/08/10 任一同名通过，全不同报差异 | `README.md:107` | `internal/filingaudit/responsibility_contact_test.go::TestResponsibilityContactComparison`（06、08、10 各自命中通过；“三栏已填姓名均不同”报差异；通过仅保留两处定位）；`TestPersonnelMismatchSettlesLocally`、`TestResponsibilityColumnAmbiguityStaysPending`；`responsibility_contact_scope_test.go::TestR05PersonnelRoleLabels`、`TestR05PersonnelSingleOwner`；`deepseek_person_reconciliation_test.go::TestSummaryAcceptsOtherCandidateMatchingReportSupervisor`、`TestSummaryKeepsMatchedNamesWhenFindingCitesDataOfficer`（表六负责人不能替代）；`audit_policy_test.go::TestAuditPolicyResponsibilityNameOptional`。 | **已有，无缺口。** 三个候选栏目、全不同、读不清/归属歧义待核、06 不另证分管职责和策略开关都有直测。 |
| ③ 保护等级四个独立语义缺口标题 | `README.md:92` | `internal/filingaudit/conclusion_checkpoint_title_test.go::TestProtectionLevelCardsCarryCheckpointTitles` 精确断言四张卡分别带“业务信息侵害客体论证 / 业务信息侵害程度 / 系统服务侵害客体论证 / 系统服务侵害程度”。`semantic_bundle_recovery_test.go::TestSemanticBundleInvalidKeepsRetryableGap` 只断言格式错误可续审，未走到四张卡。 | **已有（标题拆分直接覆盖）。** P2：没有从 D 包格式无效到四张不同标题卡片的端到端断言；建议 `TestProtectionLevelInvalidBundleCreatesFourTitledGaps`。 |
| ④ comprehensive 跨章补证且不撤销确定性缺陷 | `README.md:83、95、98` | 跨章补证有：`comprehensive_relations_context_test.go::TestRelationBoundaryContext`、`TestRelationAudienceCorroboration`、`verdict_scope_test.go::TestVerdictBoundaryPeer`、`relation_access_test.go::TestAccessRouteInSeparateParagraph`、`review_evidence_settlement_test.go::TestEvidenceGateSupplement`、`comprehensive_relations_resume_test.go::TestRelationResumeAcceptedImpact`。不撤销确定性缺陷：**无**；`internal/review/comprehensive_test.go::TestComprehensiveAPI` 只在离线路径断言本地硬缺陷仍发布。 | **P0 缺口。** 没有“已有确定性缺陷 + 跨章/二次语义返回 checked 或补充线索后，缺陷仍保留、items 只增依据不推翻”的测试。建议 `TestComprehensiveSecondaryReviewCannotRevokeDeterministicDefect`。 |
| ⑤a 相同意见文字质量合并 | `README.md:94` | `internal/filingaudit/quality_isolation_test.go::TestQualityLocationAndIdentity`（同文案同类同引文跨位置合为 1 条、汇集 4 处证据、不同错词仍 2 张）；`review_completeness_test.go::TestQualityAcrossWindowLimit`（124 处证据）；`golden_batch_a8772fdd_replay_test.go::TestGoldenBatchA8772fddReplay`；`review_issue_ledger_test.go::TestReviewIssueLedgerInvariantsOnPublishedBatch`。 | **已有。** P2 残余：同引文但意见/标题不同的负例未单测；建议 `TestQualitySameQuoteDifferentOpinionNotMerged`。 |
| ⑤b `resumeKey` 跨实例续审占用 409 | `README.md:110`（resume 在 `internal/review`） | HEAD 已有：`internal/review/resume_test.go::TestAuditResumeBoundary`（单实例同键异版/异 profile/名录 409；另建内存 handler 因不共享状态而 200）；`TestResumeCapacityAndLifetime`（内存占用 409）；`resume_disk_test.go::TestResumeDiskExclusiveAndAuthentic`（同目录两个缓存实例占用/异版 409）、`TestResumeHandlerStorage`（同目录 HTTP 异版 409）；`TestResumeIdentity`。 | **P1 缺口（基线）。** 存储层跨实例占用 409 已有；HEAD 缺两个 HTTP handler 之间“第一个占用期间第二个返回 409”的端到端测试。本轮新增的 `TestRedisResumeKeyAcrossInstancesHTTP409` 已补 Redis 路径（见 §6），共享目录 HTTP 路径也已由 §7 的 `TestResumeSharedDirKeyAcrossInstancesHTTP409` 补齐。 |

## 2. 回执协议 v22–v31 与解析 v3（每版一条主条款）

| 版本（README） | 主条款要点 | HEAD 覆盖现状（代表测试） | 缺口判断 |
|---|---|---|---|
| v31（91–94） | `materialNotice`、仅有备案表时质量 `skipped` / 关闭时 `disabled`、`resumeEligible`；语义可恢复错误写入续审许可且已有检查点缺口不追加泛化卡；关系回包 JSON 清洗和补审；R04 具名清单、同类待核、台账和四标题 | `review_scope_test.go::TestSingleMaterialReviewScope`、`TestShippedReviewQuality`、`TestQualityScopeDistinguishesDisabled`；`delivery_test.go::TestStreamModelRecovery`；`semantic_bundle_recovery_test.go::TestSemanticBundleInvalidKeepsRetryableGap`；`record_failure_test.go::TestRecordReviewFailureKeepsSpecificModelGaps`；`comprehensive_relation_format_test.go::TestRelationMalformedReplyRetriedOnce`、`TestDecodeRelationReplyFenced`；`report_category_named_subject_test.go::TestReportR04NamedSubjectCategoriesAndGrade`；`conclusion_grouping_test.go::TestGroupRepeatedPendingConclusionsBySharedCause`；`review_issue_ledger_test.go::TestReviewIssueLedgerRoutesOnlyGapBackedTechnical`、`TestReviewIssueLedgerInvariantsOnPublishedBatch`；`review_reason_presenter_test.go::TestPresentReviewReasonStripsModelHintPrefix`；`golden_batch_replay_test.go::TestGoldenBatch04874Replay` 与 `golden_batch_*_replay_test.go`（a8772fdd、2dd855d4、e05561bc）。 | 主路径已有。P2：配对歧义时的 `materialNotice` 无直测（建议 `TestComprehensiveMaterialNoticeForUnpairedMaterials`）；关系回包的 BOM、裸引号、重试提示文案无直测（建议 `TestRelationReplyCleansBOMAndRawQuotes`）；平台“尝试上限内自动补审”属平台侧，本仓无测试。 |
| v30（95） | 基础/跨章引文统一原位恢复；跨章首轮优先、剩余预算只补未定位关系一次、仍受 4 请求/15 秒约束；核验失败可续审、业务待核保留 | `relation_citation_test.go::TestCitationRecoveryBoundaries`（排版/数字/否定/勾选）、`TestRelationCitationRetry`、`TestRelationCitationGate`、`TestRelationCitationFirstPassBudget`；`comprehensive_relations_context_test.go::TestRelationConsequenceOutcomes`。 | 主体已有。P2：`relationFocus` 按首轮待核位置排序、15 秒阶段上限都无直接断言；建议 `TestRelationWindowsPrioritizeFirstRoundPending`、`TestRelationStageFifteenSecondDeadline`。 |
| v29（96） | 人员接入、设备边界与系统间数据库互联分开；R03 只写互联时可回查 R02 访问路径并与 R10 服务人群并列；仅“用户”不足以证明全部可直接登录 | `relation_access_test.go::TestAccessRouteInSeparateParagraph`；`comprehensive_relations_context_test.go::TestRelationBoundaryContext`、`TestRelationBoundaryRequiresRealAudience`；`verdict_scope_test.go::TestVerdictBoundaryPeer`；`comprehensive_relations_test.go::TestRelationDirectPublicAccess`；`comprehensive_relations_reuse_test.go::TestRelationAudienceCorroboration`。 | 无已确认缺口；正面、否定、跨报告与待核边界都有覆盖。 |
| v28（97–98） | 表二互联选项与同报告多处直接连接引文保留具名对端；名称无法对应则材料待核；计划/离线/无定位/跨报告片段不能当完成；同对象同窗补证不判名称差异为缺陷 | `verdict_scope_test.go::TestVerdictThreeInterconnectionQuotes`；`interconnection_consistency_test.go::TestInterconnectionPendingKeepsPairedReportDatabaseEvidence`、`TestInterconnectionRequiresSameObject`；`interconnection_issue_ownership_test.go::TestInterconnectionIssuesKeepOneOwnerForSamePair`；`terminal_comparison_summary_test.go::TestInterconnectionTerminalSummaryRequiresSameNamedPair`；`verdict_scope_test.go::TestVerdictImpactNames`。 | 无已确认缺口。 |
| v27（100–102） | 双侧定位的互联分歧只留一项待核、不另显示通过；候选材料不必然相互补证；表六/表二补证需同对象、范围与时点；边界/服务人群/入口口径、R10 第三处定位；拓扑分区括号限定与成员归属 | `publication_consistency_test.go::TestReceiptConflictByPhysicalPair`；`interconnection_consistency_test.go::TestInterconnectionRequiresSameObject`；`review_evidence_settlement_test.go::TestEvidenceGateSupplement`、`TestEvidenceGateBoundary`、`TestEvidenceGateHistory`、`TestEvidenceGateZones`、`TestEvidenceGateZoneMembers`、`TestEvidenceGateBoundaryAlias`；`topology_placement_alias_test.go::TestTopologyPlacementAliases`。 | 主体已有；“时点”只作为组合断言出现，未见单独负例（可留 P2，不阻断）。 |
| v26（104–105） | 按两侧材料、位置、格位和引文核对同一事实；待核/缺陷不与通过并存；名称归属提醒并入实值卡；未声明投运日期的可读报告单独判适用性；客体与后果同段独立原句、错引程度不自动补成通过；设备名归并保留原图回执 | `publication_consistency_test.go::TestReceiptConflictByPhysicalPair`、`TestNameCardAcrossCheckpoints`、`TestOptionalCommissionDateSummary`；`review_evidence_settlement_test.go::TestEvidenceGateRuntimeReceipt`；`relation_alignment_test.go::TestRelationRoleAlignment`；`topology_placement_alias_test.go::TestTopologyGapPreservesOrigin`。 | 无已确认缺口。 |
| v24（109） | 质量意见按原件位置去重并完整保留；`unfinishedRanges`、超长单句和 `retryable`；跨章按对象/窗口复用与章节缺失；解析协议 v3（DOCX 当前修订删行删格） | `quality_isolation_test.go::TestQualityLocationAndIdentity`；`review_completeness_test.go::TestQualityAcrossWindowLimit`、`TestQualityMissingLocations`；`quality_isolation_test.go::TestQualityResumeOnlyUnfinishedWindows`；`comprehensive_relations_resume_test.go::TestRelationResumeAcceptedImpact`、`TestRelationResumeWindowIsolation`、`TestRelationResumePartialPair`；解析 v3 见 §1①。 | 无 P0/P1；P2 残余同 §1① / §1⑤a。 |
| v23（116–117） | 文字包 B 跨 R01/R05 取证（无须重复“网络管理”），单一头衔/冲突/缺证待核；部署地点排除否定与计划；表四按实际分支取证；区域异写提示 | `semantic_network_duty_test.go::TestNetworkDutyEvidenceAcrossSections`、`TestNetworkDutyCannotProveDeployment`；`semantic_asset_review_test.go::TestSemanticR02NeedsReportBody`、`TestSemanticBoundaryNamesAndDeployment`；`asset_scope_test.go::TestAssetScopeCloudCustomer`；`semantic_asset_review_test.go::TestSemanticAssetWireScope`。 | 主体已有。P2：未单测“单一头衔/责任冲突”负例；建议 `TestNetworkDutyConflictingRolesStayPending`。 |
| v22（118–120） | 拓扑图节点类型、实例编号不等于台数、用户位置/邻近不能证明部署；连线类型与旧端点对兼容；归一化框/触点 0–1000；仅声明直线并提供触点时检查空白；图内事实逐项核验 | `topology_scene_test.go::TestSceneGraphTypes`、`TestSceneEdgeIdentity`、`TestSceneAuditDisposition`、`TestSceneRejectsBlankStraightLine`；`topology_graph_test.go::TestTopologyConnectionKinds`、`TestTopologyTypedEvidence`；`topology_links_test.go::TestTopologyLinkEvidence`；`topology_placement_alias_test.go::TestTopologyPlacementAliases`；`deepseek_audit_metadata_test.go::TestVisionAuditSeparatesReportedAndVerified`。 | 主体已有。P2：框/触点坐标越界或非归一化数据无直接拒绝测试（`TestSceneEdgeIdentity`、`TestSceneRejectsBlankStraightLine` 仅用合法点）；建议 `TestTopologyDiagramPointBoundsAndNormalization`。 |
| 解析协议 v3（109） | 忽略 DOCX 当前修订已删除的行和单元格，并同步用于取证、图像、定位 | 同 §1①；`TestDOCXDeletedTableContent` 同时核对正文、网格、图片段号和预览书签；`TestAuditWordTracksVisibleContent` 覆盖 `w:del`/`w:delText`。 | 已有，无 P0/P1；P2 残余同 §1①。 |

### 2.1 同节未编号条款（简表）

| 条款与 README 位置 | HEAD 覆盖现状 | 缺口判断 |
|---|---|---|
| 报告投运日按实际字段/事件取证，建设、计划、定级日期分开，跨材料仍凭同对象双边证据（`README.md:113`） | `audit_subchecks_test.go::TestCoverageSeparatesTableAndCrossMaterialDates`；`report_date_readings_test.go::TestReportComparableDatesReadCurrentFieldAndNarrative`；`cross_material_repair_test.go::TestDateComparisonUsesSameKnownObjectAndFilledField`；`publication_consistency_test.go::TestOptionalCommissionDateSummary`。 | 无缺口。 |
| 引文不可核实时保留字段级缺口；行业缺证时唯一可定位勾选项导航；同位置同原因待核合一（`README.md:114`） | `evidence_gate_test.go::TestEnforceEvidenceBoundResults`、`TestAttachUnlocatedDefectGaps`；`filing_industry_test.go::TestFilingIndustryUsesOnlyTableOneSelection`；`independent_review_test.go::TestIndependentFieldGapDoesNotFailRule`；`precision_bugfix_test.go::TestDefectSuppressesSameLocationCoveragePending`；`semantic_manual_label_test.go::TestSemanticManualLabelKeepsOriginals`。 | 无缺口。 |
| 拓扑四维独立验收；四项都有声明且至少一项有验证引文时其余可 `unreadable`；逐设备名称/数量分别核对（`README.md:115`） | `independent_review_test.go::TestIndependentTopologyValidation`、`TestIndependentTopologyRejectsInvalidClaims`；`topology_graph_test.go::TestTopologyStructuredClosure`；`comprehensive_topology_test.go::TestComprehensiveTopologyReceipt`。 | 无缺口。 |
| 视觉审计 `vision_element` 只存枚举/序号，不存业务名/坐标/原始回包；语义待核兼容中文展示名；缓存协议升级后旧任务保留历史结果（`README.md:120`） | `topology_scene_test.go::TestSceneAuditDisposition`；`deepseek_audit_metadata_test.go::TestVisionAuditSeparatesReportedAndVerified`、`TestPublicReviewMetadataKeepsOnlySafeAggregates`；`semantic_manual_label_test.go::TestSemanticManualLabelKeepsOriginals`。 | 视觉审计枚举与中文展示名兼容已有；缓存协议升级后旧任务结果保留**无直测**（P2），建议 `TestReviewCacheProtocolUpgradeKeepsPriorTask`。 |
| 全面审核 `comprehensive.items` 的 `topology_visual_nodes` / `topology_visual_containment`：图像证据在首、待核可附原文、部分引文不结清同图其他项（`README.md:121`） | `comprehensive_topology_test.go::TestComprehensiveTopologyInstances`、`TestComprehensiveTopologyRelations`、`TestComprehensiveTopologyReceipt`；`comprehensive_publication_test.go::TestComprehensiveTopologyPublication`；`topology_scene_test.go::TestSceneGraphTypes`。 | 无缺口。 |

## 3. 全面审核 comprehensive 关键条款（README 78–87）

| 条款 | HEAD 覆盖现状（代表测试） | 缺口判断 |
|---|---|---|
| `reviewProfile=comprehensive` / `v1.Comprehensive`、省略不启用、`level` 仅材料等级、宿主缓存键需含 profile/授权/附件（`README.md:80`） | `internal/review/comprehensive_test.go::TestComprehensiveAPI`（默认不启用、未知 400、comprehensive 200）；`internal/review/client_test.go::TestHostSDK`（客户端带 `v1.Comprehensive` 往返）；`internal/review/resume_test.go::TestAuditResumeBoundary`（异 profile 409）；`TestResumeIdentity`（附件/授权/模型档案进入 scope）。 | 无缺口；宿主自己的缓存键不在本仓可测范围。 |
| 先本地/语义/授权视觉保留正式缺陷，再至多 4 窗跨章、共享预算、15 秒、3500 字/窗、10 组关系、首轮优先、找不到原句保留限制；二次语义只作线索、不得撤销确定性缺陷（`README.md:82–83`） | `TestComprehensiveAPI`（离线仍发布硬缺陷、0 调用）；`TestComprehensiveSinglePublication`、`TestComprehensiveDataPublication`；`TestComprehensiveRelations`、`TestRelationProgressIncludesMissingPairs`（10 组）、`TestRelationCausalContext`（窗长）、`TestRelationCitationFirstPassBudget`、`TestRelationResumeRequestBudget`、`TestRelationCitationGate`、`TestComprehensiveNoPhantomVisionGap`。 | **P0**：不得撤销确定性缺陷无直测（§1④）。P2：首轮待核优先、15 秒上限无直测。 |
| 顶层 `comprehensive` 与 `coverage.comprehensive` 同一终审、`published`、`relationTotal/Checked/Pending`、未执行不计通过（`README.md:84`）；`reviewed/unresolved`、`secondaryCalls` 计入总 `calls`、`status/limitations`（`README.md:85`） | `TestComprehensiveAPI`、`TestHostSDK`（两处 comprehensive 一致、published）；`TestRelationProgressIncludesMissingPairs`、`TestRelationResumeDeferredBeforeRepeat`（未执行窗不计通过）；`TestComprehensivePublication`（reviewed/status/limitations）；`TestScopeReviewKinds`（unresolved）。`TestEmbeddedLocalReviewScope` 只断言 `secondaryCalls==0`。 | 主体已有。P2：没有 `secondaryCalls>0` 且已计入总 `calls` 的断言；建议 `TestComprehensiveSecondaryCallsIncludedInTotalCalls`。 |
| `reviewKind` 三分；`citationPreview` 至多四个定位入口，完整 `evidence/reviewLocations` 保留；仅 `coverage.conclusions` 生成可裁决卡，items 只补依据不重复造问题；模型不可用已授权 503（`README.md:86–87`） | `TestScopeReviewKinds`；`conclusion_cards_test.go::TestConclusionCardsLimitCombinedCitations`、`TestConclusionCardsRetainSourcesOutsidePreview`；`TestComprehensivePublication`、`TestComprehensiveSinglePublication`；`internal/review/http_test.go::TestAuditBoundary`（授权但无模型 503）；`TestRunSuiteAuditsPublishedDateFinding`（只评 published 结论）。 | 无缺口。 |

## 4. 缺口优先级清单（建议补测）

| 优先级 | 缺口 | 建议测试名（落点） |
|---|---|---|
| **P0** | comprehensive 二次语义/跨章 `checked` 线索不得撤销已有确定性缺陷（`README.md:83`） | `TestComprehensiveSecondaryReviewCannotRevokeDeterministicDefect`（`internal/filingaudit`） |
| **P1（本轮已补）** | HEAD 缺 HTTP 层跨实例“占用中返回 409”；只在存储层/单实例 HTTP 覆盖。Redis 与磁盘共享目录两条 HTTP 路径已分别由 §6/§7 的测试补齐 | `TestResumeSharedDirKeyAcrossInstancesHTTP409`（`internal/review`）与 `TestRedisResumeKeyAcrossInstancesHTTP409` |
| P2 | 关系回包 BOM / 裸引号 / 重试提示未直测 | `TestRelationReplyCleansBOMAndRawQuotes`（`internal/filingaudit`） |
| P2 | 材料未唯一配对时 `materialNotice` 无直测 | `TestComprehensiveMaterialNoticeForUnpairedMaterials`（`internal/filingaudit`） |
| P2 | 保护等级四标题仅单测 `buildAuditConclusions`，未从 D 包格式无效走到四张卡 | `TestProtectionLevelInvalidBundleCreatesFourTitledGaps`（`internal/filingaudit`） |
| P2 | 跨章首轮待核优先、15 秒上限无直测 | `TestRelationWindowsPrioritizeFirstRoundPending`、`TestRelationStageFifteenSecondDeadline`（`internal/filingaudit`） |
| P2 | `secondaryCalls` 正数与总 `calls` 的汇总无直测 | `TestComprehensiveSecondaryCallsIncludedInTotalCalls`（`internal/filingaudit`） |
| P2 | 拓扑框/触点归一化越界无直测 | `TestTopologyDiagramPointBoundsAndNormalization`（`internal/filingaudit`） |
| P2 | 质量“同引文、不同意见/标题”不合并负例未单测 | `TestQualitySameQuoteDifferentOpinionNotMerged`（`internal/filingaudit`） |
| P2 | v23 单一头衔/责任冲突负例未单测 | `TestNetworkDutyConflictingRolesStayPending`（`internal/filingaudit`） |
| P2 | DOCX 常驻表格单元格内的行内 `w:del` 未单测 | `TestDOCXDeletedRunInsideKeptTableCell`（`internal/wordtext`） |
| P2 | 审核缓存协议升级后旧任务历史结果保留无直测 | `TestReviewCacheProtocolUpgradeKeepsPriorTask`（`internal/review`） |

## 5. `scripts/benchmark` 与 `workdir` 的实际覆盖

- `scripts/benchmark/build_suite.py`：只生成 5 组合成材料与 `expected.json` 标签（`negative_patches` 含案 2 等级下限/数据分级、案 3 R05 主管人员姓名不一致与个人计数空、案 4 填表日期早于定级日期与月增长量空、案 5 局域网/互联网矛盾与错字；案 1 正样本）。没有测试调用或断言这个生成器；`scripts/benchmark/test_docx_patcher.py::DocxPatcherTest` 只覆盖 DOCX 坐标补丁。这里没有 v22–v31 的回执结构、删除修订、四标题、comprehensive 或 resume 断言，不能算协议覆盖。
- `scripts/benchmark/run_eval_test.go`：8 个测试（`TestScoreCaseRequiresDistinctPublishedFindings`、`TestSummarizeSeparatesUntestedAndPositiveErrors`、`TestScoreCaseMaximumCountsAllDefects`、`TestRunSuiteAuditsPublishedDateFinding`、`TestScoreWithModelOutcome`、`TestVerifiedGeneratedRejectsWrongDigest`、`TestTextOnlyConfigSeparateCredentialAndDisableVision`、`TestTextQualityScoreUsesSpecificOriginalQuote`）验证评分/召回/模型阶段/配置/文字质量引文，不验证 v22–v31 协议；`TestRunSuiteAuditsPublishedDateFinding` 只走离线本地日期缺陷，`TestScoreCaseRequiresDistinctPublishedFindings` 仅间接反映“只评 published 结论”。
- `scripts/benchmark/workdir`：被 `scripts/benchmark/workdir/.gitignore` 的 `*` 忽略，不入库、不在 CI 运行；只有本地快照（`20261214-1238` 的五案回归/保留待核/调用计量，`20261216-baseline` 的 offline/model 快照）。它们是没有断言的基线记录，`docs/evaluation-baseline-20261216.md` 也说明仅作起点，不能替代测试覆盖。

## 6. 相对审计基线的新增（审计时未提交，未计入 HEAD 基线）

相对审计基线 `3bafb9b`，本轮同时新增以下实现与测试（审计时未提交，不计入既有覆盖）：

- 新增 `internal/review/resume_redis_test.go`：`TestRedisResumeStoreExclusiveScopeEncryptedTTL`、`TestRedisResumeStoreClaimTTLAndCorruptSnapshot`、`TestRedisResumeKeyAcrossInstancesHTTP409`（第一个 store 占用时第二个 HTTP handler 返回 409，补上 Redis 跨实例端到端路径）。
- 新增 `internal/review/concurrency_test.go`（`TestReviewConcurrencyFromEnv`、`TestReviewMaxConcurrencyAdmission`、`TestReviewInvalidConcurrencyFailsStartup`）与 `internal/localwork/heavy_test.go::TestHeavySemaphoreBoundsAndHonorsCancellation`；并修改 `go.mod`/`go.sum`、`internal/review/http.go`、`resume.go`、`resume_handler.go`、wordtext 转换/渲染及 reportextract 代码。
- 这些改动合入后，§1⑤b 的 Redis HTTP 409 可从 P1 降为已有；磁盘共享目录的 HTTP 占用 409 也已由 §7 补齐。除此之外，本文件在审计阶段只读核查，未修改其他文件。

## 7. 本轮补测与修复（2026-12-17）

- **P0 comprehensive 不撤销确定性缺陷**：新增 `internal/filingaudit/protocol_core_regression_test.go::TestProtocolCoreComprehensiveDoesNotRevokeDefect`；跨章 `checked` 补证与新增 `pending` 线索后，原有 `defect` 的结论、原因与证据均保留。
- **P1 resumeKey 共享目录 HTTP 跨实例占用 409**：新增 `internal/review/resume_shared_http_test.go::TestResumeSharedDirKeyAcrossInstancesHTTP409`；与 Redis 版 `TestRedisResumeKeyAcrossInstancesHTTP409` 一起覆盖两种跨实例 ResumeStore 的 HTTP 端到端冲突。
- **P2 常驻表格单元格行内 w:del**：新增 `internal/wordtext/protocol_core_revision_test.go::TestProtocolCoreDocxDelRevisionFiltering`；测试暴露出定位副本仍保留行内删除修订，已修复 `anchorParagraphs` 增加 `visibleWordPreviewRuns`，在正文/图片/定位副本统一过滤 `w:del`、`w:delText`、`w:moveFrom`，并断言当前值书签仍存在。
- **其余核心直测**：同文件补充 `TestProtocolCoreR05AnyNameMatchAndAllDifferent`（06/08/10 命中/全不同差异）、`TestProtocolCoreProtectionLevelFourIndependentTitles`（四独立标题）、`TestProtocolCoreQualitySameOpinionMerge`（同意见合并/不同错词不合并）。
- 仍未补测的 P2 见 §4（关系 BOM/裸引号、materialNotice 配对歧义、15 秒上限等）；`scripts/benchmark` 仍非 v22–v31 协议测试套件。


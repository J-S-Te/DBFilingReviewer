# DBFilingReviewer · 材料审核服务

服务从表单、报告和图像中提取证据，核对材料之间的差异，返回可定位到原文的结论。仓库提供 Go 服务、HTTP 接口、Go 客户端和离线评测工具。服务独立运行，无需读取平台数据库。

业务平台负责前端页面、原件预览和人工复核。平台后端鉴权后读取同一版案件附件，调用审核 API 并保存结果。浏览器只与平台交互。

## 启动和验证

使用 Go 1.26。纯 DOCX 文本审核无需启动数据库。旧 DOC 转换、PDF 和图像处理按材料需要在服务机准备 LibreOffice Writer、Poppler、Tesseract 和中英文语言包。图像脱敏无法完成时保留核验缺口，不能依此确认通过。

```sh
export REVIEW_SERVICE_TOKEN="$(openssl rand -hex 32)"
go run ./cmd/reviewer
```

服务默认只监听 `127.0.0.1:18446`。同一终端生成的临时凭据仅适合本机开发。正式部署由密钥管理系统为宿主和审核服务注入同一高熵随机密钥，至少 32 个字符。需要跨主机时通过限定来源的 TLS 入口访问，并限制来源。不要在浏览器、日志或仓库中保存服务密钥。

| 设置 | 行为 |
| --- | --- |
| `REVIEW_ADDR` | 服务监听地址 |
| `REVIEW_CACHE_DIR` | 服务独占的私有目录，启用 DOC 转换缓存和加密续审检查点，分别按 30 天和 24 小时清理。文件锁 flock、临时文件加同目录 os.Rename 原子替换，可供多实例挂载共享卷。默认只在内存中短期续审 |
| `REVIEW_MAX_CONCURRENCY` | HTTP 审核请求准入上限，默认 4、范围 1–16，非法值启动失败；满载返回 429 和 Retry-After。LibreOffice 转换、Poppler 与 Tesseract 另有独立的 3 个本机重型子进程槽位，纯 DOCX 文本审核不等待这些槽位 |
| `REVIEW_REDIS_URL` | 可选 Redis URL（`redis://` 或 `rediss://`）；设置后自动启用 AES-256-GCM 加密、`SET NX` 占用锁、异版 409 和 TTL 的分布式 ResumeStore。未设置时不连接任何外部服务，保持内存或共享目录模式 |
| `REVIEW_RULES_DICT_PATH` | 可选外部规则词典 YAML；在内置词典上覆盖同义词、异写词、技术缩写错字、模板说明前缀与业务阈值。YAML/字段/阈值非法时启动失败；词典 SHA-256 摘要进入规则/模型配置指纹和同版续审范围 |
| `REVIEW_MODEL_CONFIG` | 部署端 JSON 文件路径。不设置时仅运行本地规则 |
| `REVIEW_TEXT_API_KEY`、`REVIEW_VISION_API_KEY` | 新配置中两个独立通道各自的 Bearer 凭据，即使使用相同网关也要分别注入 |

`GET /readyz` 检查进程可响应，不探测付费模型。缺少服务密钥或显式模型配置无效时启动失败。每个实例的 HTTP 审核请求准入上限由 `REVIEW_MAX_CONCURRENCY` 控制：默认 4、范围 1–16，超限返回 429 和 Retry-After。重型外部子进程（LibreOffice 转换、Poppler、Tesseract）另用独立于 HTTP 准入的 3 个本机槽位；纯 DOCX 文本审核不等待重型槽位。上传总量上限 80 MiB，每份非 ZIP 文档不超过 20 MiB，每批最多 32 件，受压缩包成员和解压预算额外约束。

### 规则词典

默认词典内嵌在 [policy/default_rules_dict.yaml](internal/filingaudit/policy/default_rules_dict.yaml)，无需外部文件即可启动。它包含拓扑设备同义组（如 WAF / Web应用防护 / 漏洞防护、堡垒机 / 运维堡垒机）、区域与术语异写组（如 公众服务区 / 公共服务区）、常见技术缩写错字（如 laaS → IaaS）、模板填表说明过滤前缀，以及发布卡片引用上限、文本预筛阈值和引文回查阈值。加载时预编译忽略大小写、全半角、空白与兼容符号的 `aliasToCanonical` 反查索引，运行期查询不扫描列表，也不需为新行业设备名改 Go 代码。

设置 `REVIEW_RULES_DICT_PATH` 时在默认词典上叠加外部 YAML：未给字段继承内置值；同义词、异写组按规范名替换或追加；技术错字映射与模板说明前缀追加（同名覆盖）；阈值逐项覆盖。`thresholds.max_citations_per_card` 允许 `1–20`，`text_prefilter_threshold` 与 `citation_lookup_threshold` 允许 `(0, 1]`。非法 YAML、未知字段、空别名或越界阈值会直接阻止启动。词典内容的 SHA-256 摘要进入 `RuleProfile()`、模型 `Profile()` 与 `resumeScope`，修改词典后同一 `resumeKey` 不会误用旧回执。

## 宿主调用

`POST /v1/audits` 使用 `Authorization: Bearer` 和 multipart/form-data。manifest 是一个 JSON 字符串，每份文件的表单字段名必须与清单里的唯一附件 ID 完全一致。文件名保留原扩展名。以下命令在包含两份合成材料的目录中执行，默认不会调用外部模型。

```sh
curl --fail-with-body http://127.0.0.1:18446/v1/audits \
  -H "Authorization: Bearer $REVIEW_SERVICE_TOKEN" \
  --form-string 'manifest={"level":2,"attachments":[{"id":"form","kind":"filing_form"},{"id":"report","kind":"classification_report"}]}' \
  -F 'form=@form.docx' -F 'report=@report.docx'
```

- `level` 取材料中填写的分级值（1 至 5），未知时传 0。附件类别有 `filing_form`、`classification_report`、`filing_document`、`filing_package`、`expert_opinion` 和 `authorization_letter`。仅 filing_package 接收 ZIP。
- `unit` 可提供 Name、Code、District、directoryUnbound 和 directoryAuthorityFingerprint。未绑定名录时省略或设置 directoryUnbound 为 true。可选 `directory` 以单位的 `Code` 为键，只传宿主授权范围内的 Name、District、Affiliation、SuperiorDepartment、ApprovedObjects 和 HistoryComplete。历史台账不全时不要标记完整。
- `previous` 可传同一任务上次返回的 `coverage.conclusions` 数组。服务核对历史问题是否有通过依据，结果在 `coverage.conclusionDiff` 和 `coverage.fixedConclusions`。清单最大 256 KiB。
- 宿主核实并记录外发授权后才可传 `authorizeText: true`。图像另须 `authorizeImages: true`，只授权图像会被拒绝。请勿让客户端自由选择服务端点、凭据或授权。
- [PDF 主审接入说明](docs/pdf-review.md) 列出整份原件、OCR、文本和视觉授权。解析器默认开启，需后端配置 `DBFP_ENDPOINT`、`DBFP_TOKEN`；未配置会启动失败，显式 `DBFP_ENABLED=false` 可关闭。平台确认 `pdfEnabled` 且取得办件许可后，正式主审传 `authorizePDF: true`，扫描识别另传 `authorizeOCR: true`。请展示 `coverage.pdfParses` 的逐件状态和 `coverage.gaps`，特别是需要重交的文件。
- 回包包含 checks、issues、coverage、mode、calls、promptTokens 和 completionTokens。以 `coverage.conclusions` 作为问题卡片集合，不要重复拼接 checks、issues。mode 为 local、model 或 partial，代表执行路径。业务判断须看 coverage.status、gaps、quality 和具体结论，不能用 HTTP 200 或 mode=model 判定通过。未报告的 token 不能用于推算实际费用。
- 跨材料差异分别核对双方引文和对象身份。缺一侧时保留已定位原文，名称相似但归属未确认时只提示核对。同一数据项的分级差异按原件位置合并，未具名的勾选地点按表独立提示。
- 错误包括 400 参数或材料不合要求、401 服务鉴权失败、429 并发满、503 请求的模型通道不可用、504 执行中止。单件无法解析、模型回执部分缺失时也可能返回带缺口的快照。
- 普通 JSON 请求处理时限 10 分钟，流式模型阶段按附件数和请求期限计算，最长 30 分钟。宿主负责预审排队、审核批次、同版幂等、取消、授权留痕、结果加密和复核持久化。请求重发可能产生重复调用，建议宿主使用材料摘要、名录、规则、模型配置和授权状态联合区分批次。服务不回写原平台。

### 只读取证协议

`POST /v1/extractions` 仅接受平台服务令牌，复用审核服务凭据、版本门禁和共享处理槽。
它是独立于 `prepare`、`audits` 的只读入口：不调用模型，不创建审核快照、预审批次、续审回执或正式记录，不改变既有接口行为。
multipart 只允许一个 `request` JSON 文本字段和一个 `original` DOCX 文件段；`request` 最多 16 KiB，原件最多 20 MiB，整个表单最多 21 MiB。
首批 `contractVersion=extraction.v1`、`formatScope=docx_2025`，`materialKind` 为 `filing_form` 或 `classification_report`。
可选 `objectHints` 是调用方不透明线索，只在唯一对象名称完全匹配时回显 `objectHintRef`，不产生平台稳定标识。
服务只读取 DOCX 可见正文、表格、勾选和标题，支持单位名称、对象名称、业务描述、服务对象、采用技术及表六可定位数据项；逐项返回原始值、保守规范化候选、读取状态、位置精度和未完成原因。
首批仅声明单个对象、带清晰表题/栏名或显式 R03 标题的文档；多对象并排、无标题、旧 DOC、PDF、扫描件和无法唯一归属的表格不猜测。
复杂容量、占位内容、未选项或缺少可靠结构时不生成候选；空栏、有问题或损坏文档分别以 `unsupported`、`ambiguous`、`failed`、`partial` 结构化返回。
HTTP 200 只表示协议请求已处理，不能解释为材料合格；调用方应检查文档级和逐项状态。完整字段、限制和响应定义见 [HTTP 契约](api/v1/openapi.yaml)。

### 平台集成与独立发布

[私有部署说明](deploy/README.md) 涵盖持久化目录、凭据和切换顺序。服务不读平台业务库。平台先用带凭据的 `GET /v1/profile` 锁定版本和启用能力，按案件单独授予文本及图片许可。

- 上传后可用 `POST /v1/prepare` 预读原件，失败不阻塞主审。历史对象取证走 `POST /v1/directory-history`。
- `POST /v1/audits` 加 `Accept: application/x-ndjson` 时逐条返回进度、初审和调用信息。唯一的末条 `result` 才能发布。中断或 `error` 不能算通过。只有明确配置 `REVIEW_AUDIT_CALL_CONTENT=true` 才附带脱敏调用正文。已有脱敏记录可由 `POST /v1/trace-restore` 复原旧版调用摘要。
- 同案同版用 `resumeKey` 续审，强制重跑换键。用 `prior` 文件段提交上次回执，最多 32 MiB。单图补审还须提交原批次精确缺口 `visualRecheck`、对应原件及双重授权。旧客户端仍可使用普通 JSON。
- 平台只读回执类型、历史定位与复核助手由本仓库生成。在仓库根执行 `go run ./scripts/hostcontract > "$OUTPUT_DIR/view_gen.go"`（`OUTPUT_DIR` 指向专用临时目录），检查生成成功后与平台 `internal/filingcontract/view_gen.go` 比对。平台构建不依赖审核仓库源码。审核服务与平台独立发版时应先上线兼容旧客户端的审核服务。

### 接入独立服务

[HTTP 契约](api/v1/openapi.yaml) 和 [Go 类型](api/v1/contract.go) 描述同一版协议。宿主只需调用 [客户端](client/client.go)，无需导入审核引擎或读取模型配置。服务不读取宿主的文件路径，原件由宿主检查权限后流式上传。服务返回附件 ID 和原件定位信息，宿主负责校验每次预览和下载的案件访问权限。

同级目录开发时，宿主可用 Go workspace 同时加载这两个模块，也可在宿主 go.mod 中按实际相对目录引用。下面的示例假设两个仓库位于同一目录下。

```go
require dbfilingreviewer v0.0.0
replace dbfilingreviewer => ../DBFilingReviewer
```

跨仓构建时可让宿主的构建环境提供固定版本的模块目录，或直接按 HTTP 协议调用。仅运行已编译的服务时两个仓库不必位于同一台主机。两端共用审核服务凭据，模型密钥只保存在审核服务端。客户端只允许回环 HTTP 和 HTTPS，禁止重定向，审核请求不会自动重试。若出现 429，可通过 `errors.As` 取出 `*client.HTTPError` 的 Status 和 RetryAfter，结合队列和幂等策略处理。

[可执行示例](examples/host/main.go) 默认不外发材料。启动服务后，另一个终端通过密钥管理工具注入相同的 REVIEW_SERVICE_TOKEN，进入本仓库运行下面的命令。输出为完整审核快照，应在有权查看原文的环境使用。

```sh
export REVIEW_URL=http://127.0.0.1:18446
go run ./examples/host -level 2 form.doc report.docx
```

宿主创建 `client.New` 后可复用客户端，使用 `Ready(ctx)` 检查就绪，再调用 `Audit(ctx, req)`。每次请求的 `v1.Attachment.Body` 由宿主打开和关闭，文件名只传基本名称。示例使用固定的合成附件标识，实际对接须换成当前案件的真实附件 ID。结果的 `RawJSON` 用于宿主存档和版本比对，类型化字段供后端查询。对下一版设置 `req.Previous = snapshot.Previous()` 可保留完整的比对依据。宿主需自行区分案件及材料版本，不得跨案件复用。

### 全面审核

在 manifest 中增加 `"reviewProfile":"comprehensive"`，Go 客户端使用 `v1.Comprehensive`。省略时沿用原审核流程，不发起跨章复核。`level` 只表示材料中填写的分级值。宿主生成同版缓存键时还要纳入 reviewProfile、附件身份和外发授权，以免把普通审核快照当作全面审核结果。

- 先运行本地规则、语义及授权的视觉核验，保留正式缺陷。个人信息处理事实、跨材料声明冲突和分级依据分开核对。按同一对象对照数据表和报告 R04 的类别、级别与主存储地点。拓扑核对区分设备名称、实例编号、数量、分区和连接关系。
- 已授权文本且服务已配置模型时，才追加最多 4 窗跨章核验，共享单案调用与用量上限，阶段最长 15 秒。每窗正文最多 3500 字，每个对象计划检查 10 组业务、数据、安全职责、服务影响和分级关系，优先检查首轮仍存疑的章节。找不到两侧连续原句时保留限制说明。二次语义核对只提供线索，不得撤销确定性缺陷。
- 顶层 `comprehensive` 和 `coverage.comprehensive` 表示同一次终审。published 表示明细已参与发布。跨章计划数、已核对和存疑数分别取 relationTotal、relationChecked、relationPending，未执行部分不计入通过。
- `comprehensive.items` 提供逐项定位。reviewed 和 unresolved 分别为明细条数和待核明细数，不能与正式问题数相加。secondaryCalls 已包含在总 calls 中。未配对、授权不足、预算耗尽或回执未验证时，查看 `comprehensive.status` 和 `limitations`。complete 表示该流程执行完成，仍应检查结论，不代表材料合格。
- `reviewKind` 区分材料待核、外部待查与技术未完成。优先使用 `citationPreview` 的原件证据和待核位置展示至多四个定位入口，完整出处保存在结论的 `evidence` 与 `reviewLocations` 中。
- 仅以 `coverage.conclusions` 生成可裁决卡片。`comprehensive.items` 仅补充核验依据，避免重复生成补正问题。模型不可用时，已授权的请求可能返回 503，不要擅自更改授权或改按本地结论放行。

### 证据和待核的判读

- 回执协议 v31 在 `coverage.comprehensive.materialNotice` 说明缺件或配对歧义，按原件范围保留对应的材料待核项。仅有表单时报告文字复核为 `skipped`。有报告但关闭文字审核时为 `disabled`，须明确展示未启用。两种状态均不代表报告审核通过。使用 `coverage.resumeEligible` 判断同版技术补审，旧批次可缺省。本次镜像开启文字质量审核，启动和健康探针仍不发起推理。
- 语义响应格式异常时，系统会标明受影响的检查点，并为可恢复的错误保留续审资格。平台达到自动补审上限后，仍可继续未完成的审核。业务信息和系统服务各自区分影响对象与影响程度，共四个检查点。已有明确位置时不再生成笼统的重复提示。
- 跨章复核回包先经统一 JSON 清洗（BOM、代码围栏、裸引号），解析失败时记录 invalid 与脱敏失败分类，并把该窗口全部关系登记为同轮可补审一次；重试提示明确只返回 reviews 数组的 JSON 对象。
- 报告 R04 的数据清单支持系统名前缀。数据名可以包含“生产计划”，分级声明可以只写括号前的主类名。主存储位置缺证时，同一原因的待核项合并展示并保留原件位置。
- [审核问题台账](docs/review-issue-ledger-20261216.md)按对象、检查点、原因和证据归并待核结论。只有覆盖缺口中存在对应的技术问题时，待核才会标为 `technical`。
- 相同意见和引文的文字质量问题在 `mergeQualityFindings` 汇总时合并，保留所有位置。不同错词分别展示。发布时由 `presentReviewReason` 去除内部模型提示前缀。
- 回执协议 v30 统一基础审核和跨章复核的引文定位。排版差异只在指定来源唯一命中时恢复原句，保留数字、否定词和勾选状态。跨章首轮优先，剩余预算内仅对未定位的关系补审一次，沿用每轮四次请求和十五秒上限。未取得有效引文仍记录具体原因并允许续审，已验收的业务存疑单独保留。
- 回执协议 v29 区分人员接入、设备边界和系统间数据库互联。同一报告 R03 只说明互联时，可从完整窗口中回查 R02 其他段的访问路径，与 R10 服务人群并列展示。仅写“用户”不能证明所有人都可直接登录，角色未对齐时保留待核。
- 回执协议 v28 对同一表二互联选项和同一报告的多处直接连接引文保留具名对端。名称无法对应时标记材料待核。计划、离线、无定位或跨报告的片段不能补成已完成的核验。
- 跨章复核在同一对象和完整窗口内补证。R03 只说明数据库互联时，由同一报告 R10 的唯一服务人群陈述补充 R02 边界，入口归属仍待核。业务信息仅在清单和后果原句都可定位时展示名称差异，名称差异本身不判缺陷。
- 同源互联和存储摘要仅在主卡唯一时归并。重审须验证两批的原文及范围，保留人工意见、独立疑点和缺失回执。
- 回执协议 v27 将有双侧定位的互联分歧保留为一项待核，避免同一事实又被标为通过。可比较的候选材料不一定能相互补证。表六的责任分工与表二的服务对象需要核实身份、责任单位和时点，才可作为报告的补充依据。
- R02 明确审核范围、R03 明确服务人群，但未说明入口时，按已取证的口径差异发待核卡。同一报告 R10 有唯一使用者原句时附上第三处定位。跨章引文失效、窗口截断或缺回执仍记录未完成。历史名称提醒仅在本批保留同源实值差异时合并。
- 拓扑分区核验同时比较网络名与括号中的平台或架构。按分区简称确认成员时，要求同句明确归属和匹配的实例编号。同类设备的不同叫法无法单独证明设备实例相同。

- 回执协议 v26 按两侧材料、位置、格位和引文核对同一事实。同项有待核或缺陷时不再同时显示通过。仅由同一名称差异引起的归属提醒并入实值卡，其他材料和独立问题分开保留。未声明投运日期的可读报告单独判断日期适用性。
- 跨章的客体与后果可取自同段独立原句。错引损害程度时，只有同窗同分项四项依据通过验收才允许补入后果，保留人工复核。拓扑图设备名称归并后保留原图回执，归属核对区分网络限定词、服务器编号和用途。

- 仅在同一对象内核对主管人员姓名。报告 R05 中的负责人或主管人与表一第 06、08、10 栏任一已填姓名一致即可通过，并保留两处原文位置。姓名均明确但无一匹配时提示差异，文字不清或归属有歧义时保留待核。其他表格中的联系人不能替代这三栏。判定条件见[审核策略](docs/audit-policy-20261216.md)。

- 回执协议 v24 的文字质量意见按原件位置去重后完整保留。未完成的范围见 `coverage.quality.unfinishedRanges`。超长单句交由人工核对，可补审的技术中断标记 `retryable`。跨章按对象和窗口复用已验收的证据，章节缺失仍标记为部分完成。解析协议 v3 忽略 DOCX 当前修订已删除的行和单元格，同步适用于取证、图像及定位。
- 独立服务需要续审时，由宿主为每案每版生成高熵随机 `manifest.resumeKey`，使用 32 至 128 个 URL 安全字符。同版且同原件、授权、名录和模型档案时复用已完成的核验。省略该字段保留独立审核行为，`previous` 仍仅用于比较。占用或同键异版返回 409，满载返回 429。默认内存存储最多 8 案、每案 256 条且不超过 4 MiB，空闲 10 分钟后过期；`REVIEW_CACHE_DIR` 使用 AES-256-GCM 加密检查点、flock 文件锁与同目录 `os.Rename` 原子替换，挂载同一私有共享卷的实例可在 24 小时 TTL 内跨重启/跨实例续审；设置 `REVIEW_REDIS_URL` 后改用 Redis `SET NX` 占用锁（进程崩溃后 1 小时租约自动释放）、异版 409 与 24 小时 TTL 的加密快照，支持无状态水平扩展。未配置持久化存储时重启、切换实例、超限或到期后可能重新请求并计费。客户端不会自动重发。
- 官方目录查询在 5 秒总期限内对瞬态故障最多重试一次。查看 `catalogFailures` 可区分网络、鉴权、限流、服务和回包问题。未发出推理的目录故障不计入推理次数或 token，仍保留未审范围。

- 报告的投运日按实际投运字段或明确的投运事件取证。建设日期、计划日期和分级日期各自核对。报告中的日期提取成功后，跨材料核对仍由同一对象的双边证据决定。
- 模型返回了检查项但引文无法核实，保留字段级缺口。表一行业归属缺证时，唯一可定位的勾选项用于导航。同一位置、同一原因的本地与语义待核合成一张卡，勾选事实不能证明行业归属。
- 拓扑图的分区、边界、部署、连线分别验收。完整报告四个维度且至少一项有可验证引文时，其余维度可以明确填不可读。调用回执有效仍可能有待核项。逐设备名称和数量须分别核对，按图像及设备范围结清。
- 回执协议 v23 下，文字包 B 连续摘取同一对象 R01 的分级职责、主管部门和运维分工，联读 R05 的日常职责。证据相互印证时无需重复写出“网络管理”。单一头衔、责任冲突或缺证仍待核。部署地点单独回查 R02 实填分句，排除否定和计划部署。待核描述用一句话指出位置和差异，原文证据单独保留。历史结果不回写，重新预审按新协议取证。
- 文字包 B 按表四实际适用的分支取证。仅有图题、云角色或不相关的引文时保留待核。同一报告的区域名称出现“公众服务区”和“公共服务区”异写时提示核对两处原文。
- 拓扑回执 v22 区分设备、应用、平台、数据库、用户、组合框与区域。图内编号仅用于解析实例，不能据此推算台数。用户所在位置、边界设备靠近某区均不能证明部署归属。连线区分箭头、无向、经由、互通及框端点，仍可读取旧版端点对。可选的框和触点坐标按图宽高归一化至 0–1000。仅在模型标明直线并提供触点时检查空白断点，像素本身不能确认连线。
- 同一报告 R02 内的明确部署原句可逐对补证，保留每处依据。经由某设备交换数据不能证明已隔离。互通和归属分别核对，并列访问目标不能互相推导出连线。模型声称冲突仍须检查双方对应的事实。
- 视觉审计 `vision_element` 按字段和原数组序号记录类型及本地处理结果，沿用明细条数和截断标记限制。该记录不保存业务名称、坐标及视觉原始回包。语义待核以检查点编号和可回查原文为准，兼容同一编号下附带中文展示名的待核提示。审核缓存协议升级后，旧任务保留历史结果。
- 全面审核的 `comprehensive.items` 中，`domain=topology` 的 `topology_visual_nodes`、`topology_visual_containment` 分别列示节点和归属。图像证据排在该条明细的首位，其余为对应正文。待核项可以带相关原文供核对。部分引文不会结清整条图示描述，也不会覆盖同图其他待核项。

## 模型接入

复制 `config/filing-audit.example.json` 为不受版本管理的 `config/filing-audit.local.json`，填写实际模型名和基址，设置 REVIEW_MODEL_CONFIG 并注入密钥。示例域名不会提供真实服务。纯文本只需保留 text 并把 include_images 设为 false。新配置不自动把文本密钥发送到视觉服务。

- text 和 vision 可分别选 `openai-compatible` 或 `deepseek`。每个通道都须明确指定 provider、base_url、model。地址为包含所需版本前缀的 HTTPS 基址或完整的 /chat/completions 地址，本机测试可用 HTTP 回环 IP。禁用重定向，禁止 URL 中携带凭据和查询参数。
- 使用非流式 Chat Completions，要求返回单个 choices、message.content 中的 JSON 文本和 finish_reason。视觉端需接受 image_url 的 data URI。兼容模式省略 thinking、reasoning_effort 和专有图像 detail。json_mode、supports_seed、omit_sampling 默认关闭。token_field 支持 max_tokens 和 max_completion_tokens。按实际模型能力设置，供应商不支持时不要强开 JSON 模式或 seed。
- 官方 DeepSeek 示例使用 `DeepSeek-V4.1-Flash` 全名，客户端通过官方模型列表解析唯一 ID。解析失败时保留错误，不自动切换模型。兼容网关按所配置的模型标识调用。
- 历史单通道配置继续使用 `config/filing-audit.deepseek.example.json` 和 DEEPSEEK_API_KEY，可选 DEEPSEEK_BASE_URL、DEEPSEEK_VISION_MODEL。新旧两种配置不可混用。原有 deepseek 阶段标识保留，避免破坏历史证据和界面契约。
- 协议扩展位置为 `internal/filingaudit/model_endpoint.go` 的 modelProtocol 和路由构造函数。其他原生协议尚未实现。新协议须独立验证鉴权、请求格式、响应计量、截断和超时，保留现有的出站授权、像素脱敏、并发和预算、证据校验。

## 维护和回归

[离线回放说明](docs/review-golden-replay-20261216.md)列出了四组脱敏样本及其验收条件。

服务启动及健康探针均不发起模型推理。仅在明确授权外发和计费后，才可单独调用 `reviewer filing-model-smoke` 验证官方 DeepSeek 文本与视觉通道，或调用 `reviewer filing-topology-vision-smoke` 验证合成拓扑图和正文的对应关系。两条命令使用服务模型配置，完成后退出。

```sh
go test -race ./...
go vet ./...
go build ./...
go run ./scripts/benchmark -suite "$SYNTHETIC_SUITE" -as-of 2026-12-14
go run ./scripts/platformsync -platform "$PLATFORM_DIR"
```

正式提示词和规则文本位于 `internal/filingaudit/prompts/`，经 `go:embed` 内嵌进二进制；修改后直接跑审核回归并重新生成平台只读契约。`scripts/platformsync` 核对两仓共享辅助实现：`wordtext`、`creditcode`、`geoarea`、`localwork` 必须归一模块路径后逐字节一致，`privacy`、`filingpolicy`、`reportextract` 只允许 `scripts/platformsync/main.go` 中已登记的已知分叉，新增分叉会失败。`PLATFORM_DIR` 指向 `DBReviewerWeb` 仓库根目录。CI 在公开主系统 main 上执行同一检查。

[评测指南](tests/FILING_AUDIT_EVALUATION.md)介绍了样本准备和评分方法。每个 `case_*` 目录需要两份 DOCX 和 `expected.json`。请保留[生成器](scripts/benchmark/docx_patcher.py)中 `OUTPUT_NAMES` 指定的文件名。上面的 `form.docx` 和 `report.docx` 仅用于接口示例。默认离线评测，不会把未执行的模型项算作已通过。材料、密钥和评测输出留在私有工作目录。批量评测入口只允许显式授权的合成文本出站。

## 构建和发布边界

本仓库的 [CI](.github/workflows/ci.yml) 在 PR 和 main 推送时运行。它执行 Go 静态检查、离线规则和接口测试、竞态测试，构建镜像并核对版本。私有黄金材料、模型计费和服务器凭据不进入公共 CI。

本仓库 main 的推送 CI 成功后，[通知工作流](.github/workflows/notify-platform.yml) 只向 DBReviewerWeb 的 `filing-reviewer-cd.yml` 发送已验证的提交 SHA。PR、失败的 CI 和过期提交不会触发发布。通知成功只表示平台已接收请求，实际发布结果以 DBReviewerWeb 的 Filing reviewer test CD 为准。

即时通知使用本仓库的 Actions 仓库密钥 `PLATFORM_CD_TOKEN`。使用仅选中 J-S-Te/DBReviewerWeb 的细粒度令牌，授予 Actions 读写和默认的 Metadata 只读权限。令牌缺失或失效时，通知作业会报错。平台仍在主平台发布成功后及每半小时检查两仓最新主线，补查不依赖此令牌。

只有主平台已经发布后，DBReviewerWeb 才按审核仓通过 CI 的最新提交构建审核镜像，使用平台实际调用端验证合成文档，再按镜像摘要更新审核实例。阿里云 ACR 登录、镜像推送、服务器部署及相关凭据均由 DBReviewerWeb 管理。发布顺序、开关和回退说明见平台的 `docs/deployment/filing-reviewer.md`。

`GET /version` 返回服务名、API 版本与构建提交。直接运行 Go 时版本为 development。镜像启动时默认在容器内监听 18446，宿主只应映射回环端口。生产调用者可发送 `X-Reviewer-Revision` 锁定请求版本。版本不一致时服务在读取材料前返回 409，宿主应重新读取路由及任务状态，避免自动重放产生重复计费。审核响应通过同名头标明实际版本，industryType 用于平台行业回填。

审核响应的 `usage[].Trace` 保留请求标识、摘要、图像数、调用类别、尝试次数和收发时间。并行调用的跨度可以重叠。`returned[].receiptType` 区分视觉提取计数 `vision_extraction`、模型维度声明 `vision_dimension`、本地验收计数 `vision_validation` 和语义 JSON 根对象补齐标记 `json_root_recovery`。计数按字段及状态归并，不能用作问题卡片数。该摘要不含图像、提示词、视觉原始回包或业务引文。历史批次没有这些字段时不推算模型输出。

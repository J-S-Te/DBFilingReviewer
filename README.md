# DBFilingReviewer · 等保备案材料审核

基线为原平台内网 main 的 `ef0c293`。本仓库提供独立的 Go 审核服务和 Vue 3 组件库。宿主后端鉴权、读取一版案件附件并调用服务，浏览器只与宿主交互。新服务无需访问原平台数据库，不创建用户或案件表。

## 启动和验证

使用 Go 1.26、Node 24 和 pnpm 12。纯 DOCX 文本审核无需启动数据库。旧 DOC 转换、PDF 和图像处理按材料需要在服务机准备 LibreOffice Writer、Poppler、Tesseract 和中英文语言包。图像脱敏无法完成时保留核验缺口，不能依此确认通过。

```sh
export REVIEW_SERVICE_TOKEN="$(openssl rand -hex 32)"
go run ./cmd/reviewer
```

服务默认只监听 `127.0.0.1:18446`。同一终端生成的临时凭据仅适合本机开发。正式部署由密钥管理系统为宿主和审核服务注入同一高熵随机密钥，至少 32 个字符。需要跨主机时通过受保护的内网 TLS 入口访问，并限制来源。不要在浏览器、日志或仓库中保存服务密钥。

| 设置 | 行为 |
| --- | --- |
| `REVIEW_ADDR` | 服务监听地址 |
| `REVIEW_CACHE_DIR` | 服务独占的私有目录，启用按摘要加锁的 DOC 转换缓存和 30 天清理。默认不持久化 |
| `REVIEW_MODEL_CONFIG` | 部署端 JSON 文件路径。不设置时仅运行本地规则 |
| `REVIEW_TEXT_API_KEY`、`REVIEW_VISION_API_KEY` | 新配置中两个独立通道各自的 Bearer 凭据，即使使用相同网关也要分别注入 |

`GET /readyz` 检查进程可响应，不探测付费模型。缺少服务密钥或显式模型配置无效时启动失败。服务每个实例同时处理至多两个审核请求，超限返回 429 和 Retry-After。上传总量上限 80 MiB，每份非 ZIP 文档不超过 20 MiB，每批最多 32 件，受压缩包成员和解压预算额外约束。

## 宿主调用

`POST /v1/audits` 使用 `Authorization: Bearer` 和 multipart/form-data。manifest 是一个 JSON 字符串，每份文件的表单字段名必须与清单里的唯一附件 ID 完全一致。文件名保留原扩展名。以下命令在包含两份合成材料的目录中执行，默认不会调用外部模型。

```sh
curl --fail-with-body http://127.0.0.1:18446/v1/audits \
  -H "Authorization: Bearer $REVIEW_SERVICE_TOKEN" \
  --form-string 'manifest={"level":2,"attachments":[{"id":"form","kind":"filing_form"},{"id":"report","kind":"classification_report"}]}' \
  -F 'form=@备案表.docx' -F 'report=@定级报告.docx'
```

- `level` 为备案登记等级 1 至 5，未知时传 0。附件类别有 `filing_form`、`classification_report`、`filing_document`、`filing_package`、`expert_opinion` 和 `authorization_letter`。仅 filing_package 接收 ZIP。
- `unit` 可提供 Name、Code、District、directoryUnbound 和 directoryAuthorityFingerprint。未绑定名录时省略或设置 directoryUnbound 为 true。可选 `directory` 以信用代码为键，只传宿主授权范围内的 Name、District、Affiliation、SuperiorDepartment、ApprovedObjects 和 HistoryComplete。历史台账不全时不要标记完整。
- `previous` 可传同一备案上次返回的 `coverage.conclusions` 数组。服务核对历史问题是否有通过依据，结果在 `coverage.conclusionDiff` 和 `coverage.fixedConclusions`。清单最大 256 KiB。
- 宿主核实并记录外发授权后才可传 `authorizeText: true`。图像另须 `authorizeImages: true`，只授权图像会被拒绝。请勿让客户端自由选择服务端点、凭据或授权。
- 回包包含 checks、issues、coverage、mode、calls、promptTokens 和 completionTokens。以 `coverage.conclusions` 作为问题卡片集合，不要重复拼接 checks、issues。mode 为 local、model 或 partial，代表执行路径。业务判断须看 coverage.status、gaps、quality 和具体结论，不能用 HTTP 200 或 mode=model 判定通过。未报告的 token 不能用于推算实际费用。
- 错误包括 400 参数或材料不合要求、401 服务鉴权失败、429 并发满、503 请求的模型通道不可用、504 执行中止。单件无法解析、模型回执部分缺失时也可能返回带缺口的快照。
- 接口同步执行，处理时限 10 分钟。宿主负责预审排队、审核批次、同版幂等、取消、授权留痕、结果加密和复核持久化。请求重发可能产生重复调用，建议宿主使用材料摘要、名录、规则、模型配置和授权状态联合区分批次。服务不回写原平台。

## 模型接入

复制 `config/filing-audit.example.json` 为不受版本管理的 `config/filing-audit.local.json`，填写实际模型名和基址，设置 REVIEW_MODEL_CONFIG 并注入密钥。示例域名不会提供真实服务。纯文本只需保留 text 并把 include_images 设为 false。新配置不自动把文本密钥发送到视觉服务。

- text 和 vision 可分别选 `openai-compatible` 或 `deepseek`。每个通道都须明确指定 provider、base_url、model。地址为包含所需版本前缀的 HTTPS 基址或完整的 /chat/completions 地址，本机测试可用 HTTP 回环 IP。禁用重定向，禁止 URL 中携带凭据和查询参数。
- 使用非流式 Chat Completions，要求返回单个 choices、message.content 中的 JSON 文本和 finish_reason。视觉端需接受 image_url 的 data URI。兼容模式省略 thinking、reasoning_effort 和专有图像 detail。json_mode、supports_seed、omit_sampling 默认关闭。token_field 支持 max_tokens 和 max_completion_tokens。按实际模型能力设置，供应商不支持时不要强开 JSON 模式或 seed。
- 历史单通道配置继续使用 `config/filing-audit.deepseek.example.json` 和 DEEPSEEK_API_KEY，可选 DEEPSEEK_BASE_URL、DEEPSEEK_VISION_MODEL。新旧两种配置不可混用。原有 deepseek 阶段标识保留，避免破坏历史证据和界面契约。
- 协议扩展位置为 `internal/filingaudit/model_endpoint.go` 的 modelProtocol 和路由构造函数。其他原生协议尚未实现。新协议须独立验证鉴权、请求格式、响应计量、截断和超时，保留现有的出站授权、像素脱敏、并发和预算、证据校验。

## Vue 组件

在 web 目录安装锁定依赖、构建后，可通过宿主本地依赖引入 `@dbfiling/reviewer` 和 `@dbfiling/reviewer/style.css`。Vue 与 Vue Router 由宿主提供。

```vue
<script setup lang="ts">
import { AuditResult, type AuditResponse, type FilingRuleEvidence } from '@dbfiling/reviewer'
import '@dbfiling/reviewer/style.css'
defineProps<{ snapshot: AuditResponse }>()
const emit = defineEmits<{ locate: [ref: FilingRuleEvidence] }>()
</script>
<template>
  <AuditResult :result="snapshot" @locate="emit('locate', $event)" />
</template>
```

`AuditResult` 直接消费宿主转交的结果，无需案件路由。locate 返回完整原件引用，宿主据 attachmentId、Word 或 PDF 锚点定位。开启 reviewable 后监听 review 事件自行保存复核，或使用 actions 插槽。原件下载必须重新校验用户对该案件的访问权。

`FilingReview`、`PrecheckPanel`、`FilingMaterialReview` 和 `FilingReviewDocument` 适用于保留原平台同源接口的宿主。其中完整审阅页需要 Vue Router、原 /api/v1/filings 下的案件、附件、预审、历史对比和人工复核接口。用 app.provide(reviewPermissionKey, 宿主权限判断函数) 提供入口权限。服务端仍须逐项鉴权。部署 Word/PDF 预览时连同构建目录下的异步 JS 和 assets/review-pdf-6.5.438 一并发布到对应静态路径。单独启动审核 API 不提供上述案件接口。

## 维护和回归

```sh
go test -race ./...
go vet ./...
go build ./...
pnpm --dir web install --frozen-lockfile
pnpm --dir web typecheck
pnpm --dir web test
pnpm --dir web build
go run ./scripts/benchmark -suite "$SYNTHETIC_SUITE" -as-of 2026-12-14
```

评测目录的每个 case_* 需要备案表.docx、定级报告.docx、expected.json。默认离线评测，不会把未执行的模型项算作已通过。材料、密钥和评测输出留在私有工作目录。批量评测入口只允许显式授权的合成文本出站。

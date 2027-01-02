# 独立部署材料审核服务

`compose.lan.yaml` 仅管理 DBFilingReviewer。平台继续保管原件、权限、队列、历史与复核结果。两个进程只通过审核接口交互，无须共享平台数据库或附件卷。

## 配置与边界

1. 将 [reviewer.env.example](reviewer.env.example) 复制到仓库外的私有目录，将文件绝对路径赋给当前终端的 `REVIEW_ENV_FILE` 变量，由发布账户独占，权限设为 0600。使用独立的发布环境，避免同名环境变量覆盖配置。密钥由密钥管理系统注入。不要打印解析后的 Compose 配置。
2. 将 `REVIEW_REVISION` 设置为本次审核服务经验证的 40 位小写提交标识。用对应的干净源码构建。平台和服务使用同一个 `REVIEW_SERVICE_TOKEN`，至少 32 个字符，建议使用 32 个随机字节的十六进制编码。平台不需要模型密钥。
3. 在 `REVIEW_CONFIG_DIR` 指定的绝对路径准备 `filing-audit.json`。此目录只放模型配置，挂载为只读，容器用户 65532 必须可遍历目录并读取配置。双通道使用 [模型配置示例](../config/filing-audit.example.json)，填写实际受信端点和模型，分别注入 `REVIEW_TEXT_API_KEY` 和 `REVIEW_VISION_API_KEY`。使用 [旧版配置](../config/filing-audit.deepseek.example.json) 时保留已批准的模型档案，改用 `DEEPSEEK_API_KEY`，按需传入 `DEEPSEEK_BASE_URL`、`DEEPSEEK_VISION_MODEL`。两种配置选其一。此部署方式要求明确提供模型配置和密钥，缺失时会启动失败。
4. `REVIEW_AUDIT_CALL_CONTENT` 默认关闭。仅在允许向平台回传脱敏调用明细、且平台已限制审计记录访问和保留范围时，显式设置为 `true`。模型外发还须由平台按案分别授权文本和图像。
5. Compose 创建专用网络 `filing-review-lan`，只给同机受信平台容器加入该网络，设置 `REVIEW_SERVICE_URL=http://reviewer:18446`。平台为同机 systemd 服务时使用 `http://127.0.0.1:18446`。跨主机通过限定来源的 HTTPS 网关连接，禁止把原始端口发布到公网。
6. `dbfilingreviewer-lan-cache` 是本机持久卷，服务以 65532 用户写入私有子目录。保留文件锁及原子重命名语义，建议底层存储加密。卷中有 30 天未使用后回收的旧 DOC 转换产物，以及加密续审检查点。文件系统只读时服务启动或保存会失败。检查点不替代平台历史入库。
7. `REVIEW_MAX_CONCURRENCY` 为 HTTP 审核准入上限（默认 4、范围 1–16），超限返回 429。LibreOffice、Poppler、Tesseract 另有独立的 3 个重型子进程槽位，不占用该上限。可选 `REVIEW_REDIS_URL`（`redis://`/`rediss://`，含凭据时只放 0600 环境文件）会启用 Redis 分布式续审：`SET NX` 占用锁、异版 409、AES-256-GCM 加密快照及 TTL；配置后优先于本机共享目录。未设置时保持内存/共享卷单机模式，不连接任何外部服务。Redis 不可用会使启动失败，须与审核服务同受信网络。
8. `REVIEW_RULES_DICT_PATH` 可选，指向审核服务可读的规则词典 YAML（如放进只读 `REVIEW_CONFIG_DIR`）；未设置使用内嵌默认词典。外部规则覆盖/追加拓扑设备同义词、区域/术语异写、技术缩写错字、模板说明前缀与关键阈值；非法 YAML、未知字段或越界阈值会阻断启动。词典 SHA-256 摘要进入配置指纹与续审范围，更新词典需保留旧文件和回滚版本。

## 可选的业务审核策略

在审核服务的私有环境文件中配置单行 `FILING_AUDIT_POLICY_JSON`，服务启动时读取。
五组[业务核验](../docs/pdf-review.md#可选业务规则)默认开启，对 Word、PDF 与混合办件统一生效。
未配置策略或旧策略没有指定新开关时，2.1 表内核验、2.2 关联核验、2.3.1 业务数据核验、2.3.2 业务合理性核验和 2.3.3 定级论证核验均会执行。
如需单独关闭，将对应字段 `filingValueChecks`、`filingRelationChecks`、`businessDataChecks`、`businessContextChecks` 或 `impactReasoningChecks` 设为 `false`。
以下示例显式写出默认配置。

```dotenv
FILING_AUDIT_POLICY_JSON={"version":"2027-01-02.5","responsibilityNameMatchRequired":true,"filingValueChecks":true,"filingRelationChecks":true,"businessDataChecks":true,"businessContextChecks":true,"impactReasoningChecks":true}
```

已有策略请保留实际使用的 `responsibilityNameMatchRequired` 值，更新版本号并显式指定新开关。
版本号建议使用字母、数字、短横线或点。开关只接受布尔值，未知字段会导致启动失败。
变更策略后沿用旧续审键会产生范围冲突，需按新策略重新发起审核。
仅回退 2.3.3 时，将 `impactReasoningChecks` 设为 `false`，原有的矩阵、等级计算和定级依据审核继续执行。
仅回退 2.3.2 时，将 `businessContextChecks` 设为 `false`，保留其他字段原值。
仅回退 2.3.1 时，将 `businessDataChecks` 设为 `false`。要恢复五组扩展前的审核口径，可将五个扩展开关都显式设为 `false`。

## 可选的 PDF 解析服务

默认开启：向解析服务方确认受信 HTTPS 地址和证书，
由后端私有环境注入 `DBFP_ENDPOINT`、`DBFP_TOKEN` 原值即可，无需另设开关；缺少必需配置时审核服务启动失败。
仅在明确停用解析能力时设置 `DBFP_ENABLED=false`。
完整路径以 `/v1/parse` 结尾。审核器在容器内时需确认容器可达的地址，宿主回环地址只适用于宿主进程。
审核器内嵌交接包的公开证书，仍校验主机名与有效期。当前证书于 2027 年 12 月 30 日 08:40 UTC 到期，
服务方轮换时应先核实新证书，同步替换 `internal/dbfpclient/dbfp-47.crt` 并重新构建验证。

`DBFP_TIMEOUT` 默认为 `5m`，`DBFP_MAX_CONCURRENCY` 默认为 `2`，按单实例计。
两项配置独立于整案时限和审核准入数。配置启用只代表具备调用能力，仍须取得逐案的原件许可。
上线前按 [PDF 主审接入说明](../docs/pdf-review.md) 核对真实端点与原件回查。
关闭时先停发主审 PDF 授权，再按原发布流程停用解析器。没有原件授权的请求保持原读取方式。

内网 Gitea 发布使用受信运行器时，可由仓库 Secrets 提供 `DBFP_ENDPOINT`、`DBFP_TOKEN`。
工作流只把两项写入本次检出的私有临时文件，发布脚本核验权限后合并到 `/etc/dbfilingreviewer/reviewer.env`，
随后随临时目录清理；令牌不会进入仓库、命令参数或日志。没有该临时文件时沿用服务器已有私有配置。
手工部署仍按上段方式直接在私有环境配置，不要复用自动化密钥作为日常手工配置入口。

## 构建与切换

以下命令供取得目标环境发布授权后在本仓库根目录执行。沿用现网备份与审批流程。先记录当前镜像标识、校验配置备份和恢复方法，确认上一版镜像可用。平台暂停接收新的审核，等待在途任务结束，避免跨版本重新计费。

```sh
docker compose --env-file "${REVIEW_ENV_FILE:?请先指定配置文件路径}" -f deploy/compose.lan.yaml config --quiet
docker compose --env-file "${REVIEW_ENV_FILE:?请先指定配置文件路径}" -f deploy/compose.lan.yaml build reviewer
docker compose --env-file "${REVIEW_ENV_FILE:?请先指定配置文件路径}" -f deploy/compose.lan.yaml up -d --no-build --wait --wait-timeout 120 reviewer
curl -fsS http://127.0.0.1:18446/readyz
curl -fsS http://127.0.0.1:18446/version
```

首次接入先启动审核服务，再将平台接入专用网络。核对 `/version` 的 revision 与构建标识一致，并从平台使用服务凭据读取 `/v1/profile`，检查文本、视觉能力和版本。用合成材料验证平台预读、无外发审核、定位和历史查看，再恢复任务。就绪检查不调用模型，不能代替模型连通性验收。外发和计费测试需要单独授权。

## 续审和回滚

服务将同案标识与原件、授权、名录、审核策略、模型、构建版本绑定，单图补审同时绑定上批回执。设置 `REVIEW_REDIS_URL` 时多个无状态实例共享 `SET NX` 租约与加密快照（占用锁 1 小时租约、快照 24 小时 TTL）；配置 `REVIEW_CACHE_DIR` 时共享私有卷通过 flock 互斥及同目录 `os.Rename` 原子替换协调。同一任务重试、同一版本再次发起普通审核时，可沿用标识复用已验收的回执。材料或授权范围等发生变化、显式从头重审、单图补审时必须分别使用新的独立标识。从头重审之后的普通审核沿用最近一次刷新后的标识。存储卷按最后持久写入保留 24 小时，定时清理间隔 15 分钟。最多 256 案，每案最多 256 条回执、4 MiB。超出单案缓存上限、尚未保存的窗口或过期后可能重新执行。并发占用或同键异版返回 409，容量满返回 429。密钥轮换后旧检查点无法解密，提前排空任务再轮换。存储失败返回 503 或流式错误事件，禁止据此标记完成。

如切换失败，暂停任务，恢复上版的配置与服务凭据，将 `REVIEW_REVISION` 恢复为前一版的已验证标识。确认上版镜像和平台协议兼容后，重新执行上面的 `up -d --no-build --wait` 与后续核验。若回退到迁移前平台，按平台原有发布流程整体恢复对应版本和模型配置。保留命名卷，不删除缓存或凭据备份。跨版本或疑似重复计量的任务先核对平台审计记录，避免自动重发。

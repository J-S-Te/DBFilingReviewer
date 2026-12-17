# 主管人员姓名核对策略（R05-02）

## 问题

检查点 `responsibility_contact_name` 将报告中直接负责的主管人员与同一对象表一第 06、08、10 栏的已填姓名逐一比较。任一姓名匹配即满足要求。如果不同角色可以由不同的人担任，固定要求姓名一致可能造成误报。

## 本轮实现

- 新增 AuditPolicy（internal/filingaudit/audit_policy.go），当前版本 AuditPolicyVersion = 2026-12-16.1：
  - ResponsibilityNameMatchRequired：是否启用上述姓名匹配前提；
  - 默认 true，保留既有口径；修改业务前提必须关联配置版本并保留回归测试。
- 服务启动时可设置环境变量 FILING_AUDIT_POLICY_JSON（`{"version":"example-v1","responsibilityNameMatchRequired":false}`）注入策略；空环境变量使用默认策略；未知字段或缺 version 启动失败，避免拼写错误静默改变口径。
- evaluateResponsibilityContact 在进入姓名比对前读取策略：关闭时不再产生该姓名不一致缺陷/待核，并在 Notes 写明所依据策略版本，供追溯；角色存在、任命句提取等其它检查不受影响。
- 新增 audit_policy_test.go：锁定默认严格行为、关闭策略不判缺陷且记录版本、JSON 校验拒绝缺版本及未知字段。

## 仍需业务确认

默认要求匹配。业务负责人确认放宽姓名匹配条件后，可在部署配置中将 `responsibilityNameMatchRequired` 设为 `false`，并更新策略版本。

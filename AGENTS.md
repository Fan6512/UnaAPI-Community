# UnaAPI 开发约束

- 开工前读取 README.md、PROJECT_CONTEXT.md 和相关源码；以实际代码及固定提交为准。
- 遵循 KISS、YAGNI、DRY，先查现有实现，修复共享根因；不为未来需求增加抽象或依赖。
- 保持 Una 品牌独立，不向用户暴露底层转发服务的前端或管理端点。
- 保持桌面端及 320px 以上移动端兼容；模型图标使用仓库本地素材。
- 不公开模型真实价格，不宣传公开注册赠送余额，不擅自改变产品决策。
- Business API 是钱包与人民币计费的唯一 owner；不得绕过原有认证、幂等、资金来源和事务约束。
- 支付、认证、数据库迁移、安全边界和恢复逻辑必须保留输入验证、明确错误处理和必要定向测试。
- 变更前确认调用方与数据影响；完成后运行相关测试，说明未验证范围。资源测试不能用普通单元测试替代。
- 不提交密码、私钥、Token、真实环境文件、用户数据、构建二进制或镜像归档。
- 不覆盖或删除无关的未提交文件。变更通过独立分支和 PR，提交采用 Conventional Commits。
- 合并、生产部署、迁移、破坏性操作、付费调用和公开发行分别需要负责人授权。
- 部署使用版本目录与 current 软链接；nginx -t 成功后才能重载。准备备份、迁移验证与回滚。
- 保留第三方版权、许可证、修改说明和对应源码；不得将第三方许可证当作 UnaAPI 自有代码的分发许可。

- Before pushing any public branch, follow `docs/governance/PUBLIC_EXPORT_POLICY.md`, review the entire candidate for privacy, verify the exact path allowlist and scan source plus independent Git history. Never transfer private data, refs, or credentials into public CI.

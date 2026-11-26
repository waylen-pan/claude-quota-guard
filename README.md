# Claude Quota Guard

CLIProxyAPI v8 原生插件。为选定的一条 Claude OAuth 凭证保护 5 小时和全账号周额度。Linux 安装包支持 amd64 和 arm64。

在管理面板的插件商店源中添加本仓库的 `registry.json`，安装 `claude-quota-guard`。将 `auth_index` 设为要保护的 Claude 凭证索引，并为两个剩余百分比设置下限。插件以及网关的插件系统均须启用。

```yaml
plugins:
  enabled: true
  configs:
    claude-quota-guard:
      enabled: true
      auth_index: "<target credential index>"
      five_hour_remaining_percent: 5
      weekly_remaining_percent: 5
```

插件在网关选中这条凭证后、发送推理请求前，通过该订阅向 Anthropic 的固定 HTTPS 额度接口查询最新读数。两项均达到下限时放行，任一项低于下限时返回 429。下一次读到额度恢复便放行。查询失败或读数缺失时返回 503，等待 15 秒后重新查询。并发请求共享正在进行的查询。每组请求会增加一次额度查询及相应的响应时间；额度接口自身限流时也会暂停转发。已经发出的请求继续执行。

插件不接收请求正文，不保存 OAuth 令牌或额度查询响应。访问令牌只用于官方额度接口，请求禁止重定向。插件只保护配置的凭证，替换凭证后需要更新索引。

本地验证可运行 `go test -race ./...` 和 `go vet ./...`。编译原生库使用 `CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o claude-quota-guard.so .`。按目标平台选择编译器。

原生 ABI 桥接代码改编自 CLIProxyAPI 8.1.3 的 host-callback-auth-files 示例。许可证见 LICENSE。

管理密钥可通过 `GET /v0/management/plugins/claude-quota-guard/check` 查询当前两项剩余百分比、配置下限和放行决定。此接口只查额度，不发起推理。

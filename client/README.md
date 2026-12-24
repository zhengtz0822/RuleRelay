# RuleRelay Windows 客户端

[返回仓库首页](../README.md) · [客户端使用说明](../docs/客户端使用说明.md) · [命令行兼容模式](../docs/命令行兼容模式.md)

## 开发与打包

以下命令在仓库根目录的 PowerShell 中执行。只构建 Go 内核时可运行 `go build -o dist/rule-relay.exe ./client/core`。完整发布包还包含 WPF 界面、.NET 10 桌面运行时和独立的网络内核。

~~~powershell
.\deploy\publish.ps1 -Target client
go test -p 1 ./client/core
~~~

首次打包会按 [PrepareTunCore.ps1](desktop/PrepareTunCore.ps1) 准备 Mihomo、Wintun 和许可文件。第三方依赖及版本见 [NetworkCore.NOTICE.md](desktop/NetworkCore.NOTICE.md)。网络内核保存在本地构建目录，发布时会一同复制。

需要测试 TUN 分流规则时，可在打包后运行以下命令。该测试使用本机控制接口，不创建 TUN 网卡。

~~~powershell
$env:RULE_RELAY_TEST_TUN_CORE = (Resolve-Path .\client\desktop\obj\tun\mihomo.exe).Path
go test -count=1 -run '^TestWindowsNetworkCoreRouting$' ./client/core
Remove-Item Env:RULE_RELAY_TEST_TUN_CORE
~~~

## 使用桌面客户端

1. 完整解压到可写目录，保留所有 DLL 和 network-core 子目录。双击 RuleRelay.Desktop.exe。程序附带 .NET 10 桌面运行时，不需要单文件解包。
2. 接收端管理员提供 receiver.txt 时，将它放在 EXE 旁再启动。首次登录自动预填入口并核对证书指纹。未提供文件时填写接收端或中转入口的主机和端口，第一次登录先与管理员核对证书指纹，确认后才发送密码。指纹不符时请停止操作并联系管理员。
3. 输入参与者账号和密码，点「登录」，成功后点「启动客户端」。登录密码不保存在本地，设备令牌由当前 Windows 账户保护。下次启动可直接连接。管理员修改密码或重置令牌后需重新登录。
4. 旧版邀请仍可通过「使用邀请链接或文件」粘贴链接或导入 .rrinvite。手动指定令牌时在「连接选项」里点「应用」。
5. 默认自动分流会请求 Windows 管理员权限以创建 TUN 网卡。也可在「连接选项」关闭自动分流，使用显式代理。需将对应应用的 HTTP 和 HTTPS 代理设置为界面显示的地址，默认 http://127.0.0.1:8780 。如启动失败可运行 RuleRelay-Diagnostics.cmd，检查 data/startup.log 或 data/startup-host.log。
6. 昵称可选，系统版本默认不分享。接收端能看到连接来源 IP、转发目标及流量统计。「自动同步接收端发布的分流规则」默认开启，管理员变更会影响本机后续连接。只连接可信接收端。关闭同步后沿用现有快照，服务器仍会检查授权。
7. 展开分流规则查看目标和动作。命中转发的 TCP 连接由接收端访问，匹配转发的 UDP 在 TUN 下会被拒绝。未命中直连。程序停止时退出本机内核。使用显式代理时，请同步移除应用中的代理设置。

设置保存在 EXE 旁的 data/client-settings.json。旧的 settings.json 仅作为首次读取的兼容来源。请不要将已登录的 data 目录发给其他用户。


## 使用命令行静态代理


这个工具让你主动选择哪些应用使用本机代理，并按 `client.json` 中的规则决定目标是直接访问、阻断，还是经测试组织者的中继访问。开始测试前，请查看配置中的 `relay.address` 和 `rules`。

1. 确认收到 `client.json`、对应的令牌，以及使用自签证书时需要的公开证书。把 `client.json` 和公开证书放到 `rule-relay.exe` 旁边。可参考[示例配置](../examples/client.example.json)。
2. 在解压目录打开 PowerShell。示例配置用 `RULE_RELAY_TOKEN`，如果你的 `relay.tokenEnv` 是其他名称，请替换下面的环境变量名。

   ```powershell
   $env:RULE_RELAY_TOKEN = Read-Host '输入中继令牌'
   .\rule-relay.exe client -config .\client.json
   ```

3. 将要测试的应用的 HTTP 和 HTTPS 代理地址设为 `http://127.0.0.1:8780`。如果配置修改了 `listen`，请使用相应地址。也可按中继提供的目标做单次测试，示例如下。

   ```powershell
   curl.exe --noproxy no-proxy.invalid --proxy http://127.0.0.1:8780 http://lab.test/
   ```

规则从上到下匹配，首条命中生效。`direct` 表示本机直连，`block` 表示本机拒绝，`relay` 表示通过配置中的中继。中继端也需要对该令牌开放相同的目标主机和端口。修改规则后重启客户端。结束测试时按 `Ctrl+C`，并移除应用端填写的代理设置。

启动后，客户端会定期向配置的接收端更新在线状态，接收端可以看到连接的来源 IP。命令行配置可用 `"presence": {"nickname": "我的昵称", "system": "Windows"}` 选择分享昵称和系统版本。这两个字段均可省略。

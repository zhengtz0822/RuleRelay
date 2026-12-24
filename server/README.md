# RuleRelay 接收端

接收端将 Go 转发服务与 Web 管理页面打包为一个程序，支持 Windows 和 Linux x64。运行时无需 Node.js 或 .NET。

[安装与升级](../docs/接收端使用说明.md) · [线路订阅和测速](../docs/VMess线路管理.md) · [分组与个人出口](../docs/多订阅与分组出口.md) · [返回仓库首页](../README.md)

## 构建

以下命令从仓库根目录执行。先安装前端依赖并生成管理页面，再编译当前系统的接收端。页面产物嵌入可执行文件，每次修改前端都需要重新编译。

~~~sh
npm --prefix server/web ci
npm --prefix server/web run build
go build -o dist/rulerelay-receiver ./server/cmd/receiver
~~~

在 Windows 上运行 `.\deploy\publish.ps1 -Target receiver` 可生成 Windows 和 Linux 两个发布包，包含启动或服务示例、说明和第三方许可。

## 运行

- 管理入口默认为 [本机 9080 端口](http://127.0.0.1:9080)，可使用 `-admin` 指定其他回环端口。首次登录需读取数据目录下的 `setup.txt`。
- 数据目录默认为程序旁的 `receiver-data/`。可用 `-data` 指定独立路径。迁移前先停止进程，完整备份数据库和配套密钥。
- 转发入口默认监听 `0.0.0.0:9443`，在管理页启动接收后生效。开启内置 VMess 出口只影响接收端发起的相应连接。新连接依次采用个人指定、分组和全局设置。

## 测试

~~~powershell
go test -p 1 ./server/...
go test ./server/receiver -run 'Test(Line|Subscription|Route)'
~~~

在 Windows 上完成前端构建并安装 Chrome 后，可用临时 HTTPS 模拟订阅和本机回环端口验证管理界面。

~~~powershell
$env:RULERELAY_SUBSCRIPTION_UI = "1"
go test -count=1 -run '^TestSubscriptionBrowser$' ./server/receiver -timeout 160s
Remove-Item Env:RULERELAY_SUBSCRIPTION_UI
~~~

打包后执行 `node server/web/tests/lines.mjs` 测试 Windows 线路管理。在 Linux 仓库根目录执行 `python3 tests/linux_package.py` 验证 Linux 压缩包、TLS 监听和重启后的线路分配。

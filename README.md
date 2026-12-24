# RuleRelay

RuleRelay 由 Windows 客户端和独立接收端组成。客户端按规则处理 TCP 流量，命中 `relay` 的连接通过 TLS 交给接收端，命中 `block` 的连接在本机拒绝，其余流量默认直连。接收端按账号校验访问权限，支持统一下发规则、管理多份 VMess 订阅，以及为分组和个人指定主备线路。

[接收端指南](server/README.md) · [客户端指南](client/README.md) · [分组与出口](docs/多订阅与分组出口.md) · [命令行示例](docs/命令行兼容模式.md)

## 工程目录

| 目录 | 内容 |
| --- | --- |
| [client/core](client/core) | 客户端 Go 内核，处理显式代理、TUN、规则同步和心跳 |
| [client/desktop](client/desktop) | Windows WPF 客户端、网络内核准备脚本和诊断工具 |
| [server/cmd/receiver](server/cmd/receiver) | 接收端程序入口和 Windows 服务入口 |
| [server/receiver](server/receiver) | 转发服务、管理接口、身份验证、订阅、线路和存储 |
| [server/web](server/web) | React、TypeScript、Ant Design 6.7.4 管理页面及浏览器测试 |
| [internal/wire](internal/wire) | 两端共享的通信协议与规则校验 |
| [internal/defaults](internal/defaults) | 接收端和 WPF 客户端共用的初始规则 |
| [examples](examples) | 本机测试用的静态 JSON 配置 |
| [deploy](deploy) | 独立打包脚本、Windows 启动脚本和 Linux 服务示例 |
| [tests](tests) | .NET 登录联调和 Linux 发布包验证 |
| [docs](docs) | 使用、部署、设计与验收文档 |

仓库使用一个 Go 模块。两端独立编译、独立发布，各自保存配置。客户端运行时无需部署接收端代码。

## 从源码构建

在 Windows 仓库根目录使用 PowerShell。两端都需要 Go 1.25 或更高版本及 Python 3.10 或更高版本。客户端另需 .NET 10 SDK，接收端另需 Node.js 24 和 npm。

~~~powershell
# Windows 和 Linux 接收端
.\deploy\publish.ps1 -Target receiver

# Windows 客户端
.\deploy\publish.ps1 -Target client
~~~

也可使用 `.\deploy\publish.ps1 -Target all` 一次构建两端。脚本将发布目录写入 `dist/standalone/`，将压缩包和对应的 SHA-256 校验文件写入 `dist/`。首次构建需要下载依赖。请解压到单独的运行目录，避免把运行数据带入下一次打包。

| 构建产物 | 启动方式 |
| --- | --- |
| `RuleRelay-Receiver-Windows-x64.zip` | `Start-Receiver.cmd` 或 `RuleRelay.Receiver.exe` |
| `RuleRelay-Receiver-Linux-x64.tar.gz` | `./rulerelay-receiver` |
| `RuleRelay-Client-Windows-x64.zip` | 完整解压后启动 `RuleRelay.Desktop.exe`，包内包含 .NET 桌面运行时 |

## 首次使用

1. 在接收端本机打开 [Web 管理页](http://127.0.0.1:9080)，读取 `receiver-data/setup.txt` 中的初始化码并设置管理员密码。确认对外地址和端口。经过中转机时填写实际 TCP 中转入口。
2. 在「参与者」添加账号。需要专用出口时，在「订阅管理」添加 HTTPS 订阅或在「线路管理」导入 VMess 线路。可设置全局、分组或个人出口。检查规则后启动接收。
3. 将管理页下载的 `receiver.txt` 放在客户端 EXE 旁。它包含接收端入口和公开证书指纹。单独交付各自的账号密码，登录后启动客户端。
4. 客户端默认使用 TUN 自动分流，也支持显式代理。开启规则同步后，客户端约每 15 秒检查一次更新。管理页可查看设备回执和账号的活动出口。

只向获准的参与者开放接收端。不要提交或分享 `data/`、`receiver-data/`、订阅地址、设备令牌、证书私钥、管理密码或有效邀请。

## 验证

~~~powershell
go test -p 1 ./...
go vet ./...
~~~

浏览器联调需要本机 Chrome 和已构建的两端发布目录。使用临时数据和回环端口运行。

~~~powershell
dotnet build tests/desktop/ClientCheck.csproj -c Release
node server/web/tests/smoke.mjs
~~~

更多说明见[独立交付设计](docs/独立接收端与规则同步.md)、[账号登录](docs/账号登录.md)和[验收记录](docs/验收记录.md)。

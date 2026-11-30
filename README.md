# 神仙面板 Windows 接入 Agent

独立 Windows 服务，提供神仙面板的 **TCP 内网穿透**和 **交互式 PowerShell**。安装包覆盖 Windows 11 x64 与 ARM64。

Agent 通过 TLS 验证所配置的面板，并使用设备 UUID 和 Agent 密钥认证。为维持面板在线状态，它上报平台、架构、版本和空心跳。面板上的性能指标没有采集数据。文件管理、自动更新、远程配置、批量命令、监控探测及系统信息采集已从本分支移除。

## 安装

1. 在神仙面板新增一台设备，使用该设备的 UUID 和适用的 Agent 密钥。面板的 gRPC 入口须支持 TLS 和 HTTP/2。
2. 下载与系统架构相符的 ZIP，核对 `SHA256SUMS`，解压全部文件。
3. 复制 `config.example.yml` 为 `config.yml`。填写设备信息，`server` 使用 `主机名:端口`。系统证书库用于验证面板证书。私有 CA 可将 PEM 文本作为配置中的 `ca_pem: |` 多行字符串提供。
4. 使用管理员 Windows PowerShell，在解压目录执行以下命令。

   ```powershell
   Unblock-File -LiteralPath .\Install.ps1, .\Uninstall.ps1
   powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File .\Install.ps1 -ConfigPath .\config.yml
   Get-Service ShenxianAccessAgent
   ```

5. 面板显示设备在线后，打开设备的终端，或为此设备配置 TCP 穿透。安装完成后可删除解压目录中自行创建的明文配置文件。已安装配置位于 `%ProgramFiles%\Shenxian Access Agent\config.yml`。

服务开机自动启动，使用 Windows `LocalService`，通过独立服务 SID 读取安装目录。Shell 以服务身份运行，访问权限取决于 Windows ACL。只应将终端与穿透权限授予可信的面板操作员。可在配置中将 `disable_shell` 或 `disable_nat` 设为 `true` 并重启服务，分别关闭对应入口。

## 诊断与卸载

应用程序事件日志的来源是 `ShenxianAccessAgent`。Windows 服务显示 Running 后，仍需在面板确认设备在线。失败重连由 Agent 处理，进程异常退出由 Windows 服务管理器恢复。

```powershell
Get-WinEvent -FilterHashtable @{LogName='Application'; ProviderName='ShenxianAccessAgent'} -MaxEvents 10
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File "$env:ProgramFiles\Shenxian Access Agent\Uninstall.ps1"
```

卸载会停止并删除该服务，同时删除安装目录和其中的配置。升级前将配置备份到访问受限的目录，再卸载旧的接入版并安装新版。同一设备 UUID 仅应有一个正在使用的 Agent。

## 构建

在具备 Go 工具链、`zip` 和 `shasum` 的环境执行 `go test ./...` 和 `./packaging/package-windows.sh 0.1.0`。安装包和 SHA-256 清单位于 `dist/`。默认产物未签名。

# 神仙面板 Shell-Only Agent

仅保留神仙面板 **交互式终端（Shell）** 功能的精简版 Agent，**完全沿用原版 `shenxian-agent` 的安装、配置、CLI 与跨平台系统服务运行方式**（Linux / macOS / FreeBSD / Windows 通用）。

## 保留与移除范围

- **保留（与原版完全一致）**：
  - 安装与服务管理：`shenxian-agent service [-c <path>] <install|uninstall|start|stop|restart>`（通过 `github.com/nezhahq/service` 注册为原版服务名 `shenxian-agent` / `shenxian-agent.exe` 或带路径哈希后缀的多实例名，完全兼容原版 `/sx/i`、`agent-install.ps1`、`agent-install.sh`）。
  - 配置与环境变量：默认读取程序同目录 `config.yml`（或 `-c`/`--config` 指定路径），非严格解析（兼容旧版 `config.yml` 冗余字段），支持 `SX_SERVER`、`SX_CLIENT_SECRET`、`SX_UUID`、`SX_TLS`、`SX_INSECURE_TLS`、`SX_DEBUG`、`SX_DISABLE_COMMAND_EXECUTE`、`SX_CA_PEM` 环境变量覆盖，缺失 UUID 时自动生成并以 `0600` 写入 `config.yml`。
  - Windows 独立单文件模式：通过 `-ldflags` 注入 `standaloneMode=user|admin` 时，保留原版自拷贝、注册表配置与管理员 UAC 提权行为。
  - 在线与交互式 Shell：最小身份注册（仅 `Platform` / `Arch` / `Version`）、空心跳维持在线、`TaskTypeKeepalive`（7）以及交互式终端 `TaskTypeTerminalGRPC`（8，Unix PTY / Windows ConPTY）。
- **已移除**：
  - 系统硬件/性能监控采集（CPU、内存、磁盘、网络、GPU、温度、进程、连接数）与 `gopsutil`/`ghw`
  - GeoIP 探测与外部 IP API
  - TCP / ICMP / HTTP 监控探测
  - TCP 内网穿透（NAT）
  - 文件管理（FM）
  - MCP `exec` / `fs`
  - 批量命令执行、自动/强制更新、远程配置下发与热重载

## 使用与安装

直接沿用神仙面板原有的安装命令（将下载源指向本分支编译的二进制即可），无需修改安装脚本：

- **Windows**：
  ```powershell
  $env:SX_SERVER="sx.010199.xyz:5443"
  $env:SX_CLIENT_SECRET="<密钥>"
  $env:SX_TLS="true"
  .\shenxian-agent.exe service install
  # 卸载
  .\shenxian-agent.exe service uninstall
  ```
- **Linux / macOS / FreeBSD**：
  ```sh
  sudo env SX_SERVER="sx.010199.xyz:5443" SX_CLIENT_SECRET="<密钥>" SX_TLS="true" \
    /opt/shenxian/agent/shenxian-agent service -c /opt/shenxian/agent/config.yml install
  # 卸载
  sudo /opt/shenxian/agent/shenxian-agent service -c /opt/shenxian/agent/config.yml uninstall
  ```
- **前台直接运行 / 校验配置**：
  ```sh
  ./shenxian-agent -c /path/to/config.yml
  ./shenxian-agent -c /path/to/config.yml --check-config
  ```

## 构建与测试

```sh
go test -race ./...
./packaging/package-windows.sh 0.2.0
```

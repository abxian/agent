# 神仙面板 Proxy (NAT 反代) + Shell Agent

仅保留神仙面板 **TCP 内网穿透/反代（`TaskTypeNAT`）** 与 **交互式终端（`TaskTypeTerminalGRPC`）** 功能的精简版 Agent，**完全沿用原版 `shenxian-agent` 的安装、配置、CLI 与跨平台系统服务运行方式**（Linux / macOS / FreeBSD / Windows 通用）。

## 保留与移除范围

- **保留（与原版完全一致）**：
  - 安装与服务管理：`shenxian-agent service [-c <path>] <install|uninstall|start|stop|restart>`（通过 `github.com/nezhahq/service` 注册服务，完全兼容原版安装脚本，按可执行文件名自动隔离共存）。
  - 配置与环境变量：默认读写同目录 `config.yml`（或 `-c`/`--config`），非严格 YAML 解析，支持 `SX_SERVER`、`SX_CLIENT_SECRET`、`SX_UUID`、`SX_TLS`、`SX_INSECURE_TLS`、`SX_DEBUG`、`SX_DISABLE_COMMAND_EXECUTE`、`SX_DISABLE_NAT`、`SX_CA_PEM`。
  - Windows 独立单文件模式：保留 `-ldflags` 注入 `standaloneMode=user|admin`。
  - 业务功能：最小身份注册（`Platform` / `Arch` / `Version`）、空心跳维持在线、`TaskTypeKeepalive`（7）、交互式终端 `TaskTypeTerminalGRPC`（8）以及 TCP 内网穿透/反代 `TaskTypeNAT`（9）。
- **已物理移除**：
  - 系统监控采集（`gopsutil` / `ghw`）、GeoIP、TCP/ICMP/HTTP 探测、文件管理（FM）、MCP `exec`/`fs`、批量命令、自动/强制更新与远程改配。

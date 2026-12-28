# CR880X 原厂固件：SSH 一键安装 sing-box + Zashboard

保留小米原厂 Wi-Fi、DHCP 和管理界面。通过 SSH 安装精简 ARMv7 核心和网页面板，在手机或电脑上输入密码即可切换节点、测试延迟。

**v0.1.0 为预览版。** CR8808 原厂 6.2.220 已用早期部署方式实测核心、面板及单设备试跑。此处直接在 SSH 中安装的新入口仅做了隔离模拟测试，其他 CR880X 机型尚未实测。首次安装应备份配置并保证可以有线管理。已安装的设备请勿重复安装。

## 一键安装

使用已开启的 root SSH 登录自己的路由器。确认路由器时间正确，能够通过 HTTPS 访问 GitHub Releases。复制整行到 SSH 终端执行：

```sh
(set -eu; umask 077; b=https://github.com/ZephyrFu/CR880X-sing-box/releases/download/v0.1.0; f=$(mktemp /tmp/crboot.XXXXXX); trap 'rm -f "$f"' EXIT; (ulimit -f 10; curl -q -fsSL --proto "=http,https" --connect-timeout 10 --max-time 60 --max-filesize 4900 -o "$f" "$b/install.sh"); h=$(openssl dgst -sha256 "$f"); [ "${h##* }" = fe71514f85a7a92de7262e58932beca88085b79d629930eb83dafc4f3e0c6479 ] || { echo "安装脚本校验失败" >&2; exit 1; }; sh "$f" "$b")
```

1. 命令检查脚本 SHA-256，安装脚本再逐一校验下载文件。脚本只在设备上处理节点，不需要把 SSH 密码或节点提交到 GitHub。
2. 看到 `节点 1:` 后逐行输入分享链接，回车提交，空行完成。输入不回显。支持 `hy2://`、`hysteria2://` 和 `vless://`（仅 WebSocket + TLS），要求有效证书。暂不支持机场订阅 URL、自动更新或 `vmess://` 分享链接。
3. 保存终端显示的随机密码和管理地址。在可信主 LAN 中打开 `http://路由器IPv4:19090/ui/`，输入密码，在「代理 → PROXY」中测试延迟、选择节点。名称来自分享链接备注，优先选择首个 VLESS 节点。HTTP 为明文，浏览器会保存登录信息，请勿暴露到公网或使用公用电脑登录。

**默认只运行面板，不接管家庭流量，不启用开机启动。** 不刷固件，不重启路由器。安装器拒绝覆盖已有安装，失败时尝试清理本次写入。管理 API 只允许回环和主 LAN。原厂防火墙重载或服务异常时需检查服务与规则。

## 前置条件

- ARMv7 Linux，机型标识为 CR880 加一位数字；`br-lan` 有唯一的私网 IPv4 地址。安装后若修改网段，需重新核对配置，服务会拒绝按旧地址启动。
- 原厂 BusyBox、procd、fw3、iptables 和 `prerouting_lan_rule`，有 `curl`、CA 证书、OpenSSL、tar、gzip、usleep 等基础工具。试跑需支持 REDIRECT、conntrack、multiport、addrtype。
- `/overlay` 可用空间大于 16500 KiB，`MemAvailable` 大于 49000 KiB；19090、1053、12345 空闲。运行时解压到 `/tmp`，在小内存设备上请先观察可用内存。

## 日常管理

按需选择命令，在路由器 SSH 中运行：

| 操作 | 命令 |
| --- | --- |
| 查看状态 | `/etc/init.d/crproxy status` |
| 启动 | `/etc/init.d/crproxy start` |
| 停止 | `/etc/init.d/crproxy stop` |
| 单台客户端试跑 | `sh /etc/crproxy/service.sh trial <客户端IPv4>`（替换占位符） |

试跑只针对指定主 LAN 设备的 IPv4 TCP 和普通 TCP/UDP DNS，约 180 秒后尝试恢复面板模式。内网 TCP 排除；匹配 AI 和 GFW 域名的流量共用 PROXY，其余直连。普通 UDP、QUIC、IPv6、DoH/DoT 不保证覆盖。确认客户端以此路由器为网关。试跑结束核对 `status` 返回 `panel`，检查 `CRPROXY_NAT`、`CRPROXY_IN` 规则已消失。长期稳定性、多人并发、断电恢复尚未验证。

**卸载**：先通过可信 SSH 通道另存 `/etc/crproxy/factory.tar.gz`（部分原厂配置备份）及需要的私有配置。执行停止命令，确认 `/tmp/crproxy`、`iptables-save` 中的 `CRPROXY` 规则和相关监听均已消失，再删除本项目专属 `/etc/init.d/crproxy` 及 `/etc/crproxy/`。删除会丢失已保存的节点、密钥及本机备份。异常时保留文件排查，不清空原厂防火墙。

## 构建与源码

开发机需要 Python 3.12+、Go（脚本指定 go1.27.5）、GitHub CLI、Node.js 24 及 Corepack。构建阶段会拉取固定版本并校验源码，安装阶段不需要这些开发工具。

```sh
python3 -B build.py --panel
python3 -B build.py --release release
```

第二条命令要求目标目录不存在，默认生成适用于本地文件服务的命令：只在受信任的主 LAN 通过 SSH 客户端所在电脑的 8000 端口提供 `release/`，运行本地生成的 `command.txt`。发布其他版本时，用 `--base-url` 指定固定 HTTPS 下载目录，以本次生成的新摘要和命令为准。

[本版本发布附件](https://github.com/ZephyrFu/CR880X-sing-box/releases/tag/v0.1.0) 的 `upstream-sources.tar.gz` 包含 Go 模块原始源码归档、Zashboard 源码及规则原文。仓库包含修改与构建脚本：自定义 sing-box 注册入口、面板登录页和启动校验、路由器安装、分流及服务脚本。

## 上游与许可

- [sing-box 1.14.11](https://github.com/SagerNet/sing-box) © 2022 nekohasekai，定制核心按 GPL-3.0-or-later 分发，见 [上游声明](LICENSE.sing-box) 与 [GPLv3](LICENSE)。
- [Zashboard v3.30.0](https://github.com/Zephyruso/zashboard) © 2024 Zephyruso，MIT，见 [LICENSE.zashboard](LICENSE.zashboard)。本项目替换登录页面和启动入口。
- [Loyalsoldier/v2ray-rules-dat 202612272203](https://github.com/Loyalsoldier/v2ray-rules-dat/releases/tag/202612272203) 的 `gfw.txt` 转为本地 JSON 域名后缀快照，见 [LICENSE.rules](LICENSE.rules)。不自动更新。

本项目为非官方适配，修改版日期 2026-12-28。其他第三方组件保留各自的许可及版权声明。

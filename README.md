# CR880X 原厂固件：SSH 一键安装 sing-box + Zashboard

保留小米原厂 Wi-Fi、DHCP 和管理界面。通过 SSH 安装精简 ARMv7 核心和网页面板，在手机或电脑上输入密码即可管理订阅、切换节点、测试延迟。

**[v0.3.0](https://github.com/ZephyrFu/CR880X-sing-box/releases/tag/v0.3.0)** 新增可选的主网 TCP、双栈普通 DNS 和 IPv4 UDP/QUIC 分流。默认只启动面板。CR8808 原厂 6.2.220 已实机短测分流；一键首装仅做隔离模拟，其他机型、长期稳定性和断电恢复尚未验证。先备份配置并确保能通过有线 SSH 恢复。已有设备请看下方升级说明，不要重复安装。

## 一键安装

使用已开启的 root SSH 登录自己的路由器。确认路由器时间正确，能够通过 HTTPS 访问 GitHub Releases。复制整行到 SSH 终端执行：

```sh
(set -eu; umask 077; b=https://github.com/ZephyrFu/CR880X-sing-box/releases/download/v0.3.0; f=$(mktemp /tmp/crboot.XXXXXX); trap 'rm -f "$f"' EXIT; (ulimit -f 10; curl -q -fsSL --proto "=http,https" --connect-timeout 10 --max-time 60 --max-filesize 5111 -o "$f" "$b/install.sh"); h=$(openssl dgst -sha256 "$f"); [ "${h##* }" = a3789a04fadd19b306de34d6e77beb28e564ba23b6383ce3f4977cdda093b4c1 ] || { echo "安装脚本校验失败" >&2; exit 1; }; sh "$f" "$b")
```

1. 命令检查脚本 SHA-256，安装脚本再逐一校验下载文件。脚本只在设备上处理节点，不需要把 SSH 密码或节点提交到 GitHub。
2. 看到 `已导入 0，继续输入：` 后逐行输入节点、Base64 或 HTTPS 地址，空行完成。仅 `save ` 加地址会保存订阅并启用自动更新，详见下文。
3. 保存终端显示的随机密码和管理地址。在可信主 LAN 中打开 `http://路由器IPv4:19090/ui/`，输入密码，在「代理 → PROXY」中测试延迟、选择节点。名称来自分享链接备注，优先选择首个 VLESS 节点。HTTP 为明文，浏览器会保存登录信息，请勿暴露到公网或使用公用电脑登录。

**默认只运行面板，不接管家庭流量，不启用开机启动。** 不刷固件，不重启路由器。安装器拒绝覆盖已有安装，失败时尝试清理本次写入。管理 API 只允许回环和主 LAN。原厂防火墙重载或服务异常时需检查服务与规则。

## 从 v0.2.0 升级到 v0.3.0

仅适用于未改动的 v0.2.0。**不要再次运行一键安装命令。** 核心、面板、规则与模板未变，只需更新服务和启动脚本。自定义版本先核对差异；更早版本见下方旧版迁移。

1. 确认有线 SSH 可用，退出单设备试跑，执行 `/etc/init.d/crproxy stop`，确认 `/tmp/crproxy` 和项目防火墙规则已清理。私下备份整个 `/etc/crproxy/` 和 `/etc/init.d/crproxy`，保留权限。不要公开备份。
2. 从 [v0.3.0 发布页](https://github.com/ZephyrFu/CR880X-sing-box/releases/tag/v0.3.0) 下载 `install.sh`、`service.sh` 和 `crproxy`。用 `openssl dgst -sha256 install.sh` 核对上方命令中的摘要，再按 `install.sh` 的两条对应 `fetch` 记录核对另两个附件。校验失败立即停止，不执行安装器。
3. 通过 SSH 将 `service.sh` 和 `crproxy` 更新到 `/etc/crproxy/`，权限均为 `0600`；另将同一份 `crproxy` 更新到 `/etc/init.d/crproxy`，权限 `0700`。复核设备上的摘要，保留配置、订阅、密钥和节点选择。
4. 执行 `/etc/init.d/crproxy start`，确认 `status` 为 `panel`，验证原密码、节点及订阅后再按需开启主网分流。回退时先用新版脚本停服务并确认规则和路由已清理，再按原权限恢复升级前备份并启动。无法确认清理结果时不要直接覆盖。

## 网页订阅管理与定时更新

登录 Zashboard，点「订阅」打开订阅管理，添加名称和可信的 HTTPS Base64 订阅直达地址。可管理多个来源、查看有效和跳过数量、最近尝试与成功时间、立即刷新、改名、换地址或确认删除。编辑时地址留空保留原地址。不会删除手工节点或其他来源，也不能删掉最后一个可用节点。

默认每 24 小时刷新，可关闭或选 1、6、12、24、48、168 小时。只在服务运行时执行，开机自启需单独开启（见[日常管理](#日常管理)）。服务冷启动后按顺序错峰检查，每分钟最多一个来源；下载失败保留旧配置，一小时后再试。单设备试跑时暂停更新。状态记录保存在运行目录，完整停止服务会清除。节点配置变化时面板会短暂断连，等待恢复即可；内容不变不重启。同来源连接参数未变则保留原名称和选择；选中节点消失时优先选首个 VLESS，否则选首个节点。启动验证不等于代理线路可用。

**安全提示**：订阅下载使用 HTTPS，但浏览器到面板是 HTTP，管理密码和提交的 URL 可能被同网段窃听。仅在可信主 LAN 操作，不要映射到公网。URL 和节点凭据以明文私有文件保存在设备上，包括可能留存的上一代配置；不要公开备份或截图。接口不会返回已保存的 URL，不保存订阅响应原文。

### SSH 安装时导入

看到 `已导入 0，继续输入：` 后，可混合使用以下方式，输入均不回显：

- **订阅地址**：直接粘贴 HTTPS 地址只导入一次。输入 `save `（含空格）再粘贴地址，才会保存来源并默认每 24 小时更新。仅支持路由器可直连的公网 IPv4，要求证书有效、HTTP 200、15 秒内完成，不跟随重定向。
- **订阅内容**：单行 Base64 直接粘贴；多行先输入 `base64` 并回车，再粘贴内容，空行结束该订阅。支持标准及 URL-safe Base64，可省略填充。解码后需为 UTF-8 文本，每行一个节点链接，不支持 Clash YAML。
- **手工节点**：逐行粘贴下表支持的分享链接。每次输入后检查导入和跳过数量，全部完成后再输入空行。

| 分享链接 | 支持范围 |
|---|---|
| `hy2://`、`hysteria2://` | Hysteria2，启用证书校验 |
| `vless://` | WS + TLS；TCP + Reality（可选 `xtls-rprx-vision`）；gRPC + TLS 或 Reality，不支持 gRPC 叠加 Vision 或 multi 模式 |
| `vmess://` | 常见 Base64 JSON，TCP、WS、gRPC，可选 TLS；未声明 TLS 时不自动启用 |

单次订阅上限 512 KiB，每条分享链接上限 8192 字节，合计最多 128 个节点。不支持或无效的条目会跳过；没有可用节点或超限则拒绝本次导入，不删除之前输入的节点。相同备注会追加序号。直接粘贴的 Base64 或单条节点属于静态节点，不参与订阅更新。不要把订阅地址写入 shell 命令、聊天或仓库。

### 旧版迁移（不是覆盖安装）

1. v0.1.0、早期 Windows 部署及一次性导入版没有来源记录，无法反推订阅地址。先检查非试跑状态，停服务，核对进程、临时目录和项目防火墙规则已清理。通过 SSH 将整个 `/etc/crproxy` 和 `/etc/init.d/crproxy` 连同权限、选择数据库、备份、管理密码私下备份到可信电脑并校验；无法确认恢复路径时不要升级。
2. 在电脑上的备份副本准备新布局，保留旧 `selection.db`、`owner`、备份和 `lan`（缺失时须与 `br-lan` 唯一私网 IPv4/CIDR 及配置监听地址核对）。确认两份配置的 outbounds 相同且依次为 direct、PROXY selector 和 1–128 个受支持节点。保持原密码、节点和规则不变，把 `panel.json`、`trial.json` 移到新建 `a/`。根目录 `current` 写入 `a` 加换行。以新版 `templates.json` 所在目录为工作目录，运行 `python3 -c 'import json,secrets; print(json.dumps(dict(Revision=secrets.token_hex(12),Reserved=json.load(open("templates.json"))["reserved"],Sources=[])))' > a/subscriptions.json`。旧节点均视作手工节点。
3. 核实新版本 `command.txt` 固定的安装脚本摘要，再按脚本 `fetch` 行验证每个附件 SHA-256。将准备好的 `current`、`a/` 和核实过的 `lan` 放到 `/etc/crproxy/`，同时替换项目核心压缩包、面板压缩包、`service.sh`、`crproxy` 及对应 init 脚本。通过 SSH 分步传输并复核摘要，目录及 init 脚本 0700、私有文件 0600，保留至少一代配置和 1 MiB 闪存余量。设备空间不足以安全替换时停止，不要盲删旧文件。不要将备份放在 HTTP 服务目录。
4. 启动并验证旧密码、节点选择、订阅页面和试跑。若失败，停服务并按原权限恢复完整旧备份再启动。新版本只读取 `current` 指定的 `a/` 或 `b/`，不要用旧部署脚本写根目录配置。需自动更新的来源在网页重新添加，旧静态节点不会自动去重或删除。

## 前置条件

- ARMv7 Linux，机型标识为 CR880 加一位数字；`br-lan` 有唯一的私网 IPv4 地址。安装后若修改网段，需重新核对配置，服务会拒绝按旧地址启动。
- 原厂 BusyBox、procd、fw3、iptables 和 `prerouting_lan_rule`，有 `curl`、CA 证书、OpenSSL、tar、gzip、sync、usleep 等基础工具。试跑需支持 REDIRECT、conntrack、multiport、addrtype。
- `/overlay` 可用空间大于 16500 KiB，`MemAvailable` 大于 49000 KiB；19090、1053、12345 空闲。运行时解压到 `/tmp`，在小内存设备上请先观察可用内存。

## 日常管理

按需选择命令，在路由器 SSH 中运行：

| 操作 | 命令 |
| --- | --- |
| 查看状态 | `/etc/init.d/crproxy status` |
| 启动 | `/etc/init.d/crproxy start` |
| 停止 | `/etc/init.d/crproxy stop` |
| 开启面板自启 | `/etc/init.d/crproxy enable` |
| 检查自启 | `/etc/init.d/crproxy enabled && echo enabled \|\| echo disabled` |
| 关闭面板自启 | `/etc/init.d/crproxy disable` |
| 单台客户端试跑 | `sh /etc/crproxy/service.sh trial <客户端IPv4>`（替换占位符） |

**重启后打不开面板？** 先确认设备接入主 LAN，路由器 LAN 地址和网段与安装时一致。查 `status`，若为 `stopped`，执行 `start`，稍后确认状态为 `panel`，无需重装。

**开机自启可选，默认关闭。** `enable` 和 `disable` 只改变下次开机行为，不会立即启动或停止服务。开启后按持久模式启动，默认只启动面板，不恢复单设备试跑。`enabled` 只检查自启设置，实际运行状态以 `status` 为准。

试跑只针对指定主 LAN 设备的 IPv4 TCP 和普通 TCP/UDP DNS，约 180 秒后尝试恢复面板模式。内网 TCP 排除；匹配 AI 和 GFW 域名的流量共用 PROXY，其余直连。普通 UDP、QUIC、IPv6、DoH/DoT 不保证覆盖。确认客户端以此路由器为网关。试跑结束核对 `status` 返回 `panel`，检查 `CRPROXY_NAT`、`CRPROXY_IN` 规则已消失。长期稳定性、多人并发、断电恢复尚未验证。

**卸载**：先通过可信 SSH 通道另存 `/etc/crproxy/factory.tar.gz`（部分原厂配置备份）及需要的私有配置。先执行 `/etc/init.d/crproxy disable` 清除自启链接，再执行 `/etc/init.d/crproxy stop`，确认 `/tmp/crproxy`、IPv4/IPv6 的 `CRPROXY` 规则、相关 ipset 集合和监听均已消失，再删除本项目专属 `/etc/init.d/crproxy` 及 `/etc/crproxy/`。删除会丢失已保存的节点、密钥及本机备份。异常时保留文件排查，不清空原厂防火墙。

## 全主网分流（v0.3.0 可选）

先确认面板、节点和主 LAN 地址正常，`/etc/crproxy/lan` 与 `br-lan` 的 IPv4/CIDR 一致，设备已备份且可通过有线 SSH 恢复。建议先启用 TCP 和普通 DNS，验证后再启用 B2。全主网模式另需 LuaSocket、jsonfilter、ipset 超时集合、iptables 的 `set` 和 `-w` 支持；有链路本地 IPv6 地址时还需 Lua CJSON、IPv6 UDP 和 ip6tables NAT。

在路由器 SSH 中按需执行，切换会短暂断开现有代理连接：

| 操作 | 命令 |
| --- | --- |
| 开启主网分流 | `touch /etc/crproxy/full && /etc/init.d/crproxy restart` |
| 需要随开机运行 | `/etc/init.d/crproxy enable` |
| 检查实际状态 | `/etc/init.d/crproxy status` |
| 恢复仅面板 | `rm -f /etc/crproxy/full && /etc/init.d/crproxy restart` |

- `full`：以本机为网关的主 LAN 设备无需手动设代理。公网 IPv4 TCP 按 AI/GFW 规则选择 PROXY，否则直连。保留原厂小米域名例外、内网及路由器管理入口。普通 IPv4 TCP/UDP 53 和主网发给本路由器 `br-lan` 链路本地 IPv6 地址的 TCP/UDP 53 共用 DNS 分流；不修改 DHCP、原厂 DNS 或客户端配置。不接管一般 IPv6 上网流量；QUIC 和其他公网 IPv4 UDP 需另启下方 B2。应用自带加密 DNS 可能绕过分流。
- `bypass`：暂不接管新连接，**包括原应代理的请求也可能直连**。运行中检测内存、DNS（`www.baidu.com`）和当前节点 HTTPS（`www.gstatic.com/generate_204`），失败暂停续租并清空租约，恢复后重试。守护进程意外中断后，内核租约最长约 30 秒过期；已建立连接或已缓存解析可能需重连或等待过期。`stopped` 则先排查启动依赖、端口、内存、LAN 地址和规则，再启动服务。
- 验收时从主网客户端分别访问规则命中站和直连站，检查面板连接出站、`iptables -t nat -nvL CRPROXY_NAT` 及有 IPv6 时的 `ip6tables -t nat -nvL PREROUTING` 计数。仅面板可用或节点测延迟成功不能证明设备已分流。单设备试跑需先切回仅面板。

### B2：主网 IPv4 UDP 分流（可选）

v0.3.0 已包含 B2，只有在 `full` 模式下才会生效。切回面板不会删除 `udp` 标记，重新开启主网分流时会沿用该设置。需要支持 system TUN 的核心、`/dev/net/tun`、Lua CJSON、策略路由和 iptables mangle/MARK。默认安装及单设备试跑不启用。在路由器 SSH 中按需执行，重启服务后已有连接可能需要重连。

| 操作 | 命令 |
| --- | --- |
| 启用 B2 | `touch /etc/crproxy/udp && /etc/init.d/crproxy restart` |
| 查看状态 | `/etc/init.d/crproxy status` |
| 只撤回 B2，保留 TCP 和 DNS | `rm -f /etc/crproxy/udp && /etc/init.d/crproxy restart` |

- `full` 且 `udp=tun` 表示 UDP 租约生效。`udp=bypass` 表示 UDP 暂不接管，TCP/DNS 看首行状态。故障时流量可能直连。检查 `ip -s link show crudp0` 和 `iptables -t mangle -nvL CRPROXY_UDP`，并在面板核对 `tun/udp-in` 的实际出站。CR8808 实机短测中，NTP 走 direct，Google 和 Cloudflare 强制 HTTP/3 走 PROXY；尚未验证长期稳定性。
- 仅将来自 `br-lan` 的符合条件的公网 IPv4 UDP 送入同一核心。排除 DNS、DHCP、内网和已有 NAT 映射。UDP 443 尝试识别 QUIC 域名，结合 DNS 反查复用 AI/GFW 规则，未识别或未命中时直连。若访问超时，先对比客户端默认解析与路由器解析结果。
- 使用 `crudp0`（`198.18.254.1/30`）、标记位 `0x40000000`、路由表和优先级 `10214`，不替换系统默认路由。启动冲突时跳过 B2。UDP 会话上限 128，空闲超时 30 秒；分片、游戏和语音通话可能受影响。
- B2 的 Go 软目标为 14 MiB，不是进程内存上限。UDP 独立租约为 20 秒，可用内存低于 16000 KiB 时暂停，恢复至 18000 KiB 且路径检查通过再续租。`udp_low_KiB` 和 `udp_suspensions` 分别记录续租时的最低可用内存和 UDP 独立暂停次数，重启服务后清零。

## 构建与源码

开发机需要 Python 3.12+、Go（脚本指定 go1.27.5）、GitHub CLI、Node.js 24 及 Corepack。构建阶段会拉取固定版本并校验源码，安装阶段不需要这些开发工具。

```sh
python3 -B build.py --panel
python3 -B build.py --release release
```

第二条命令要求目标目录不存在，默认生成适用于本地文件服务的命令：只在受信任的主 LAN 通过 SSH 客户端所在电脑的 8000 端口提供 `release/`，运行本地生成的 `command.txt`。发布其他版本时，用 `--base-url` 指定固定 HTTPS 下载目录，以本次生成的新摘要和命令为准。

[本版本发布附件](https://github.com/ZephyrFu/CR880X-sing-box/releases/tag/v0.3.0) 的 `upstream-sources.tar.gz` 包含 Go 模块原始源码归档、Zashboard 源码及规则原文。仓库包含修改与构建脚本：自定义 sing-box 注册入口、Clash API 认证组订阅路由、面板登录及订阅管理页和启动校验、路由器安装、分流及服务脚本。

## 上游与许可

- [sing-box 1.14.11](https://github.com/SagerNet/sing-box) © 2022 nekohasekai，定制核心按 GPL-3.0-or-later 分发，见 [上游声明](LICENSE.sing-box) 与 [GPLv3](LICENSE)。
- [Zashboard v3.30.0](https://github.com/Zephyruso/zashboard) © 2024 Zephyruso，MIT，见 [LICENSE.zashboard](LICENSE.zashboard)。本项目替换登录页面和启动入口，并注入订阅管理路由、导航和页面。
- [Loyalsoldier/v2ray-rules-dat 202612272203](https://github.com/Loyalsoldier/v2ray-rules-dat/releases/tag/202612272203) 的 `gfw.txt` 转为本地 JSON 域名后缀快照，见 [LICENSE.rules](LICENSE.rules)。不自动更新。

本项目为非官方适配，修改版日期 2026-12-28。其他第三方组件保留各自的许可及版权声明。

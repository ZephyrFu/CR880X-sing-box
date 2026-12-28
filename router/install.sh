#!/bin/sh
set -eu
umask 077
base=${1:?missing download URL}
home=/etc/crproxy
init=/etc/init.d/crproxy
lock=/tmp/crproxy-install.lock

die() {
    echo "$1" >&2
    exit 1
}

unused() {
    for path in "$home" "$init" /tmp/crproxy; do
        if [ -e "$path" ] || [ -L "$path" ]; then die "已存在 $path，拒绝覆盖。"; fi
    done
}

preflight() {
    [ "$(id -u)" = 0 ] && [ -t 0 ] && [ -t 1 ] || die '请在 root SSH 交互终端运行。'
    unused
    [ "$(uname -m)" = armv7l ] || die '仅支持 ARMv7。'
    for cmd in awk grep tr openssl tar gzip ip iptables iptables-save netstat df readlink usleep cut rmdir sync; do
        command -v "$cmd" >/dev/null || die "缺少 $cmd"
    done
    model=$(cat /tmp/sysinfo/model /proc/xiaoqiang/model /proc/device-tree/model /etc/xiaoqiang_version 2>/dev/null | tr '\000' '\n' | grep -Ei '(^|[^[:alnum:]])CR880[0-9]([^[:alnum:]]|$)' || :)
    [ -n "$model" ] || die '无法识别 CR880X 机型，已停止。'
    [ -s /etc/ssl/certs/ca-certificates.crt ] && [ -s /lib/functions/procd.sh ] && [ -x /etc/rc.common ] || die '缺少 CA 或 procd。'
    cidr=$(ip -4 addr show br-lan | awk '$1=="inet" {print $2}')
    [ "$(printf '%s\n' "$cidr" | awk 'END{print NR}')" = 1 ] && [ -n "$cidr" ] || die '需要 br-lan 上唯一的 IPv4 地址。'
    lan=${cidr%/*}
    [ "$(df -k /overlay | awk 'END{print $4}')" -gt 16500 ] || die '闪存可用空间不足 16500 KiB。'
    [ "$(awk '/^MemAvailable:/{print $2}' /proc/meminfo)" -gt 49000 ] || die '内存可用空间不足 49000 KiB。'
    ports=$(netstat -ln)
    if printf '%s\n' "$ports" | grep -Eq ':(19090|1053|12345) '; then die '端口冲突。'; fi
    iptables -t nat -S prerouting_lan_rule >/dev/null || die '缺少 fw3 LAN 链。'
    rules=$(iptables-save)
    case "$rules" in *CRPROXY*) die '已有 CRPROXY 规则。' ;; esac
}

cleanup() {
    cd /
    if [ -n "$stage" ]; then rm -rf "$stage"; fi
    if [ -n "$work" ]; then rm -rf "$work"; fi
    if [ "$committed" = 0 ] && [ -n "$owner" ] && [ "$(cat "$home/owner" 2>/dev/null)" = "$owner" ]; then
        echo '安装失败，正在回退。' >&2
        if [ "$installed" = 1 ] && ! "$init" stop; then
            echo '停止失败，保留文件以便排查。' >&2
        else
            rm -f "$init"
            rm -rf "$home"
        fi
    fi
    rmdir "$lock"
}

fetch() {
    case "$1" in configure|templates.json) target=$work ;; *) target=$stage ;; esac
    echo "下载并校验 $1"
    (ulimit -f $(( $3 / 512 + 1 )); curl -q -fsSL --proto '=http,https' --connect-timeout 10 --max-time 240 --max-filesize "$3" -o "$target/$1" "$base/$1")
    hash=$(openssl dgst -sha256 "$target/$1")
    [ "${hash##* }" = "$2" ] || die "$1 校验失败。"
}

status_code() {
    curl -q -s --noproxy '*' --max-time 3 -o /dev/null -w '%{http_code}' "$@"
}

preflight
mkdir "$lock" || die '已有安装任务或残留锁。'
work= stage= owner= installed=0 committed=0
trap cleanup EXIT
trap 'exit 1' INT TERM HUP
work=$(mktemp -d /tmp/crsetup.XXXXXX)
stage=$(mktemp -d /etc/crsetup.XXXXXX)
cd "$work"
# DOWNLOADS
chmod 700 configure
./configure "$cidr"
rm -f configure templates.json
printf '%s\n' "$rules" > rules.v4
unset rules
(cd / && tar -czf "$stage/factory.tar.gz" "${work#/}/rules.v4" etc/config/firewall etc/config/dhcp etc/config/network etc/firewall.user etc/rc.local)
cp lan owner "$stage/"
printf 'a\n' > "$stage/current"
chmod 600 "$stage"/*
mkdir "$stage/a"
cp panel.json trial.json subscriptions.json "$stage/a/"
chmod 600 "$stage/a/"*
unused
owner=$(cat owner)
mv "$stage" "$home"
stage=
cp "$home/crproxy" "$home/init"
chmod 700 "$home/init"
mv "$home/init" "$init"
installed=1
"$init" start
url="http://$lan:19090"
for n in 1 2 3 4 5 6 7 8 9 10; do
    if [ "$(status_code "$url/proxies")" = 401 ]; then break; fi
    sleep 1
done
[ "$(status_code "$url/proxies")" = 401 ] || die '匿名鉴权未通过。'
printf 'Authorization: Bearer %s\n' "$(cat key)" > auth
[ "$(status_code -H @auth "$url/proxies/PROXY")" = 200 ] || die '节点组鉴权未通过。'
[ "$(status_code -H @auth "$url/crproxy/subscriptions")" = 200 ] || die '订阅接口未就绪。'
[ "$(status_code "$url/ui/")" = 200 ] || die '面板未就绪。'
status=$("$init" status)
[ "${status%%[[:space:]]*}" = panel ] || die '面板进程未保持运行。'
printf '管理面板：%s/ui/\n管理密码：%s\n' "$url" "$(cat key)"
echo '请保存密码。仅面板已启动，未接管家庭流量，未启用自启。'
committed=1

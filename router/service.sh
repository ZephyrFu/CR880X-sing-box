#!/bin/sh
set -eu
umask 077
home=/etc/crproxy
run=/tmp/crproxy
cidr=$(cat "$home/lan")
lan=${cidr%/*}

iptables() { command iptables -w 2 "$@"; }
ip6tables() { command ip6tables -w 2 "$@"; }

check_lan() {
    [ "$(ip -4 addr show br-lan | awk '$1=="inet" {print $2}')" = "$cidr" ]
}

valid_client() {
    awk -v ip="$1" -v lan="$lan" -v mask="${cidr#*/}" '
        function ipv4(s, a, i, n) {
            if (split(s, a, "[.]") != 4) exit 1
            for (i=1; i<=4; i++) {
                if (a[i] !~ /^(0|[1-9][0-9]?[0-9]?)$/ || a[i]+0 > 255) exit 1
                n = n * 256 + a[i]
            }
            return n
        }
        BEGIN {
            size = 1
            for (i=mask; i<32; i++) size *= 2
            host = ipv4(lan)
            base = int(host/size)*size
            client = ipv4(ip)
            exit !(client > base && client < base+size-1 && client != host)
        }'
}
export GOMEMLIMIT=12MiB GOMAXPROCS=2 SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
private_nets='0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 198.18.0.0/15 224.0.0.0/3'
udp_mark=0x40000000/0x40000000
udp_table=10214
udp=0

api_rule() {
    iptables "$1" INPUT -d "$lan" -p tcp --dport 19090 -j CRPROXY_API
}

api_guard() {
    iptables -N CRPROXY_API
    iptables -A CRPROXY_API -i lo -j ACCEPT
    iptables -A CRPROXY_API -i br-lan -s "$cidr" -j ACCEPT
    iptables -A CRPROXY_API -j DROP
    api_rule -I
    api_rule -C
}

redirect_rule() {
    set -- "$1" prerouting_lan_rule -i br-lan -s "$client"
    if [ -f "$run/full" ]; then
        set -- "$@" -m set --match-set CRPROXY_OK src
    fi
    iptables -t nat "$@" -j CRPROXY_NAT
}

input_rule() {
    iptables "$1" INPUT -d "$lan" -p "$2" -m multiport --dports "$3" -j CRPROXY_IN
}

redirect_guard() {
    iptables -N CRPROXY_IN || return 1
    if [ -f "$run/full" ]; then
        iptables -A CRPROXY_IN -i lo -p udp --dport 1053 -j ACCEPT || return 1
    fi
    iptables -A CRPROXY_IN -i br-lan -s "$client" -m conntrack --ctstate DNAT -j ACCEPT &&
        iptables -A CRPROXY_IN -j DROP && input_rule -I tcp 1053,12345 && input_rule -I udp 1053
}

redirect_client() {
    iptables -t nat -N CRPROXY_NAT || return 1
    for proto in tcp udp; do
        iptables -t nat -A CRPROXY_NAT -p "$proto" --dport 53 -j REDIRECT --to-ports 1053 || return 1
    done
    iptables -t nat -A CRPROXY_NAT -m addrtype --dst-type LOCAL -j RETURN || return 1
    for net in $private_nets; do
        iptables -t nat -A CRPROXY_NAT -d "$net" -j RETURN || return 1
    done
    iptables -t nat -A CRPROXY_NAT -p tcp -j REDIRECT --to-ports 12345 && redirect_rule -A
}

remove_chain() {
    if iptables -t "$1" -S "$2" >/dev/null 2>&1; then
        iptables -t "$1" -F "$2"
        iptables -t "$1" -X "$2"
    fi
}

dns6_rules() {
    for proto in tcp udp; do
        ip6tables "$1" INPUT -d "$lan6" -p "$proto" --dport 1053 -j CRPROXY_IN6 || [ "$1" = -D ] || return 1
        ip6tables -t nat "$1" PREROUTING -i br-lan -d "$lan6" -p "$proto" --dport 53 \
            -m set --match-set CRPROXY_DNS6 dst -j DNAT --to-destination "[$lan6]:1053" || [ "$1" = -D ] || return 1
    done
}

setup_dns6() {
    lan6=$(ip -6 addr show dev br-lan scope link | awk '$1=="inet6" && !/tentative|dadfailed/ {split($2,a,"/"); print a[1]; exit}')
    [ -n "$lan6" ] || return 0
    if ip6tables -S CRPROXY_IN6 >/dev/null 2>&1; then return 1; fi
    ipset create CRPROXY_DNS6 hash:ip family inet6 hashsize 64 maxelem 1 timeout 30 &&
        echo "$lan6" > "$run/lan6" &&
        ip6tables -N CRPROXY_IN6 &&
        ip6tables -A CRPROXY_IN6 -i lo -p udp -j ACCEPT &&
        ip6tables -A CRPROXY_IN6 -i br-lan -m conntrack --ctstate DNAT -j ACCEPT &&
        ip6tables -A CRPROXY_IN6 -j DROP && dns6_rules -I
}

udp_policy() {
    ip -4 rule "$1" pref "$udp_table" iif br-lan fwmark "$udp_mark" lookup "$udp_table"
}

udp_hook() {
    iptables -t mangle "$1" PREROUTING -i br-lan -s "$cidr" -p udp \
        -m set --match-set CRPROXY_OK src -m set --match-set CRPROXY_UDP_OK src -j CRPROXY_UDP
}

udp_forward() {
    iptables "$1" forwarding_lan_rule -i br-lan -s "$cidr" -o crudp0 -p udp -m mark --mark "$udp_mark" -j ACCEPT
}

udp_guard() {
    iptables "$1" INPUT ! -i lo -d 198.18.254.1 -j DROP
}

udp_preflight() {
    [ -c /dev/net/tun ] && [ ! -e /sys/class/net/crudp0 ] &&
        [ "$(cat /proc/sys/net/ipv4/ip_forward)" = 1 ] &&
        [ "$(cat /proc/sys/net/ipv4/conf/all/rp_filter)" = 0 ] &&
        [ "$(cat /proc/sys/net/ipv4/conf/default/rp_filter)" = 0 ] || return 1
    rules=$(ip -4 rule show) || return 1
    routes=$(ip -4 route show table all) || return 1
    marks=$(iptables -t mangle -S) || return 1
    if echo "$rules" | grep -Eq "^$udp_table:|lookup $udp_table($| )|fwmark" ||
        echo "$routes" | grep -Eq "table $udp_table($| )|198[.]18[.]254[.]" ||
        echo "$marks" | grep -Eq 'CRPROXY_UDP|MARK|--mark' ||
        ipset list CRPROXY_UDP_OK >/dev/null 2>&1; then return 1; fi
    iptables -S forwarding_lan_rule >/dev/null &&
        ip -4 route get 198.18.254.1 | grep -q ' via '
}

udp_main() {
    routes=$(ip -4 route show table main) || return 1
    printf '%s\n' "$routes" | grep -v ' dev crudp0 '
}

udp_chain() {
    nets=$(awk '$1 ~ /^[0-9]/ { print $1 }' "$1") || return 1
    iptables -t mangle -A CRPROXY_UDP -p udp -m multiport --dports 53,67,68 -j RETURN || return 1
    iptables -t mangle -A CRPROXY_UDP -m addrtype ! --dst-type UNICAST -j RETURN || return 1
    for net in $private_nets 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 198.51.100.0/24 203.0.113.0/24 $nets; do
        iptables -t mangle -A CRPROXY_UDP -d "$net" -j RETURN || return 1
    done
    iptables -t mangle -A CRPROXY_UDP -m conntrack --ctdir ORIGINAL ! --ctstate SNAT,DNAT,INVALID,UNTRACKED \
        -j MARK --set-xmark "$udp_mark"
}

udp_setup() {
    udp_preflight || return 1
    ipset create CRPROXY_UDP_OK hash:net family inet hashsize 64 maxelem 1 timeout 20 || return 1
    touch "$run/udp" || return 1
    udp_guard -I && udp_forward -A && iptables -t mangle -N CRPROXY_UDP || return 1
    udp_main > "$run/main.before" && udp_chain "$run/main.before" || return 1
    udp_policy add && udp_hook -A && ip -4 rule show > "$run/udp.rules" || return 1
    udp=1
}

udp_cleanup() {
    udp=0
    [ -e "$run/udp" ] || return 0
    ipset flush CRPROXY_UDP_OK 2>/dev/null || :
    udp_hook -D 2>/dev/null || :
    udp_policy del 2>/dev/null || :
    ip -4 route del default dev crudp0 table "$udp_table" 2>/dev/null || :
    udp_forward -D 2>/dev/null || :
    remove_chain mangle CRPROXY_UDP || :
    ipset destroy CRPROXY_UDP_OK 2>/dev/null || :
    udp_guard -D 2>/dev/null || :
    rm -f "$run/udp" "$run/udp.dirty" "$run/main.next"
    unset udp_candidate
}

udp_path() {
    [ -e /sys/class/net/crudp0 ] &&
        ip -4 route show table "$udp_table" | awk 'NR == 1 && $1 == "default" && $2 == "dev" && $3 == "crudp0" && !/linkdown/ { ok=1 } END { exit !(ok && NR == 1) }' &&
        [ "$(ip -4 rule show)" = "$(cat "$run/udp.rules")" ] &&
        udp_hook -C && udp_forward -C && udp_guard -C
}

udp_wan_change() {
    reserved=$(ip -4 route show table main match 198.18.254.1/32) || return 1
    if printf '%s\n' "$reserved" | grep -v ' dev crudp0 ' | grep -qv '^default via '; then return 1; fi
    marks=$(iptables -t mangle -S) || return 1
    if printf '%s\n' "$marks" | grep -v '^-A CRPROXY_UDP ' | grep -Eq 'MARK|--mark'; then return 1; fi
    # Only the gateway, source address and connected prefix of the same WAN may change.
    awk '
        FNR == 1 { file++; gateway="" }
        $1 == "default" {
            if ($2 != "via" || $4 != "dev" || $5 == "br-lan" || ($0 ~ /linkdown|nexthop/)) exit 1
            if (!wan) wan=$5
            if (!gateway) gateway=$3
            if (wan != $5 || gateway != $3) exit 1
            $3="GW"
            for (i=6; i<NF; i++) if ($i == "src") $(i+1)="ADDR"
        }
        $2 == "dev" && $3 == wan && $4 == "proto" && $5 == "kernel" && $6 == "scope" && $7 == "link" && $8 == "src" {
            if ($1 !~ /^[0-9]/ || $1 ~ /^198[.]18[.]254[.]/ || $0 ~ /linkdown/) exit 1
            connected[file]++
            $1="WAN"; $9="ADDR"
        }
        { count[$0] += (file == 1 ? 1 : -1) }
        END {
            if (file != 2 || !gateway || connected[1] != 1 || connected[2] != 1) exit 1
            for (line in count) if (count[line]) exit 1
        }' "$run/main.before" "$run/main.next"
}

udp_ready() {
    if ! udp_path || ! current_routes=$(udp_main) || [ -z "$current_routes" ]; then
        unset udp_candidate
        return 1
    fi
    if [ ! -e "$run/udp.dirty" ] && [ "$current_routes" = "$(cat "$run/main.before")" ]; then
        unset udp_candidate
        return 0
    fi
    [ "${1:-}" = renew ] || return 1
    if [ "${udp_candidate:-}" != "$current_routes" ]; then
        udp_candidate=$current_routes
        return 1
    fi
    unset udp_candidate
    # Never renew a partially rebuilt chain, even if the old WAN comes back.
    printf '%s\n' "$current_routes" > "$run/main.next" && udp_wan_change &&
        ipset flush CRPROXY_UDP_OK && touch "$run/udp.dirty" &&
        iptables -t mangle -F CRPROXY_UDP && udp_chain "$run/main.next" &&
        udp_path && [ "$(udp_main)" = "$current_routes" ] &&
        mv "$run/main.next" "$run/main.before" && rm -f "$run/udp.dirty" && return 0
    rm -f "$run/main.next"
    return 1
}

udp_lease() {
    if [ "$available" -lt "${udp_floor:-16000}" ]; then
        unset udp_candidate
        return 1
    fi
    udp_ready renew && ipset -exist add CRPROXY_UDP_OK "$cidr" timeout 20
}

udp_renew() {
    [ "$udp" = 1 ] || return 0
    if ! udp_lease; then
        ipset flush CRPROXY_UDP_OK 2>/dev/null || :
        if [ "${udp_floor:-16000}" = 16000 ]; then udp_failures=$(( ${udp_failures:-0} + 1 )); fi
        udp_floor=18000
    else
        udp_floor=16000
    fi
    if [ -z "${udp_low:-}" ] || [ "$available" -lt "$udp_low" ]; then
        udp_low=$available
    elif [ "$udp_last" = "$udp_floor" ]; then
        return 0
    fi
    udp_last=$udp_floor
    echo "udp_low_KiB=$udp_low udp_suspensions=${udp_failures:-0}" > "$run/udp.stats"
}

bypass() {
    unset udp_candidate
    if [ -e "$run/udp" ]; then ipset flush CRPROXY_UDP_OK 2>/dev/null || :; fi
    ipset flush CRPROXY_OK
    if [ -s "$run/lan6" ]; then ipset flush CRPROXY_DNS6; fi
}

unroute() {
    if [ -s "$run/lan6" ]; then
        lan6=$(cat "$run/lan6")
        dns6_rules -D 2>/dev/null || :
        ip6tables -F CRPROXY_IN6 2>/dev/null || :
        ip6tables -X CRPROXY_IN6 2>/dev/null || :
        ipset destroy CRPROXY_DNS6 || :
    fi
    if [ -s "$run/client" ]; then
        client=$(cat "$run/client")
        redirect_rule -D 2>/dev/null || :
        remove_chain nat CRPROXY_NAT
    fi
    if [ -f "$run/full" ]; then ipset destroy CRPROXY_OK || :; fi
}

end_trial() {
    input_rule -D tcp 1053,12345 2>/dev/null || :
    input_rule -D udp 1053 2>/dev/null || :
    remove_chain filter CRPROXY_IN
    rm -f "$run/client"
}

alive() {
    [ -s "$run/pid" ] && [ "$(readlink /proc/$(cat "$run/pid")/exe)" = "$run/core" ]
}

stop_core() {
    if alive; then
        pid=$(cat "$run/pid")
        kill "$pid" 2>/dev/null || :
        wait "$pid" 2>/dev/null || :
    fi
    rm -f "$run/pid" "$run/status"
}

leave_mode() {
    if [ -f "$run/full" ]; then bypass || :; fi
    stop_core
    udp_cleanup
    unroute
    end_trial
    rm -f "$run/full" "$run/lan6" "$run/udp.stats" "$run/full.json"
    unset lan6 udp_floor udp_last udp_low udp_failures next_dns
}

cleanup() {
    leave_mode
    api_rule -D 2>/dev/null || :
    remove_chain filter CRPROXY_API
    rm -rf "$run"
}

ready() {
    alive && api_rule -C && [ "$(curl -s --max-time 2 -o /dev/null -w '%{http_code}' "http://$lan:19090/version")" = 401 ]
}

launch() {
    if [ "$1" = full ] && [ "$udp" = 1 ]; then
        if launch_core "$@" && ip -4 route add default dev crudp0 table "$udp_table" && udp_path; then
            return 0
        fi
        stop_core
        udp_cleanup
    fi
    launch_core "$@"
}

launch_core() {
    slot=
    if [ -f "$home/current" ]; then
        slot=${2:-$(cat "$home/current")}
        case "$slot" in a|b) ;; *) return 1 ;; esac
    fi
    config=$1
    if [ "$config" = full ]; then config=trial; fi
    config="$home/${slot:+$slot/}$config.json"
    if [ "$1" = full ] && { [ -s "$run/lan6" ] || [ "$udp" = 1 ]; }; then
        lua - "$config" "${lan6:-}" "$udp" > "$run/full.json" <<'LUA' || return 1
local json = require('cjson')
local cfg = json.decode(assert(io.open(arg[1])):read('*a'))
local dns = cfg.route.rules[1]
assert(dns.action == 'hijack-dns' and dns.inbound == 'dns-in')
if arg[2] ~= '' then
    dns.inbound = {'dns-in', 'dns6-in'}
    table.insert(cfg.inbounds, {type='direct', tag='dns6-in', listen=arg[2]..'%br-lan', listen_port=1053})
end
if arg[3] == '1' then
    table.insert(cfg.inbounds, {type='tun', tag='udp-in', interface_name='crudp0', address={'198.18.254.1/30'},
        mtu=1500, stack='system', auto_route=false, auto_redirect=false, dns_mode='disabled',
        udp_mapping='address_and_port_dependent', udp_filtering='address_and_port_dependent',
        udp_nat_max=128, udp_timeout='30s'})
    table.insert(cfg.route.rules, 2, {inbound='udp-in', network='udp', port=443, action='sniff',
        sniffer={'quic'}, timeout='300ms'})
end
io.write(json.encode(cfg))
LUA
        config="$run/full.json"
    fi
    CRPROXY_MODE=$1 CRPROXY_SLOT=$slot "$run/core" -c "$config" >/dev/null 2>&1 &
    echo $! > "$run/pid"
    for delay in 1 2 3 4 5 6 7 8; do
        usleep 250000
        ready && return 0
    done
    return 1
}

verified() {
    for n in 1 2 3 4 5 6 7 8 9 10 11 12; do
        [ ! -e "$run/stop" ] && alive || return 1
        if [ -s "$run/verified" ] && [ "$(cat "$run/verified")" = "$(cat "$run/apply")" ]; then
            ready && check_lan && return 0
        fi
        usleep 250000
    done
    return 1
}

dns_ready() {
    # A www.baidu.com via the same UDP listener used by LAN clients.
    lua - "$lan" "${lan6:-}" <<'LUA'
local socket = require('socket')
local function check(s, addr)
    s:settimeout(2)
    assert(s:setpeername(addr, 1053))
    assert(s:send('\018\052\001\000\000\001\000\000\000\000\000\000\003www\005baidu\003com\000\000\001\000\001'))
    local r = s:receive()
    if not r or #r < 12 or r:sub(1,2) ~= '\018\052' or r:byte(3) < 128 or r:byte(4) % 16 ~= 0 or r:sub(7,8) == '\000\000' then os.exit(1) end
end
check(socket.udp(), arg[1])
if arg[2] ~= '' then check(socket.udp6(), arg[2]..'%br-lan') end
LUA
}

proxy_ready() {
    printf 'Authorization: Bearer %s\n' "$(jsonfilter -i "$config" -e '@.experimental.clash_api.secret')" |
        curl -q -fs --noproxy '*' --max-time 5 -o /dev/null -H @- \
        "http://$lan:19090/proxies/PROXY/delay?timeout=4000&url=https%3A%2F%2Fwww.gstatic.com%2Fgenerate_204"
}

redirect_ready() {
    ready && check_lan && redirect_rule -C && input_rule -C tcp 1053,12345 && input_rule -C udp 1053 || return 1
    if [ -s "$run/lan6" ]; then
        lan6=$(cat "$run/lan6")
        dns6_rules -C
    fi
}

leased() {
    redirect_ready && ipset test CRPROXY_OK "$lan" >/dev/null 2>&1 || return 1
    if [ -s "$run/lan6" ]; then ipset test CRPROXY_DNS6 "$lan6" >/dev/null 2>&1; fi
}

renew() {
    redirect_ready || return 1
    now=$(cut -d. -f1 /proc/uptime)
    available=$(awk '/^MemAvailable:/{print $2}' /proc/meminfo)
    if [ "$available" -lt 12000 ] ||
        { [ "$now" -ge "${next_dns:-0}" ] && ! dns_ready; } ||
        { [ "$now" -ge "$next_probe" ] && ! proxy_ready; }; then
        next_probe=0
        next_dns=0
        bypass
        publish_status bypass
        return
    fi
    if [ "$now" -ge "${next_dns:-0}" ]; then next_dns=$((now + 12)); fi
    if [ "$now" -ge "$next_probe" ]; then next_probe=$((now + 60)); fi
    # A dead or hung supervisor cannot leave new connections redirected indefinitely.
    if [ -s "$run/lan6" ]; then ipset -exist add CRPROXY_DNS6 "$lan6" timeout 30; fi
    ipset -exist add CRPROXY_OK "$cidr" timeout 30
    udp_renew
    publish_status full
}

apply_update() {
    candidate=$(cat "$home/next")
    rm -f "$run/verified"
    if [ "$mode" = full ]; then bypass; next_probe=0; next_dns=0; fi
    stop_core
    if launch "$mode" "$candidate" && verified && mv "$home/next" "$home/current"; then
        sync
        rm -f "$run/apply"
    else
        stop_core
        mv "$run/apply" "$run/failed"
        [ ! -e "$run/stop" ] || return 0
        launch "$mode"
    fi
    rmdir "$run/lock"
}

full_preflight() {
    for cmd in lua ipset jsonfilter; do command -v "$cmd" >/dev/null || return 1; done
    lua -e 'require("socket")' && iptables -t nat -S prerouting_lan_rule >/dev/null || return 1
    if netstat -ln | grep -Eq ':(1053|12345) '; then return 1; fi
    if iptables-save | grep -Eq 'CRPROXY_(IN|NAT)'; then return 1; fi
}

start_mode() {
    mode=$1
    export GOMEMLIMIT=$base_limit
    if [ "$mode" = full ]; then
        client=$cidr
        ipset create CRPROXY_OK hash:net family inet hashsize 64 maxelem 1 timeout 30 &&
            touch "$run/full" && echo "$client" > "$run/client" &&
            redirect_guard && redirect_client && setup_dns6 || return 1
        if [ -f "$home/udp" ]; then
            export GOMEMLIMIT=14MiB
            udp_setup || udp_cleanup
        fi
        next_probe=0
    fi
    launch "$mode"
}

publish_status() {
    udp_state=off
    if [ "$1" != panel ] && [ "$1" != trial ] && [ -f "$home/udp" ]; then
        udp_state=bypass
        if [ "$1" = full ] && [ "$udp" = 1 ] && [ "$udp_floor" = 16000 ]; then udp_state=tun; fi
    fi
    echo "$1 $udp_state" > "$run/status.tmp" && mv "$run/status.tmp" "$run/status"
}

switch_mode() {
    target=$(cat "$run/switch")
    previous=$mode
    rm -f "$run/switch.failed"
    if [ "$target" = full ] && ! full_preflight; then
        touch "$run/switch.failed"
    elif [ "$target" != "$mode" ]; then
        leave_mode
        [ ! -e "$run/stop" ] || return 0
        if start_mode "$target" && persist_mode; then
            sync
        else
            leave_mode
            [ ! -e "$run/stop" ] || return 0
            start_mode "$previous"
            touch "$run/switch.failed"
        fi
    fi
}

persist_mode() {
    case "$mode" in
        full) redirect_ready && touch "$home/full" ;;
        panel) rm -f "$home/full" ;;
    esac
}

startup_memory() {
    [ "$(awk '/^MemAvailable:/{print $2}' /proc/meminfo)" -gt 46000 ]
}

boot_ready() {
    local dev
    [ -f /tmp/boot_check_done ] && startup_memory && check_lan || return 1
    for dev in wl0 wl1; do
        [ -d "/sys/class/net/br-lan/brif/$dev" ] &&
            [ "$(cat "/sys/class/net/$dev/operstate")" = up ] || return 1
    done
    [ "$(cat /sys/class/net/eth0/carrier 2>/dev/null)" = 1 ] &&
        ip -4 route show default dev eth0 | grep -q '^default via '
}

wait_boot() {
    local since= now
    while :; do
        now=$(cut -d. -f1 /proc/uptime)
        if boot_ready; then
            since=${since:-$now}
            if [ "$now" -ge 90 ] && [ $((now - since)) -ge 10 ]; then return 0; fi
        else
            since=
        fi
        sleep 5
    done
}

supervise() {
    base_limit=$GOMEMLIMIT
    mode=panel
    if [ -f "$home/full" ]; then
        mode=full
        full_preflight
    fi
    check_lan
    startup_memory
    if netstat -ln | grep -Eq ':19090 '; then exit 1; fi
    if iptables-save | grep -q CRPROXY; then exit 1; fi
    mkdir "$run"
    trap cleanup EXIT
    rm -f "$home"/.write-* "$home/a"/.write-* "$home/b"/.write-* "$home/next"
    trap 'exit 0' HUP INT TERM
    gzip -dc "$home/sing-box-panel.gz" > "$run/core"
    chmod 700 "$run/core"
    tar -xzf "$home/zashboard.tar.gz" -C "$run"
    test -s "$run/ui/index.html"
    api_guard
    start_mode "$mode"
    while [ ! -e "$run/stop" ]; do
        alive && api_rule -C && check_lan || exit 1
        switched=0
        if [ -s "$run/switch" ]; then
            switch_mode
            switched=1
        elif [ -s "$run/apply" ]; then
            apply_update
        elif [ -s "$run/request" ]; then
            mv "$run/request" "$run/client"
            client=$(cat "$run/client")
            stop_core
            redirect_guard
            launch trial
            redirect_client
            deadline=$(( $(cut -d. -f1 /proc/uptime) + 180 ))
            while [ ! -e "$run/stop" ] && [ "$(cut -d. -f1 /proc/uptime)" -lt "$deadline" ]; do
                redirect_ready || break
                publish_status trial
                sleep 2
            done
            unroute
            stop_core
            end_trial
            [ ! -e "$run/stop" ] || break
            api_rule -C
            launch panel
            rmdir "$run/lock"
        fi
        [ ! -e "$run/stop" ] || break
        if [ "$mode" = full ]; then
            renew
        else
            publish_status panel
        fi
        if [ "$switched" = 1 ]; then
            rm -f "$run/switch"
            rmdir "$run/lock"
        fi
        sleep 3
    done
}

case "$1" in
    boot) wait_boot; supervise ;;
    run) supervise ;;
    stop)
        if [ -d "$run" ]; then
            touch "$run/stop"
            for n in 1 2 3 4 5 6 7 8 9 10; do
                [ -d "$run" ] || exit 0
                sleep 1
            done
            exit 1
        fi ;;
    cleanup) cleanup ;;
    status)
        if ! alive; then echo stopped; exit 0; fi
        ready
        if [ -f "$run/full" ]; then
            client=$cidr
            if leased; then echo full; else echo bypass; fi
            if [ -f "$home/udp" ]; then
                if [ -f "$run/udp" ] && udp_ready && ipset test CRPROXY_UDP_OK "$lan" >/dev/null 2>&1; then
                    echo udp=tun
                else
                    echo udp=bypass
                fi
                if [ -s "$run/udp.stats" ]; then cat "$run/udp.stats"; fi
            fi
        elif [ -f "$run/client" ]; then
            echo "trial $(cat "$run/client")"
        else
            echo panel
        fi
        awk '/^(VmRSS|VmHWM|MemAvailable):/{print $1,$2,$3}' /proc/$(cat "$run/pid")/status /proc/meminfo ;;
    trial)
        ready
        check_lan
        case "$2" in ''|*[!0-9.]*) exit 1 ;; esac
        valid_client "$2"
        mkdir "$run/lock" || exit 1
        if [ -e "$run/client" ] || [ -e "$run/request" ] || [ -e "$run/stop" ] ||
            netstat -ln | grep -Eq ':(1053|12345) ' ||
            ! { echo "$2" > "$run/request.tmp" && mv "$run/request.tmp" "$run/request"; }; then
            rmdir "$run/lock"
            exit 1
        fi
        for n in 1 2 3 4 5 6 7 8; do
            sleep 1
            client=$2
            if redirect_rule -C 2>/dev/null; then echo "trial $client 180s"; exit 0; fi
        done
        exit 1 ;;
    *) exit 2 ;;
esac

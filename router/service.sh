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
    iptables -N CRPROXY_IN
    if [ -f "$run/full" ]; then
        iptables -A CRPROXY_IN -i lo -p udp --dport 1053 -j ACCEPT
    fi
    iptables -A CRPROXY_IN -i br-lan -s "$client" -m conntrack --ctstate DNAT -j ACCEPT
    iptables -A CRPROXY_IN -j DROP
    input_rule -I tcp 1053,12345
    input_rule -I udp 1053
}

redirect_client() {
    iptables -t nat -N CRPROXY_NAT
    for proto in tcp udp; do
        iptables -t nat -A CRPROXY_NAT -p "$proto" --dport 53 -j REDIRECT --to-ports 1053
    done
    iptables -t nat -A CRPROXY_NAT -m addrtype --dst-type LOCAL -j RETURN
    for net in 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 198.18.0.0/15 224.0.0.0/3; do
        iptables -t nat -A CRPROXY_NAT -d "$net" -j RETURN
    done
    iptables -t nat -A CRPROXY_NAT -p tcp -j REDIRECT --to-ports 12345
    redirect_rule -A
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
    ipset create CRPROXY_DNS6 hash:ip family inet6 hashsize 64 maxelem 1 timeout 30
    echo "$lan6" > "$run/lan6"
    ip6tables -N CRPROXY_IN6
    ip6tables -A CRPROXY_IN6 -i lo -p udp -j ACCEPT
    ip6tables -A CRPROXY_IN6 -i br-lan -m conntrack --ctstate DNAT -j ACCEPT
    ip6tables -A CRPROXY_IN6 -j DROP
    dns6_rules -I
}

bypass() {
    ipset flush CRPROXY_OK
    if [ -s "$run/lan6" ]; then ipset flush CRPROXY_DNS6; fi
}

unroute() {
    if [ -f "$run/full" ]; then bypass || :; fi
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
    rm -f "$run/pid"
}

cleanup() {
    unroute
    stop_core
    end_trial
    api_rule -D 2>/dev/null || :
    remove_chain filter CRPROXY_API
    rm -rf "$run"
}

ready() {
    alive && api_rule -C && [ "$(curl -s --max-time 2 -o /dev/null -w '%{http_code}' "http://$lan:19090/version")" = 401 ]
}

launch() {
    slot=
    if [ -f "$home/current" ]; then
        slot=${2:-$(cat "$home/current")}
        case "$slot" in a|b) ;; *) return 1 ;; esac
    fi
    config=$1
    if [ "$config" = full ]; then config=trial; fi
    config="$home/${slot:+$slot/}$config.json"
    if [ "$1" = full ] && [ -s "$run/lan6" ]; then
        lua - "$config" "$lan6" > "$run/full.json" <<'LUA' || return 1
local json = require('cjson')
local cfg = json.decode(assert(io.open(arg[1])):read('*a'))
local dns = cfg.route.rules[1]
assert(dns.action == 'hijack-dns' and dns.inbound == 'dns-in')
dns.inbound = {'dns-in', 'dns6-in'}
table.insert(cfg.inbounds, {type='direct', tag='dns6-in', listen=arg[2]..'%br-lan', listen_port=1053})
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
    if [ "$(awk '/^MemAvailable:/{print $2}' /proc/meminfo)" -lt 12000 ] ||
        { [ "$now" -ge "${next_dns:-0}" ] && ! dns_ready; } ||
        { [ "$now" -ge "$next_probe" ] && ! proxy_ready; }; then
        next_probe=0
        next_dns=0
        bypass
        return
    fi
    if [ "$now" -ge "${next_dns:-0}" ]; then next_dns=$((now + 12)); fi
    if [ "$now" -ge "$next_probe" ]; then next_probe=$((now + 60)); fi
    # A dead or hung supervisor cannot leave new connections redirected indefinitely.
    if [ -s "$run/lan6" ]; then ipset -exist add CRPROXY_DNS6 "$lan6" timeout 30; fi
    ipset -exist add CRPROXY_OK "$cidr" timeout 30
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

supervise() {
    mode=panel
    if [ -f "$home/full" ]; then
        mode=full
        for cmd in lua ipset jsonfilter; do command -v "$cmd" >/dev/null; done
        lua -e 'require("socket")'
        iptables -t nat -S prerouting_lan_rule >/dev/null
        if netstat -ln | grep -Eq ':(1053|12345) '; then exit 1; fi
    fi
    check_lan
    [ "$(awk '/^MemAvailable:/{print $2}' /proc/meminfo)" -gt 46000 ]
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
    if [ "$mode" = full ]; then
        ipset create CRPROXY_OK hash:net family inet hashsize 64 maxelem 1 timeout 30
        touch "$run/full"
        client=$cidr
        echo "$client" > "$run/client"
        redirect_guard
        redirect_client
        setup_dns6
        next_probe=0
    fi
    launch "$mode"
    while [ ! -e "$run/stop" ]; do
        alive && api_rule -C && check_lan || exit 1
        if [ -s "$run/apply" ]; then
            apply_update
        elif [ "$mode" = full ]; then
            renew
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
        sleep 3
    done
}

case "$1" in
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
        [ ! -e "$run/client" ] && [ ! -e "$run/request" ] || exit 1
        if netstat -ln | grep -Eq ':(1053|12345) '; then exit 1; fi
        mkdir "$run/lock" || exit 1
        if ! { echo "$2" > "$run/request.tmp" && mv "$run/request.tmp" "$run/request"; }; then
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

#!/bin/sh
set -eu
umask 077
home=/etc/crproxy
run=/tmp/crproxy
cidr=$(cat "$home/lan")
lan=${cidr%/*}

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

trial_rule() {
    iptables -t nat "$1" prerouting_lan_rule -i br-lan -s "$client" -j CRPROXY_NAT
}

input_rule() {
    iptables "$1" INPUT -d "$lan" -p "$2" -m multiport --dports "$3" -j CRPROXY_IN
}

trial_guard() {
    iptables -N CRPROXY_IN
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
    trial_rule -A
}

remove_chain() {
    if iptables -t "$1" -S "$2" >/dev/null 2>&1; then
        iptables -t "$1" -F "$2"
        iptables -t "$1" -X "$2"
    fi
}

unroute() {
    if [ -s "$run/client" ]; then
        client=$(cat "$run/client")
        trial_rule -D 2>/dev/null || :
        remove_chain nat CRPROXY_NAT
    fi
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
    slot=${2:-$(cat "$home/current")}
    case "$slot" in a|b) ;; *) return 1 ;; esac
    CRPROXY_MODE=$1 CRPROXY_SLOT=$slot "$run/core" -c "$home/$slot/$1.json" >/dev/null 2>&1 &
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

apply_update() {
    candidate=$(cat "$home/next")
    rm -f "$run/verified"
    stop_core
    if launch panel "$candidate" && verified && mv "$home/next" "$home/current"; then
        sync
        rm -f "$run/apply"
    else
        stop_core
        mv "$run/apply" "$run/failed"
        [ ! -e "$run/stop" ] || return 0
        launch panel
    fi
    rmdir "$run/lock"
}

supervise() {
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
    launch panel
    while [ ! -e "$run/stop" ]; do
        alive && api_rule -C && check_lan || exit 1
        if [ -s "$run/apply" ]; then
            apply_update
        elif [ -s "$run/request" ]; then
            mv "$run/request" "$run/client"
            client=$(cat "$run/client")
            stop_core
            trial_guard
            launch trial
            redirect_client
            deadline=$(( $(cut -d. -f1 /proc/uptime) + 180 ))
            while [ ! -e "$run/stop" ] && [ "$(cut -d. -f1 /proc/uptime)" -lt "$deadline" ]; do
                ready && check_lan && trial_rule -C && input_rule -C tcp 1053,12345 && input_rule -C udp 1053 || break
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
        if [ -f "$run/client" ]; then echo "trial $(cat "$run/client")"; else echo panel; fi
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
            if trial_rule -C 2>/dev/null; then echo "trial $client 180s"; exit 0; fi
        done
        exit 1 ;;
    *) exit 2 ;;
esac

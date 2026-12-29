import subprocess
import tempfile
import unittest
from pathlib import Path


class ServiceTest(unittest.TestCase):
    def run_shell(self, body):
        source = Path(__file__).with_name('service.sh').read_text()
        functions = source[source.index('check_lan()'):source.index('\ncase "$1" in')]
        functions = functions.replace('/sys/class/net/', 'net/').replace('/tmp/boot_check_done', 'boot_check_done')
        with tempfile.TemporaryDirectory() as directory:
            script = '''set -eu
home=$PWD/config
run=$PWD/run
cidr=192.168.10.1/24
lan=${cidr%/*}
mkdir "$home" "$run"
iptables() { echo "iptables $*" >> calls; }
ip6tables() { echo "ip6tables $*" >> calls; test "$1" != -S; }
ipset() { echo "ipset $*" >> calls; }
''' + functions + '\n' + body
            subprocess.run(['sh', '-c', script], cwd=directory, check=True)

    def test_boot_readiness(self):
        self.run_shell('''
ip() {
    case "$*" in
        '-4 addr show br-lan') echo "inet $cidr" ;;
        '-4 route show default dev eth0') echo "$route" ;;
        *) return 1 ;;
    esac
}
awk() {
    if [ "${2:-}" = /proc/meminfo ]; then echo "$available"; else command awk "$@"; fi
}
blocked() { if boot_ready; then exit 1; fi; }
available=50000 route='default via 192.168.2.2'
mkdir -p net/br-lan/brif/wl0 net/br-lan/brif/wl1 net/wl0 net/wl1 net/eth0
echo up > net/wl0/operstate
echo up > net/wl1/operstate
echo 1 > net/eth0/carrier
blocked
touch boot_check_done
boot_ready
available=46000
blocked
available=46001
route=
blocked
route='default via 192.168.1.1'
echo 0 > net/eth0/carrier
blocked
echo 1 > net/eth0/carrier
echo down > net/wl1/operstate
blocked
echo up > net/wl1/operstate
boot_ready
rmdir net/br-lan/brif/wl0
blocked
test ! -e calls
''')

    def test_boot_stability(self):
        self.run_shell('''
cut() { echo "$uptime"; }
sleep() {
    uptime=$((uptime + $1))
    test "$uptime" -lt 300
}
boot_ready() { return 0; }
uptime=40
wait_boot
test "$uptime" = 90
boot_ready() { test "$uptime" != 95; }
wait_boot
test "$uptime" = 110
wait_boot
test "$uptime" = 120
test ! -e calls
''')

    def test_init_boot_command(self):
        init = Path(__file__).with_name('crproxy').read_text()
        self.run_shell(init + '''
procd_open_instance() { :; }
procd_close_instance() { :; }
procd_set_param() { echo "$*" >> calls; }
for action in boot start restart; do
    start_service
done
test "$(grep -cx 'command /bin/sh /etc/crproxy/service.sh boot' calls)" = 1
test "$(grep -cx 'command /bin/sh /etc/crproxy/service.sh run' calls)" = 2
''')

    def test_lease(self):
        self.run_shell('''
redirect_ready() { return 0; }
awk() { echo 30000; }
dns_ready() { return "$dns"; }
proxy_ready() { return "$proxy"; }
next_probe=0 dns=0 proxy=1
renew
test "$(cat calls)" = 'ipset flush CRPROXY_OK'
proxy=0
renew
test "$(tail -1 calls)" = 'ipset -exist add CRPROXY_OK 192.168.10.1/24 timeout 30'
dns=1 next_dns=0
renew
test "$(tail -1 calls)" = 'ipset flush CRPROXY_OK'
test "$next_probe" = 0
''')

    def test_scope_and_cleanup(self):
        self.run_shell('''
client=192.168.10.4
redirect_rule -A
test "$(cat calls)" = 'iptables -t nat -A prerouting_lan_rule -i br-lan -s 192.168.10.4 -j CRPROXY_NAT'
touch "$run/full"
client=$cidr
echo "$client" > "$run/client"
redirect_guard
redirect_client
unroute
grep -q -- '-i br-lan -s 192.168.10.1/24 -m conntrack --ctstate DNAT -j ACCEPT' calls
for op in -A -D; do
    grep -q -- "$op prerouting_lan_rule -i br-lan -s $cidr -m set --match-set CRPROXY_OK src -j CRPROXY_NAT" calls
done
test "$(grep -c 'REDIRECT --to-ports 1053' calls)" = 2
test "$(tail -1 calls)" = 'ipset destroy CRPROXY_OK'
''')

    def test_link_local_dns(self):
        self.run_shell('''
ip() { echo '    inet6 fe80::1234/64 scope link'; }
touch "$run/full"
setup_dns6
test "$(cat "$run/lan6")" = fe80::1234
redirect_ready() { return 0; }
awk() { echo 30000; }
dns_ready() { return 0; }
proxy_ready() { return 0; }
next_probe=0
renew
grep -q 'ipset -exist add CRPROXY_DNS6 fe80::1234 timeout 30' calls
unroute
for op in -I -D; do
    for proto in tcp udp; do
        grep -qF -- "$op PREROUTING -i br-lan -d fe80::1234 -p $proto --dport 53 -m set --match-set CRPROXY_DNS6 dst -j DNAT --to-destination [fe80::1234]:1053" calls
    done
done
grep -q 'ipset destroy CRPROXY_DNS6' calls
''')

    def test_udp_scope_and_cleanup(self):
        self.run_shell('''
udp_preflight() { return 0; }
ip() { echo "ip $*" >> calls; }
udp_setup
test "$udp" = 1
grep -qF -- '-i br-lan -s 192.168.10.1/24 -p udp -m set --match-set CRPROXY_OK src -m set --match-set CRPROXY_UDP_OK src' calls
grep -qF -- '--dports 53,67,68 -j RETURN' calls
grep -qF -- '-d 192.168.0.0/16 -j RETURN' calls
grep -qF -- '--ctdir ORIGINAL' calls
grep -qF -- '-o crudp0 -p udp -m mark' calls
grep -qF -- 'INPUT ! -i lo -d 198.18.254.1 -j DROP' calls
for op in add del; do
    if [ "$op" = del ]; then udp_cleanup; udp_cleanup; fi
    test "$(grep -cF "rule $op pref 10214 iif br-lan fwmark $udp_mark lookup 10214" calls)" = 1
done
test "$udp" = 0
test ! -e "$run/udp"
test "$(grep -c 'ipset destroy CRPROXY_UDP_OK' calls)" = 1
''')

    def test_udp_failure_and_recovery(self):
        self.run_shell('''
udp=1
touch "$run/udp"
udp_ready() { test "$valid" = 1; }
valid=1 available=15999
udp_renew
test "$(tail -1 calls)" = 'ipset flush CRPROXY_UDP_OK'
available=17000
udp_renew
test "$(tail -1 calls)" = 'ipset flush CRPROXY_UDP_OK'
available=18000
udp_renew
test "$(tail -1 calls)" = 'ipset -exist add CRPROXY_UDP_OK 192.168.10.1/24 timeout 20'
valid=0
udp_renew
test "$(tail -1 calls)" = 'ipset flush CRPROXY_UDP_OK'
grep -q 'udp_low_KiB=15999 udp_suspensions=2' "$run/udp.stats"
! grep -q 'flush CRPROXY_OK' calls
bypass
test "$(tail -1 calls)" = 'ipset flush CRPROXY_OK'
''')

    def test_udp_wan_renewal(self):
        self.run_shell('''
udp=1 available=25000
udp_path() { test "${path_ok:-1}" = 1; }
old='default via 10.0.0.1 dev eth0 proto static src 10.0.0.3
default via 10.0.0.1 dev eth0 metric 50
10.0.0.0/23 dev eth0 proto kernel scope link src 10.0.0.3
192.168.10.0/24 dev br-lan proto kernel scope link src 192.168.10.1'
new='default via 10.5.0.1 dev eth0 proto static src 10.5.0.7
default via 10.5.0.1 dev eth0 metric 50
192.168.10.0/24 dev br-lan proto kernel scope link src 192.168.10.1
10.5.0.0/24 dev eth0 proto kernel scope link src 10.5.0.7'
echo "$old" > "$run/main.before"
ip() {
    case "$*" in
        *'main match'*) echo 'default via 10.5.0.1 dev eth0'; echo '198.18.254.0/30 dev crudp0 scope link' ;;
        *main) echo "$live"; echo '198.18.254.0/30 dev crudp0 scope link' ;;
        *) return 1 ;;
    esac
}
live=$new
if udp_ready; then exit 1; fi
test ! -e calls
udp_renew
test "$udp_floor" = 18000
path_ok=0
udp_renew
path_ok=1
udp_renew
test "$(cat "$run/main.before")" = "$old"
available=15000
udp_renew
available=25000
udp_renew
test "$udp_floor" = 18000
if grep -q -- '-F CRPROXY_UDP' calls; then exit 1; fi
udp_renew
test "$udp_floor" = 16000
test "$(cat "$run/main.before")" = "$new"
grep -q -- '-d 10.5.0.0/24 -j RETURN' calls
! grep -q -- '-d 10.0.0.0/23' calls
! grep -q -- '-d 198.18.254.0/30' calls
test "$(tail -1 calls)" = 'ipset -exist add CRPROXY_UDP_OK 192.168.10.1/24 timeout 20'
udp_renew
test "$(grep -c -- '-F CRPROXY_UDP' calls)" = 1
for live in "$(echo "$new" | sed s/eth0/eth1/g)" "$new
10.8.0.0/16 dev vpn0" "$(echo "$new" | grep -v '^default')"; do
    udp_renew
    udp_renew
    test "$udp_floor" = 18000
    test "$(cat "$run/main.before")" = "$new"
    test ! -e "$run/main.next"
done
test "$(grep -c -- '-F CRPROXY_UDP' calls)" = 1
live=$old
iptables() { echo "iptables $*" >> calls; test "$3" != -A || test "${fail:-0}" = 0; }
fail=1
udp_renew
udp_renew
test -e "$run/udp.dirty"
test "$(cat "$run/main.before")" = "$new"
live=$new
fail=0
udp_renew
test "$udp_floor" = 18000
udp_renew
test "$udp_floor" = 16000
test ! -e "$run/udp.dirty"
! grep -q 'flush CRPROXY_OK' calls
''')

    def test_udp_partial_setup_and_fallback(self):
        self.run_shell('''
udp_preflight() { return 1; }
udp_setup || udp_cleanup
test ! -f calls
ip() { echo "ip $*" >> calls; return 1; }
udp_preflight() { return 0; }
udp_setup || udp_cleanup
test ! -e "$run/udp"
grep -q 'ipset destroy CRPROXY_UDP_OK' calls
udp=1
launch_core() { echo "launch $udp $*" >> calls; }
stop_core() { echo stop >> calls; }
launch full b
grep -q 'launch 1 full b' calls
test "$(tail -1 calls)" = 'launch 0 full b'
''')

    def test_udp_slot_update(self):
        self.run_shell('''
mode=full udp=1
touch "$run/udp" "$run/apply"
mkdir "$run/lock"
echo a > "$home/current"
echo b > "$home/next"
stop_core() { echo stop >> calls; }
launch_core() { echo "start $1 ${2:-$(cat "$home/current")}" >> calls; }
ip() { echo "ip $*" >> calls; }
udp_path() { return 0; }
verified() { return 1; }
apply_update
test "$(head -1 calls)" = 'ipset flush CRPROXY_UDP_OK'
test "$(cat "$home/current")" = a
grep -q 'start full b' calls
grep -q 'start full a' calls
test "$(grep -c 'route add default dev crudp0 table 10214' calls)" = 2
! grep -q 'ipset -exist add' calls
''')

    def test_switch_round_trip(self):
        self.run_shell('''
base_limit=$GOMEMLIMIT mode=panel
touch "$home/udp"
ip() { echo "ip $*" >> calls; }
full_preflight() { return 0; }
redirect_ready() { return 0; }
udp_preflight() { return 0; }
udp_path() { return 0; }
udp_ready() { return 0; }
launch_core() { echo "launch $1 $GOMEMLIMIT" >> calls; }
sync() { :; }
echo full > "$run/switch"
switch_mode
test -f "$home/full" && test -f "$run/udp"
grep -q 'launch full 14MiB' calls
available=2000000
udp_renew
grep -q 'udp_low_KiB=2000000' "$run/udp.stats"
publish_status full
test "$(cat "$run/status")" = 'full tun'
available=15000
udp_renew
publish_status full
test "$(cat "$run/status")" = 'full bypass'
publish_status bypass
test "$(cat "$run/status")" = 'bypass bypass'
echo panel > "$run/switch"
switch_mode
publish_status panel
test "$(cat "$run/status")" = 'panel off'
test "$mode" = panel
test ! -e "$home/full"
test ! -e "$run/full"
test ! -e "$run/udp"
test -f "$home/udp"
test "$(tail -1 calls)" = 'launch panel 12MiB'
''')

    def test_switch_preflight_and_start_failure(self):
        self.run_shell('''
base_limit=$GOMEMLIMIT mode=panel
full_preflight() { return "$blocked"; }
ip() { :; }
launch() { echo "launch $1" >> calls; test "$1" = panel; }
echo full > "$run/switch"
blocked=1
switch_mode
test ! -e calls
test -f "$run/switch.failed"
blocked=0
switch_mode
test -f "$run/switch.failed"
test ! -f "$home/full"
test ! -e "$run/full"
test ! -e "$run/client"
grep -q 'ipset destroy CRPROXY_OK' calls
test "$(tail -1 calls)" = 'launch panel'
test "$mode" = panel
''')

    def test_layouts(self):
        self.run_shell('''
ready() { return 0; }
usleep() { wait "$(cat "$run/pid")"; }
printf '%s\\n' '#!/bin/sh' 'echo "$CRPROXY_MODE:$CRPROXY_SLOT:$2" > launched' > "$run/core"
chmod 700 "$run/core"
launch panel
test "$(cat launched)" = "panel::$home/panel.json"
launch full
test "$(cat launched)" = "full::$home/trial.json"
echo a > "$home/current"
launch trial
test "$(cat launched)" = "trial:a:$home/a/trial.json"
launch full b
test "$(cat launched)" = "full:b:$home/b/trial.json"
if launch full invalid; then exit 1; fi
''')


if __name__ == '__main__':
    unittest.main()

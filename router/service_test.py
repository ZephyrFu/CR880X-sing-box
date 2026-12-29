import subprocess
import tempfile
import unittest
from pathlib import Path


class ServiceTest(unittest.TestCase):
    def run_shell(self, body):
        source = Path(__file__).with_name('service.sh').read_text()
        functions = source[source.index('check_lan()'):source.index('\ncase "$1" in')]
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
udp_ready() { return 0; }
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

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

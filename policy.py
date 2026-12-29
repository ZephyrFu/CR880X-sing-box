AI = [
    'chatgpt.com', 'openai.com', 'oaistatic.com', 'oaiusercontent.com',
    'claude.ai', 'claude.com', 'claudeusercontent.com', 'anthropic.com',
    'gemini.google.com', 'aistudio.google.com', 'generativelanguage.googleapis.com',
    'copilot.microsoft.com', 'githubcopilot.com', 'cursor.com', 'cursor.sh',
    'perplexity.ai', 'grok.com', 'x.ai',
]

# https://core.telegram.org/resources/cidr.txt (IPv4)
TELEGRAM_IPV4 = [
    '91.105.192.0/23', '91.108.4.0/22', '91.108.8.0/22', '91.108.12.0/22',
    '91.108.16.0/22', '91.108.20.0/22', '91.108.56.0/22', '149.154.160.0/20',
    '185.76.151.0/24',
]

RESERVED = {'PROXY', 'GLOBAL', 'DIRECT', 'direct', 'REJECT', 'dns-in', 'tcp-in', 'test-in',
            '__proto__', 'constructor', 'prototype'}

def base_config():
    groups = ['ai', 'gfw']
    return {
        'log': {'level': 'warn'},
        'inbounds': [
            {'type': 'socks', 'tag': 'test-in', 'listen': '127.0.0.1', 'listen_port': 10808},
            {'type': 'direct', 'tag': 'dns-in', 'listen': '127.0.0.1', 'listen_port': 1053},
        ],
        'outbounds': [{'type': 'direct', 'tag': 'direct'}],
        'dns': {
            'servers': [
                {'tag': 'domestic', 'type': 'udp', 'server': '223.5.5.5'},
                {'tag': 'remote', 'type': 'https', 'server': '1.1.1.1', 'detour': 'PROXY',
                 'tls': {'enabled': True, 'server_name': 'cloudflare-dns.com'}},
            ],
            'rules': [{'rule_set': groups, 'action': 'route', 'server': 'remote'}],
            'final': 'domestic', 'cache_capacity': 1024, 'reverse_mapping': True,
        },
        'route': {
            'default_domain_resolver': 'domestic',
            'rule_set': [
                {'type': 'inline', 'tag': 'ai', 'rules': [{'domain_suffix': AI}]},
                {'type': 'local', 'tag': 'gfw', 'format': 'source', 'path': 'gfw.json'},
            ],
            'rules': [
                {'inbound': 'dns-in', 'action': 'hijack-dns'},
                {'rule_set': groups, 'action': 'route', 'outbound': 'PROXY'},
            ],
            'final': 'direct',
        },
    }

def router_settings(c, trial, lan='', secret=''):
    controller = f'{lan}:19090' if lan else ''
    c['route']['rule_set'][1]['path'] = '/etc/crproxy/gfw.json'
    c['experimental'] = {
        'cache_file': {'enabled': True, 'path': '/etc/crproxy/selection.db'},
        'clash_api': {'external_controller': controller, 'external_ui': '/tmp/crproxy/ui',
                      'secret': secret, 'access_control_allow_origin': ['http://' + controller] if lan else []},
    }
    c['inbounds'] = []
    if trial:
        c['inbounds'] = [
            {'type': 'direct', 'tag': 'dns-in', 'listen': lan, 'listen_port': 1053},
            {'type': 'redirect', 'tag': 'tcp-in', 'listen': lan, 'listen_port': 12345},
        ]
        c['route']['rules'][1:1] = [
            {'ip_cidr': TELEGRAM_IPV4, 'action': 'route', 'outbound': 'PROXY'},
            {'inbound': 'tcp-in', 'action': 'sniff', 'sniffer': ['tls', 'http'], 'timeout': '500ms'},
        ]
        c['dns']['servers'].append({'type': 'udp', 'tag': 'local-dns', 'server': '127.0.0.1'})
        c['dns']['rules'].insert(0, {'domain_suffix': ['lan', 'local', 'in-addr.arpa', 'ip6.arpa'],
                                    'action': 'route', 'server': 'local-dns'})
        c['dns']['final'] = 'local-dns'
    return c

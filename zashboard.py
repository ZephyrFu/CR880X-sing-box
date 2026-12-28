"""Integrate the router subscription view into the pinned Zashboard v3.30.0 tree."""

import shutil
from pathlib import Path


def integrate(src: Path):
    root = src / 'src'

    def patch(path, *changes):
        file = root / path
        code = file.read_text()
        for anchor, addition in changes:
            if code.count(anchor) != 1 or addition in code:
                raise ValueError(f'Unexpected Zashboard v3.30.0 source: {path}: {anchor!r}')
            code = code.replace(anchor, anchor + addition)
        file.write_text(code)

    patch('constant/index.ts',
          ('  GlobeAltIcon,\n', '  RssIcon,\n'),
          ("  proxies = 'proxies',\n", "  subscriptions = 'subscriptions',\n"),
          ('  [ROUTE_NAME.proxies]: GlobeAltIcon,\n', '  [ROUTE_NAME.subscriptions]: RssIcon,\n'))
    patch('router/index.ts',
          ("import ProxiesPage from '@/views/ProxiesPage.vue'\n",
           "import Subscriptions from '@/views/Subscriptions.vue'\n"),
          ('    component: ProxiesPage,\n  },\n',
           "  {\n    path: 'subscriptions',\n    name: ROUTE_NAME.subscriptions,\n"
           "    component: Subscriptions,\n  },\n"))
    for lang, proxies in [('en', 'Proxies'), ('zh', '代理'), ('zh-tw', '代理'), ('ru', 'Прокси')]:
        patch(f'i18n/{lang}.ts', (f"  proxies: '{proxies}',\n", "  subscriptions: '订阅',\n"))
    shutil.copyfile(Path(__file__).with_name('Subscriptions.vue'), root / 'views/Subscriptions.vue')

"""Integrate router controls and subscriptions into the pinned Zashboard v3.30.0 tree."""

import shutil
from pathlib import Path


def integrate(src: Path):
    root = src / 'src'

    def patch(path, *changes, replace=False):
        file = root / path
        code = file.read_text()
        for anchor, addition in changes:
            if code.count(anchor) != 1 or addition in code:
                raise ValueError(f'Unexpected Zashboard v3.30.0 source: {path}: {anchor!r}')
            code = code.replace(anchor, addition if replace else anchor + addition)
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
    patch('router/index.ts',
          ('    router.push({ name: ROUTE_NAME.setup, query: to.query })',
           '    return { name: ROUTE_NAME.setup, query: to.query, replace: true }'), replace=True)
    for lang, proxies in [('en', 'Proxies'), ('zh', '代理'), ('zh-tw', '代理'), ('ru', 'Прокси')]:
        patch(f'i18n/{lang}.ts', (f"  proxies: '{proxies}',\n", "  subscriptions: '订阅',\n"))
    shutil.copyfile(Path(__file__).with_name('Subscriptions.vue'), root / 'views/Subscriptions.vue')
    shutil.copyfile(Path(__file__).with_name('RouterControl.vue'), root / 'components/controls/RouterControl.vue')
    patch('components/controls/ProxiesCtrl.tsx',
          ("import CtrlsBar from '../common/CtrlsBar.vue'\n",
           "import { isRouterBackend } from '@/main'\n"
           "import { activeBackend } from '@/store/setup'\n"
           "import RouterControl from './RouterControl.vue'\n"),
          ('      const modeSelect = ',
           'isRouterBackend(activeBackend.value)\n'
           "        ? <RouterControl key={activeBackend.value.uuid} class={isLargeCtrlsBar.value ? 'w-40' : 'w-24'} />\n"
           '        : '))
    # RulesCtrl remounts when the list crosses the virtual scrolling threshold. Keep drafts on the page.
    shutil.copyfile(Path(__file__).with_name('CustomRules.vue'), root / 'components/rules/CustomRules.vue')
    patch('views/RulesPage.vue',
          ('    :style="isRuleTable ? padding : undefined"\n  >\n',
           '    <CustomRules v-if="isRouterBackend(activeBackend)" :key="activeBackend.uuid" '
           'v-model="customOpen" />\n'),
          ("import RulesCtrl from '@/components/controls/RulesCtrl'\n",
           "import CustomRules from '@/components/rules/CustomRules.vue'\n"
           "import { isRouterBackend } from '@/main'\n"
           "import { activeBackend } from '@/store/setup'\n"),
          ("provide('expandedRule', expandedRule)\n",
           "const customOpen = ref(false)\nprovide('openCustomRules', () => { customOpen.value = true })\n"))
    patch('components/controls/RulesCtrl.tsx',
          ("import CtrlsBar from '../common/CtrlsBar.vue'\n",
           "import { inject } from 'vue'\n"
           "import { isRouterBackend } from '@/main'\n"
           "import { activeBackend } from '@/store/setup'\n"),
          ('    const settingsModel = ref(false)\n',
           "    const openCustomRules = inject<() => void>('openCustomRules')\n"),
          ('      const settingsModal = (\n        <>\n',
           '          {isRouterBackend(activeBackend.value) && (\n'
           '            <button class="btn btn-sm shrink-0" onClick={openCustomRules}>自定义规则</button>\n'
           '          )}\n'))
    menu = 'components/settings/backend/BackendSwitch.vue'
    patch(menu,
          ("import BackendStatusDot from '@/components/common/BackendStatusDot.vue'\n",
           "import { isRouterBackend, returnToLogin } from '@/main'\n"),
          ('  Cog6ToothIcon,\n', '  ArrowRightOnRectangleIcon,\n'),
          ("            {{ backendList.length ? $t('manageBackends') : $t('addBackend') }}\n          </button>\n",
           '''          <button
            v-if="isRouterBackend(activeBackend)"
            class="hover:bg-base-200 flex flex-none items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm transition-colors"
            @click="logout"
            @mouseenter="closeActions"
          >
            <ArrowRightOnRectangleIcon class="h-4 w-4 flex-none opacity-60" />
            退出登录
          </button>
'''),
          ("  setActiveBackend(uuid)\n  close()\n}\n",
           '''
const logout = async () => {
  if (!isRouterBackend(activeBackend.value)) return
  close()
  setActiveBackend('')
  backendList.value = backendList.value.filter(item => !isRouterBackend(item))
  await nextTick()
  localStorage.removeItem('setup/active-uuid')
  returnToLogin()
}
'''))

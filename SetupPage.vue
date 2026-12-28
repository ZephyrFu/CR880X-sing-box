<template>
  <main class="bg-base-200/50 text-base-content flex h-full w-full overflow-auto p-5">
    <form class="bg-base-100 border-base-border m-auto w-96 max-w-full rounded-xl border p-6" @submit.prevent="login">
      <div class="mb-6 flex items-center gap-3">
        <div class="bg-primary text-primary-content grid size-11 shrink-0 place-items-center rounded-xl">
          <WifiIcon class="size-6" aria-hidden="true" />
        </div>
        <div>
          <h1 class="text-lg font-medium">路由器代理管理</h1>
          <p class="text-base-content/60 text-sm">小米 CR8808 · Zashboard</p>
        </div>
      </div>
      <label class="mb-2 block text-sm font-medium" for="password">管理密码</label>
      <input id="password" v-model="password" autocomplete="current-password" type="password"
        class="input focus:outline-primary h-11 w-full text-base" :class="{ 'input-error': error }"
        required placeholder="请输入管理密码" :disabled="busy" aria-describedby="error" />
      <p id="error" class="text-error min-h-8 pt-1 text-sm" role="alert">{{ error }}</p>
      <button class="btn btn-primary h-11 w-full" type="submit" :disabled="busy || !password">
        {{ busy ? '登录中…' : '登录' }}
      </button>
    </form>
  </main>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { WifiIcon } from '@heroicons/vue/24/outline'
import { useRouter } from 'vue-router'
import { probeBackend } from '@/assembly/probe'
import { ROUTE_NAME } from '@/constant'
import { syncSettingsFromCore } from '@/helper/auto-import-settings'
import { addBackend, backendList, setActiveBackend, updateBackend } from '@/store/setup'
import type { Backend } from '@/types'

const router = useRouter()
const password = ref('')
const busy = ref(false)
const error = ref('')

async function login() {
  if (busy.value || !password.value) return
  busy.value = true
  error.value = ''
  const backend: Omit<Backend, 'uuid'> = {
    type: 'clash', protocol: location.protocol === 'https:' ? 'https' : 'http',
    host: location.hostname, port: location.port || (location.protocol === 'https:' ? '443' : '80'),
    password: password.value, label: '小米 CR8808', secondaryPath: '',
  }
  try {
    const result = await probeBackend({ ...backend, uuid: '' }, 8000, undefined, true)
    if (!result.ok) {
      error.value = result.kind === 'unauthorized' ? '管理密码不正确，请重新输入' : '暂时无法连接路由器，请稍后重试'
      return
    }
    const saved = backendList.value.find(item => item.type === backend.type &&
      item.protocol === backend.protocol && item.host === backend.host &&
      item.port === backend.port && !item.secondaryPath)
    if (saved) {
      updateBackend(saved.uuid, { ...saved, ...backend })
      setActiveBackend(saved.uuid)
    } else {
      addBackend(backend)
    }
    await router.replace({ name: ROUTE_NAME.proxies })
    await syncSettingsFromCore().catch(() => {})
  } finally {
    busy.value = false
  }
}
</script>

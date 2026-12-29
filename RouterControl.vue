<template>
  <button type="button" class="btn btn-sm shrink-0 flex-nowrap gap-1 px-1 font-normal"
    :class="{ 'btn-primary btn-soft': state?.enabled }" aria-label="主网代理开关"
    :aria-pressed="state?.enabled" :disabled="locked" @click="toggle">
    <PowerIcon class="h-4 w-4 shrink-0" aria-hidden="true" />
    <span role="status" class="flex flex-col leading-tight">
      <span>{{ status[0] }}</span>
      <span v-if="status[1]" class="text-xs leading-none">{{ status[1] }}</span>
    </span>
  </button>
</template>

<script setup lang="ts">
import { showConfirmDialog } from '@/helper/confirm-dialog'
import { isRouterBackend } from '@/main'
import { activeBackend } from '@/store/setup'
import { PowerIcon } from '@heroicons/vue/24/outline'
import { useDocumentVisibility } from '@vueuse/core'
import { computed, onBeforeUnmount, ref, watch } from 'vue'

const modes = { panel: '代理已关', full: '代理已开', bypass: '回退直连', trial: '单机试跑' }
type Control = {
  enabled: boolean
  mode: keyof typeof modes
  udp: 'off' | 'tun' | 'bypass'
  busy: boolean
  pending: boolean
  failed: boolean
}

const state = ref<Control>()
const message = ref<string[]>([])
const confirming = ref(false)
let target: boolean | undefined
let deadline = 0
let timer: number | undefined
let generation = 0

const locked = computed(() => confirming.value || !state.value || state.value.pending ||
  state.value.busy || state.value.mode === 'trial')
const status = computed(() => {
  const s = state.value
  if (!s) return message.value
  if (s.pending) return ['切换中…']
  const mode = modes[s.mode]
  if (s.failed) return ['切换失败', mode]
  if (s.busy && s.mode !== 'trial') return ['配置忙', mode]
  if (s.mode === 'full' && s.udp !== 'off') return [mode, s.udp === 'tun' ? 'UDP 分流' : 'UDP 回退']
  return [mode]
})

function invalidate() {
  window.clearTimeout(timer)
  return ++generation
}

async function sync(enabled?: boolean) {
  const id = invalidate()
  const backend = activeBackend.value
  if (document.hidden || !isRouterBackend(backend)) return
  const write = enabled !== undefined
  if (write) {
    target = enabled
    deadline = Date.now() + 30000
    state.value = undefined
    message.value = ['切换中…']
  }
  try {
    const response = await fetch('/crproxy/control', {
      method: write ? 'POST' : 'GET', mode: 'same-origin', redirect: 'error', cache: 'no-store',
      headers: { Authorization: `Bearer ${backend.password}`, 'Content-Type': 'application/json' },
      body: write ? JSON.stringify({ enabled }) : undefined, signal: AbortSignal.timeout(4000),
    })
    if (id !== generation) return
    if (!response.ok) {
      const errors: Record<number, string[]> = {
        401: ['认证失败'], 403: ['认证失败'], 404: ['旧版核心', '不支持'], 409: ['配置忙'],
      }
      if (!errors[response.status]) throw new Error()
      state.value = undefined
      message.value = errors[response.status]
      target = undefined
      deadline = 0
      return
    }
    if (write) return
    const s: Control = await response.json()
    if (id !== generation) return
    if (!Object.keys(modes).includes(s.mode) || !['off', 'tun', 'bypass'].includes(s.udp) ||
      ![s.enabled, s.busy, s.pending, s.failed].every(value => typeof value === 'boolean')) throw new Error()
    if (s.pending) {
      if (!deadline) deadline = Date.now() + 30000
      if (Date.now() >= deadline) {
        state.value = undefined
        message.value = ['切换超时']
        return
      }
    } else {
      if (target !== undefined && s.enabled !== target && !s.failed && s.mode !== 'trial' && Date.now() < deadline) {
        message.value = ['切换中…']
        return
      }
      target = undefined
      deadline = 0
    }
    state.value = s
  } catch {
    if (id !== generation) return
    state.value = undefined
    message.value = ['状态未知']
  } finally {
    if (id === generation && !document.hidden) {
      timer = window.setTimeout(() => sync(), write || Date.now() < deadline ? 1500 : 15000)
    }
  }
}

async function toggle() {
  if (locked.value || !state.value) return
  const id = invalidate()
  confirming.value = true
  const enabled = !state.value.enabled
  const action = enabled ? '开启' : '关闭'
  const { confirmed } = await showConfirmDialog({
    title: `${action}主网代理`,
    message: `确定${action}主网代理吗？这会影响主网所有设备。切换时部分连接可能中断，面板会自动重连。`,
    confirmText: `确认${action}`,
  })
  if (id !== generation) return
  confirming.value = false
  sync(confirmed ? enabled : undefined)
}

watch([activeBackend, useDocumentVisibility()], () => {
  confirming.value = false
  state.value = undefined
  message.value = ['读取中…']
  sync()
}, { immediate: true })
onBeforeUnmount(invalidate)
</script>

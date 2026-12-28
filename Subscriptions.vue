<template>
  <main class="text-base-content size-full overflow-y-auto">
    <div class="mx-auto flex max-w-4xl flex-col gap-4 p-4 sm:p-6"
      :style="isMiddleScreen ? { paddingBottom: `${dockTop + 20}px` } : undefined">
      <header class="flex items-center justify-between gap-3">
        <div>
          <h1 class="text-xl font-semibold">订阅管理</h1>
          <p v-if="state" class="text-base-content/65 mt-1 text-sm">共 {{ state.items.length }} 个订阅</p>
        </div>
        <button class="btn btn-primary" :disabled="locked" @click="open()">
          <PlusIcon class="size-5" />添加订阅
        </button>
      </header>

      <div v-if="status" class="base-container sticky top-2 z-10 flex items-center gap-3 p-4 text-sm" role="status">
        <span v-if="working" class="loading loading-spinner loading-sm shrink-0" />
        <span class="flex-1" :class="{ 'text-error': problem }">{{ status }}</span>
        <button v-if="problem && !working" class="btn btn-sm" @click="readState()">重新读取</button>
      </div>
      <div v-if="state && !state.items.length" class="base-container px-4 py-12 text-center">
        <RssIcon class="text-primary mx-auto mb-3 size-9" />
        <p class="font-medium">暂无订阅</p>
        <p class="text-base-content/65 mt-1 text-sm">添加订阅后，可手动或定时刷新节点。</p>
      </div>

      <article v-for="item in state?.items" :key="item.id" class="base-container p-4 sm:p-5">
        <div class="flex items-start justify-between gap-3">
          <h2 class="min-w-0 font-semibold [overflow-wrap:anywhere]">{{ item.name || '名称已隐藏' }}</h2>
          <span class="badge badge-soft shrink-0" :class="item.error ? 'badge-error' : item.success ? 'badge-success' : ''">
            {{ item.error ? '刷新失败' : item.success ? '已更新' : '待刷新' }}
          </span>
        </div>
        <div class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
          <span>{{ item.count }} 个节点</span>
          <span class="text-base-content/65">跳过 {{ item.skipped }} 个</span>
          <span class="flex items-center gap-1">
            <ClockIcon class="size-4" />{{ item.hours ? period(item.hours) : '定时已关闭' }}
          </span>
        </div>
        <div class="text-base-content/65 mt-3 flex flex-wrap gap-x-6 gap-y-1 text-sm">
          <span>最近尝试：{{ date(item.attempt) }}</span>
          <span>最近成功：{{ date(item.success) }}</span>
        </div>
        <div class="border-base-content/10 mt-4 flex gap-2 border-t pt-3">
          <button class="btn btn-soft btn-primary" :disabled="locked" @click="submit({ action: 'refresh', id: item.id })">
            <ArrowPathIcon class="size-4" />刷新
          </button>
          <button class="btn btn-ghost" :disabled="locked" @click="open(item)">编辑</button>
          <button class="btn btn-ghost text-error ml-auto" :disabled="locked" @click="open(item, true)">删除</button>
        </div>
      </article>
    </div>

    <dialog ref="dialog" class="modal" aria-labelledby="subscription-title" @cancel="clearUrl">
      <form method="dialog" class="modal-box max-w-md" autocomplete="off" @submit.prevent="confirm" @input="invalid = ''">
        <h2 id="subscription-title" class="mb-5 text-lg font-semibold">
          {{ deleting ? '删除订阅' : id ? '编辑订阅' : '添加订阅' }}
        </h2>
        <p v-if="deleting" class="[overflow-wrap:anywhere]">确定删除{{ name ? `“${name}”` : '此订阅' }}及其节点吗？此操作无法撤销。</p>
        <div v-else class="flex flex-col gap-4 text-sm">
          <label>订阅名称
            <input v-model.trim="name" required class="input mt-2 w-full text-base" placeholder="输入名称" />
          </label>
          <label>{{ id ? '替换订阅 URL' : '订阅 URL' }}
            <input ref="urlInput" type="password" autocomplete="new-password" spellcheck="false" :required="!id"
              class="input mt-2 w-full text-base" :placeholder="id ? '留空保留原地址' : '粘贴订阅地址'" />
            <span class="text-base-content/65 mt-1 block text-xs">地址仅用于提交，保存后不再显示。</span>
          </label>
          <label class="flex items-center justify-between">定时刷新
            <input v-model="scheduled" type="checkbox" class="toggle toggle-primary" />
          </label>
          <label v-if="scheduled" class="flex items-center justify-between">刷新周期
            <select v-model="hours" class="select w-auto text-base">
              <option v-for="h in periods" :key="h" :value="h">{{ period(h) }}</option>
            </select>
          </label>
        </div>
        <p v-if="invalid" role="alert" class="text-error mt-3 text-sm">{{ invalid }}</p>
        <div class="modal-action">
          <button type="button" class="btn" @click="closeDialog">取消</button>
          <button type="submit" class="btn" :class="deleting ? 'btn-error' : 'btn-primary'" :disabled="locked">
            {{ deleting ? '确认删除' : '保存' }}
          </button>
        </div>
      </form>
    </dialog>
  </main>
</template>

<script lang="ts">
import { fetchProxies } from '@/assembly/proxies'
import { isRouterBackend } from '@/main'
import { activeBackend } from '@/store/setup'
import { computed, ref, watch } from 'vue'

type Item = {
  id: string, name: string, hours: number, count: number, skipped: number,
  attempt: number, success: number, error: string
}
type State = { items: Item[], busy: boolean, trial: boolean, revision: string, failed: string }
type Change = { action: 'save', id?: string, name: string, url?: string, hours: number }
  | { action: 'refresh' | 'delete', id: string }

// A switch can finish after navigation back to the proxy list. Keep one reader and one write lock.
const state = ref<State>()
const working = ref(false)
const problem = ref('')
const notice = ref('')
let mounted = false
let timer: number | undefined
let target = ''
let deadline = 0
let reloadNodes = false
const locked = computed(() => working.value || !state.value || state.value.busy || state.value.trial || !!target)
const status = computed(() => problem.value || (state.value?.trial ? '试用期间暂停订阅操作。' : '') ||
  (working.value ? (state.value ? '正在同步，请稍候…' : '正在读取订阅…') : notice.value))

function request(password: string, change?: Change) {
  return fetch('/crproxy/subscriptions', {
    method: change ? 'POST' : 'GET', mode: 'same-origin', redirect: 'error', cache: 'no-store',
    headers: { Authorization: `Bearer ${password}`, 'Content-Type': 'application/json' },
    body: JSON.stringify(change), signal: AbortSignal.timeout(change ? 60000 : 8000),
  })
}

// Never display server diagnostics: upstream errors can contain the complete subscription URL.
function failure(code: number) {
  if (code === 401 || code === 403) return '认证失败，请重新登录。'
  if (code === 409) return '配置正在变更，请稍后再试。'
  if (code === 400 || code === 422) return '请检查订阅名称、地址和刷新周期。'
  return `操作失败（HTTP ${code}），请稍后再试。`
}

async function readState(writeError = '') {
  const backend = activeBackend.value
  if (working.value || !isRouterBackend(backend)) return
  window.clearTimeout(timer)
  working.value = true
  let retry = 0
  try {
    const response = await request(backend.password)
    if (backend !== activeBackend.value) return
    if (!response.ok && response.status < 500) {
      problem.value = failure(response.status)
      state.value = undefined
      return
    }
    if (!response.ok) throw new Error()
    const next: State = await response.json()
    if (backend !== activeBackend.value) return
    if (!Array.isArray(next.items) || typeof next.busy !== 'boolean') throw new Error()
    if (next.busy || (state.value && state.value.revision !== next.revision)) reloadNodes = true
    for (const item of next.items) {
      if (item.name.includes('://')) item.name = ''
    }
    state.value = next
    problem.value = writeError
    if (target && Date.now() > deadline && next.revision !== target && next.failed !== target) {
      target = ''
      notice.value = '无法确认此前操作结果，请核对当前订阅状态。'
    }
    if (next.busy || (target && next.revision !== target && next.failed !== target)) {
      retry = 1200
      return
    }
    if (reloadNodes) {
      await fetchProxies()
      if (backend !== activeBackend.value) return
      reloadNodes = false
    }
    if (target) {
      if (next.failed === target) problem.value = '配置应用失败，已回退。'
      else notice.value = '配置已应用，节点列表已更新。'
      target = ''
    }
    if (next.trial) retry = 3000
  } catch {
    if (backend !== activeBackend.value) return
    problem.value = '暂时无法同步，正在重连…'
    retry = 2000
  } finally {
    if (backend === activeBackend.value) {
      if (retry) {
        timer = window.setTimeout(() => {
          working.value = false
          if (mounted || reloadNodes) readState(writeError)
        }, retry)
      } else {
        working.value = false
      }
    }
  }
}

async function submit(change: Change) {
  const backend = activeBackend.value
  if (locked.value || !isRouterBackend(backend)) return
  working.value = true
  problem.value = notice.value = ''
  try {
    const response = await request(backend.password, change)
    if (backend !== activeBackend.value) return
    if (!response.ok) {
      problem.value = failure(response.status)
      if (response.status === 400) {
        const { error } = await response.json()
        if (['请先添加其他节点，不能删除最后一个节点', '订阅下载失败，请检查网络、系统时间和证书',
          '订阅内容超过 512 KiB', '不是有效的 Base64 订阅', '配置校验失败，未应用'].includes(error)) {
          problem.value = error
        } else if (typeof error === 'string' && error.startsWith('订阅无可用节点')) {
          problem.value = '订阅无可用节点，请检查协议和证书设置。'
        }
      }
      return
    }
    const result = await response.json()
    if (backend !== activeBackend.value) return
    if (result.pending && result.revision) {
      target = result.revision
      deadline = Date.now() + 30000
    } else if (result.pending === false) notice.value = '操作已完成。'
    else throw new Error()
  } catch {
    if (backend !== activeBackend.value) return
    // A lost POST response does not mean the operation failed. Only retry reads.
    notice.value = '提交结果未知，请核对订阅状态后再操作。'
  } finally {
    if (backend === activeBackend.value) {
      working.value = false
      // Even a rejected refresh may have updated the last attempt or the busy flag.
      reloadNodes = !problem.value
      readState(problem.value)
    }
  }
}

watch(activeBackend, backend => {
  window.clearTimeout(timer)
  state.value = undefined
  working.value = reloadNodes = false
  target = notice.value = ''
  problem.value = isRouterBackend(backend) ? '' : '请使用当前路由器的管理密码登录。'
  if (mounted) readState()
}, { immediate: true })
</script>

<script setup lang="ts">
import { dockTop } from '@/helper/padding-views'
import { isMiddleScreen } from '@/helper/utils'
import { ArrowPathIcon, ClockIcon, PlusIcon, RssIcon } from '@heroicons/vue/24/outline'
import { nextTick, onBeforeUnmount, onMounted } from 'vue'

const periods = [1, 6, 12, 24, 48, 168]
const period = (hours: number) => hours === 168 ? '每周' : `每 ${hours} 小时`
const date = (seconds: number) => seconds ? new Date(seconds * 1000).toLocaleString('zh-CN') : '暂无'
const dialog = ref<HTMLDialogElement>()
const urlInput = ref<HTMLInputElement>()
const id = ref('')
const name = ref('')
const hours = ref(24)
const scheduled = ref(true)
const deleting = ref(false)
const invalid = ref('')

function clearUrl() {
  if (urlInput.value) urlInput.value.value = ''
}

async function open(item?: Item, remove = false) {
  if (locked.value) return
  clearUrl()
  invalid.value = ''
  deleting.value = remove
  id.value = item?.id ?? ''
  name.value = item?.name ?? ''
  hours.value = item?.hours || 24
  scheduled.value = item?.hours !== 0
  await nextTick()
  dialog.value?.showModal()
}

function confirm() {
  if (locked.value) return
  if (deleting.value) {
    submit({ action: 'delete', id: id.value })
  } else {
    if (!name.value || name.value.includes('://')) {
      invalid.value = '请填写名称，不要将订阅地址作为名称。'
      return
    }
    const url = urlInput.value?.value.trim()
    if ((!url && !id.value) || (url && !/^https:\/\/\S+$/.test(url))) {
      invalid.value = '请输入 HTTPS 订阅直达地址。'
      return
    }
    submit({ action: 'save', id: id.value || undefined, name: name.value,
      hours: scheduled.value ? hours.value : 0, url: url || undefined })
  }
  closeDialog()
}

function closeDialog() {
  clearUrl()
  dialog.value?.close()
}

watch(activeBackend, closeDialog)
let refreshTimer: number
onMounted(() => {
  mounted = true
  readState()
  refreshTimer = window.setInterval(() => {
    if (!document.hidden && !dialog.value?.open && !problem.value) readState()
  }, 60000)
})
onBeforeUnmount(() => {
  window.clearInterval(refreshTimer)
  mounted = false
  closeDialog()
})
</script>

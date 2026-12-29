<template>
  <DialogWrapper v-model="open" title="自定义规则" box-class="max-w-2xl">
    <div v-if="confirming" class="flex flex-col gap-4 text-sm">
      <p>{{ confirming === 'clear' ? '确定删除全部自定义规则并应用吗？' : '重新加载将放弃未保存的草稿，确定继续吗？' }}</p>
      <div class="flex justify-end gap-2">
        <button class="btn" @click="confirming = ''">取消</button>
        <button class="btn btn-error" @click="sync(confirming === 'clear')">
          {{ confirming === 'clear' ? '确认清空' : '放弃草稿' }}
        </button>
      </div>
    </div>
    <div v-else class="flex min-w-0 flex-col gap-3 text-sm [overflow-wrap:anywhere]">
      <p class="text-base-content/70">
        优先匹配精确域名、域名及子域、IPv4，后缀和网段越具体越优先。域名规则同步分流 DNS。
        仅对已接管且可识别的流量生效，不改变故障直连策略。
      </p>
      <div v-if="status" role="status" class="flex items-center gap-2" :class="{ 'text-error': problem }">
        <span v-if="working" class="loading loading-spinner loading-sm shrink-0" />{{ status }}
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <span class="mr-auto font-medium">{{ draft.length }} / {{ limit }} 条{{ dirty ? ' · 未保存' : '' }}</span>
        <button class="btn btn-sm btn-ghost" :disabled="working || !!mode" @click="sync(false)">重新加载</button>
        <template v-if="!mode">
          <button class="btn btn-sm" :disabled="locked || draft.length >= limit" @click="mode = 'batch'">批量导入</button>
          <button class="btn btn-sm btn-primary" :disabled="locked || draft.length >= limit" @click="edit()">
            <PlusIcon class="size-4" />新增
          </button>
        </template>
      </div>
      <form v-if="mode" class="bg-base-200/50 flex flex-col gap-3 rounded-lg p-3" @submit.prevent="accept">
        <template v-if="mode === 'batch'">
          <label>每行填写「类型,值,出站」，支持 DOMAIN、DOMAIN-SUFFIX、IP、IP-CIDR
            <textarea v-model="batch" class="textarea mt-2 w-full text-base" rows="4" spellcheck="false"
              placeholder="DOMAIN-SUFFIX,example.com,PROXY&#10;IP-CIDR,1.2.3.0/24,DIRECT" />
          </label>
          <div v-if="preview.length" class="max-h-40 overflow-y-auto">
            <p v-for="row in preview" :key="row.line" :class="{ 'text-error': row.error }">
              第 {{ row.line }} 行：{{ row.error || `${types[row.item.type].label} · ${row.item.value} → ${row.item.outbound}` }}
            </p>
          </div>
        </template>
        <template v-else>
          <div class="flex flex-wrap gap-2">
            <label class="grow">规则类型
              <select v-model="form.type" class="select mt-1 w-full text-base">
                <option v-for="(info, key) in types" :key="key" :value="key">{{ info.label }}</option>
              </select>
            </label>
            <label class="grow">出站
              <select v-model="form.outbound" class="select mt-1 w-full text-base">
                <option value="PROXY">代理</option><option value="direct">直连</option>
              </select>
            </label>
          </div>
          <input v-model="form.value" class="input w-full text-base" aria-label="规则值" required
            spellcheck="false" autocapitalize="off" :placeholder="types[form.type].example" />
          <p v-if="form.value && preview[0].error" role="alert" class="text-error">{{ preview[0].error }}</p>
        </template>
        <div class="flex flex-wrap justify-end gap-2">
          <button type="button" class="btn btn-sm" @click="cancel">取消</button>
          <button class="btn btn-sm btn-primary" :disabled="!valid">
            {{ mode === 'batch' ? `导入 ${preview.length} 条` : index < 0 ? '添加到草稿' : '确认修改' }}
          </button>
        </div>
      </form>
      <template v-else-if="state">
        <ul v-if="draft.length" class="divide-base-content/10 max-h-[42dvh] divide-y overflow-y-auto">
          <li v-for="(item, i) in draft" :key="keyOf(item)" class="flex flex-wrap items-center gap-2 py-2">
            <div class="min-w-0 flex-[1_1_10rem]" :class="{ 'opacity-60': !item.enabled }">
              <p class="font-medium">{{ item.value }}</p>
              <span class="text-base-content/65 text-xs">{{ types[item.type].label }} · {{ item.outbound === 'PROXY' ? '代理' : '直连' }}</span>
            </div>
            <div class="ml-auto flex items-center gap-2">
              <input v-model="item.enabled" type="checkbox" class="toggle toggle-primary toggle-sm"
                :aria-label="`启用 ${item.value}`" :disabled="locked" @change="notice = ''" />
              <button class="btn btn-ghost btn-sm" :disabled="locked" @click="edit(i)">编辑</button>
              <button class="btn btn-ghost btn-sm text-error" :disabled="locked" @click="draft.splice(i, 1); notice = ''">删除</button>
            </div>
          </li>
        </ul>
        <p v-else class="text-base-content/65 py-4 text-center">暂无自定义规则</p>
        <p class="text-base-content/65 text-xs">保存并应用时面板可能短暂重连。代理已关闭时，保存不会自动开启代理。</p>
        <div class="flex justify-end gap-2">
          <button class="btn" @click="open = false">关闭</button>
          <button class="btn btn-primary" :disabled="locked || !dirty" @click="sync(true)">保存并应用</button>
        </div>
      </template>
    </div>
  </DialogWrapper>
</template>

<script setup lang="ts">
import { fetchRules } from '@/assembly/rules'
import DialogWrapper from '@/components/common/DialogWrapper.vue'
import { isRouterBackend } from '@/main'
import { activeBackend } from '@/store/setup'
import { PlusIcon } from '@heroicons/vue/24/outline'
import { isEqual } from 'lodash'
import { computed, onBeforeUnmount, ref, watch } from 'vue'

const types = {
  domain: { label: '精确域名', token: 'DOMAIN', example: 'www.example.com' },
  domain_suffix: { label: '域名及子域', token: 'DOMAIN-SUFFIX', example: 'example.com' },
  ipv4: { label: 'IPv4 地址', token: 'IP', example: '1.2.3.4' },
  ipv4_cidr: { label: 'IPv4 网段', token: 'IP-CIDR', example: '1.2.3.0/24' },
}
type Kind = keyof typeof types
type Rule = { type: Kind, value: string, outbound: 'PROXY' | 'direct', enabled: boolean }
type State = { revision: string, items: Rule[], busy: boolean, trial: boolean, failed: string }
const kinds = Object.keys(types) as Kind[]
const limit = 256
const maxBytes = 96 * 1024
const empty: Rule = { type: 'domain', value: '', outbound: 'PROXY', enabled: true }
const open = defineModel<boolean>({ required: true })
const state = ref<State>()
const draft = ref<Rule[]>([])
const mode = ref<'' | 'single' | 'batch'>('')
const form = ref({ ...empty })
const index = ref(-1)
const batch = ref('')
const confirming = ref<'' | 'clear' | 'reload'>('')
const working = ref(false)
const stale = ref(false)
const problem = ref('')
const notice = ref('')
const status = computed(() => problem.value || (state.value?.trial ? '单机试跑期间仅可查看规则。' : notice.value))
const locked = computed(() => working.value || stale.value || !state.value || state.value.busy || state.value.trial)
const dirty = computed(() => !isEqual(draft.value, state.value?.items ?? []))

function address(ip: string) {
  return ip.split('.').reduce((n, part) => n * 256 + Number(part), 0)
}

// Reject overlaps, including a public-looking base whose prefix covers a protected network.
const reserved = [
  '0.0.0.0/8', '10.0.0.0/8', '100.64.0.0/10', '127.0.0.0/8', '169.254.0.0/16', '172.16.0.0/12',
  '192.0.0.0/24', '192.0.2.0/24', '192.88.99.0/24', '192.168.0.0/16', '198.18.0.0/15',
  '198.51.100.0/24', '203.0.113.0/24', '224.0.0.0/3',
].map(block => {
  const [ip, bits] = block.split('/')
  return { start: address(ip), end: address(ip) + 2 ** (32 - Number(bits)) }
})

function validate(item: Rule) {
  const { type, value } = item
  if (type === 'domain' || type === 'domain_suffix') {
    const labels = value.split('.')
    if (value.length > 253 || labels.length < 2 || /^\d+$/.test(labels[labels.length - 1]) ||
      labels.some(label => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))) {
      return '请输入至少两段的 ASCII 域名，不能包含通配符、地址或网址。'
    }
    const health = 'www.baidu.com'
    if (['lan', 'local', 'localhost', 'in-addr.arpa', 'ip6.arpa'].some(zone => value === zone || value.endsWith('.' + zone)) ||
      value === health || (type === 'domain_suffix' && health.endsWith('.' + value))) return '不能覆盖本地、反查或健康检查域名。'
    return ''
  }
  const [ip, bits] = value.split('/')
  const parts = ip.split('.')
  if (parts.length !== 4 || parts.some(part => !/^(0|[1-9]\d{0,2})$/.test(part) || Number(part) > 255)) return '请输入规范 IPv4 地址。'
  if (type === 'ipv4_cidr' ? !/^[^/]+\/(?:[1-9]|[12]\d|3[0-2])$/.test(value) : bits !== undefined) return `请按 ${types[type].example} 的格式填写。`
  const start = address(ip)
  const size = 2 ** (32 - Number(bits ?? 32))
  if (start % size) return '请填写网段的网络地址，主机位必须为零。'
  if (reserved.some(net => start < net.end && start + size > net.start)) return '只支持公网 IPv4，不能覆盖本地或保留网段。'
  return ''
}

function keyOf(item: Rule) {
  return item.type === 'ipv4' ? `ipv4_cidr:${item.value}/32` : `${item.type}:${item.value}`
}

const preview = computed(() => {
  const seen = new Set(draft.value.filter((_, i) => i !== index.value).map(keyOf))
  const rows: { line: number, item: Rule, error: string }[] = []
  const lines = mode.value === 'batch' ? batch.value.split(/\r?\n/) : ['']
  for (const [i, line] of lines.entries()) {
    let item = { ...form.value }
    let error = ''
    if (mode.value === 'batch') {
      if (!line.trim()) continue
      const fields = line.split(',').map(field => field.trim())
      const type = kinds.find(kind => types[kind].token === fields[0].toUpperCase())
      const out = fields[2]?.toUpperCase()
      if (fields.length !== 3 || !type || !['DIRECT', 'PROXY'].includes(out)) error = '请填写「类型,值,PROXY 或 DIRECT」。'
      else item = { type, value: fields[1], outbound: out === 'PROXY' ? 'PROXY' : 'direct', enabled: true }
    }
    item.value = item.value.trim()
    if (item.type === 'domain' || item.type === 'domain_suffix') {
      item.value = item.value.replace(/[A-Z]/g, c => c.toLowerCase()).replace(/\.$/, '')
    }
    const key = keyOf(item)
    error ||= validate(item) || (seen.has(key) ? '规则目标重复。' : '')
    if (!error) seen.add(key)
    const overflow = draft.value.length + rows.length - Number(index.value >= 0) >= limit
    rows.push({ line: i + 1, item, error: overflow ? `最多 ${limit} 条，未导入。` : error })
    if (overflow) break
  }
  return rows
})
const valid = computed(() => !locked.value && preview.value.length > 0 && preview.value.every(row => !row.error))

function edit(i = -1) {
  index.value = i
  form.value = { ...(draft.value[i] ?? empty) }
  mode.value = 'single'
}

function cancel() {
  mode.value = batch.value = ''
  index.value = -1
}

function accept() {
  if (!valid.value) return
  const items = preview.value.map(row => row.item)
  if (index.value < 0) draft.value.push(...items)
  else draft.value[index.value] = items[0]
  notice.value = problem.value = ''
  cancel()
}

let session = new AbortController()
let timer: number | undefined
function stop() {
  session.abort()
  window.clearTimeout(timer)
}
watch(activeBackend, () => {
  stop()
  session = new AbortController()
  open.value = working.value = false
  state.value = undefined
  draft.value = []
  cancel()
}, { flush: 'sync' })
onBeforeUnmount(stop)
watch(open, visible => {
  confirming.value = ''
  if (visible && !dirty.value && !mode.value) sync(false)
}, { immediate: true })

function validState(next: State) {
  return next?.revision && typeof next.revision === 'string' && Array.isArray(next.items) &&
    typeof next.busy === 'boolean' && typeof next.trial === 'boolean' &&
    next.items.every(item => kinds.includes(item?.type) && typeof item.value === 'string' &&
      typeof item.enabled === 'boolean' && ['PROXY', 'direct'].includes(item.outbound))
}

function failure(code: number, error?: string) {
  if (code === 404) return '当前核心或安装方式不支持自定义规则，请检查核心版本和 A/B 槽。'
  if (code === 401 || code === 403) return '认证失败，请重新登录。'
  if (code === 409) return `草稿已保留。${error || '配置已变更或正忙'}${error?.includes('重新加载') ? '' : '，请稍后重新加载。'}`
  return error || `操作失败（HTTP ${code}）。`
}

// Never replace the draft while an earlier revision is still active.
function checkState(next: State, write: boolean, target: string) {
  if (!validState(next)) {
    stale.value = true
    problem.value = '当前后端不支持自定义规则或返回格式无效。'
    return true
  }
  if (write && !next.busy) {
    if (!target) {
      stale.value = true
      problem.value = '提交结果未知，草稿已保留，请重新加载核对。'
      return true
    }
    if (next.failed === target) {
      problem.value = '规则应用失败，已回退。草稿已保留。'
      return true
    }
  }
  const ready = !next.busy && (!write || next.revision === target)
  if (!write || ready) {
    state.value = next
    draft.value = next.items.map(item => ({ ...item }))
    stale.value = false
  }
  notice.value = next.busy ? '配置正在变更，请稍候…' : ready ? '' : '正在确认生效版本…'
  return ready
}

async function sync(write: boolean) {
  const backend = activeBackend.value
  const signal = session.signal
  if (signal.aborted || !isRouterBackend(backend) || working.value || (write && (locked.value || !dirty.value))) return
  if (dirty.value && (!write || !draft.value.length) && !confirming.value) {
    confirming.value = write ? 'clear' : 'reload'
    return
  }
  confirming.value = ''
  working.value = true
  const request = async (body?: string) => {
    try {
      const response = await fetch('/crproxy/rules', {
        method: body ? 'POST' : 'GET', mode: 'same-origin', redirect: 'error', cache: 'no-store',
        headers: { Authorization: `Bearer ${backend.password}`, 'Content-Type': 'application/json' },
        body, signal: AbortSignal.any([signal, AbortSignal.timeout(8000)]),
      })
      if (!body && write && response.status >= 500) throw new Error()
      const data = await response.json().catch(() => null)
      if (signal.aborted) return
      if (!response.ok) {
        stale.value = !body || [401, 403, 404, 409].includes(response.status)
        problem.value = failure(response.status, data?.error)
        return
      }
      return data
    } catch {
      if (!signal.aborted) notice.value = '暂时无法同步，正在重连…'
    }
  }
  try {
    problem.value = ''
    notice.value = write ? '正在保存并应用…' : '正在读取规则…'
    let target = ''
    if (write) {
      const revision = state.value!.revision
      const body = JSON.stringify({ revision, items: draft.value })
      if (new TextEncoder().encode(body).length > maxBytes) {
        problem.value = '规则请求超过 96 KiB。'
        return
      }
      const result = await request(body)
      if (signal.aborted || problem.value) return
      if (typeof result?.pending === 'boolean' && typeof result.revision === 'string') {
        target = result.revision || (result.pending ? '' : revision)
        notice.value = '正在确认生效版本…'
      }
    }
    // Even if the POST response was lost, retry only reads.
    const deadline = Date.now() + 30000
    while (Date.now() < deadline) {
      const next = await request()
      if (signal.aborted || problem.value) return
      if (next !== undefined && checkState(next, write, target)) {
        if (write && !problem.value) {
          notice.value = '自定义规则已保存并应用。'
          await fetchRules().catch(() => {
            if (!signal.aborted) problem.value = '规则已应用，但运行规则刷新失败，请刷新页面。'
          })
        }
        return
      }
      await new Promise<void>(resolve => { timer = window.setTimeout(resolve, 1200) })
      if (signal.aborted) return
    }
    stale.value = true
    problem.value = write ? '确认超时，无法确认是否已应用。草稿已保留，请重新加载核对。' : '读取超时，请重新加载。'
  } finally {
    if (!signal.aborted) working.value = false
  }
}
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AlertTriangle, CheckCircle2, ExternalLink, Globe, HelpCircle, Plus, RefreshCw, Trash2, X } from 'lucide-vue-next'
import { addEndpoint, appState, releaseActiveLease, removeEndpoint, showToast, stopSSE } from '@/core/state'
import type { PanelEndpoint } from '@/core/types'
import IosSelect from '@/components/IosSelect.vue'

const PROTOCOL_OPTIONS = [
  { value: 'http', label: 'HTTP' },
  { value: 'https', label: 'HTTPS' },
]

defineProps<{
  collapsed: boolean
}>()

const popoverOpen = ref(false)
const modalOpen = ref(false)
const rootEl = ref<HTMLElement | null>(null)

// Zashboard-style "添加后端" form fields
const protocol = ref<'http' | 'https'>('http')
const defaultHost = window.location.hostname || '127.0.0.1'
const host = ref(defaultHost)
const port = ref('8088')
const basePath = ref('')
const label = ref('')
const password = ref('')
const formError = ref('')

// Connectivity probe state
const probeState = ref<'idle' | 'checking' | 'ok' | 'fail'>('idle')
const probeHint = ref('')
let probeSeq = 0

const currentHost = computed(() => window.location.host)
const currentOrigin = computed(() => window.location.origin)

const builtOrigin = computed(() => {
  const h = host.value.trim()
  const p = port.value.trim()
  if (!h) return ''
  return `${protocol.value}://${h}${p ? `:${p}` : ''}`
})

const canSubmit = computed(() => {
  const h = host.value.trim()
  if (!h) return false
  const p = port.value.trim()
  if (p && !/^\d{1,5}$/.test(p)) return false
  return true
})

function onDocClick(e: MouseEvent) {
  if (popoverOpen.value && rootEl.value && !rootEl.value.contains(e.target as Node)) {
    popoverOpen.value = false
  }
}
onMounted(() => document.addEventListener('mousedown', onDocClick))
onBeforeUnmount(() => document.removeEventListener('mousedown', onDocClick))

function openAddModal() {
  popoverOpen.value = false
  protocol.value = window.location.protocol === 'https:' ? 'https' : 'http'
  host.value = defaultHost
  port.value = '8088'
  basePath.value = ''
  label.value = ''
  password.value = ''
  formError.value = ''
  probeState.value = 'idle'
  probeHint.value = ''
  modalOpen.value = true
  void probeBackend()
}

function closeAddModal() {
  modalOpen.value = false
  password.value = ''
}

async function probeBackend() {
  if (!canSubmit.value) {
    probeState.value = 'fail'
    probeHint.value = '请填写有效的主机名与端口'
    return
  }
  const mySeq = ++probeSeq
  probeState.value = 'checking'
  probeHint.value = ''
  const cleanBase = basePath.value.trim().replace(/\/+$/, '')
  const normalizedBase = cleanBase ? (cleanBase.startsWith('/') ? cleanBase : `/${cleanBase}`) : ''
  const targetUrl = `${builtOrigin.value}${normalizedBase}/api/v1/health/live`

  const controller = new AbortController()
  const timer = window.setTimeout(() => controller.abort(), 3000)
  try {
    const res = await fetch(targetUrl, {
      method: 'GET',
      mode: builtOrigin.value === window.location.origin ? 'same-origin' : 'no-cors',
      cache: 'no-store',
      signal: controller.signal,
    })
    if (mySeq !== probeSeq) return
    if (res.type === 'opaque' || res.ok) {
      probeState.value = 'ok'
      probeHint.value = '后端连接正常'
    } else {
      probeState.value = 'fail'
      probeHint.value = `后端返回 HTTP ${res.status}，请检查地址与端口是否正确`
    }
  } catch {
    if (mySeq !== probeSeq) return
    probeState.value = 'fail'
    probeHint.value = '后端连不上，请检查地址与端口是否正确、服务是否在运行'
  } finally {
    window.clearTimeout(timer)
  }
}

watch([protocol, host, port, basePath], () => {
  if (!modalOpen.value) return
  probeState.value = 'idle'
  formError.value = ''
})

function handleSaveBackend() {
  formError.value = ''
  const err = addEndpoint(label.value, builtOrigin.value, basePath.value)
  if (err) {
    formError.value = err
    return
  }
  closeAddModal()
  popoverOpen.value = true
  showToast('已保存后端节点（密码不落盘，切换后在该节点独立登录）', 'success')
}

async function switchTo(ep: PanelEndpoint) {
  try {
    const u = new URL(ep.origin)
    if (u.protocol !== 'http:' && u.protocol !== 'https:') {
      showToast('已拦截非法协议地址', 'error')
      return
    }
    const targetHref = `${u.origin}${ep.basePath || ''}`
    if (u.origin === window.location.origin && !ep.basePath) {
      popoverOpen.value = false
      return
    }
    await releaseActiveLease()
    stopSSE()
    window.location.href = targetHref
  } catch {
    showToast('无效的目标面板地址', 'error')
  }
}
</script>

<template>
  <div ref="rootEl" class="relative w-full">
    <button
      type="button"
      :title="`切换后端节点 (${currentHost})`"
      class="ez-press flex w-full cursor-pointer items-center gap-1.5 rounded-lg px-2 py-1.5 text-left transition hover:bg-[var(--bg-surface-hover)]"
      :class="collapsed ? 'justify-center' : 'justify-between'"
      @click.stop="popoverOpen = !popoverOpen"
    >
      <div class="flex min-w-0 items-center gap-1.5">
        <span
          class="h-2 w-2 shrink-0 rounded-full"
          :class="appState.sseConnected ? 'bg-[var(--success)]' : 'bg-[var(--warning)]'"
        />
        <span v-if="!collapsed" class="truncate font-mono text-[11px] font-semibold text-[var(--text-primary)]">
          {{ currentHost }}
        </span>
      </div>
      <Globe v-if="!collapsed" class="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
    </button>

    <!-- Saved Backends Switcher Popover -->
    <Transition name="ios-slide-right">
      <div
        v-if="popoverOpen"
        class="ez-card absolute bottom-0 left-full z-50 ml-2 w-72 space-y-2.5 p-3"
        style="box-shadow: var(--shadow-popover)"
      >
        <div class="flex items-center justify-between border-b border-[var(--border-subtle)] pb-2">
          <span class="text-xs font-bold text-[var(--text-primary)]">切换后端节点</span>
          <span class="text-[10px] text-[var(--text-muted)]">独立鉴权</span>
        </div>

        <div class="max-h-48 space-y-1 overflow-y-auto">
          <div
            v-for="ep in appState.endpoints"
            :key="ep.id"
            class="flex items-center justify-between gap-1.5 rounded-lg px-2 py-1.5 text-xs"
            :class="
              ep.origin === currentOrigin && !ep.basePath
                ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                : 'hover:bg-[var(--bg-surface-hover)]'
            "
          >
            <button
              type="button"
              class="flex min-w-0 flex-1 cursor-pointer flex-col text-left"
              @click="switchTo(ep)"
            >
              <span class="truncate font-semibold">{{ ep.label }}</span>
              <span class="truncate font-mono text-[10px] opacity-75">
                {{ ep.origin.replace(/^https?:\/\//, '') }}{{ ep.basePath || '' }}
              </span>
            </button>
            <div class="flex shrink-0 items-center gap-1">
              <ExternalLink v-if="ep.origin !== currentOrigin || ep.basePath" class="h-3 w-3 opacity-60" />
              <button
                v-if="ep.origin !== currentOrigin || ep.basePath"
                type="button"
                class="cursor-pointer rounded p-1 text-[var(--text-muted)] hover:text-[var(--danger)]"
                @click="removeEndpoint(ep.id)"
              >
                <Trash2 class="h-3 w-3" />
              </button>
            </div>
          </div>
        </div>

        <button
          type="button"
          class="ez-press flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg border border-dashed border-[var(--border-strong)] bg-[var(--bg-surface-subtle)] px-3 py-2 text-xs font-semibold text-[var(--text-primary)] transition hover:border-[var(--accent)] hover:text-[var(--accent)]"
          @click="openAddModal"
        >
          <Plus class="h-3.5 w-3.5" />
          添加后端
        </button>
      </div>
    </Transition>

    <!-- Zashboard-style "添加后端" Modal -->
    <Teleport to="body">
      <Transition name="ios-pop">
        <div
          v-if="modalOpen"
          class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4 backdrop-blur-[2px]"
          @click.self="closeAddModal"
        >
          <div
            class="ez-card w-full max-w-[460px] space-y-4 p-5"
            style="box-shadow: var(--shadow-popover)"
          >
            <!-- Header -->
            <div class="flex items-center justify-between">
              <h3 class="text-base font-bold text-[var(--text-primary)]">添加后端</h3>
              <button
                type="button"
                class="cursor-pointer rounded-lg p-1 text-[var(--text-muted)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
                @click="closeAddModal"
              >
                <X class="h-4 w-4" />
              </button>
            </div>

            <!-- Backend Type Pill (Zashboard visual alignment) -->
            <div class="space-y-1.5">
              <label class="block text-xs font-medium text-[var(--text-secondary)]">后端类型</label>
              <div class="grid grid-cols-1 rounded-full bg-[var(--bg-surface-hover)] p-1">
                <div class="rounded-full bg-[var(--text-primary)] py-1.5 text-center text-xs font-semibold text-[var(--bg-surface)] shadow-sm">
                  maa-EZGUI
                </div>
              </div>
            </div>

            <!-- Protocol / Host / Port 3-column row -->
            <div class="grid grid-cols-12 gap-2.5">
              <div class="col-span-3 space-y-1.5">
                <label class="block text-xs font-medium text-[var(--text-secondary)]">协议</label>
                <IosSelect
                  :model-value="protocol"
                  :options="PROTOCOL_OPTIONS"
                  full-width
                  @update:model-value="(v) => (protocol = v as 'http' | 'https')"
                />
              </div>
              <div class="col-span-6 space-y-1.5">
                <label class="block text-xs font-medium text-[var(--text-secondary)]">主机</label>
                <input
                  v-model="host"
                  type="text"
                  placeholder="panel.example.org"
                  class="w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 font-mono text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
                />
              </div>
              <div class="col-span-3 space-y-1.5">
                <label class="block text-xs font-medium text-[var(--text-secondary)]">端口</label>
                <input
                  v-model="port"
                  type="text"
                  inputmode="numeric"
                  placeholder="8088"
                  class="w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 font-mono text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
                />
              </div>
            </div>

            <!-- Optional Sub-path -->
            <div class="space-y-1.5">
              <label class="inline-flex items-center gap-1 text-xs font-medium text-[var(--text-secondary)]">
                二级路径 (可选)
                <span
                  title="若后端部署在反向代理子路径下（如 /maa），请在此填写"
                  class="inline-flex cursor-help text-[var(--text-muted)]"
                >
                  <HelpCircle class="h-3.5 w-3.5" />
                </span>
              </label>
              <input
                v-model="basePath"
                type="text"
                placeholder="例如：/maa（留空表示根路径）"
                class="w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 font-mono text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
              />
            </div>

            <!-- Label -->
            <div class="space-y-1.5">
              <label class="block text-xs font-medium text-[var(--text-secondary)]">标签</label>
              <input
                v-model="label"
                type="text"
                placeholder="例如：主面板 / 家里台式机"
                class="w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
              />
            </div>

            <!-- Password (optional, never persisted in plaintext) -->
            <div class="space-y-1.5">
              <label class="flex items-center justify-between text-xs font-medium text-[var(--text-secondary)]">
                <span>密码</span>
                <span class="text-[10px] font-normal text-[var(--text-muted)]">仅作备注提示，不明文保存，切换后独立鉴权</span>
              </label>
              <input
                v-model="password"
                type="password"
                autocomplete="off"
                placeholder="留空即可，切换目标节点后在登录页认证"
                class="w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
              />
            </div>

            <!-- Connectivity Probe Bar (matching Zashboard warning + Retry layout) -->
            <div class="flex items-center justify-between gap-2 pt-0.5 text-xs">
              <div v-if="probeState === 'fail'" class="flex min-w-0 items-center gap-1.5 text-[var(--danger)]">
                <AlertTriangle class="h-4 w-4 shrink-0" />
                <span class="truncate">{{ probeHint }}</span>
              </div>
              <div v-else-if="probeState === 'ok'" class="flex items-center gap-1.5 text-[var(--success)]">
                <CheckCircle2 class="h-4 w-4 shrink-0" />
                <span>{{ probeHint }}</span>
              </div>
              <div v-else-if="probeState === 'checking'" class="flex items-center gap-1.5 text-[var(--text-muted)]">
                <RefreshCw class="h-3.5 w-3.5 animate-spin" />
                <span>正在探测后端连通性…</span>
              </div>
              <div v-else class="text-[var(--text-muted)]">
                点击右侧可测试该后端是否在线
              </div>

              <button
                type="button"
                class="shrink-0 cursor-pointer rounded-lg px-2 py-1 text-xs font-semibold text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
                @click="probeBackend"
              >
                {{ probeState === 'idle' ? '测试连接' : '重试' }}
              </button>
            </div>

            <p v-if="formError" class="text-xs font-medium text-[var(--danger)]">{{ formError }}</p>

            <!-- Footer Buttons -->
            <div class="flex items-center justify-end gap-2 pt-1">
              <button
                type="button"
                class="ez-press cursor-pointer rounded-xl bg-[var(--bg-surface-hover)] px-4 py-2 text-xs font-semibold text-[var(--text-primary)] hover:opacity-90"
                @click="closeAddModal"
              >
                取消
              </button>
              <button
                type="button"
                :disabled="!canSubmit"
                class="ez-press cursor-pointer rounded-xl px-4 py-2 text-xs font-semibold transition disabled:cursor-not-allowed disabled:opacity-45"
                :class="
                  canSubmit
                    ? 'bg-[var(--accent)] text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]'
                    : 'bg-[var(--bg-surface-hover)] text-[var(--text-muted)]'
                "
                @click="handleSaveBackend"
              >
                保存
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

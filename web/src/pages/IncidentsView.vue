<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  AlertTriangle,
  Camera,
  CheckCircle2,
  Copy,
  Download,
  FileCode2,
  Maximize2,
  RefreshCw,
  Smartphone,
  Terminal,
  X,
} from 'lucide-vue-next'
import IncidentHints from './IncidentHints.vue'
import { api } from '@/api/client'
import { appState, refreshIncidents, showToast } from '@/core/state'
import type { IncidentDetail } from '@/core/types'

const statusFilter = ref<'all' | 'open' | 'resolved'>('all')
const categoryFilter = ref<string>('all')

const selectedIncidentId = ref<string>('')
const detail = ref<IncidentDetail | null>(null)
const detailLoading = ref(false)
const maaLogTab = ref<'stderr' | 'stdout' | 'toml'>('stderr')
const lightboxUrl = ref<string>('')
const screenshotFailed = ref(false)
let detailReqSeq = 0
let detailAbort: AbortController | null = null

const categories = computed(() => {
  const s = new Set<string>()
  for (const inc of appState.incidents) {
    if (inc.category) s.add(inc.category)
  }
  return Array.from(s).sort()
})

const filteredIncidents = computed(() =>
  appState.incidents.filter((inc) => {
    if (statusFilter.value === 'open' && inc.resolvedAt) return false
    if (statusFilter.value === 'resolved' && !inc.resolvedAt) return false
    if (categoryFilter.value !== 'all' && inc.category !== categoryFilter.value) return false
    return true
  }),
)

async function openIncidentDetail(id: string) {
  const reqId = ++detailReqSeq
  detailAbort?.abort()
  detailAbort = new AbortController()
  if (selectedIncidentId.value !== id) {
    detail.value = null
    maaLogTab.value = 'stderr'
  }
  selectedIncidentId.value = id
  detailLoading.value = true
  screenshotFailed.value = false
  try {
    const res = await api.getIncidentDetail(id, detailAbort.signal)
    if (reqId !== detailReqSeq || selectedIncidentId.value !== id) return
    detail.value = res
  } catch (err) {
    if (reqId !== detailReqSeq) return
    if (err instanceof DOMException && err.name === 'AbortError') return
    detail.value = null
    showToast(err instanceof Error ? err.message : '加载三层黑匣子详情失败', 'error')
  } finally {
    if (reqId === detailReqSeq) {
      detailLoading.value = false
    }
  }
}

function closeDrawer() {
  detailReqSeq++
  detailAbort?.abort()
  detailAbort = null
  selectedIncidentId.value = ''
  detail.value = null
  detailLoading.value = false
  lightboxUrl.value = ''
}

function handleEscape(event: KeyboardEvent) {
  if (event.key !== 'Escape') return
  if (lightboxUrl.value) lightboxUrl.value = ''
  else if (selectedIncidentId.value) closeDrawer()
}

watch(() => appState.navigationRefreshTick, () => {
  if (selectedIncidentId.value) void openIncidentDetail(selectedIncidentId.value)
})

onMounted(() => window.addEventListener('keydown', handleEscape))
onBeforeUnmount(() => {
  window.removeEventListener('keydown', handleEscape)
  closeDrawer()
})

async function resolve(id: string) {
  try {
    await api.resolveIncident(id)
    await refreshIncidents()
    if (selectedIncidentId.value === id) {
      await openIncidentDetail(id)
    }
    showToast('已标记事故为已解决', 'success')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '操作失败', 'error')
  }
}

async function copyText(text: string, label: string) {
  try {
    await navigator.clipboard.writeText(text)
    showToast(`已复制 ${label}`, 'success')
  } catch {
    showToast('复制失败', 'error')
  }
}

function fmt(ms?: number) {
  if (!ms) return '-'
  return new Date(ms).toLocaleString('zh-CN', { hour12: false })
}

function stepBadge(status: string) {
  switch (status) {
    case 'succeeded':
      return 'bg-[var(--success-soft)] text-[var(--success)]'
    case 'failed':
      return 'bg-[var(--danger-soft)] text-[var(--danger)]'
    case 'running':
      return 'bg-[var(--accent-soft)] text-[var(--accent)]'
    default:
      return 'bg-[var(--bg-surface-hover)] text-[var(--text-muted)]'
  }
}
</script>

<template>
  <div class="grid w-full grid-cols-1 gap-4 p-4 lg:grid-cols-12 lg:p-6">
    <!-- Three-Layer Black-Box Incident List -->
    <section class="ez-card flex flex-col gap-3 p-4 lg:col-span-6">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <AlertTriangle class="h-4 w-4 text-[var(--warning)]" />
          <h2 class="text-sm font-bold text-[var(--text-primary)]">三层黑匣子故障中心</h2>
          <span class="rounded bg-[var(--bg-surface-hover)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--text-muted)]">
            {{ filteredIncidents.length }} / {{ appState.incidents.length }}
          </span>
        </div>

        <button
          type="button"
          class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md border border-[var(--border-subtle)] px-2 py-1 text-[11px] text-[var(--text-secondary)] hover:text-[var(--accent)]"
          @click="refreshIncidents"
        >
          <RefreshCw class="h-3 w-3" />
          刷新
        </button>
      </div>

      <!-- Status & Category Filters -->
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] pb-2.5">
        <div class="inline-flex rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-0.5 text-[11px] font-semibold">
          <button
            v-for="tab in ([['all', '全部'], ['open', '未解决'], ['resolved', '已解决']] as const)"
            :key="tab[0]"
            type="button"
            class="ez-press cursor-pointer rounded-md px-2.5 py-1 transition-colors"
            :class="
              statusFilter === tab[0]
                ? 'bg-[var(--accent)] text-[var(--accent-fg)]'
                : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
            "
            @click="statusFilter = tab[0]"
          >
            {{ tab[1] }}
          </button>
        </div>

        <div v-if="categories.length > 0" class="flex flex-wrap items-center gap-1">
          <button
            type="button"
            class="cursor-pointer rounded-full px-2 py-0.5 text-[10px] font-semibold"
            :class="
              categoryFilter === 'all'
                ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                : 'bg-[var(--bg-surface-subtle)] text-[var(--text-muted)] hover:text-[var(--text-primary)]'
            "
            @click="categoryFilter = 'all'"
          >
            全部分类
          </button>
          <button
            v-for="cat in categories"
            :key="cat"
            type="button"
            class="cursor-pointer rounded-full px-2 py-0.5 text-[10px] font-semibold"
            :class="
              categoryFilter === cat
                ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                : 'bg-[var(--bg-surface-subtle)] text-[var(--text-muted)] hover:text-[var(--text-primary)]'
            "
            @click="categoryFilter = cat"
          >
            {{ cat }}
          </button>
        </div>
      </div>

      <div v-if="filteredIncidents.length === 0" class="py-12 text-center text-xs text-[var(--text-muted)]">
        当前筛选条件下无故障记录 · 系统运行平稳
      </div>

      <div v-else class="max-h-[520px] space-y-2.5 overflow-y-auto pr-1">
        <div
          v-for="inc in filteredIncidents"
          :key="inc.id"
          class="ez-card-subtle cursor-pointer space-y-1.5 p-3 transition hover:border-[var(--accent)]/60 hover:shadow-xs"
          :class="{ 'ring-2 ring-[var(--accent)] border-[var(--accent)]': selectedIncidentId === inc.id }"
          @click="openIncidentDetail(inc.id)"
        >
          <div class="flex items-center justify-between gap-2">
            <div class="flex min-w-0 items-center gap-1.5">
              <span
                class="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase"
                :class="inc.resolvedAt ? 'bg-[var(--success-soft)] text-[var(--success)]' : 'bg-[var(--danger-soft)] text-[var(--danger)]'"
              >
                {{ inc.resolvedAt ? '已解决' : inc.category }}
              </span>
              <span class="truncate text-xs font-semibold text-[var(--text-primary)]">{{ inc.summary }}</span>
            </div>
            <div class="flex shrink-0 items-center gap-1.5">
              <button
                v-if="!inc.resolvedAt"
                type="button"
                class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] text-[var(--text-secondary)] hover:border-[var(--success)] hover:text-[var(--success)]"
                @click.stop="resolve(inc.id)"
              >
                <CheckCircle2 class="h-3 w-3 text-[var(--success)]" />
                标记已解决
              </button>
            </div>
          </div>

          <IncidentHints :text="inc.summary" compact />
          <div class="flex items-center justify-between gap-2 text-[11px] text-[var(--text-muted)]">
            <span>{{ fmt(inc.createdAt) }}</span>
            <span class="font-medium text-[var(--accent)]">点击查看三层黑匣子详情 →</span>
          </div>
        </div>
      </div>
    </section>

    <!-- Live SSE Log Stream -->
    <section class="ez-card flex flex-col p-4 lg:col-span-6">
      <div class="mb-2.5 flex items-center justify-between">
        <div class="flex items-center gap-2">
          <Terminal class="h-4 w-4 text-[var(--accent)]" />
          <h2 class="text-sm font-bold text-[var(--text-primary)]">实时日志流（SSE）</h2>
        </div>
        <button
          type="button"
          class="cursor-pointer text-xs text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
          @click="appState.liveLogs.splice(0)"
        >
          清空
        </button>
      </div>
      <div class="h-[520px] flex-1 overflow-auto rounded-lg bg-[#0a0f18] p-3 font-mono text-[11px] leading-relaxed text-slate-300">
        <div v-if="appState.liveLogs.length === 0" class="text-slate-500">
          等待实时任务输出…（启动任务后将实时流式推送 MAA 步骤日志）
        </div>
        <div v-for="(line, i) in appState.liveLogs" :key="i" class="whitespace-pre-wrap break-all">
          <span>{{ line }}</span>
          <IncidentHints :text="line" compact class="ml-1" />
        </div>
      </div>
    </section>

    <!-- ==================== THREE-LAYER BLACK-BOX DETAIL DRAWER ==================== -->
    <Teleport to="body">
      <Transition name="ios-pop">
        <div
          v-if="selectedIncidentId"
          class="fixed inset-0 z-50 flex justify-end bg-black/50 backdrop-blur-[2px]"
          @click.self="closeDrawer"
        >
          <aside
            class="flex h-full w-full max-w-2xl flex-col border-l border-[var(--border-subtle)] bg-[var(--bg-surface)] shadow-2xl"
          >
            <!-- Drawer Header -->
            <div class="flex items-center justify-between gap-3 border-b border-[var(--border-subtle)] px-5 py-3.5">
              <div class="min-w-0 flex-1">
                <div class="flex items-center gap-2">
                  <span
                    class="rounded px-1.5 py-0.5 text-[10px] font-bold uppercase"
                    :class="
                      detail?.incident.resolvedAt
                        ? 'bg-[var(--success-soft)] text-[var(--success)]'
                        : 'bg-[var(--danger-soft)] text-[var(--danger)]'
                    "
                  >
                    {{ detail?.incident.resolvedAt ? '已解决' : detail?.incident.category || '故障' }}
                  </span>
                  <h3 class="truncate text-sm font-bold text-[var(--text-primary)]">
                    {{ detail?.incident.summary || '正在加载黑匣子证据…' }}
                  </h3>
                </div>
                <div v-if="detail" class="mt-0.5 font-mono text-[10.5px] text-[var(--text-muted)]">
                  ID: {{ detail.incident.id }} · {{ fmt(detail.incident.createdAt) }}
                  <span v-if="detail.attempt"> · Attempt #{{ detail.attempt.attemptNo }} ({{ detail.attempt.bundleId }})</span>
                </div>
              </div>

              <div class="flex shrink-0 items-center gap-2">
                <button
                  v-if="detail && !detail.incident.resolvedAt"
                  type="button"
                  class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg bg-[var(--success)] px-3 py-1.5 text-xs font-semibold text-white"
                  @click="resolve(detail.incident.id)"
                >
                  <CheckCircle2 class="h-3.5 w-3.5" />
                  标记已解决
                </button>
                <button
                  type="button"
                  class="cursor-pointer rounded-lg p-1.5 text-[var(--text-muted)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
                  @click="closeDrawer"
                >
                  <X class="h-4 w-4" />
                </button>
              </div>
            </div>

            <!-- Drawer Body -->
            <div v-if="detailLoading" class="flex flex-1 items-center justify-center text-xs text-[var(--text-muted)]">
              正在读取三层黑匣子证据（截图 / logcat / MAA 日志）…
            </div>

            <div v-else-if="detail" class="flex-1 space-y-5 overflow-y-auto p-5">
              <section class="space-y-2">
                <div class="whitespace-pre-wrap break-all text-xs text-[var(--text-primary)]">{{ detail.incident.summary }}</div>
                <IncidentHints :text="detail.incident.summary" />
                <div class="flex flex-wrap items-center gap-2">
                  <a
                    class="ez-press inline-flex items-center gap-1 rounded-lg bg-[var(--accent-soft)] px-3 py-1.5 text-xs font-semibold text-[var(--accent)] hover:underline"
                    :href="`/api/v1/incidents/${encodeURIComponent(detail.incident.id)}/diagnostics`"
                    download
                  >
                    <Download class="h-3.5 w-3.5" />
                    下载脱敏诊断包
                  </a>
                  <span class="text-[11px] text-[var(--text-muted)]">仅下载到本地，分享前请人工复核。</span>
                </div>
              </section>

              <!-- Layer 1: Visual Layer (Embedded Failure Screenshot) -->
              <section class="space-y-2">
                <div class="flex items-center justify-between">
                  <div class="flex items-center gap-1.5 text-xs font-bold text-[var(--text-primary)]">
                    <Camera class="h-3.5 w-3.5 text-[var(--accent)]" />
                    视觉层 · 失败瞬间截图
                  </div>
                  <button
                    v-if="detail.visual.hasScreenshot && !screenshotFailed"
                    type="button"
                    class="inline-flex cursor-pointer items-center gap-1 text-[11px] font-medium text-[var(--accent)] hover:underline"
                    @click="lightboxUrl = api.incidentScreenshotUrl(detail.incident.id)"
                  >
                    <Maximize2 class="h-3 w-3" />
                    放大查看
                  </button>
                </div>

                <div
                  v-if="detail.visual.hasScreenshot && !screenshotFailed"
                  class="group relative overflow-hidden rounded-xl border border-[var(--border-subtle)] bg-[#070b12]"
                >
                  <img
                    :src="api.incidentScreenshotUrl(detail.incident.id)"
                    alt="失败瞬间截图"
                    class="max-h-72 w-full cursor-zoom-in object-contain transition duration-200 group-hover:scale-[1.01]"
                    @click="lightboxUrl = api.incidentScreenshotUrl(detail.incident.id)"
                    @error="screenshotFailed = true"
                  />
                </div>
                <div
                  v-else
                  class="rounded-xl border border-dashed border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] py-6 text-center text-xs text-[var(--text-muted)]"
                >
                  本次故障未采集到有效屏幕截图（可能容器离线或预启动前失败）
                </div>
              </section>

              <!-- Layer 3: MAA Layer (Steps + stdout / stderr / input.toml) -->
              <section class="space-y-2.5">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <div class="flex items-center gap-1.5 text-xs font-bold text-[var(--text-primary)]">
                    <FileCode2 class="h-3.5 w-3.5 text-[var(--block-weekly)]" />
                    MAA 执行层 · 步骤快照与日志
                    <span
                      v-if="detail.maa.truncated"
                      class="rounded bg-[var(--warning-soft)] px-1.5 py-0.5 text-[10px] text-[var(--warning)]"
                    >
                      已截断
                    </span>
                  </div>
                  <div class="inline-flex rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-0.5 text-[10.5px] font-semibold">
                    <button
                      v-for="tab in ([['stderr', 'stderr'], ['stdout', 'stdout'], ['toml', 'input.toml']] as const)"
                      :key="tab[0]"
                      type="button"
                      class="cursor-pointer rounded-md px-2 py-0.5 transition-colors"
                      :class="
                        maaLogTab === tab[0]
                          ? 'bg-[var(--accent)] text-[var(--accent-fg)]'
                          : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                      "
                      @click="maaLogTab = tab[0]"
                    >
                      {{ tab[1] }}
                    </button>
                  </div>
                </div>

                <!-- Step Results Strip -->
                <div v-if="detail.steps.length > 0" class="flex flex-wrap gap-1.5">
                  <div
                    v-for="st in detail.steps"
                    :key="st.ordinal"
                    class="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2 py-1 text-[11px]"
                  >
                    <span class="font-mono text-[10px] text-[var(--text-muted)]">#{{ st.ordinal }}</span>
                    <span class="font-semibold text-[var(--text-primary)]">{{ st.displayName }}</span>
                    <span class="rounded px-1.5 py-0.5 text-[9.5px] font-semibold" :class="stepBadge(st.status)">
                      {{ st.status }}
                    </span>
                  </div>
                </div>

                <!-- Interventions (if any) -->
                <div v-if="detail.interventions.length > 0" class="rounded-lg bg-[var(--warning-soft)] px-3 py-2 text-[11px] text-[var(--warning)]">
                  期间记录到 {{ detail.interventions.length }} 次人工介入：
                  {{ detail.interventions.map((iv) => `${iv.kind}${iv.ordinal ? ` (#${iv.ordinal})` : ''}`).join('、') }}
                </div>

                <IncidentHints v-if="maaLogTab !== 'toml'" :text="detail.maa[maaLogTab]" />
                <div class="relative">
                  <button
                    type="button"
                    class="ez-press absolute top-2 right-2 inline-flex cursor-pointer items-center gap-1 rounded bg-slate-800/90 px-2 py-1 text-[10px] text-slate-200 hover:bg-slate-700"
                    @click="
                      copyText(
                        maaLogTab === 'stderr'
                          ? detail.maa.stderr
                          : maaLogTab === 'stdout'
                            ? detail.maa.stdout
                            : detail.maa.inputToml,
                        maaLogTab,
                      )
                    "
                  >
                    <Copy class="h-3 w-3" />
                    复制
                  </button>
                  <pre class="max-h-56 overflow-auto rounded-xl bg-[#0a0f18] p-3 pr-16 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all text-slate-200">{{
                    (maaLogTab === 'stderr'
                      ? detail.maa.stderr
                      : maaLogTab === 'stdout'
                        ? detail.maa.stdout
                        : detail.maa.inputToml) || '（无输出内容）'
                  }}</pre>
                </div>
              </section>

              <!-- Layer 2: Android / Redroid Layer (logcat) -->
              <section class="space-y-2">
                <div class="flex items-center justify-between">
                  <div class="flex items-center gap-1.5 text-xs font-bold text-[var(--text-primary)]">
                    <Smartphone class="h-3.5 w-3.5 text-[var(--block-daily)]" />
                    Android / Redroid 层 · 有界 logcat
                    <span v-if="detail.android.truncated" class="rounded bg-[var(--warning-soft)] px-1.5 py-0.5 text-[10px] text-[var(--warning)]">
                      已截断
                    </span>
                  </div>
                  <button
                    v-if="detail.android.logcat"
                    type="button"
                    class="inline-flex cursor-pointer items-center gap-1 text-[11px] text-[var(--text-secondary)] hover:text-[var(--accent)]"
                    @click="copyText(detail.android.logcat, 'logcat')"
                  >
                    <Copy class="h-3 w-3" />
                    复制 logcat
                  </button>
                </div>
                <IncidentHints :text="detail.android.logcat" />
                <pre class="max-h-56 overflow-auto rounded-xl bg-[#0a0f18] p-3 font-mono text-[10.5px] leading-relaxed whitespace-pre-wrap break-all text-emerald-200/90">{{
                  detail.android.logcat || '（无 logcat 采集内容）'
                }}</pre>
              </section>
            </div>
          </aside>
        </div>
      </Transition>

      <!-- Fullscreen Screenshot Zoom Lightbox -->
      <Transition name="ios-pop">
        <div
          v-if="lightboxUrl"
          class="fixed inset-0 z-[110] flex items-center justify-center bg-black/85 p-6 backdrop-blur-sm"
          @click="lightboxUrl = ''"
        >
          <img
            :src="lightboxUrl"
            alt="放大查看失败截图"
            class="max-h-full max-w-full rounded-xl border border-white/15 shadow-2xl"
          />
          <button
            type="button"
            class="fixed top-5 right-5 cursor-pointer rounded-full bg-white/15 p-2 text-white hover:bg-white/25"
            @click="lightboxUrl = ''"
          >
            <X class="h-5 w-5" />
          </button>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { DownloadCloud, Info, LogOut, RefreshCw, RotateCcw } from 'lucide-vue-next'
import EzCheckbox from '@/components/EzCheckbox.vue'
import { api } from '@/api/client'
import { appState, refreshSettings, refreshUpdateStatus, showToast, logout } from '@/core/state'

defineProps<{
  collapsed: boolean
}>()

const open = ref(false)
const busy = ref(false)
const rootEl = ref<HTMLElement | null>(null)

function onDocClick(e: MouseEvent) {
  if (open.value && rootEl.value && !rootEl.value.contains(e.target as Node)) {
    open.value = false
  }
}

onMounted(() => document.addEventListener('mousedown', onDocClick))
onBeforeUnmount(() => document.removeEventListener('mousedown', onDocClick))

const panel = computed(() => appState.updateStatus?.panel)
const updating = computed(() => ['checking', 'downloading', 'verifying', 'applying'].includes(panel.value?.state ?? ''))
const autoUpdate = computed(() => appState.settings?.settings.panelAutoUpdate ?? panel.value?.autoUpdate ?? false)
const badge = computed(() => {
  const status = panel.value
  switch (status?.state) {
    case 'checking': return '检查中…'
    case 'available': return '发现 ' + status.latestVersion
    case 'downloading': return status.progress ? '下载中 ' + Math.round(status.progress.percent) + '%' : '下载中…'
    case 'verifying': return '校验中…'
    case 'waiting_idle': return '等待空闲'
    case 'applying': return '重启中…'
    case 'up_to_date': return '已是最新'
    case 'failed': return '更新失败'
    default: return ''
  }
})

async function handlePanelUpdate(enabled?: boolean) {
  if (busy.value) return
  busy.value = true
  try {
    if (enabled !== undefined) {
      appState.updateStatus = await api.setPanelAutoUpdate(enabled)
      if (appState.settings) appState.settings.settings.panelAutoUpdate = enabled
      if (!enabled) return
    }
    const apply = enabled === undefined && panel.value?.helperAvailable &&
      (panel.value.state === 'available' || panel.value.state === 'waiting_idle')
    appState.updateStatus = await (apply ? api.applyPanelUpdate() : api.checkPanelUpdate())
    const status = appState.updateStatus.panel
    if (status.state === 'available') {
      const hint = status.helperAvailable ? '再次点击「更新本面板」即可安装' : status.message
      showToast('发现 ' + status.latestVersion + '，' + hint, 'info')
    } else if (status.state === 'waiting_idle') {
      showToast(status.message, 'info')
    } else if (status.state === 'up_to_date') {
      showToast('面板已是最新版本', 'success')
    }
  } catch (err) {
    if (panel.value?.state !== 'applying') {
      showToast(err instanceof Error ? err.message : '面板更新失败', 'error')
      await refreshUpdateStatus()
    }
  } finally {
    busy.value = false
  }
}

async function handleRestart() {
  if (!window.confirm('确认安全重启 maa-EZGUI 控制面？（若当前无任务、投屏或更新占用，将立即由 systemd 重启）')) return
  busy.value = true
  try {
    const res = await api.restartPanel()
    showToast(res.message || '已发出重启指令', 'success')
    open.value = false
  } catch (err) {
    showToast(err instanceof Error ? err.message : '重启不可用（开发模式需手动重启）', 'error')
  } finally {
    busy.value = false
  }
}

async function handleResetDefaults() {
  if (!window.confirm('确认初始化默认偏好配置？（仅重置面板偏好，不会删除你的密码、任务库与生效序列）')) return
  busy.value = true
  try {
    await api.resetDefaultSettings()
    await refreshSettings()
    showToast('已恢复面板默认偏好配置', 'success')
    open.value = false
  } catch (err) {
    showToast(err instanceof Error ? err.message : '初始化默认配置失败', 'error')
  } finally {
    busy.value = false
  }
}

async function handleLogout() {
  open.value = false
  await logout()
}
</script>

<template>
  <div ref="rootEl" class="relative min-w-0">
    <button
      type="button"
      title="版本信息与维护选项"
      class="ez-press inline-flex max-w-full cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:border-[var(--accent)] hover:text-[var(--text-primary)]"
      @click.stop="open = !open"
    >
      <Info class="h-3.5 w-3.5 shrink-0" />
      <span v-if="!collapsed" class="min-w-0 truncate font-mono">{{ appState.settings?.version || panel?.currentVersion || '—' }}</span>
    </button>

    <!-- iOS-Style Rightward Expanding Popover Menu -->
    <Transition name="ios-slide-right">
      <div
        v-if="open"
        class="ez-card absolute bottom-0 left-full z-50 ml-2 w-60 p-2"
        style="box-shadow: var(--shadow-popover)"
      >
        <div class="mb-2 flex items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-2 pb-2 text-xs">
          <span class="font-bold text-[var(--text-primary)]">maa-EZGUI</span>
          <EzCheckbox
            :model-value="autoUpdate"
            label="自动更新"
            size="sm"
            :disabled="busy || updating"
            @update:model-value="handlePanelUpdate"
          />
        </div>

        <div class="space-y-1 text-xs">
          <button
            type="button"
            :disabled="busy || updating"
            class="ez-press flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
            @click="handlePanelUpdate()"
          >
            <DownloadCloud class="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
            <span class="shrink-0">更新本面板</span>
            <span
              v-if="badge"
              class="ml-auto truncate rounded-md bg-[var(--bg-surface-hover)] px-1.5 py-0.5 text-[10px] tabular-nums"
              :class="panel?.state === 'failed' ? 'text-[var(--danger)]' : 'text-[var(--accent)]'"
              :title="badge"
            >{{ badge }}</span>
          </button>
          <p
            v-if="panel?.message && ['available', 'failed', 'waiting_idle'].includes(panel.state)"
            class="px-2.5 pb-1 text-[11px] leading-relaxed break-words text-[var(--text-muted)]"
            role="status"
          >{{ panel.message }}</p>

          <button
            type="button"
            :disabled="busy || updating"
            class="ez-press flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
            @click="handleRestart"
          >
            <RefreshCw class="h-3.5 w-3.5 text-[var(--warning)]" />
            重启控制面
          </button>

          <button
            type="button"
            :disabled="busy || updating"
            class="ez-press flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
            @click="handleResetDefaults"
          >
            <RotateCcw class="h-3.5 w-3.5 text-[var(--text-secondary)]" />
            初始化默认配置
          </button>

          <div v-if="!appState.auth.authDisabled" class="my-1 border-t border-[var(--border-subtle)]" />

          <button
            v-if="!appState.auth.authDisabled"
            type="button"
            class="ez-press flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[var(--danger)] hover:bg-[var(--danger-soft)]"
            @click="handleLogout"
          >
            <LogOut class="h-3.5 w-3.5" />
            退出登录
          </button>
        </div>
      </div>
    </Transition>
  </div>
</template>

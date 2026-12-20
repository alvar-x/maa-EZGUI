<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { DownloadCloud, Info, LogOut, RefreshCw, RotateCcw } from 'lucide-vue-next'
import { api } from '@/api/client'
import { appState, refreshSettings, showToast, logout } from '@/core/state'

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

async function handleCheckPanelUpdate() {
  open.value = false
  showToast('面板当前运行版本 ' + (appState.settings?.version ?? 'dev'), 'info')
}

async function handleRestart() {
  if (!window.confirm('确认安全重启 maa-EZGUI 控制面？（将等待当前任务与投屏释放后由 systemd 拉起）')) return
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
      <span v-if="!collapsed" class="min-w-0 truncate font-mono">{{ appState.settings?.version || 'v1.0' }}</span>
    </button>

    <!-- iOS-Style Rightward Expanding Popover Menu -->
    <Transition name="ios-slide-right">
      <div
        v-if="open"
        class="ez-card absolute bottom-0 left-full z-50 ml-2 w-60 p-2"
        style="box-shadow: var(--shadow-popover)"
      >
        <div class="mb-2 border-b border-[var(--border-subtle)] px-2 pb-2 text-[11px]">
          <div class="truncate font-bold text-[var(--text-primary)]" :title="appState.settings?.version || 'dev'">
            maa-EZGUI {{ appState.settings?.version || 'dev' }}
          </div>
          <div
            class="mt-0.5 truncate font-mono text-[10px] text-[var(--text-muted)]"
            :title="`Commit: ${appState.settings?.commit || 'local'} · Bundle: ${appState.settings?.maaBundleId || 'system'}`"
          >
            Commit: {{ (appState.settings?.commit || 'local').slice(0, 8) }} · Bundle: {{ appState.settings?.maaBundleId || 'system' }}
          </div>
        </div>

        <div class="space-y-1 text-xs">
          <button
            type="button"
            :disabled="busy"
            class="ez-press flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
            @click="handleCheckPanelUpdate"
          >
            <DownloadCloud class="h-3.5 w-3.5 text-[var(--accent)]" />
            更新本面板
          </button>

          <button
            type="button"
            :disabled="busy"
            class="ez-press flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
            @click="handleRestart"
          >
            <RefreshCw class="h-3.5 w-3.5 text-[var(--warning)]" />
            重启控制面
          </button>

          <button
            type="button"
            :disabled="busy"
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
            :disabled="busy"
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

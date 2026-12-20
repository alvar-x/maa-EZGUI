<script setup lang="ts">
import { useRoute } from 'vue-router'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowLeft,
  ArrowUp,
  Download,
  Eye,
  File as FileIcon,
  Folder,
  FolderOpen,
  Gamepad2,
  Hand,
  Home,
  Monitor,
  MonitorOff,
  OctagonX,
  Power,
  RefreshCw,
  Smartphone,
  Upload,
  Volume1,
  Volume2,
  VolumeX,
  X,
} from 'lucide-vue-next'
import { api } from '@/api/client'
import IosSelect from '@/components/IosSelect.vue'
import { useScreenStream } from '@/core/screenStream'
import {
  appState,
  clientId,
  refreshOverview,
  releaseActiveLease,
  showToast,
  startLeaseHeartbeat,
} from '@/core/state'
import type { DeviceFileEntry, PowerPolicy, VolumeState } from '@/core/types'

const POWER_POLICY_OPTIONS: Array<{ value: PowerPolicy; label: string }> = [
  { value: 'screen_idle_10m', label: '关屏 10 分钟后关机' },
  { value: 'panel_active', label: '面板访问时保持开机' },
  { value: 'always_on', label: '长期开机' },
]

const readOnlyOverlay = ref(false)
const busy = ref(false)
const navBusy = ref(false)
const policyBusy = ref(false)
const volume = ref<VolumeState>({ level: 8, max: 15, muted: false })
const volumeBusy = ref(false)
const confirmDialog = ref<{
  title: string
  message: string
  confirmLabel: string
  onConfirm: () => Promise<void>
} | null>(null)

// Live 1-second clock for smooth shutdown countdown
const nowMs = ref(Date.now())
const serverOffsetMs = ref(0)
let countdownTimer: ReturnType<typeof setInterval> | null = null

// Direct VM File Transfer Drawer state
const filesOpen = ref(false)
const currentDir = ref('/sdcard/Download')
const fileEntries = ref<DeviceFileEntry[]>([])
const filesLoading = ref(false)
const uploading = ref(false)
const fileInputRef = ref<HTMLInputElement | null>(null)

const deviceState = computed(() => appState.overview?.device.deviceState ?? 'off')
const vmOnline = computed(() => deviceState.value === 'ready')
const isSimMode = computed(() => appState.overview?.capabilities.targetKind === 'sim')
const isRunning = computed(() => Boolean(appState.overview?.liveProgress))
const liveStep = computed(() => appState.overview?.liveProgress ?? null)
const powerPolicy = computed<PowerPolicy>(() => {
  const raw = appState.overview?.device.powerPolicy
  if (raw === 'screen_idle_10m' || raw === 'panel_active' || raw === 'always_on') return raw
  return appState.overview?.device.keepAlive ? 'always_on' : 'screen_idle_10m'
})
const graceUntil = computed(() => appState.overview?.device.graceUntil ?? null)
const safeScreenUrl = computed(() => {
  const u = appState.activeLease?.screenUrl ?? ''
  return u.startsWith('/screen-proxy/') ? u : ''
})
const iframeScreenSrc = computed(() => {
  const base = safeScreenUrl.value
  if (!base || isSimMode.value) return base
  if (base.includes('#')) return base
  const wsProto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const udid = 'redroid:5555'
  const wsUrl = `${wsProto}//${window.location.host}/screen-proxy/?action=proxy-adb&remote=tcp%3A8886&udid=${encodeURIComponent(udid)}`
  return `${base}#!action=stream&udid=${encodeURIComponent(udid)}&player=mse&ws=${encodeURIComponent(wsUrl)}`
})

const route = useRoute()
const tabVisible = ref(!document.hidden)
function syncVisibility() {
  tabVisible.value = !document.hidden
}

const streamLeaseId = computed(() =>
  safeScreenUrl.value && !isSimMode.value ? appState.activeLease?.leaseId : undefined,
)
const streamVisible = computed(() =>
  route.name === 'screen' && tabVisible.value &&
  (appState.activeLease?.expiresAt ?? 0) > nowMs.value + serverOffsetMs.value,
)
const { iframeEl, iframeKey, streamState, retryCount, reconnectStream } = useScreenStream(streamLeaseId, streamVisible)

const readyLabel = computed(() => {
  if (!appState.activeLease) return '虚拟机在线'
  if (isSimMode.value || streamState.value === 'streaming') return '屏幕已连接'
  return streamState.value === 'stalled' ? '画面未连接' : '屏幕连接中'
})

watch(
  () => appState.overview?.serverTime,
  (st) => {
    if (st) {
      serverOffsetMs.value = st - Date.now()
    }
  },
  { immediate: true },
)

const countdownSec = computed(() => {
  if (deviceState.value !== 'ready' || !graceUntil.value || isRunning.value) return 0
  const estServerNow = nowMs.value + serverOffsetMs.value
  return Math.max(0, Math.ceil((graceUntil.value - estServerNow) / 1000))
})

const isCountingDown = computed(() => deviceState.value === 'ready' && countdownSec.value > 0)

function formatCountdown(sec: number): string {
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

const deviceBadge = computed(() => {
  if (deviceState.value === 'ready' && isCountingDown.value) {
    return {
      label: `剩余 ${formatCountdown(countdownSec.value)} 关机`,
      cls: 'bg-[var(--warning-soft)] text-[var(--warning)]',
      pulse: false,
    }
  }
  const map: Record<string, { label: string; cls: string; pulse?: boolean }> = {
    off: { label: '虚拟机已关机', cls: 'bg-[var(--bg-surface-hover)] text-[var(--text-secondary)]' },
    booting: { label: '虚拟机启动中…', cls: 'bg-[var(--warning-soft)] text-[var(--warning)]', pulse: true },
    ready: {
      label: readyLabel.value,
      cls: 'bg-[var(--success-soft)] text-[var(--success)]',
    },
    stopping: { label: '虚拟机关机中…', cls: 'bg-[var(--warning-soft)] text-[var(--warning)]', pulse: true },
    fault: { label: '设备异常', cls: 'bg-[var(--danger-soft)] text-[var(--danger)]' },
  }
  return map[deviceState.value] ?? map.off
})

async function refreshVolume() {
  if (!vmOnline.value) return
  try {
    volume.value = await api.getVolume()
  } catch {
    // ignore transient read error
  }
}

async function handleVolume(action: 'up' | 'down' | 'mute' | 'set', level?: number) {
  if (!vmOnline.value || volumeBusy.value) return
  volumeBusy.value = true
  try {
    volume.value = await api.adjustVolume(action, level)
  } catch (err) {
    showToast(err instanceof Error ? err.message : '音量调节失败', 'error')
  } finally {
    volumeBusy.value = false
  }
}

async function handleNavKey(key: 'back' | 'home') {
  if (!vmOnline.value || navBusy.value) return
  navBusy.value = true
  try {
    await api.sendKeyEvent(key)
  } catch (err) {
    showToast(err instanceof Error ? err.message : '发送安卓按键失败', 'error')
  } finally {
    navBusy.value = false
  }
}

async function handleStartVM() {
  busy.value = true
  try {
    await api.openVM()
    await refreshOverview()
    await refreshVolume()
    showToast('安卓虚拟机已开机', 'success')
    if (filesOpen.value) void loadFiles(currentDir.value)
  } catch (err) {
    showToast(err instanceof Error ? err.message : '启动虚拟机失败', 'error')
  } finally {
    busy.value = false
  }
}

function requestShutdownVM() {
  if (isRunning.value) {
    showToast('当前有 MAA 任务正在运行，请先终止任务后再关机', 'error')
    return
  }
  confirmDialog.value = {
    title: '确认关闭安卓虚拟机',
    message: '关闭后将断开当前投屏连接并释放容器内存，不影响已保存的排程任务。',
    confirmLabel: '确认关机',
    onConfirm: async () => {
      busy.value = true
      try {
        if (appState.activeLease) {
          await releaseActiveLease()
        }
        await api.shutdownVM()
        await refreshOverview()
        fileEntries.value = []
        showToast('安卓虚拟机已安全关闭', 'info')
      } catch (err) {
        showToast(err instanceof Error ? err.message : '关闭虚拟机失败', 'error')
      } finally {
        busy.value = false
      }
    },
  }
}

async function handlePowerButton() {
  if (busy.value || deviceState.value === 'booting' || deviceState.value === 'stopping') return
  if (vmOnline.value) {
    requestShutdownVM()
  } else {
    await handleStartVM()
  }
}

async function ensureOpen(launchGame: boolean) {
  busy.value = true
  try {
    const lease = launchGame ? await api.openGame(clientId.value) : await api.openScreen(clientId.value)
    startLeaseHeartbeat(lease)
    showToast(launchGame ? '设备已唤醒并启动 B 服明日方舟' : '已开启屏幕投屏（ws-scrcpy）', 'success')
    await refreshOverview()
    await refreshVolume()
  } catch (err) {
    showToast(err instanceof Error ? err.message : '连接屏幕失败', 'error')
  } finally {
    busy.value = false
  }
}

async function handleToggleScreen() {
  if (busy.value) return
  if (appState.activeLease) {
    busy.value = true
    try {
      await releaseActiveLease()
      readOnlyOverlay.value = false
      const msg =
        powerPolicy.value === 'screen_idle_10m'
          ? '已关闭屏幕连接，虚拟机将按策略进入关机倒计时'
          : '已关闭屏幕连接（ws-scrcpy 已停止）'
      showToast(msg, 'info')
    } catch (err) {
      showToast(err instanceof Error ? err.message : '关闭屏幕失败', 'error')
    } finally {
      busy.value = false
    }
    return
  }
  await ensureOpen(false)
}

async function handleLaunchGameButton() {
  if (busy.value) return
  if (appState.activeLease && vmOnline.value) {
    const { leaseId } = appState.activeLease
    busy.value = true
    try {
      await api.launchGameOnDevice()
      if (appState.activeLease?.leaseId === leaseId) {
        appState.activeLease = { ...appState.activeLease, gameStarted: true }
      }
      showToast('已拉起 B 服明日方舟', 'success')
    } catch (err) {
      showToast(err instanceof Error ? err.message : '启动游戏失败', 'error')
    } finally {
      busy.value = false
    }
    return
  }
  await ensureOpen(true)
}

function requestCancelAndTakeover() {
  confirmDialog.value = {
    title: '终止任务并接管屏幕',
    message: '将立即中断当前正在执行的 MAA 任务，并将控制权完全移交手动操作。',
    confirmLabel: '终止并接管',
    onConfirm: async () => {
      busy.value = true
      try {
        await api.cancelActiveRun(appState.activeLease?.leaseId)
        readOnlyOverlay.value = false
        showToast('已请求终止当前任务，屏幕已移交手动控制', 'success')
        await refreshOverview()
      } catch (err) {
        showToast(err instanceof Error ? err.message : '终止任务失败', 'error')
      } finally {
        busy.value = false
      }
    },
  }
}

async function runConfirmDialog() {
  const dlg = confirmDialog.value
  if (!dlg) return
  confirmDialog.value = null
  await dlg.onConfirm()
}

async function handlePowerPolicyChange(nextPolicy: string) {
  const val = nextPolicy as PowerPolicy
  if (policyBusy.value || val === powerPolicy.value) return
  policyBusy.value = true
  try {
    await api.setPowerPolicy(val)
    await refreshOverview()
    const labels: Record<PowerPolicy, string> = {
      screen_idle_10m: '已切换为：关屏 10 分钟后自动关机',
      panel_active: '已切换为：面板访问时保持开机',
      always_on: '已切换为：长期开机',
    }
    showToast(labels[val] ?? '启动策略已更新', 'info')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '切换启动策略失败', 'error')
  } finally {
    policyBusy.value = false
  }
}

// ---- Direct VM File Manager (/sdcard) ----
async function loadFiles(dir: string) {
  if (!vmOnline.value) {
    fileEntries.value = []
    return
  }
  filesLoading.value = true
  try {
    const res = await api.listDeviceFiles(dir)
    currentDir.value = res.dir
    fileEntries.value = res.files ?? []
  } catch (err) {
    showToast(err instanceof Error ? err.message : '读取虚拟机目录失败', 'error')
  } finally {
    filesLoading.value = false
  }
}

function toggleFilesDrawer() {
  filesOpen.value = !filesOpen.value
  if (filesOpen.value && vmOnline.value) {
    void loadFiles(currentDir.value)
  }
}

function goParentDir() {
  if (currentDir.value === '/sdcard') return
  const parts = currentDir.value.split('/').filter(Boolean)
  parts.pop()
  const parent = parts.length <= 1 ? '/sdcard' : '/' + parts.join('/')
  void loadFiles(parent)
}

function triggerUploadPicker() {
  if (!vmOnline.value) {
    showToast('请先点击右上角开机键启动安卓虚拟机', 'info')
    return
  }
  fileInputRef.value?.click()
}

async function onFileSelected(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  uploading.value = true
  try {
    const res = await api.uploadDeviceFile(currentDir.value, file)
    showToast(`已上传至虚拟机：${res.path}`, 'success')
    await loadFiles(currentDir.value)
  } catch (err) {
    showToast(err instanceof Error ? err.message : '上传文件失败', 'error')
  } finally {
    uploading.value = false
  }
}

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

watch([vmOnline, () => appState.navigationRefreshTick], ([online]) => {
  if (route.name !== 'screen') {
    confirmDialog.value = null
    return
  }
  if (online) {
    void refreshVolume()
    if (filesOpen.value) void loadFiles(currentDir.value)
  }
}, { immediate: true })

onMounted(() => {
  document.addEventListener('visibilitychange', syncVisibility)
  countdownTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, 1000)
})

onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', syncVisibility)
  if (countdownTimer) {
    clearInterval(countdownTimer)
    countdownTimer = null
  }
})
</script>

<template>
  <div class="flex h-[calc(100dvh-4.5rem)] flex-col lg:h-screen">
    <!-- Grounded Square Fixed Top Bar -->
    <header class="ez-shell-square sticky top-0 z-20 border-b px-4 py-2.5 lg:px-6">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <!-- Left: Live VM / Countdown Status + Running Step + Volume Control + Android Home/Back -->
        <div class="flex flex-wrap items-center gap-2">
          <span
            class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-semibold tabular-nums transition-colors"
            :class="deviceBadge.cls"
            :title="isCountingDown ? '虚拟机已进入空闲自动关机倒计时' : '安卓虚拟机状态'"
          >
            <span
              class="h-2 w-2 rounded-full bg-current"
              :class="{ 'animate-pulse': deviceBadge.pulse }"
            />
            {{ deviceBadge.label }}
          </span>

          <!-- Real-time Running Step Indicator -->
          <div
            v-if="liveStep"
            class="inline-flex items-center gap-2 rounded-full bg-[var(--accent-soft)] px-3 py-1 text-xs font-medium text-[var(--accent)]"
          >
            <span class="h-2 w-2 animate-pulse rounded-full bg-[var(--accent)]" />
            <span v-if="liveStep.confidence === 'high'">
              正在运行：<strong>{{ liveStep.displayName }}</strong> ({{ liveStep.ordinal }}/{{ liveStep.totalSteps }})
            </span>
            <span v-else>任务运行中 · 详细进度同步中</span>
          </div>

          <!-- Media Volume Control Pill -->
          <div
            v-if="vmOnline"
            class="inline-flex items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-1.5 py-1 text-xs"
            title="安卓虚拟机媒体音量"
          >
            <button
              type="button"
              :disabled="volumeBusy"
              :title="volume.muted || volume.level === 0 ? '取消静音' : '静音'"
              class="ez-press cursor-pointer rounded p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
              @click="handleVolume('mute')"
            >
              <VolumeX v-if="volume.muted || volume.level === 0" class="h-3.5 w-3.5 text-[var(--danger)]" />
              <Volume1 v-else-if="volume.level <= 7" class="h-3.5 w-3.5" />
              <Volume2 v-else class="h-3.5 w-3.5" />
            </button>

            <button
              type="button"
              :disabled="volumeBusy || volume.level <= 0"
              title="降低音量"
              class="ez-press cursor-pointer rounded px-1.5 py-0.5 font-mono text-xs font-bold text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
              @click="handleVolume('down')"
            >
              −
            </button>

            <input
              type="range"
              :min="0"
              :max="volume.max || 15"
              :value="volume.muted ? 0 : volume.level"
              class="h-1 w-16 cursor-pointer accent-[var(--accent)]"
              @change="handleVolume('set', Number(($event.target as HTMLInputElement).value))"
            />

            <button
              type="button"
              :disabled="volumeBusy || volume.level >= (volume.max || 15)"
              title="提高音量"
              class="ez-press cursor-pointer rounded px-1.5 py-0.5 font-mono text-xs font-bold text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
              @click="handleVolume('up')"
            >
              +
            </button>

            <span class="min-w-[30px] text-center font-mono text-[10.5px] text-[var(--text-muted)]">
              {{ volume.muted ? 0 : volume.level }}/{{ volume.max || 15 }}
            </span>
          </div>

          <!-- Android Home & Back Navigation Buttons (Right of Volume Control) -->
          <div
            v-if="vmOnline"
            class="inline-flex items-center gap-0.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-0.5 text-xs"
          >
            <button
              type="button"
              :disabled="navBusy"
              title="安卓返回键 (Back)"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
              @click="handleNavKey('back')"
            >
              <ArrowLeft class="h-3.5 w-3.5" />
              返回
            </button>
            <span class="h-3.5 w-px bg-[var(--border-subtle)]" />
            <button
              type="button"
              :disabled="navBusy"
              title="返回安卓主菜单 (Home)"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
              @click="handleNavKey('home')"
            >
              <Home class="h-3.5 w-3.5" />
              主菜单
            </button>
          </div>
        </div>

        <!-- Right: Screen WS Toggle -> Other Controls -> Startup Policy Dropdown -> Launch Game -> Power Button (far right) -->
        <div class="flex flex-wrap items-center gap-1.5">
          <!-- Screen (ws-scrcpy) Toggle — replaces original Start VM slot -->
          <button
            type="button"
            :disabled="busy || deviceState === 'booting' || deviceState === 'stopping'"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] border px-2.5 py-1.5 text-xs font-semibold transition disabled:opacity-50"
            :class="
              appState.activeLease
                ? 'border-[var(--border-strong)] bg-[var(--bg-surface-subtle)] text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]'
                : 'border-[var(--accent)] bg-[var(--accent)] text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]'
            "
            @click="handleToggleScreen"
          >
            <MonitorOff v-if="appState.activeLease" class="h-3.5 w-3.5" />
            <Monitor v-else class="h-3.5 w-3.5" />
            {{ appState.activeLease ? '关闭屏幕' : '启动屏幕' }}
          </button>

          <!-- Direct VM File Manager Toggle -->
          <button
            type="button"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] border px-2.5 py-1.5 text-xs font-medium transition"
            :class="
              filesOpen
                ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                : 'border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]'
            "
            @click="toggleFilesDrawer"
          >
            <FolderOpen class="h-3.5 w-3.5" />
            文件传输
          </button>

          <!-- Anti-misclick Read-only Toggle -->
          <button
            v-if="appState.activeLease"
            type="button"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] border px-2.5 py-1.5 text-xs font-medium transition"
            :class="
              readOnlyOverlay
                ? 'border-[var(--warning)] bg-[var(--warning-soft)] text-[var(--warning)]'
                : 'border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]'
            "
            @click="readOnlyOverlay = !readOnlyOverlay"
          >
            <Eye v-if="readOnlyOverlay" class="h-3.5 w-3.5" />
            <Hand v-else class="h-3.5 w-3.5" />
            {{ readOnlyOverlay ? '观战防误触' : '协同触控' }}
          </button>

          <!-- Cancel MAA & Full Takeover -->
          <button
            v-if="isRunning"
            type="button"
            :disabled="busy"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--danger)] px-3 py-1.5 text-xs font-semibold text-white hover:opacity-90 disabled:opacity-60"
            @click="requestCancelAndTakeover"
          >
            <OctagonX class="h-3.5 w-3.5" />
            终止任务并接管
          </button>

          <!-- Power Startup Policy Dropdown (No Icon, No Label) -->
          <IosSelect
            :model-value="powerPolicy"
            :options="POWER_POLICY_OPTIONS"
            compact
            @update:model-value="handlePowerPolicyChange(String($event))"
          />

          <!-- Standalone Launch Game Button (immediately left of Power button, right of other buttons) -->
          <button
            type="button"
            :disabled="busy || deviceState === 'booting' || deviceState === 'stopping'"
            title="启动 / 切回 B 服明日方舟"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] border border-[var(--accent)]/40 bg-[var(--accent-soft)] px-2.5 py-1.5 text-xs font-semibold text-[var(--accent)] hover:bg-[var(--accent)] hover:text-[var(--accent-fg)] disabled:opacity-50"
            @click="handleLaunchGameButton"
          >
            <Gamepad2 class="h-3.5 w-3.5" />
            打开游戏
          </button>

          <!-- Top-Right Corner: VM Power On / Off Icon Button -->
          <button
            type="button"
            :disabled="busy || deviceState === 'booting' || deviceState === 'stopping' || (vmOnline && isRunning)"
            :title="
              vmOnline
                ? isRunning
                  ? '任务运行期间不可直接关机'
                  : '关闭安卓虚拟机释放内存'
                : '启动安卓虚拟机'
            "
            :aria-label="vmOnline ? '关闭安卓虚拟机' : '启动安卓虚拟机'"
            class="ez-press inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-[var(--radius-control)] border transition disabled:cursor-not-allowed disabled:opacity-45"
            :class="
              vmOnline
                ? 'border-[var(--danger)]/45 bg-[var(--danger-soft)] text-[var(--danger)] hover:bg-[var(--danger)] hover:text-white'
                : 'border-[var(--success)]/45 bg-[var(--success-soft)] text-[var(--success)] hover:bg-[var(--success)] hover:text-white'
            "
            @click="handlePowerButton"
          >
            <Power class="h-4 w-4" />
          </button>
        </div>
      </div>
    </header>

    <!-- Main Body: Screen Canvas + Slide-in Direct VM File Transfer Drawer -->
    <div class="relative flex min-h-0 flex-1 gap-3 p-3 lg:p-4">
      <!-- Screen Stream Canvas -->
      <div class="ez-card relative flex min-w-0 flex-1 items-center justify-center overflow-hidden bg-black/90">
        <template v-if="safeScreenUrl && isSimMode">
          <!-- Local Simulation Screen Canvas (real devices stream through ws-scrcpy) -->
          <div class="flex h-full w-full flex-col items-center justify-center gap-4 bg-gradient-to-br from-slate-900 via-slate-950 to-slate-900 p-6 text-center text-slate-200">
            <div class="flex h-16 w-16 items-center justify-center rounded-2xl border border-sky-400/30 bg-sky-500/15 text-sky-400 shadow-lg">
              <Gamepad2 v-if="appState.activeLease?.gameStarted" class="h-8 w-8" />
              <Smartphone v-else class="h-8 w-8" />
            </div>
            <div class="space-y-1">
              <div class="text-base font-bold text-white">
                {{ appState.activeLease?.gameStarted ? '模拟画面 · 明日方舟 (Bilibili 服)' : '模拟画面 · Redroid 安卓桌面' }}
              </div>
              <p class="max-w-md text-xs text-slate-400">
                当前运行在本地 <code class="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-sky-300">--sim</code> 预览模式，本机未启动真实 <code class="font-mono">ws-scrcpy</code> 容器；连接实际设备后可通过面板查看投屏。
              </p>
            </div>
            <div class="flex flex-wrap items-center justify-center gap-2 text-[11px]">
              <span class="rounded-full border border-emerald-500/30 bg-emerald-500/10 px-3 py-1 text-emerald-300">
                屏幕流已开启 · 心跳保活中
              </span>
              <span class="rounded-full border border-slate-700 bg-slate-800/80 px-3 py-1 font-mono text-slate-300">
                媒体音量 {{ volume.muted ? '静音' : `${volume.level}/${volume.max}` }}
              </span>
            </div>
          </div>
          <div
            v-if="readOnlyOverlay"
            class="absolute inset-0 flex items-end justify-center bg-transparent pb-4"
          >
            <span class="rounded-full bg-black/70 px-3 py-1 text-xs text-white/90">
              防误触观战模式：点击顶部「观战防误触」可随时解锁协同操作
            </span>
          </div>
        </template>

        <template v-else-if="safeScreenUrl">
          <iframe
            :key="iframeKey"
            ref="iframeEl"
            :src="iframeScreenSrc"
            title="ws-scrcpy"
            class="h-full w-full border-0"
            allow="fullscreen"
          />
          <div
            v-if="streamVisible && streamState !== 'streaming'"
            role="status"
            class="absolute inset-0 z-10 flex flex-col items-center justify-center gap-3 bg-black/35 text-center text-xs text-white"
          >
            <template v-if="streamState === 'stalled'">
              <p>暂时没有收到画面，投屏会话仍在保持。</p>
              <button
                type="button"
                class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--accent)] px-3 py-2 font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
                @click="reconnectStream"
              >
                <RefreshCw class="h-3.5 w-3.5" />
                重新连接画面
              </button>
            </template>
            <span v-else class="inline-flex items-center gap-2 rounded-full bg-black/70 px-3 py-1.5">
              <RefreshCw class="h-3.5 w-3.5 animate-spin" />
              {{ streamState === 'retrying' ? `正在重连画面（第 ${retryCount} 次）…` : '正在建立投屏视频流…' }}
            </span>
          </div>
          <div
            v-if="readOnlyOverlay"
            class="absolute inset-0 flex items-end justify-center bg-transparent pb-4"
          >
            <span class="rounded-full bg-black/70 px-3 py-1 text-xs text-white/90">
              防误触观战模式：点击顶部「观战防误触」可随时解锁协同操作
            </span>
          </div>
        </template>

        <div v-else class="flex flex-col items-center gap-4 p-6 text-center">
          <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-[var(--accent-soft)] text-[var(--accent)]">
            <Monitor class="h-7 w-7" />
          </div>
          <div>
            <h3 class="text-base font-semibold text-white">尚未开启投屏会话</h3>
            <p class="mt-1 max-w-sm text-xs text-slate-400">
              可通过右上角开关机键启停安卓虚拟机、切换启动策略，或点击「启动屏幕 / 打开游戏」开启实时投屏。
            </p>
          </div>
          <div class="flex flex-wrap justify-center gap-2.5">
            <button
              type="button"
              :disabled="busy"
              class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--accent)] px-4 py-2 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-60"
              @click="handleLaunchGameButton"
            >
              <Gamepad2 class="h-4 w-4" />
              {{ busy ? '唤醒中…' : '打开游戏' }}
            </button>
            <button
              type="button"
              :disabled="busy"
              class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] border border-slate-700 bg-slate-800 px-4 py-2 text-xs font-medium text-slate-200 hover:bg-slate-700 disabled:opacity-60"
              @click="ensureOpen(false)"
            >
              <Monitor class="h-4 w-4" />
              启动屏幕
            </button>
          </div>
        </div>
      </div>

      <!-- Direct VM File Transfer Drawer (/sdcard push & pull) -->
      <Transition name="ios-slide-right">
        <aside
          v-if="filesOpen"
          class="ez-card flex w-full max-w-[360px] shrink-0 flex-col overflow-hidden"
        >
          <div class="flex items-center justify-between border-b border-[var(--border-subtle)] px-3.5 py-2.5">
            <div class="flex items-center gap-1.5">
              <FolderOpen class="h-4 w-4 text-[var(--accent)]" />
              <h3 class="text-xs font-bold text-[var(--text-primary)]">虚拟机文件直连</h3>
            </div>
            <button
              type="button"
              class="cursor-pointer rounded-md p-1 text-[var(--text-muted)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
              @click="filesOpen = false"
            >
              <X class="h-3.5 w-3.5" />
            </button>
          </div>

          <!-- Quick Directory Shortcuts + Upload Action -->
          <div class="space-y-2 border-b border-[var(--border-subtle)] p-3">
            <div class="flex flex-wrap items-center gap-1">
              <button
                v-for="quick in ['/sdcard', '/sdcard/Download', '/sdcard/Pictures']"
                :key="quick"
                type="button"
                class="cursor-pointer rounded-md px-2 py-0.5 font-mono text-[10.5px] transition"
                :class="
                  currentDir === quick
                    ? 'bg-[var(--accent-soft)] font-semibold text-[var(--accent)]'
                    : 'bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]'
                "
                @click="loadFiles(quick)"
              >
                {{ quick.replace('/sdcard', 'sdcard') }}
              </button>
            </div>

            <div class="flex items-center gap-1.5">
              <button
                type="button"
                :disabled="!vmOnline || currentDir === '/sdcard'"
                title="返回上级目录"
                class="ez-press flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
                @click="goParentDir"
              >
                <ArrowUp class="h-3.5 w-3.5" />
              </button>
              <div class="min-w-0 flex-1 truncate rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2 py-1 font-mono text-[11px] text-[var(--text-primary)]">
                {{ currentDir }}
              </div>
              <button
                type="button"
                :disabled="!vmOnline || filesLoading"
                title="刷新目录"
                class="ez-press flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
                @click="loadFiles(currentDir)"
              >
                <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': filesLoading }" />
              </button>
            </div>

            <input ref="fileInputRef" type="file" class="hidden" @change="onFileSelected" />
            <button
              type="button"
              :disabled="!vmOnline || uploading"
              class="ez-press flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg bg-[var(--accent)] px-3 py-1.5 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
              @click="triggerUploadPicker"
            >
              <Upload class="h-3.5 w-3.5" />
              {{ uploading ? '正在推送到虚拟机…' : '上传文件到当前目录' }}
            </button>
          </div>

          <!-- File List -->
          <div class="flex-1 overflow-y-auto p-2">
            <div v-if="!vmOnline" class="flex h-full flex-col items-center justify-center gap-2 p-6 text-center text-xs text-[var(--text-muted)]">
              <p>安卓虚拟机当前未开机</p>
              <button
                type="button"
                class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-3 py-1.5 text-xs font-semibold text-[var(--accent-fg)]"
                @click="handleStartVM"
              >
                <Power class="h-3.5 w-3.5" />
                立即开机
              </button>
            </div>

            <div v-else-if="filesLoading && fileEntries.length === 0" class="py-8 text-center text-xs text-[var(--text-muted)]">
              正在读取目录…
            </div>

            <div v-else-if="fileEntries.length === 0" class="py-8 text-center text-xs text-[var(--text-muted)]">
              该目录暂无文件
            </div>

            <div v-else class="space-y-1">
              <div
                v-for="item in fileEntries"
                :key="item.path"
                class="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-xs transition hover:bg-[var(--bg-surface-hover)]"
              >
                <button
                  v-if="item.isDir"
                  type="button"
                  class="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left"
                  @click="loadFiles(item.path)"
                >
                  <Folder class="h-4 w-4 shrink-0 text-[var(--warning)]" />
                  <span class="truncate font-medium text-[var(--text-primary)]">{{ item.name }}</span>
                </button>

                <div v-else class="flex min-w-0 flex-1 items-center gap-2">
                  <FileIcon class="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
                  <div class="min-w-0 flex-1">
                    <div class="truncate font-medium text-[var(--text-primary)]">{{ item.name }}</div>
                    <div class="font-mono text-[10px] text-[var(--text-muted)]">{{ formatBytes(item.size) }}</div>
                  </div>
                </div>

                <a
                  v-if="!item.isDir"
                  :href="api.downloadDeviceFileUrl(item.path)"
                  :download="item.name"
                  title="下载到本地"
                  class="ez-press inline-flex shrink-0 items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:border-[var(--accent)] hover:text-[var(--accent)]"
                >
                  <Download class="h-3 w-3" />
                  下载
                </a>
              </div>
            </div>
          </div>
        </aside>
      </Transition>
    </div>

    <!-- Custom Styled Confirm Modal -->
    <Teleport to="body">
      <Transition name="ios-pop">
        <div
          v-if="confirmDialog"
          class="fixed inset-0 z-[9995] flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
          @click.self="confirmDialog = null"
        >
          <div class="ez-card w-full max-w-sm space-y-3 p-4 shadow-xl">
            <h3 class="text-sm font-bold text-[var(--text-primary)]">{{ confirmDialog.title }}</h3>
            <p class="text-xs leading-relaxed text-[var(--text-secondary)]">{{ confirmDialog.message }}</p>
            <div class="flex justify-end gap-2 pt-1">
              <button
                type="button"
                class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-1.5 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]"
                @click="confirmDialog = null"
              >
                取消
              </button>
              <button
                type="button"
                class="ez-press cursor-pointer rounded-lg bg-[var(--danger)] px-3.5 py-1.5 text-xs font-semibold text-white hover:opacity-90"
                @click="runConfirmDialog"
              >
                {{ confirmDialog.confirmLabel }}
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

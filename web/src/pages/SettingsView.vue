<script setup lang="ts">
import { useRouter } from 'vue-router'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowUp,
  CheckCircle2,
  Clock,
  Copy,
  Download,
  DownloadCloud,
  File as FileIcon,
  Folder,
  FolderOpen,
  FolderPlus,
  History,
  Lock,
  LogOut,
  RefreshCw,
  RotateCcw,
  Save,
  Server,
  Shield,
  Smartphone,
  Sparkles,
  Trash2,
  Upload,
} from 'lucide-vue-next'
import EzCheckbox from '@/components/EzCheckbox.vue'
import { api } from '@/api/client'
import { uploadAPK } from '@/core/apkUpload'
import { appState, refreshSettings, refreshUpdateStatus, showToast, logout } from '@/core/state'
import type { APKUploadProgress, MAAFileEntry, MAAFileScope, PanelSettings, UpdateTransferProgress } from '@/core/types'

const router = useRouter()
const dismissed = ref(false)
const reopening = ref(false)

async function reopenWizard() {
  reopening.value = true
  try {
    const status = await api.updateOnboardingState({ dismissed: false })
    dismissed.value = status.dismissed
    if (status.allCompleted) showToast('首次引导的所有步骤均已完成', 'success')
    else await router.push('/')
  } catch {
    showToast('无法重新打开首次引导，请稍后重试', 'error')
  } finally {
    reopening.value = false
  }
}

const form = ref<PanelSettings | null>(null)
const formDirty = ref(false)
const currentPassword = ref('')
const newPassword = ref('')
const busyAction = ref('')
const nowTick = ref(Date.now())
let tickTimer: ReturnType<typeof setInterval> | null = null
const notificationFields = [
  ['telegramToken', 'Telegram Bot Token', 'password'],
  ['telegramChatId', 'Telegram Chat ID', 'text'],
  ['smtpHost', 'SMTP 域名（TLS 465）', 'text'],
  ['smtpFrom', '发件邮箱（登录账号）', 'email'],
  ['smtpPassword', '邮箱授权码', 'password'],
  ['smtpTo', '收件邮箱', 'email'],
] as const
let syncingForm = false

// Scoped MAA File Manager state
const maaScopes = ref<MAAFileScope[]>([])
const activeMAAScope = ref('infrast')
const maaCurrentDir = ref('')
const maaFiles = ref<MAAFileEntry[]>([])
const maaFilesLoading = ref(false)
const maaUploading = ref(false)
const maaDragOver = ref(false)
const maaFileInputRef = ref<HTMLInputElement | null>(null)
const newFolderOpen = ref(false)
const newFolderName = ref('')
const deleteTarget = ref<MAAFileEntry | null>(null)

const currentMAAScopeSpec = computed(() => maaScopes.value.find((s) => s.id === activeMAAScope.value) ?? null)

let fileRequest = 0
async function loadMAAFiles(scope = activeMAAScope.value, dir = maaCurrentDir.value) {
  const request = ++fileRequest
  maaFilesLoading.value = true
  try {
    const res = await api.listMAAFiles(scope, dir)
    if (request !== fileRequest) return
    maaScopes.value = res.scopes ?? []
    activeMAAScope.value = res.scope
    maaCurrentDir.value = res.dir
    maaFiles.value = res.files ?? []
  } catch (err) {
    if (request !== fileRequest) return
    showToast(err instanceof Error ? err.message : '读取 MAA 文件目录失败', 'error')
  } finally {
    if (request === fileRequest) maaFilesLoading.value = false
  }
}

function selectMAAScope(scopeId: string) {
  if (scopeId === activeMAAScope.value && maaCurrentDir.value === '') return
  newFolderOpen.value = false
  newFolderName.value = ''
  void loadMAAFiles(scopeId, '')
}

function goMAAParentDir() {
  if (!maaCurrentDir.value) return
  const parts = maaCurrentDir.value.split('/').filter(Boolean)
  parts.pop()
  void loadMAAFiles(activeMAAScope.value, parts.join('/'))
}

function triggerMAAUpload() {
  maaFileInputRef.value?.click()
}

async function uploadMAAFileList(fileList: FileList | File[]) {
  const arr = Array.from(fileList)
  if (arr.length === 0) return
  maaUploading.value = true
  let okCount = 0
  try {
    for (const file of arr) {
      try {
        await api.uploadMAAFile(activeMAAScope.value, maaCurrentDir.value, file)
        okCount++
      } catch (err) {
        showToast(`${file.name}：${err instanceof Error ? err.message : '上传失败'}`, 'error')
      }
    }
    if (okCount > 0) {
      showToast(`已安全上传 ${okCount} 个文件至 ${currentMAAScopeSpec.value?.relativeDir || activeMAAScope.value}`, 'success')
      await loadMAAFiles(activeMAAScope.value, maaCurrentDir.value)
    }
  } finally {
    maaUploading.value = false
  }
}

async function onMAAFileSelected(ev: Event) {
  const input = ev.target as HTMLInputElement
  const files = input.files
  if (files && files.length > 0) {
    await uploadMAAFileList(files)
  }
  input.value = ''
}

async function onMAADrop(ev: DragEvent) {
  maaDragOver.value = false
  const files = ev.dataTransfer?.files
  if (files && files.length > 0) {
    await uploadMAAFileList(files)
  }
}

async function createMAAFolder() {
  const name = newFolderName.value.trim()
  if (!name) return
  try {
    await api.mkdirMAAFile(activeMAAScope.value, maaCurrentDir.value, name)
    newFolderName.value = ''
    newFolderOpen.value = false
    showToast(`已新建子目录 ${name}`, 'success')
    await loadMAAFiles(activeMAAScope.value, maaCurrentDir.value)
  } catch (err) {
    showToast(err instanceof Error ? err.message : '创建目录失败', 'error')
  }
}

async function confirmDeleteMAAEntry() {
  const entry = deleteTarget.value
  if (!entry) return
  deleteTarget.value = null
  try {
    await api.deleteMAAFile(activeMAAScope.value, entry.relPath)
    showToast(`已删除 ${entry.name}`, 'info')
    await loadMAAFiles(activeMAAScope.value, maaCurrentDir.value)
  } catch (err) {
    showToast(err instanceof Error ? err.message : '删除失败', 'error')
  }
}

async function copyMAAUsagePath(entry: MAAFileEntry) {
  try {
    await navigator.clipboard.writeText(entry.usagePath)
    showToast(`已复制路径：${entry.usagePath}`, 'success')
  } catch {
    showToast(`路径：${entry.usagePath}`, 'info')
  }
}

function fmtFileBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

watch(() => appState.navigationRefreshTick, (_, __, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  void api.getOnboardingStatus()
    .then((status) => { if (current) dismissed.value = status.dismissed })
    .catch(() => { if (current) showToast('无法读取首次引导状态', 'error') })
  void loadMAAFiles()
}, { immediate: true })

onMounted(() => {
  tickTimer = setInterval(() => {
    nowTick.value = Date.now()
  }, 15000)
})

onBeforeUnmount(() => {
  if (tickTimer) {
    clearInterval(tickTimer)
    tickTimer = null
  }
})

watch(
  () => appState.settings,
  (s) => {
    if (s && (!form.value || !formDirty.value)) {
      syncingForm = true
      form.value = { ...s.settings, notifications: { ...s.settings.notifications } }
      formDirty.value = false
      syncingForm = false
    }
  },
  { immediate: true },
)

watch(
  form,
  () => {
    if (!syncingForm && form.value) {
      formDirty.value = true
    }
  },
  { deep: true, flush: 'sync' },
)

const maaTrack = computed(() => appState.updateStatus?.maa ?? null)
const maaVersionLabel = computed(() => {
  const version = maaTrack.value?.currentVersion || appState.settings?.maaBundleId
  return version === 'system' ? '系统安装（未读到 Core 版本）' : version || '待检测'
})
const apkTrack = computed(() => appState.updateStatus?.apk ?? null)
const apkPill = computed(() => {
  const track = apkTrack.value
  if (track && ['active', 'observing'].includes(track.status) && track.probeState !== 'installed') {
    return {
      label: track.probeState === 'absent' ? '待手动安装' : '待确认安装状态',
      cls: 'bg-[var(--warning-soft)] text-[var(--warning)]',
    }
  }
  return statusPill(track?.status)
})
const updateHistory = computed(() => appState.updateStatus?.history ?? [])

function statusPill(status?: string) {
  const map: Record<string, { label: string; cls: string }> = {
    idle: { label: '空闲', cls: 'bg-[var(--bg-surface-hover)] text-[var(--text-secondary)]' },
    discovered: { label: '发现新版', cls: 'bg-[var(--accent-soft)] text-[var(--accent)]' },
    observing: { label: '1h 观察期', cls: 'bg-[var(--warning-soft)] text-[var(--warning)]' },
    downloading: { label: '下载中…', cls: 'bg-[var(--accent-soft)] text-[var(--accent)]' },
    streaming: { label: '流式下载中…', cls: 'bg-[var(--accent-soft)] text-[var(--accent)]' },
    verifying: { label: '预检 / 验签中…', cls: 'bg-[var(--accent-soft)] text-[var(--accent)]' },
    ready: { label: '等待空闲激活', cls: 'bg-[var(--success-soft)] text-[var(--success)]' },
    activating: { label: '原子切换中…', cls: 'bg-[var(--accent-soft)] text-[var(--accent)]' },
    installing: { label: 'adb 覆盖安装中…', cls: 'bg-[var(--accent-soft)] text-[var(--accent)]' },
    active: { label: '已是最新', cls: 'bg-[var(--success-soft)] text-[var(--success)]' },
    failed: { label: '更新失败', cls: 'bg-[var(--danger-soft)] text-[var(--danger)]' },
    rolled_back: { label: '已回滚', cls: 'bg-[var(--warning-soft)] text-[var(--warning)]' },
  }
  return map[status ?? 'idle'] ?? map.idle
}

function formatCountdown(eligibleAt?: number): string {
  if (!eligibleAt) return ''
  const remSec = Math.max(0, Math.ceil((eligibleAt - nowTick.value) / 1000))
  if (remSec <= 0) return '已过观察期，等待设备空闲自动安装'
  const m = Math.floor(remSec / 60)
  const s = remSec % 60
  return `剩余 ${m} 分 ${s} 秒后空闲自动安装`
}

function fmtTime(ms?: number): string {
  if (!ms) return '尚未检查'
  return new Date(ms).toLocaleString('zh-CN', { hour12: false })
}

function isTrackDownloading(status?: string): boolean {
  return status === 'downloading' || status === 'streaming'
}

function isTrackBusy(status?: string): boolean {
  return (
    status === 'downloading' ||
    status === 'streaming' ||
    status === 'verifying' ||
    status === 'installing' ||
    status === 'activating'
  )
}

function fmtSizeCompact(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

function fmtSpeed(bps?: number): string {
  if (!bps || bps <= 0) return ''
  if (bps < 1024) return `${bps} B/s`
  if (bps < 1024 * 1024) return `${(bps / 1024).toFixed(0)} KB/s`
  return `${(bps / (1024 * 1024)).toFixed(1)} MB/s`
}

function progressBarPercent(p?: UpdateTransferProgress | null): number {
  if (!p || p.percent < 0) return 35
  return Math.max(0, Math.min(100, p.percent))
}

function isIndeterminateProgress(p?: UpdateTransferProgress | null): boolean {
  return !p || p.percent < 0 || p.phase === 'extracting'
}

function progressLabel(p?: UpdateTransferProgress | null): string {
  if (!p) return '准备中…'
  if (p.phase === 'extracting') return '解压中…'
  if (p.totalBytes > 0 && p.percent >= 0) {
    const pct = p.percent >= 10 || p.percent === 0 ? `${Math.round(p.percent)}%` : `${p.percent.toFixed(1)}%`
    const speed = fmtSpeed(p.bytesPerSec)
    return speed ? `${pct} · ${speed}` : pct
  }
  return p.downloadedBytes > 0 ? fmtSizeCompact(p.downloadedBytes) : '连接中…'
}

function progressTooltip(p?: UpdateTransferProgress | null): string {
  if (!p) return '正在准备下载…'
  const parts: string[] = []
  if (p.totalBytes > 0) {
    parts.push(`${fmtSizeCompact(p.downloadedBytes)} / ${fmtSizeCompact(p.totalBytes)} (${p.percent.toFixed(1)}%)`)
  } else if (p.downloadedBytes > 0) {
    parts.push(`已下载 ${fmtSizeCompact(p.downloadedBytes)}`)
  }
  const speed = fmtSpeed(p.bytesPerSec)
  if (speed) parts.push(speed)
  if (p.phase === 'extracting') parts.push('下载完成，正在解压安装')
  return parts.join(' · ') || '下载中…'
}

async function runUpdateAction(key: string, fn: () => Promise<unknown>, okMsg: string) {
  busyAction.value = key
  try {
    const res = await fn()
    if (res && typeof res === 'object' && 'maa' in res && 'apk' in res) {
      appState.updateStatus = res as typeof appState.updateStatus
    } else {
      await refreshUpdateStatus()
    }
    showToast(okMsg, 'success')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '操作失败', 'error')
    await refreshUpdateStatus()
  } finally {
    busyAction.value = ''
  }
}

async function handleCheckMAA() {
  await runUpdateAction('maa-check', () => api.checkMAAUpdate(), '已完成 MAA 更新检查')
}

async function handleApplyMAA() {
  await runUpdateAction('maa-apply', () => api.applyMAAUpdate(), 'MAA 冻结包预检并原子切换成功')
}

async function handleRollbackMAA() {
  if (!window.confirm('确认一键回滚到上一已验证 MAA 版本？（被回滚版本将自动加入跳过列表）')) return
  await runUpdateAction('maa-rollback', () => api.rollbackMAAUpdate(), '已回滚至上一保留 MAA 版本')
}

const apkInput = ref<HTMLInputElement | null>(null)
const apkUpload = ref<APKUploadProgress | null>(null)

async function handleAPKUpload(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || busyAction.value || isTrackBusy(apkTrack.value?.status)) return
  apkUpload.value = { loaded: 0, total: file.size }
  try {
    await runUpdateAction(
      'apk-upload',
      () => uploadAPK(file, progress => { apkUpload.value = progress }),
      '本地 B 服 APK 已验签并安装，已确认设备版本',
    )
  } finally {
    apkUpload.value = null
  }
}

async function handleCheckAPK() {
  await runUpdateAction('apk-check', () => api.checkAPKUpdate(), '已完成 B 服 APK 更新检查')
}

async function handleApplyAPK() {
  await runUpdateAction('apk-apply', () => api.applyAPKUpdate(), 'B 服 APK 验签覆盖安装完成，临时安装包已自动清理')
}

async function handleDismissUpdateHistory(id: string) {
  try {
    appState.updateStatus = await api.dismissUpdateHistory(id)
  } catch (err) {
    showToast(err instanceof Error ? err.message : '移除记录失败', 'error')
  }
}

async function saveSettings() {
  if (!form.value) return
  busyAction.value = 'save-settings'
  try {
    const saved = await api.updateSettings({
      ...form.value,
      panelAutoUpdate: appState.settings?.settings.panelAutoUpdate ?? form.value.panelAutoUpdate,
    })
    form.value = saved.settings
    formDirty.value = false
    await Promise.all([refreshSettings(), refreshUpdateStatus()])
    showToast('设置已保存', 'success')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '保存失败', 'error')
  } finally {
    busyAction.value = ''
  }
}

async function handleChangePassword() {
  if (newPassword.value.length < 8) {
    showToast('新密码至少需要 8 位字符', 'error')
    return
  }
  try {
    await api.authChangePassword(currentPassword.value, newPassword.value)
    currentPassword.value = ''
    newPassword.value = ''
    showToast('密码已更新，其他设备会话已自动注销', 'success')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '修改密码失败', 'error')
  }
}

async function handleLogoutCurrent() {
  await logout()
}

async function handleLogoutAll() {
  if (!window.confirm('确认注销所有设备的登录会话？')) return
  await logout(true)
}

function fmtGB(bytes?: number) {
  if (!bytes) return '-'
  return `${(bytes / 1024 / 1024 / 1024).toFixed(1)} GB`
}
</script>

<template>
  <div v-if="form" class="w-full space-y-4 p-4 lg:p-6">
    <!-- Dual-Track Update Center (Inside Settings) -->
    <section class="ez-card space-y-4 p-4">
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] pb-3">
        <div class="flex items-center gap-2">
          <DownloadCloud class="h-4 w-4 text-[var(--accent)]" />
          <h2 class="text-sm font-bold text-[var(--text-primary)]">更新中心（MAA 与 B 服 APK 双轨管理）</h2>
        </div>
        <div class="flex items-center gap-2">
          <span class="rounded bg-[var(--bg-surface-hover)] px-2 py-0.5 font-mono text-[11px] text-[var(--text-secondary)]">
            当前 MAA Bundle: {{ maaVersionLabel }}
          </span>
          <button
            type="button"
            class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md border border-[var(--border-subtle)] px-2 py-0.5 text-[11px] text-[var(--text-secondary)] hover:text-[var(--accent)]"
            @click="refreshUpdateStatus"
          >
            <RefreshCw class="h-3 w-3" />
            刷新状态
          </button>
        </div>
      </div>

      <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
        <!-- Track 1: MAA -->
        <div class="ez-card-subtle flex flex-col justify-between gap-3 p-3.5">
          <div class="space-y-2.5">
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <Sparkles class="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
                  <h3 class="text-xs font-bold text-[var(--text-primary)]">MAA（CLI / Core / 资源）</h3>
                  <span
                    class="rounded-full px-2 py-0.5 text-[10px] font-semibold"
                    :class="statusPill(maaTrack?.status).cls"
                  >
                    {{ statusPill(maaTrack?.status).label }}
                  </span>
                  <div
                    v-if="isTrackDownloading(maaTrack?.status)"
                    class="inline-flex items-center gap-1.5"
                    :title="progressTooltip(maaTrack?.progress)"
                  >
                    <div class="h-1.5 w-24 overflow-hidden rounded-full bg-[var(--bg-surface-hover)] sm:w-28">
                      <div
                        class="h-full rounded-full bg-[var(--accent)] transition-[width] duration-300 ease-out"
                        :class="{ 'animate-pulse': isIndeterminateProgress(maaTrack?.progress) }"
                        :style="{ width: `${progressBarPercent(maaTrack?.progress)}%` }"
                      />
                    </div>
                    <span class="font-mono text-[10px] font-semibold tabular-nums text-[var(--accent)]">
                      {{ progressLabel(maaTrack?.progress) }}
                    </span>
                  </div>
                </div>
                <p class="mt-1 text-[11px] text-[var(--text-secondary)]">
                  发现新版延迟 1 小时观察并全量 --dry-run 预检，空闲原子切换；关闭时同步冻结内置热更新
                </p>
              </div>
              <EzCheckbox v-model="form.maaAutoUpdate" label="自动更新" label-position="left" />
            </div>

            <!-- Live MAA Track Telemetry -->
            <div class="grid grid-cols-2 gap-2 rounded-lg bg-[var(--bg-surface)]/80 p-2.5 text-[11px]">
              <div>
                <span class="text-[var(--text-muted)]">当前激活版本</span>
                <div class="mt-0.5 truncate font-mono font-semibold text-[var(--text-primary)]">
                  {{ maaVersionLabel }}
                </div>
              </div>
              <div>
                <span class="text-[var(--text-muted)]">保留可回滚版本</span>
                <div class="mt-0.5 truncate font-mono font-semibold text-[var(--text-primary)]">
                  {{ maaTrack?.previousVersion || '无' }}
                </div>
              </div>
              <div class="col-span-2 flex items-center justify-between border-t border-[var(--border-subtle)] pt-1.5 text-[10.5px] text-[var(--text-muted)]">
                <span>上次检查：{{ fmtTime(maaTrack?.lastCheckedAt) }}</span>
                <span v-if="maaTrack?.skippedVersions?.length" class="text-[var(--warning)]">
                  已跳过 {{ maaTrack.skippedVersions.length }} 版
                </span>
              </div>
            </div>

            <!-- Candidate / Observing Banner -->
            <div
              v-if="maaTrack?.candidate"
              class="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-2 text-[11px]"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="font-semibold text-[var(--text-primary)]">
                  候选版本：<span class="font-mono text-[var(--accent)]">{{ maaTrack.candidate.version }}</span>
                </span>
                <span class="font-mono text-[10px] text-[var(--text-muted)]">{{ maaTrack.candidate.status }}</span>
              </div>
              <div
                v-if="maaTrack.candidate.status === 'observing'"
                class="mt-1 flex items-center gap-1 text-[10.5px] text-[var(--warning)]"
              >
                <Clock class="h-3 w-3" />
                {{ formatCountdown(maaTrack.candidate.eligibleAt) }}
              </div>
              <p v-if="maaTrack.candidate.error" class="mt-1 text-[10.5px] text-[var(--danger)]">
                {{ maaTrack.candidate.error }}
              </p>
            </div>
            <p v-if="maaTrack?.lastError" class="rounded-lg bg-[var(--danger-soft)] px-2.5 py-1.5 text-[11px] text-[var(--danger)]">
              {{ maaTrack.lastError }}
            </p>
          </div>

          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              :disabled="busyAction !== ''"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
              @click="handleCheckMAA"
            >
              <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': busyAction === 'maa-check' }" />
              检查更新
            </button>
            <button
              type="button"
              :disabled="busyAction !== '' || isTrackBusy(maaTrack?.status)"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg bg-[var(--accent)] px-3 py-1.5 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
              @click="handleApplyMAA"
            >
              <DownloadCloud class="h-3.5 w-3.5" />
              {{ busyAction === 'maa-apply' || isTrackBusy(maaTrack?.status) ? '预检并切换中…' : '立即更新' }}
            </button>
            <button
              type="button"
              :disabled="busyAction !== '' || !maaTrack?.canRollback"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] disabled:cursor-not-allowed disabled:opacity-45"
              @click="handleRollbackMAA"
            >
              <RotateCcw class="h-3.5 w-3.5" />
              手动回滚上一版
            </button>
          </div>
        </div>

        <!-- Track 2: Bilibili APK -->
        <div class="ez-card-subtle flex flex-col justify-between gap-3 p-3.5">
          <div class="space-y-2.5">
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <Smartphone class="h-3.5 w-3.5 shrink-0 text-[var(--block-daily)]" />
                  <h3 class="text-xs font-bold text-[var(--text-primary)]">明日方舟 B 服 APK</h3>
                  <span
                    class="rounded-full px-2 py-0.5 text-[10px] font-semibold"
                    :class="apkPill.cls"
                  >
                    {{ apkPill.label }}
                  </span>
                  <div
                    v-if="isTrackDownloading(apkTrack?.status)"
                    class="inline-flex items-center gap-1.5"
                    :title="progressTooltip(apkTrack?.progress)"
                  >
                    <div class="h-1.5 w-24 overflow-hidden rounded-full bg-[var(--bg-surface-hover)] sm:w-28">
                      <div
                        class="h-full rounded-full bg-[var(--block-daily)] transition-[width] duration-300 ease-out"
                        :class="{ 'animate-pulse': isIndeterminateProgress(apkTrack?.progress) }"
                        :style="{ width: `${progressBarPercent(apkTrack?.progress)}%` }"
                      />
                    </div>
                    <span class="font-mono text-[10px] font-semibold tabular-nums text-[var(--block-daily)]">
                      {{ progressLabel(apkTrack?.progress) }}
                    </span>
                  </div>
                </div>
                <p class="mt-1 text-[11px] text-[var(--text-secondary)]">
                  官方源无需手填指纹，仍会验签并检查包名、架构和版本。首次安装需手动确认。
                </p>
              </div>
              <EzCheckbox v-model="form.apkAutoUpdate" label="自动更新" label-position="left" />
            </div>

            <!-- Live APK Track Telemetry -->
            <div class="grid grid-cols-2 gap-2 rounded-lg bg-[var(--bg-surface)]/80 p-2.5 text-[11px]">
              <div>
                <span class="text-[var(--text-muted)]">目标包名</span>
                <div class="mt-0.5 truncate font-mono text-[10.5px] font-semibold text-[var(--text-primary)]">
                  {{ apkTrack?.packageName || 'com.hypergryph.arknights.bilibili' }}
                </div>
              </div>
              <div>
                <span class="text-[var(--text-muted)]">{{ apkTrack?.probeState === 'unknown' && apkTrack.installedVersionCode ? '上次检测版本' : '已安装版本' }}</span>
                <div class="mt-0.5 truncate font-mono font-semibold text-[var(--text-primary)]">
                  {{
                    apkTrack?.installedVersionCode
                      ? `${apkTrack.installedVersionName || ''} (${apkTrack.installedVersionCode})`.trim()
                      : apkTrack?.probeState === 'absent' ? '未安装' : '待确认'
                  }}
                </div>
              </div>
              <div class="col-span-2 flex items-center justify-between border-t border-[var(--border-subtle)] pt-1.5 text-[10.5px] text-[var(--text-muted)]">
                <span>上次检查：{{ fmtTime(apkTrack?.lastCheckedAt) }}</span>
                <span class="text-[var(--success)]">安装后零旧包残留</span>
              </div>
            </div>

            <div
              v-if="apkTrack?.candidate"
              class="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-2 text-[11px]"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="font-semibold text-[var(--text-primary)]">
                  候选包：<span class="font-mono text-[var(--block-daily)]">{{ apkTrack.candidate.version }}</span>
                </span>
                <span class="font-mono text-[10px] text-[var(--text-muted)]">{{ apkTrack.candidate.status }}</span>
              </div>
              <div
                v-if="['observing', 'active'].includes(apkTrack.candidate.status)"
                class="mt-1 text-[10.5px] text-[var(--warning)]"
              >
                <p v-if="apkTrack.probeState === 'absent'">设备尚未安装 B 服客户端，请点击「立即更新 APK」手动安装。</p>
                <p v-else-if="apkTrack.probeState !== 'installed'">暂时无法确认安装状态。请启动设备，确认 ADB 连接后再点「检查更新」。</p>
                <div v-else-if="apkTrack.candidate.status === 'observing' && apkTrack.autoUpdate" class="flex items-center gap-1">
                  <Clock class="h-3 w-3" />
                  {{ formatCountdown(apkTrack.candidate.eligibleAt) }}
                </div>
              </div>
              <p v-if="apkTrack.candidate.error" class="mt-1 text-[10.5px] text-[var(--danger)]">
                {{ apkTrack.candidate.error }}
              </p>
            </div>
            <p v-if="apkTrack?.lastError" class="rounded-lg bg-[var(--danger-soft)] px-2.5 py-1.5 text-[11px] text-[var(--danger)]">
              {{ apkTrack.lastError }}
            </p>
          </div>

          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              :disabled="busyAction !== ''"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
              @click="handleCheckAPK"
            >
              <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': busyAction === 'apk-check' }" />
              检查更新
            </button>
            <button
              type="button"
              :disabled="busyAction !== '' || isTrackBusy(apkTrack?.status)"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg bg-[var(--block-daily)] px-3 py-1.5 text-xs font-semibold text-white hover:opacity-95 disabled:opacity-50"
              @click="handleApplyAPK"
            >
              <CheckCircle2 class="h-3.5 w-3.5" />
              {{ busyAction === 'apk-apply' || isTrackBusy(apkTrack?.status) ? '下载验签安装中…' : '立即更新 APK' }}
            </button>
            <input ref="apkInput" hidden type="file" accept=".apk" @change="handleAPKUpload" />
            <button
              type="button"
              :disabled="busyAction !== '' || isTrackBusy(apkTrack?.status)"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
              @click="apkInput?.click()"
            >
              <Upload class="h-3.5 w-3.5" />
              上传本地 APK
            </button>
          </div>
          <div class="text-[11px] leading-relaxed text-[var(--text-muted)]" role="status">
            <template v-if="apkUpload && apkUpload.loaded < apkUpload.total">
              <progress class="w-full" aria-label="APK 上传进度" :value="apkUpload.loaded" :max="apkUpload.total" />
              已上传 {{ fmtSizeCompact(apkUpload.loaded) }} / {{ fmtSizeCompact(apkUpload.total) }}
            </template>
            <template v-else-if="apkUpload">
              {{ apkTrack?.progress?.phase === 'installing' ? '正在安装并确认设备版本…' : '上传完成，正在验签并等待设备就绪…' }}
            </template>
            <template v-else>
              本地 APK 最大 4 GiB，选中后自动验签并安装。未配置证书指纹时，仅接受与当前 B 服官方清单一致的安装包。
            </template>
          </div>
        </div>
      </div>

      <!-- Recent Update Audit History -->
      <div v-if="updateHistory.length > 0" class="space-y-2 border-t border-[var(--border-subtle)] pt-3">
        <div class="flex items-center gap-1.5 text-xs font-bold text-[var(--text-secondary)]">
          <History class="h-3.5 w-3.5" />
          最近更新事务审计
        </div>
        <div class="grid grid-cols-1 gap-2 md:grid-cols-2">
          <div
            v-for="item in updateHistory.slice(0, 6)"
            :key="item.id"
            class="group relative flex items-center justify-between gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-[11px]"
          >
            <button
              type="button"
              title="删除此条记录"
              aria-label="删除此条记录"
              class="absolute -top-1.5 -right-1.5 z-10 flex h-4 w-4 cursor-pointer items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[10px] leading-none text-[var(--text-muted)] opacity-0 shadow-xs transition group-hover:opacity-100 focus-visible:opacity-100 hover:border-[var(--danger)] hover:text-[var(--danger)]"
              @click="handleDismissUpdateHistory(item.id)"
            >
              ×
            </button>
            <div class="flex min-w-0 items-center gap-1.5">
              <span class="rounded bg-[var(--bg-surface-hover)] px-1.5 py-0.5 font-mono text-[10px] font-bold uppercase text-[var(--text-secondary)]">
                {{ item.kind }}
              </span>
              <span class="truncate font-mono font-semibold text-[var(--text-primary)]">{{ item.version }}</span>
              <span v-if="item.error" class="truncate text-[10px] text-[var(--danger)]" :title="item.error">
                · {{ item.error }}
              </span>
            </div>
            <div class="flex shrink-0 items-center gap-2">
              <span class="rounded-full px-1.5 py-0.5 text-[10px] font-semibold" :class="statusPill(item.status).cls">
                {{ statusPill(item.status).label }}
              </span>
              <span class="font-mono text-[10px] text-[var(--text-muted)]">{{ fmtTime(item.updatedAt).slice(5) }}</span>
            </div>
          </div>
        </div>
      </div>

      <!-- General Preferences -->
      <div class="grid grid-cols-1 gap-3 border-t border-[var(--border-subtle)] pt-3 md:grid-cols-3">
        <div class="space-y-1">
          <label class="text-xs font-medium text-[var(--text-secondary)]">空闲自动休眠宽限（秒）</label>
          <input
            v-model.number="form.graceShutdownSec"
            type="number"
            min="30"
            class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)]"
          />
        </div>
        <div class="space-y-1">
          <label class="text-xs font-medium text-[var(--text-secondary)]">生效任务序列上限（块）</label>
          <input
            v-model.number="form.maxSequenceBlocks"
            type="number"
            min="1"
            max="24"
            class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)]"
          />
        </div>
        <div class="space-y-1">
          <label class="text-xs font-medium text-[var(--text-secondary)]">更新专用代理（不影响游戏直连）</label>
          <input
            v-model="form.updateProxyUrl"
            type="text"
            placeholder="可选，例如 http://127.0.0.1:7890"
            class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)]"
          />
        </div>
      </div>

      <details class="space-y-3 border-t border-[var(--border-subtle)] pt-3 text-xs text-[var(--text-secondary)]">
        <summary class="cursor-pointer font-semibold text-[var(--text-primary)]">异常通知（可选）</summary>
        <p>任务或更新失败时通知，识别登录失效和游戏强制更新。另提醒连续 3 次失败、排程过期和磁盘不足 5 GiB。</p>
        <p>可同时启用多个渠道。已保存的密钥隐藏显示，清空某个渠道的全部字段并保存即可关闭。</p>
        <div class="grid gap-3 md:grid-cols-2">
          <label class="space-y-1 md:col-span-2">
            <span>Webhook（Bark / 飞书 / 通用 JSON）</span>
            <input v-model="form.webhookUrl" type="password" autocomplete="new-password" placeholder="https://"
              class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-[var(--text-primary)]" />
          </label>
          <label v-for="[key, label, type] in notificationFields" :key="key" class="space-y-1">
            <span>{{ label }}</span>
            <input v-model="form.notifications[key]" :type="type" :autocomplete="type === 'password' ? 'new-password' : 'off'"
              class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-[var(--text-primary)]" />
          </label>
        </div>
      </details>

      <div class="flex justify-end">
        <button
          type="button"
          :disabled="busyAction === 'save-settings'"
          class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-4 py-2 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
          @click="saveSettings"
        >
          <Save class="h-3.5 w-3.5" />
          保存更新与系统设置
        </button>
      </div>
    </section>

    <!-- Scoped MAA File Manager (Safe Whitelisted Directories under $MAA_CONFIG_DIR) -->
    <section class="ez-card space-y-3.5 p-4">
      <div class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] pb-3">
        <div class="flex items-center gap-2">
          <FolderOpen class="h-4 w-4 text-[var(--accent)]" />
          <h2 class="text-sm font-bold text-[var(--text-primary)]">MAA 文件管理（受限安全目录）</h2>
          <span class="inline-flex items-center gap-1 rounded-full bg-[var(--success-soft)] px-2 py-0.5 text-[10.5px] font-semibold text-[var(--success)]">
            <Lock class="h-3 w-3" />
            仅限白名单目录与扩展名
          </span>
        </div>
        <div class="flex items-center gap-1.5">
          <button
            type="button"
            class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
            @click="newFolderOpen = !newFolderOpen"
          >
            <FolderPlus class="h-3.5 w-3.5" />
            新建子目录
          </button>
          <button
            type="button"
            :disabled="maaFilesLoading"
            class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
            @click="loadMAAFiles(activeMAAScope, maaCurrentDir)"
          >
            <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': maaFilesLoading }" />
            刷新
          </button>
          <input
            ref="maaFileInputRef"
            type="file"
            multiple
            :accept="currentMAAScopeSpec?.allowedExts.join(',')"
            class="hidden"
            @change="onMAAFileSelected"
          />
          <button
            type="button"
            :disabled="maaUploading"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-3 py-1 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
            @click="triggerMAAUpload"
          >
            <Upload class="h-3.5 w-3.5" />
            {{ maaUploading ? '上传中…' : '上传文件' }}
          </button>
        </div>
      </div>

      <!-- Whitelisted Scope Tabs -->
      <div class="flex flex-wrap gap-1.5">
        <button
          v-for="sc in maaScopes"
          :key="sc.id"
          type="button"
          class="ez-press cursor-pointer rounded-lg border px-3 py-1.5 text-xs font-medium transition"
          :class="
            activeMAAScope === sc.id
              ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
              : 'border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]'
          "
          @click="selectMAAScope(sc.id)"
        >
          <span>{{ sc.label }}</span>
          <span class="ml-1.5 font-mono text-[10px] opacity-75">{{ sc.id }}</span>
        </button>
      </div>

      <!-- Active Scope Metadata & Usage Hint -->
      <div
        v-if="currentMAAScopeSpec"
        class="ez-card-subtle flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-[11px]"
      >
        <div class="space-y-0.5">
          <div class="font-medium text-[var(--text-primary)]">
            {{ currentMAAScopeSpec.description }}
          </div>
          <div class="text-[var(--text-muted)]">
            {{ currentMAAScopeSpec.usageHint }} · 允许格式：
            <span class="font-mono text-[var(--text-secondary)]">{{ currentMAAScopeSpec.allowedExts.join(' ') }}</span>
            · 单文件上限 {{ Math.round(currentMAAScopeSpec.maxBytes / 1024 / 1024) }} MB
          </div>
        </div>
        <div class="flex items-center gap-1.5">
          <button
            type="button"
            :disabled="!maaCurrentDir"
            title="返回上级目录"
            class="ez-press flex h-7 w-7 cursor-pointer items-center justify-center rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
            @click="goMAAParentDir"
          >
            <ArrowUp class="h-3.5 w-3.5" />
          </button>
          <span class="rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 font-mono text-[11px] text-[var(--text-primary)]">
            {{ currentMAAScopeSpec.relativeDir }}{{ maaCurrentDir ? `/${maaCurrentDir}` : '' }}
          </span>
        </div>
      </div>

      <!-- Inline New Folder Form -->
      <div v-if="newFolderOpen" class="flex items-center gap-2">
        <input
          v-model="newFolderName"
          type="text"
          placeholder="输入子目录名（如 event-2026）"
          class="flex-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
          @keydown.enter.prevent="createMAAFolder"
        />
        <button
          type="button"
          class="ez-press cursor-pointer rounded-lg bg-[var(--accent)] px-3 py-1.5 text-xs font-semibold text-[var(--accent-fg)]"
          @click="createMAAFolder"
        >
          创建
        </button>
        <button
          type="button"
          class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-secondary)]"
          @click="newFolderOpen = false"
        >
          取消
        </button>
      </div>

      <!-- Drag-and-Drop File List Area -->
      <div
        class="rounded-xl border border-dashed p-2 transition-colors"
        :class="
          maaDragOver
            ? 'border-[var(--accent)] bg-[var(--accent-soft)]/50'
            : 'border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50'
        "
        @dragover.prevent="maaDragOver = true"
        @dragleave.prevent="maaDragOver = false"
        @drop.prevent="onMAADrop"
      >
        <div v-if="maaFilesLoading && maaFiles.length === 0" class="py-8 text-center text-xs text-[var(--text-muted)]">
          正在读取安全目录…
        </div>
        <div v-else-if="maaFiles.length === 0" class="flex flex-col items-center gap-2 py-8 text-center text-xs text-[var(--text-muted)]">
          <p>当前目录为空，可点击右上角「上传文件」或将文件拖拽至此处</p>
        </div>
        <div v-else class="divide-y divide-[var(--border-subtle)]/60">
          <div
            v-for="item in maaFiles"
            :key="item.relPath"
            class="flex flex-wrap items-center justify-between gap-2 px-2.5 py-2 text-xs transition hover:bg-[var(--bg-surface-hover)]/60"
          >
            <button
              v-if="item.isDir"
              type="button"
              class="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left"
              @click="loadMAAFiles(activeMAAScope, item.relPath)"
            >
              <Folder class="h-4 w-4 shrink-0 text-[var(--warning)]" />
              <span class="truncate font-semibold text-[var(--text-primary)]">{{ item.name }}</span>
              <span class="font-mono text-[10px] text-[var(--text-muted)]">目录</span>
            </button>

            <div v-else class="flex min-w-0 flex-1 items-center gap-2">
              <FileIcon class="h-4 w-4 shrink-0 text-[var(--accent)]" />
              <div class="min-w-0 flex-1">
                <div class="truncate font-semibold text-[var(--text-primary)]">{{ item.name }}</div>
                <div class="flex flex-wrap items-center gap-2 font-mono text-[10.5px] text-[var(--text-muted)]">
                  <span>{{ fmtFileBytes(item.size) }}</span>
                  <span>·</span>
                  <span class="truncate">{{ item.usagePath }}</span>
                </div>
              </div>
            </div>

            <div class="flex shrink-0 items-center gap-1.5">
              <button
                v-if="!item.isDir"
                type="button"
                title="复制给任务参数使用的路径"
                class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:border-[var(--accent)] hover:text-[var(--accent)]"
                @click="copyMAAUsagePath(item)"
              >
                <Copy class="h-3 w-3" />
                复制路径
              </button>
              <a
                v-if="!item.isDir"
                :href="api.downloadMAAFileUrl(activeMAAScope, item.relPath)"
                :download="item.name"
                class="ez-press inline-flex items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-secondary)] hover:border-[var(--accent)] hover:text-[var(--accent)]"
              >
                <Download class="h-3 w-3" />
                下载
              </a>
              <button
                type="button"
                title="删除"
                class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] font-medium text-[var(--text-muted)] hover:border-[var(--danger)]/50 hover:text-[var(--danger)]"
                @click="deleteTarget = item"
              >
                <Trash2 class="h-3 w-3" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- Delete Confirmation Modal -->
      <Teleport to="body">
        <Transition name="ios-pop">
          <div
            v-if="deleteTarget"
            class="fixed inset-0 z-[9995] flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
            @click.self="deleteTarget = null"
          >
            <div class="ez-card w-full max-w-sm space-y-3 p-4 shadow-xl">
              <h3 class="text-sm font-bold text-[var(--text-primary)]">确认删除 MAA 托管文件</h3>
              <p class="text-xs leading-relaxed text-[var(--text-secondary)]">
                将永久移除 <span class="font-mono font-semibold text-[var(--text-primary)]">{{ deleteTarget.relPath }}</span>，此操作不可撤销。
              </p>
              <div class="flex justify-end gap-2 pt-1">
                <button
                  type="button"
                  class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-1.5 text-xs font-medium text-[var(--text-secondary)]"
                  @click="deleteTarget = null"
                >
                  取消
                </button>
                <button
                  type="button"
                  class="ez-press cursor-pointer rounded-lg bg-[var(--danger)] px-3.5 py-1.5 text-xs font-semibold text-white"
                  @click="confirmDeleteMAAEntry"
                >
                  确认删除
                </button>
              </div>
            </div>
          </div>
        </Transition>
      </Teleport>
    </section>

    <!-- Security & Node Capabilities -->
    <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <section class="ez-card space-y-3 p-4">
        <div class="flex items-center gap-2 border-b border-[var(--border-subtle)] pb-2.5">
          <Shield class="h-4 w-4 text-[var(--accent)]" />
          <h3 class="text-sm font-bold text-[var(--text-primary)]">安全与登录会话</h3>
        </div>
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <input
            v-model="currentPassword"
            type="password"
            placeholder="当前密码"
            class="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)]"
          />
          <input
            v-model="newPassword"
            type="password"
            placeholder="新密码（至少 8 位字符）"
            class="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)]"
          />
        </div>
        <div class="flex flex-wrap gap-2">
          <button
            type="button"
            class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
            @click="handleChangePassword"
          >
            修改主密码
          </button>
          <button
            v-if="!appState.auth.authDisabled"
            type="button"
            class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-1.5 text-xs font-medium text-[var(--text-secondary)] hover:border-[var(--danger)]/50 hover:text-[var(--danger)]"
            @click="handleLogoutCurrent"
          >
            <LogOut class="h-3.5 w-3.5" />
            退出当前登录
          </button>
          <button
            type="button"
            class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg bg-[var(--danger-soft)] px-3 py-1.5 text-xs font-medium text-[var(--danger)] hover:opacity-90"
            @click="handleLogoutAll"
          >
            <LogOut class="h-3.5 w-3.5" />
            一键注销所有设备
          </button>
        </div>
      </section>

      <section class="ez-card space-y-3 p-4">
        <div class="flex items-center gap-2 border-b border-[var(--border-subtle)] pb-2.5">
          <Server class="h-4 w-4 text-[var(--accent)]" />
          <h3 class="text-sm font-bold text-[var(--text-primary)]">
            节点能力诊断（面板版本 {{ appState.settings?.version }} · {{ appState.settings?.commit }}）
          </h3>
        </div>
        <div class="grid grid-cols-2 gap-2 text-xs">
          <div class="ez-card-subtle p-2.5">
            <div class="text-[var(--text-muted)]">节点 / 目标</div>
            <div class="mt-0.5 font-semibold text-[var(--text-primary)]">
              {{ appState.settings?.capabilities.nodeName }} ({{ appState.settings?.capabilities.targetKind }})
            </div>
          </div>
          <div class="ez-card-subtle p-2.5">
            <div class="text-[var(--text-muted)]">架构 / 磁盘余量</div>
            <div class="mt-0.5 font-semibold text-[var(--text-primary)]">
              {{ appState.settings?.capabilities.arch }} · {{ fmtGB(appState.settings?.capabilities.diskFreeBytes) }}
            </div>
          </div>
        </div>
        <button
          v-if="dismissed"
          type="button"
          class="ez-press inline-flex items-center gap-1.5 rounded-lg px-2 py-1.5 text-xs text-[var(--accent)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-50"
          :disabled="reopening"
          @click="reopenWizard"
        >
          <RotateCcw class="h-3.5 w-3.5" />
          重新打开首次引导向导
        </button>
      </section>
    </div>
  </div>
</template>

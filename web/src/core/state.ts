import { coalesceRefresh } from './refresh'
import { reactive, ref, shallowReactive } from 'vue'
import { api, ApiError, setUnauthorizedHandler, subscribeEvents } from '@/api/client'
import type {
  AuthStatus,
  DateScheduleEntry,
  DateScheduleInstance,
  Incident,
  LeaseInfo,
  OverviewSnapshot,
  PanelEndpoint,
  Plan,
  PlanEntryOverride,
  PlanWithSchedule,
  PRTSFeed,
  SequenceBlock,
  SequencePreview,
  SettingsResponse,
  SingleTask,
  StepDefinition,
  StepInstance,
  UpdateStatusSnapshot,
} from '@/core/types'
import { CANONICAL_8_STEP_IDS } from '@/core/types'

const ENDPOINTS_STORAGE_KEY = 'maa-ezgui-endpoints'
const SIDEBAR_STORAGE_KEY = 'maa-ezgui-sidebar-collapsed'

export const appState = reactive<{
  auth: AuthStatus
  navigationRefreshTick: number
  authLoading: boolean
  authStatusError: boolean
  overview: OverviewSnapshot | null
  schemas: StepDefinition[]
  tasks: SingleTask[]
  plans: PlanWithSchedule[]
  sequencePreview: SequencePreview | null
  incidents: Incident[]
  settings: SettingsResponse | null
  updateStatus: UpdateStatusSnapshot | null
  prtsFeed: PRTSFeed | null
  dateSchedules: Record<string, DateScheduleInstance>
  activeLease: LeaseInfo | null
  liveLogs: string[]
  sseConnected: boolean
  theme: 'light' | 'dark'
  sidebarCollapsed: boolean
  endpoints: PanelEndpoint[]
  toast: { id: number; type: 'info' | 'success' | 'error'; text: string } | null
}>({
  auth: { initialized: false, authenticated: false, authDisabled: false },
  navigationRefreshTick: 0,
  authLoading: true,
  authStatusError: false,
  overview: null,
  schemas: [],
  tasks: [],
  plans: [],
  sequencePreview: null,
  incidents: [],
  settings: null,
  updateStatus: null,
  prtsFeed: null,
  dateSchedules: {},
  activeLease: null,
  liveLogs: [],
  sseConnected: false,
  theme: 'dark',
  sidebarCollapsed: false,
  endpoints: [],
  toast: null,
})

let unsubscribeSSE: (() => void) | null = null
let heartbeatTimer: ReturnType<typeof setInterval> | null = null
let toastSeq = 0

export const clientId = ref(
  typeof crypto !== 'undefined' && 'randomUUID' in crypto
    ? `web-${crypto.randomUUID().slice(0, 8)}`
    : `web-${Math.random().toString(36).slice(2, 10)}`,
)

export function showToast(text: string, type: 'info' | 'success' | 'error' = 'info') {
  const id = ++toastSeq
  appState.toast = { id, type, text }
  setTimeout(() => {
    if (appState.toast?.id === id) {
      appState.toast = null
    }
  }, 3800)
}

export function initUIState() {
  const savedTheme = localStorage.getItem('maa-ezgui-theme')
  if (savedTheme === 'light' || savedTheme === 'dark') {
    appState.theme = savedTheme
  } else {
    appState.theme = window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
  }
  applyTheme()

  appState.sidebarCollapsed = localStorage.getItem(SIDEBAR_STORAGE_KEY) === '1'
  loadEndpoints()
}

export function toggleSidebar() {
  appState.sidebarCollapsed = !appState.sidebarCollapsed
  localStorage.setItem(SIDEBAR_STORAGE_KEY, appState.sidebarCollapsed ? '1' : '0')
}

export function toggleTheme() {
  appState.theme = appState.theme === 'dark' ? 'light' : 'dark'
  localStorage.setItem('maa-ezgui-theme', appState.theme)
  applyTheme()
}

function applyTheme() {
  document.documentElement.classList.toggle('dark', appState.theme === 'dark')
}

function isSafeHttpOrigin(raw: unknown): raw is string {
  if (typeof raw !== 'string') return false
  try {
    const u = new URL(raw)
    return (u.protocol === 'http:' || u.protocol === 'https:') && u.origin === raw
  } catch {
    return false
  }
}

function normalizeSafeBasePath(raw: unknown): string {
  if (typeof raw !== 'string') return ''
  let p = raw.trim()
  if (!p || p === '/') return ''
  if (!p.startsWith('/')) p = `/${p}`
  p = p.replace(/\/+$/, '')
  if (p.includes('..') || p.includes('?') || p.includes('#') || p.includes('//') || /\s/.test(p)) {
    return ''
  }
  return p
}

function loadEndpoints() {
  const currentOrigin = window.location.origin
  let list: PanelEndpoint[] = []
  try {
    const raw = localStorage.getItem(ENDPOINTS_STORAGE_KEY)
    const parsed: unknown = raw ? JSON.parse(raw) : []
    if (Array.isArray(parsed)) {
      list = parsed
        .filter(
          (item): item is PanelEndpoint =>
            typeof item === 'object' &&
            item !== null &&
            typeof (item as PanelEndpoint).id === 'string' &&
            typeof (item as PanelEndpoint).label === 'string' &&
            isSafeHttpOrigin((item as PanelEndpoint).origin),
        )
        .map((item) => ({
          id: item.id,
          label: item.label,
          origin: item.origin,
          basePath: normalizeSafeBasePath(item.basePath),
        }))
    }
  } catch {
    list = []
  }
  if (!list.some((e) => e.origin === currentOrigin && !e.basePath)) {
    list.unshift({
      id: 'ep-current',
      label: window.location.host,
      origin: currentOrigin,
      basePath: '',
    })
  }
  appState.endpoints = list
  persistEndpoints()
}

export function addEndpoint(label: string, rawOrigin: string, rawBasePath = ''): string | null {
  let normalized = rawOrigin.trim()
  if (!normalized) return '请输入有效的主机与端口地址'
  if (!/^https?:\/\//i.test(normalized)) {
    normalized = `http://${normalized}`
  }
  try {
    const u = new URL(normalized)
    if (u.protocol !== 'http:' && u.protocol !== 'https:') {
      return '仅支持 HTTP 或 HTTPS 协议'
    }
    normalized = u.origin
  } catch {
    return '地址格式不正确（示例：panel.example.org:8088）'
  }
  const cleanPath = rawBasePath.trim()
  const basePath = normalizeSafeBasePath(cleanPath)
  if (cleanPath && cleanPath !== '/' && !basePath) {
    return '二级路径格式无效（禁止空格、..、? 或 #）'
  }
  if (appState.endpoints.some((e) => e.origin === normalized && (e.basePath || '') === basePath)) {
    return '该后端地址已在列表中'
  }
  appState.endpoints.push({
    id: `ep-${Date.now().toString(36)}`,
    label: label.trim() || `${normalized.replace(/^https?:\/\//, '')}${basePath}`,
    origin: normalized,
    basePath,
  })
  persistEndpoints()
  return null
}

export function removeEndpoint(id: string) {
  appState.endpoints = appState.endpoints.filter((e) => e.id !== id || e.origin === window.location.origin)
  persistEndpoints()
}

function persistEndpoints() {
  try {
    localStorage.setItem(ENDPOINTS_STORAGE_KEY, JSON.stringify(appState.endpoints))
  } catch {
    // ignore storage quota errors
  }
}

export function buildCanonical8Steps(schemas: StepDefinition[]): StepInstance[] {
  const byID = new Map(schemas.map((s) => [s.id, s]))
  const out: StepInstance[] = []
  for (const id of CANONICAL_8_STEP_IDS) {
    const def = byID.get(id)
    if (!def) continue
    const params: Record<string, unknown> = {}
    for (const f of def.fields) {
      params[f.key] = JSON.parse(JSON.stringify(f.default))
    }
    out.push({
      id: `step-${def.id.toLowerCase()}`,
      definitionId: def.id,
      definitionVersion: def.version,
      label: def.label,
      enabled: def.defaultEnabled,
      params,
    })
  }
  return out
}

export async function refreshAuth() {
  appState.authLoading = true
  appState.authStatusError = false
  try {
    const status = await api.authStatus()
    if (typeof status?.initialized !== 'boolean' || typeof status.authenticated !== 'boolean') {
      throw new Error('无效的登录状态')
    }
    appState.auth = status
  } catch {
    appState.authStatusError = true
    appState.authLoading = false
    return
  }
  try {
    if (appState.auth.authenticated) {
      await bootstrapData()
    }
  } finally {
    appState.authLoading = false
  }
}

function normalizeSequencePreview(raw: SequencePreview): SequencePreview {
  return {
    ...raw,
    sequence: {
      ...raw.sequence,
      blocks: raw.sequence?.blocks ?? [],
    },
    timeline: raw.timeline ?? [],
    warnings: raw.warnings ?? [],
  }
}

function normalizeOverview(raw: OverviewSnapshot): OverviewSnapshot {
  return {
    ...raw,
    recentRuns: raw.recentRuns ?? [],
    dailyTips: raw.dailyTips ?? [],
  }
}

// Keep library consumers (including Overview) separate from the hidden objects
// needed to resolve references in an applied sequence or a nested plan.
type Snapshot = SingleTask | Plan
const persistedSnapshots = shallowReactive(new Map<string, Snapshot>())
const localSnapshots = shallowReactive(new Map<string, Snapshot>())
const snapshotWrites = new Map<string, Promise<string>>()
let recheckSnapshotWrites = false

// The parent may have failed because GC removed a staged child. Recheck
// before retrying, retaining plans that still own globally unique entry IDs.
export function clearFailedSnapshotWrites() {
  recheckSnapshotWrites = snapshotWrites.size > 0
}

function setTaskCatalog(tasks: SingleTask[], plans: PlanWithSchedule[]) {
  appState.tasks = tasks.filter((task) => !task.ephemeral)
  appState.plans = plans.filter(({ plan }) => !plan.ephemeral)
  persistedSnapshots.clear()
  for (const task of tasks) if (task.ephemeral) persistedSnapshots.set(task.id, task)
  for (const { plan } of plans) if (plan.ephemeral) persistedSnapshots.set(plan.id, plan)
}

export function taskById(id?: string) {
  if (!id) return
  const snapshot = localSnapshots.get(id) ?? persistedSnapshots.get(id)
  return snapshot && 'mode' in snapshot ? snapshot : appState.tasks.find((task) => task.id === id)
}

export function planById(id?: string) {
  if (!id) return
  const snapshot = localSnapshots.get(id) ?? persistedSnapshots.get(id)
  return snapshot && 'kind' in snapshot ? snapshot : appState.plans.find(({ plan }) => plan.id === id)?.plan
}

export function rememberSnapshot(snapshot: Snapshot) {
  localSnapshots.set(snapshot.id, snapshot)
}

export function clearDraftSnapshots() {
  localSnapshots.clear()
  snapshotWrites.clear()
  recheckSnapshotWrites = false
}

// Keep the original IDs in editable drafts and undo history. Reuse successful
// writes across submissions, including retries after a parent request failed.
async function persistSnapshot(id: string): Promise<string> {
  const snapshot = localSnapshots.get(id)
  if (!snapshot) return id
  const pending = snapshotWrites.get(id)
  if (pending) {
    const savedId = await pending
    if (recheckSnapshotWrites) {
      await refreshTasksAndPlans()
      recheckSnapshotWrites = false
    }
    if (persistedSnapshots.has(savedId)) return savedId
    // A refresh can evict a collected snapshot still present in undo history.
    if (snapshotWrites.get(id) !== pending) return persistSnapshot(id)
    snapshotWrites.delete(id)
  }
  const write = async () => {
    const { name } = snapshot
    let saved: Snapshot
    if ('mode' in snapshot) {
      const { mode, visual, defaultLocalTime } = snapshot
      saved = await api.createTask({ name, mode, visual, defaultLocalTime, ephemeral: true })
    } else {
      const entries = await materializeSnapshots(snapshot.entries)
      const result = await api.createPlan({ name, kind: snapshot.kind, entries, ephemeral: true })
      saved = result.plan
    }
    persistedSnapshots.set(saved.id, saved)
    return saved.id
  }
  const promise = write().catch((error) => {
    if (snapshotWrites.get(id) === promise) snapshotWrites.delete(id)
    throw error
  })
  snapshotWrites.set(id, promise)
  return promise
}

export async function materializeSnapshots<T extends DateScheduleEntry | SequenceBlock>(rows: T[]): Promise<T[]> {
  const copy: T[] = JSON.parse(JSON.stringify(rows))
  async function resolveOverride(override?: PlanEntryOverride) {
    if (!override) return
    if (override.dailyPlanId) override.dailyPlanId = await persistSnapshot(override.dailyPlanId)
    for (const slot of [...(override.insertedTasks ?? []), ...(override.compositeTasks ?? [])]) {
      slot.taskId = await persistSnapshot(slot.taskId)
    }
  }
  for (const row of copy) {
    if ('refId' in row) {
      row.refId = await persistSnapshot(row.refId)
    } else {
      if (row.taskId) row.taskId = await persistSnapshot(row.taskId)
      if (row.dailyPlanId) row.dailyPlanId = await persistSnapshot(row.dailyPlanId)
      if (row.weeklyPlanId) row.weeklyPlanId = await persistSnapshot(row.weeklyPlanId)
      for (const day of Object.values(row.dayOverrides ?? {})) await resolveOverride(day)
    }
    await resolveOverride(row.override)
  }
  return copy
}

const refreshWorkspaceState = coalesceRefresh(
  refreshOverview,
  refreshTasksAndPlans,
  async () => { appState.schemas = (await api.taskSchemas()).steps ?? [] },
  refreshSequence,
  refreshIncidents,
  refreshSettings,
  refreshUpdateStatus,
)

export function refreshOnNavigate() {
  if (!appState.auth.authenticated) return
  appState.navigationRefreshTick++
  if (!appState.sseConnected) stopSSE()
  startSSE()
  return refreshWorkspaceState()
}

export async function bootstrapData() {
  await refreshOnNavigate()
  void refreshPRTSEvents(false)
}

let overviewGeneration = 0
let catalogGeneration = 0
let sequenceGeneration = 0

export async function refreshOverview() {
  const generation = ++overviewGeneration
  try {
    const overview = await api.overview()
    if (generation === overviewGeneration) appState.overview = normalizeOverview(overview)
  } catch {
    // ignore transient poll error
  }
}

export async function refreshTasksAndPlans() {
  const generation = ++catalogGeneration
  const [tk, pl] = await Promise.allSettled([api.listTasks(true, true), api.listPlans(true)])
  if (generation !== catalogGeneration) return
  if (tk.status === 'rejected') throw tk.reason
  if (pl.status === 'rejected') throw pl.reason
  setTaskCatalog(tk.value.tasks ?? [], pl.value.plans ?? [])
}

export async function refreshSequence() {
  const generation = ++sequenceGeneration
  try {
    const preview = await api.getSequence()
    if (generation === sequenceGeneration) appState.sequencePreview = normalizeSequencePreview(preview)
  } catch {
    // fallback if backend sequence endpoint not yet available
  }
}

export async function refreshIncidents() {
  const res = await api.listIncidents()
  appState.incidents = res.incidents ?? []
}

export async function refreshSettings() {
  appState.settings = await api.getSettings()
}

export async function refreshUpdateStatus() {
  try {
    appState.updateStatus = await api.getUpdateStatus()
  } catch {
    // ignore if backend does not support update endpoint yet
  }
}

export async function refreshPRTSEvents(
  forceRefresh = false,
): Promise<{ ok: boolean; source?: PRTSFeed['source']; stale?: boolean; error?: string }> {
  try {
    const feed = await api.getPRTSEvents(90, forceRefresh)
    appState.prtsFeed = feed
    return { ok: true, source: feed.source, stale: feed.stale, error: feed.error }
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : 'PRTS 请求失败' }
  }
}

export async function fetchDateSchedule(id: string): Promise<DateScheduleInstance | null> {
  if (!id) return null
  if (appState.dateSchedules[id]) return appState.dateSchedules[id]
  try {
    const inst = await api.getDateSchedule(id)
    appState.dateSchedules[id] = inst
    return inst
  } catch {
    return null
  }
}

let sseReconnectRefreshTimer: ReturnType<typeof setTimeout> | null = null

export function startSSE() {
  if (unsubscribeSSE) return
  appState.sseConnected = true
  let disconnected = false
  unsubscribeSSE = subscribeEvents(
    (ev) => {
      appState.sseConnected = true
      if (ev.type === 'attempt.log_line') {
        const line = (ev.payload as { line?: string })?.line
        if (line) {
          appState.liveLogs.push(line)
          if (appState.liveLogs.length > 400) {
            appState.liveLogs.splice(0, appState.liveLogs.length - 400)
          }
        }
        return
      }
      if (ev.type === 'sequence.changed') {
        // Another session can introduce new snapshots or release old ones.
        void refreshTasksAndPlans().catch(() => {})
        void refreshSequence()
        void refreshOverview()
        return
      }
      if (
        ev.type === 'device.state_changed' ||
        ev.type === 'lease.changed' ||
        ev.type === 'run.queued' ||
        ev.type === 'run.started' ||
        ev.type === 'run.step_updated' ||
        ev.type === 'run.finished'
      ) {
        void refreshOverview()
      }
      if (ev.type === 'incident.created') {
        void refreshIncidents().catch(() => {})
      }
      if (ev.type === 'settings.changed') {
        void refreshSettings().catch(() => {})
        return
      }
      if (ev.type === 'update.status_changed') {
        if (ev.payload && typeof ev.payload === 'object' && 'maa' in ev.payload && 'apk' in ev.payload) {
          appState.updateStatus = ev.payload as UpdateStatusSnapshot
        } else {
          void refreshUpdateStatus()
        }
      }
    },
    () => {
      disconnected = true
      appState.sseConnected = false
    },
    () => {
      appState.sseConnected = true
      if (!disconnected) return
      disconnected = false
      if (sseReconnectRefreshTimer) clearTimeout(sseReconnectRefreshTimer)
      sseReconnectRefreshTimer = setTimeout(() => {
        sseReconnectRefreshTimer = null
        if (!appState.auth.authenticated) return
        void refreshOverview()
        void refreshIncidents().catch(() => {})
        void refreshUpdateStatus().catch(() => {})
      }, 250)
    },
  )
}

export function stopSSE() {
  if (sseReconnectRefreshTimer) {
    clearTimeout(sseReconnectRefreshTimer)
    sseReconnectRefreshTimer = null
  }
  if (unsubscribeSSE) {
    unsubscribeSSE()
    unsubscribeSSE = null
  }
  appState.sseConnected = false
}

let heartbeatGeneration = 0

export function startLeaseHeartbeat(lease: LeaseInfo) {
  stopLeaseHeartbeat()
  appState.activeLease = lease
  const generation = heartbeatGeneration
  const { leaseId } = lease
  const isCurrent = () => generation === heartbeatGeneration && appState.activeLease?.leaseId === leaseId
  let failures = 0
  let pending = false
  heartbeatTimer = setInterval(async () => {
    if (pending || !isCurrent()) return
    pending = true
    try {
      const renewed = await api.heartbeatLease(leaseId)
      if (!isCurrent() || renewed.leaseId !== leaseId) return
      failures = 0
      appState.activeLease = { ...renewed, gameStarted: renewed.gameStarted || !!appState.activeLease?.gameStarted }
    } catch (error) {
      if (!isCurrent()) return
      const expired = error instanceof ApiError && (error.status === 401 || error.status === 404)
      if (!expired && ++failures < 3) return
      stopLeaseHeartbeat()
      appState.activeLease = null
      void refreshOverview()
    } finally {
      pending = false
    }
  }, 10000)
}

export function stopLeaseHeartbeat() {
  heartbeatGeneration++
  if (heartbeatTimer) {
    clearInterval(heartbeatTimer)
    heartbeatTimer = null
  }
}

async function releaseLease() {
  const lease = appState.activeLease
  stopLeaseHeartbeat()
  appState.activeLease = null
  if (lease) {
    try {
      await api.releaseLease(lease.leaseId)
    } catch {
      // already expired
    }
  }
}

export function clearActiveLeaseLocal() {
  stopLeaseHeartbeat()
  appState.activeLease = null
}

export async function releaseActiveLease() {
  await releaseLease()
  await refreshOverview()
}

function clearSession() {
  appState.auth.authenticated = false
  stopSSE()
  stopLeaseHeartbeat()
  appState.activeLease = null
}

setUnauthorizedHandler(clearSession)

export async function logout(allDevices = false) {
  try {
    await releaseLease()
    if (allDevices) await api.authLogoutAll()
    else await api.authLogout()
    clearSession()
  } catch (error) {
    showToast(error instanceof Error ? error.message : '注销失败，请重试', 'error')
  }
}

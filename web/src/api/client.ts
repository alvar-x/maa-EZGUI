import type {
  ActiveSequence,
  AuthStatus,
  DateScheduleEntry,
  DateScheduleInstance,
  DeviceFileEntry,
  Incident,
  IncidentDetail,
  LeaseInfo,
  MAAFileListResponse,
  OnboardingPatch,
  OnboardingStatus,
  OverviewSnapshot,
  PanelSettings,
  Plan,
  PlanWithSchedule,
  PowerPolicy,
  PRTSFeed,
  Run,
  RunSummary,
  Schedule,
  SequencePreview,
  SettingsResponse,
  SingleTask,
  SSEEvent,
  StepDefinition,
  UpdateStatusSnapshot,
  VisualTaskPayload,
  VolumeState,
} from '@/core/types'

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    public payload?: unknown,
  ) {
    super(message)
  }
}

let onUnauthorized: (() => void) | undefined

export function setUnauthorizedHandler(handler: () => void) {
  onUnauthorized = handler
}

const publicAuthPaths = new Set(['/api/v1/auth/login', '/api/v1/auth/setup', '/api/v1/auth/status'])

export async function fetchPanel(path: string, init?: RequestInit) {
  const response = await fetch(path, init)
  if (response.status === 401 && !publicAuthPaths.has(path)) onUnauthorized?.()
  return response
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetchPanel(path, {
    ...init,
    credentials: 'same-origin',
    headers: {
      'Content-Type': 'application/json',
      ...(init?.headers ?? {}),
    },
  })
  const text = await res.text()
  let data: unknown = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = text
    }
  }
  if (!res.ok) {
    const msg =
      typeof data === 'object' && data !== null && 'detail' in data
        ? String((data as Record<string, unknown>).detail)
        : typeof data === 'object' && data !== null && 'error' in data
          ? String((data as Record<string, unknown>).error)
          : `HTTP ${res.status}`
    throw new ApiError(res.status, msg, data)
  }
  return data as T
}

export const api = {
  iconUrl: (kind: 'avatar' | 'items', id: string) =>
    `/api/v1/extensions/icons/${kind}/${encodeURIComponent(id)}`,
  extensionCatalog: () => request<import("@/extensions/model").Catalog>("/api/v1/extensions/catalog"),
  copilot: (code: string) => request<unknown>(`/api/v1/extensions/copilot/${encodeURIComponent(code)}`),
  recognition: (id: string) => request<import("@/extensions/model").Recognition>(`/api/v1/runs/${encodeURIComponent(id)}/recognition`),
  // Auth
  authStatus: () => request<AuthStatus>('/api/v1/auth/status'),
  authSetup: (password: string) =>
    request<{ ok: boolean }>('/api/v1/auth/setup', { method: 'POST', body: JSON.stringify({ password }) }),
  authLogin: (password: string) =>
    request<{ ok: boolean }>('/api/v1/auth/login', { method: 'POST', body: JSON.stringify({ password }) }),
  authLogout: () => request<{ ok: boolean }>('/api/v1/auth/logout', { method: 'POST' }),
  authLogoutAll: () => request<{ ok: boolean }>('/api/v1/auth/logout-all', { method: 'POST' }),
  authChangePassword: (currentPassword: string, newPassword: string) =>
    request<{ ok: boolean }>('/api/v1/auth/password', {
      method: 'POST',
      body: JSON.stringify({ currentPassword, newPassword }),
    }),

  getOnboardingStatus: () => request<OnboardingStatus>('/api/v1/onboarding/status'),
  updateOnboardingState: (patch: OnboardingPatch) =>
    request<OnboardingStatus>('/api/v1/onboarding/state', { method: 'POST', body: JSON.stringify(patch) }),

  // Overview & Schemas
  overview: () => request<OverviewSnapshot>('/api/v1/overview'),
  taskSchemas: () => request<{ schemaVersion: number; steps: StepDefinition[] }>('/api/v1/schemas/tasks'),

  // Screen & Device lifecycle
  openGame: (clientId: string) =>
    request<LeaseInfo>('/api/v1/screen/open-game', { method: 'POST', body: JSON.stringify({ clientId }) }),
  openScreen: (clientId: string) =>
    request<LeaseInfo>('/api/v1/screen/open', { method: 'POST', body: JSON.stringify({ clientId }) }),
  openVM: () =>
    request<{ ok: boolean; deviceState: string; keepAlive: boolean; powerPolicy?: PowerPolicy }>('/api/v1/device/open-vm', {
      method: 'POST',
    }),
  shutdownVM: () => request<{ ok: boolean; deviceState: string }>('/api/v1/device/shutdown', { method: 'POST' }),
  launchGameOnDevice: () => request<{ ok: boolean }>('/api/v1/device/launch-game', { method: 'POST' }),
  sendKeyEvent: (key: 'home' | 'back') =>
    request<{ ok: boolean; key: string }>('/api/v1/device/keyevent', {
      method: 'POST',
      body: JSON.stringify({ key }),
    }),
  setPowerPolicy: (policy: PowerPolicy) =>
    request<{ ok: boolean; powerPolicy: PowerPolicy; keepAlive: boolean }>('/api/v1/device/power-policy', {
      method: 'POST',
      body: JSON.stringify({ policy }),
    }),
  getVolume: () => request<VolumeState>('/api/v1/device/volume'),
  adjustVolume: (action: 'up' | 'down' | 'mute' | 'set', level?: number) =>
    request<VolumeState>('/api/v1/device/volume', {
      method: 'POST',
      body: JSON.stringify(level !== undefined ? { action, level } : { action }),
    }),
  listDeviceFiles: (dir = '/sdcard') =>
    request<{ dir: string; files: DeviceFileEntry[] }>(`/api/v1/device/files?dir=${encodeURIComponent(dir)}`),
  uploadDeviceFile: async (dir: string, file: File): Promise<{ ok: boolean; path: string; size: number }> => {
    const form = new FormData()
    form.append('dir', dir)
    form.append('file', file)
    const res = await fetchPanel('/api/v1/device/files/upload', {
      method: 'POST',
      credentials: 'same-origin',
      body: form,
    })
    const text = await res.text()
    let data: unknown = null
    if (text) {
      try {
        data = JSON.parse(text)
      } catch {
        data = text
      }
    }
    if (!res.ok) {
      const msg =
        typeof data === 'object' && data !== null && 'error' in data
          ? String((data as Record<string, unknown>).error)
          : `HTTP ${res.status}`
      throw new ApiError(res.status, msg, data)
    }
    return data as { ok: boolean; path: string; size: number }
  },
  downloadDeviceFileUrl: (filePath: string) =>
    `/api/v1/device/files/download?path=${encodeURIComponent(filePath)}`,
  heartbeatLease: (leaseId: string) =>
    request<LeaseInfo>(`/api/v1/screen/leases/${encodeURIComponent(leaseId)}/heartbeat`, {
      method: 'POST',
      signal: AbortSignal.timeout(9000),
    }),
  releaseLease: (leaseId: string) =>
    request<{ ok: boolean }>(`/api/v1/screen/leases/${encodeURIComponent(leaseId)}`, { method: 'DELETE' }),
  setKeepAlive: (enabled: boolean) =>
    request<{ keepAlive: boolean }>('/api/v1/device/keep-alive', {
      method: 'POST',
      body: JSON.stringify({ enabled }),
    }),

  // Scoped MAA File Manager (Settings)
  listMAAFiles: (scope = 'infrast', dir = '') => {
    const params = new URLSearchParams({ scope })
    if (dir) params.set('dir', dir)
    return request<MAAFileListResponse>(`/api/v1/maa/files?${params}`)
  },
  uploadMAAFile: async (
    scope: string,
    dir: string,
    file: File,
  ): Promise<{ ok: boolean; scope: string; name: string; relPath: string; usagePath: string; size: number }> => {
    const form = new FormData()
    form.append('scope', scope)
    form.append('dir', dir)
    form.append('file', file)
    const res = await fetchPanel(`/api/v1/maa/files/upload?scope=${encodeURIComponent(scope)}`, {
      method: 'POST',
      credentials: 'same-origin',
      body: form,
    })
    const text = await res.text()
    let data: unknown = null
    if (text) {
      try {
        data = JSON.parse(text)
      } catch {
        data = text
      }
    }
    if (!res.ok) {
      const msg =
        typeof data === 'object' && data !== null && 'error' in data
          ? String((data as Record<string, unknown>).error)
          : `HTTP ${res.status}`
      throw new ApiError(res.status, msg, data)
    }
    return data as { ok: boolean; scope: string; name: string; relPath: string; usagePath: string; size: number }
  },
  downloadMAAFileUrl: (scope: string, relPath: string) =>
    `/api/v1/maa/files/download?scope=${encodeURIComponent(scope)}&path=${encodeURIComponent(relPath)}`,
  deleteMAAFile: (scope: string, relPath: string) =>
    request<{ ok: boolean }>(
      `/api/v1/maa/files?scope=${encodeURIComponent(scope)}&path=${encodeURIComponent(relPath)}`,
      { method: 'DELETE' },
    ),
  mkdirMAAFile: (scope: string, dir: string, name: string) =>
    request<{ ok: boolean; relPath: string }>('/api/v1/maa/files/mkdir', {
      method: 'POST',
      body: JSON.stringify({ scope, dir, name }),
    }),

  // Runs
  listRuns: (limit = 20) => request<{ runs: RunSummary[] }>(`/api/v1/runs?limit=${limit}`),
  runEphemeral: (name: string, visual: VisualTaskPayload, force = false, requestKey?: string) =>
    request<Run>('/api/v1/runs/ephemeral', {
      method: 'POST',
      body: JSON.stringify({ name, visual, force, ...(requestKey ? { requestKey } : {}) }),
    }),
  runManual: (taskId: string, force = false, requestKey?: string) =>
    request<Run>('/api/v1/runs/manual', {
      method: 'POST',
      body: JSON.stringify({ taskId, force, ...(requestKey ? { requestKey } : {}) }),
    }),
  cancelActiveRun: (retainLeaseId?: string) =>
    request<{ ok: boolean }>('/api/v1/runs/active/cancel', {
      method: 'POST',
      body: JSON.stringify({ retainLeaseId: retainLeaseId ?? '' }),
    }),
  runLogs: (runId: string) =>
    request<{ attempt: unknown; steps: unknown[]; stdout: string; stderr: string }>(
      `/api/v1/runs/${encodeURIComponent(runId)}/logs`,
    ),

  // Tasks
  listTasks: (includeArchived = false, includeEphemeral = false) => {
    const params = new URLSearchParams()
    if (includeArchived) params.set('archived', '1')
    if (includeEphemeral) params.set('includeEphemeral', '1')
    return request<{ tasks: SingleTask[] }>(`/api/v1/tasks${params.size ? '?' + params : ''}`)
  },
  createTask: (task: Partial<SingleTask>) =>
    request<SingleTask>('/api/v1/tasks', { method: 'POST', body: JSON.stringify(task) }),
  updateTask: (taskId: string, task: Partial<SingleTask>) =>
    request<SingleTask>(`/api/v1/tasks/${encodeURIComponent(taskId)}`, {
      method: 'PUT',
      body: JSON.stringify(task),
    }),
  deleteTask: (taskId: string, archive = false) =>
    request<{ ok: boolean }>(`/api/v1/tasks/${encodeURIComponent(taskId)}${archive ? '?archive=1' : ''}`, {
      method: 'DELETE',
    }),
  dryRunDraft: (task: Partial<SingleTask>) =>
    request<{ ok: boolean; output: string; toml: string; steps: unknown[]; error?: string }>(
      '/api/v1/tasks/dry-run',
      { method: 'POST', body: JSON.stringify(task) },
    ),
  dryRunTask: (taskId: string) =>
    request<{ ok: boolean; output: string; toml: string; steps: unknown[]; error?: string }>(
      `/api/v1/tasks/${encodeURIComponent(taskId)}/dry-run`,
      { method: 'POST' },
    ),
  copySourceToVisual: (taskId: string) =>
    request<SingleTask>(`/api/v1/tasks/${encodeURIComponent(taskId)}/copy-visual`, { method: 'POST' }),

  // Plans & Schedules
  listPlans: (includeEphemeral = false) =>
    request<{ plans: PlanWithSchedule[] }>(`/api/v1/plans${includeEphemeral ? '?includeEphemeral=1' : ''}`),
  createPlan: (plan: Partial<Plan>, schedule?: Partial<Schedule>) =>
    request<PlanWithSchedule>('/api/v1/plans', { method: 'POST', body: JSON.stringify({ plan, schedule }) }),
  updatePlan: (planId: string, plan: Partial<Plan>, schedule?: Partial<Schedule>) =>
    request<PlanWithSchedule>(`/api/v1/plans/${encodeURIComponent(planId)}`, {
      method: 'PUT',
      body: JSON.stringify({ plan, schedule }),
    }),
  deletePlan: (planId: string) =>
    request<{ ok: boolean }>(`/api/v1/plans/${encodeURIComponent(planId)}`, { method: 'DELETE' }),
  updateSchedule: (scheduleId: string, patch: Partial<Schedule>) =>
    request<Schedule>(`/api/v1/schedules/${encodeURIComponent(scheduleId)}`, {
      method: 'PUT',
      body: JSON.stringify(patch),
    }),

  // Active Sequence ("生效任务序列")
  getSequence: () => request<SequencePreview>('/api/v1/sequence'),
  previewSequence: (sequence: ActiveSequence) =>
    request<SequencePreview>('/api/v1/sequence/preview', {
      method: 'POST',
      body: JSON.stringify({ sequence }),
    }),
  saveSequence: (sequence: ActiveSequence, expectedRevision: number) =>
    request<SequencePreview>('/api/v1/sequence', {
      method: 'PUT',
      body: JSON.stringify({ sequence, expectedRevision }),
    }),

  // Date Schedules & PRTS Events (Step 2A)
  createDateSchedule: (payload: {
    name: string
    startDate: string
    endDate: string
    entries: DateScheduleEntry[]
  }) =>
    request<DateScheduleInstance>('/api/v1/date-schedules', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getDateSchedule: (id: string) =>
    request<DateScheduleInstance>(`/api/v1/date-schedules/${encodeURIComponent(id)}`),
  getPRTSEvents: (days = 90, refresh = false) =>
    request<PRTSFeed>(`/api/v1/prts/events?days=${days}&refresh=${refresh ? '1' : '0'}`),

  // Update Center
  checkPanelUpdate: () => request<UpdateStatusSnapshot>('/api/v1/updates/panel/check', { method: 'POST' }),
  applyPanelUpdate: () => request<UpdateStatusSnapshot>('/api/v1/updates/panel/apply', { method: 'POST' }),
  setPanelAutoUpdate: (panelAutoUpdate: boolean) =>
    request<UpdateStatusSnapshot>('/api/v1/updates/policy', {
      method: 'PUT',
      body: JSON.stringify({ panelAutoUpdate }),
    }),
  panelReadiness: (signal: AbortSignal) =>
    request<{ status: string; version: string }>('/health/ready', { cache: 'no-store', signal }),
  getUpdateStatus: () => request<UpdateStatusSnapshot>('/api/v1/updates/status'),
  checkMAAUpdate: () => request<UpdateStatusSnapshot>('/api/v1/updates/maa/check', { method: 'POST' }),
  applyMAAUpdate: () => request<UpdateStatusSnapshot>('/api/v1/updates/maa/apply', { method: 'POST' }),
  rollbackMAAUpdate: () => request<UpdateStatusSnapshot>('/api/v1/updates/maa/rollback', { method: 'POST' }),
  checkAPKUpdate: () => request<UpdateStatusSnapshot>('/api/v1/updates/apk/check', { method: 'POST' }),
  applyAPKUpdate: () => request<UpdateStatusSnapshot>('/api/v1/updates/apk/apply', { method: 'POST' }),
  dismissUpdateHistory: (id: string) =>
    request<UpdateStatusSnapshot>(`/api/v1/updates/history/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  // Incidents & Settings & Version Menu Actions
  listIncidents: (openOnly = false) =>
    request<{ incidents: Incident[] }>(`/api/v1/incidents${openOnly ? '?open=1' : ''}`),
  getIncidentDetail: (incidentId: string, signal?: AbortSignal) =>
    request<IncidentDetail>(`/api/v1/incidents/${encodeURIComponent(incidentId)}`, { signal }),
  incidentScreenshotUrl: (incidentId: string) =>
    `/api/v1/incidents/${encodeURIComponent(incidentId)}/screenshot`,
  resolveIncident: (incidentId: string) =>
    request<{ ok: boolean }>(`/api/v1/incidents/${encodeURIComponent(incidentId)}/resolve`, { method: 'POST' }),
  getSettings: () => request<SettingsResponse>('/api/v1/settings'),
  updateSettings: (settings: PanelSettings) =>
    request<{ settings: PanelSettings }>('/api/v1/settings', {
      method: 'PUT',
      body: JSON.stringify(settings),
    }),
  resetDefaultSettings: () =>
    request<{ settings: PanelSettings }>('/api/v1/system/reset-defaults', { method: 'POST' }),
  restartPanel: () =>
    request<{ ok: boolean; message: string }>('/api/v1/system/restart', { method: 'POST' }),
}

export function subscribeEvents(
  onEvent: (ev: SSEEvent) => void,
  onError?: () => void,
  onOpen?: () => void,
): () => void {
  const es = new EventSource('/api/v1/events', { withCredentials: true })
  const types = [
    'overview.snapshot',
    'device.state_changed',
    'lease.changed',
    'run.queued',
    'run.started',
    'run.step_updated',
    'run.finished',
    'attempt.log_line',
    'incident.created',
    'sequence.changed',
    'settings.changed',
    'update.status_changed',
  ]
  for (const t of types) {
    es.addEventListener(t, (e) => {
      try {
        const parsed = JSON.parse((e as MessageEvent).data) as SSEEvent
        onEvent(parsed)
      } catch {
        // ignore malformed event payload
      }
    })
  }
  es.onopen = () => {
    onOpen?.()
  }
  es.onerror = () => {
    onError?.()
  }
  return () => es.close()
}

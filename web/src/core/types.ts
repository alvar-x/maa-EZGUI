// Pure TypeScript domain models matching contracts/openapi.yaml & internal/domain/types.go.

export type DevicePowerState = 'off' | 'booting' | 'ready' | 'stopping' | 'fault'
export type OperationKind = 'none' | 'prelaunch' | 'running' | 'cancelling' | 'updating' | 'recovering'
export type RunOrigin = 'schedule' | 'manual' | 'overview_ephemeral' | 'extra'
export type RunStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'expired'
export type StepStatus = 'pending' | 'running' | 'succeeded' | 'failed' | 'stopped' | 'unknown'
export type StepConfidence = 'high' | 'degraded'
export type TaskMode = 'visual' | 'source'
export type PlanKind = 'daily' | 'weekly'
export type PostAction = 'release' | 'close_game' | 'keep_alive'
export type RepeatMode = 'loop' | 'once' | 'once_remove'
export type SequenceBlockKind = 'single' | 'daily' | 'weekly' | 'date_schedule'

export interface Capabilities {
  nodeName: string
  targetKind: string
  arch: string
  canPowerControl: boolean
  canStreamScreen: boolean
  canInstallApk: boolean
  canRunMaa: boolean
  diskFreeBytes: number
  diskTotalBytes: number
}

export interface OptionSchema {
  value: string | number
  label: string
}

export interface FieldSchema {
  key: string
  label: string
  type: 'boolean' | 'integer' | 'number' | 'slider' | 'string' | 'select' | 'multiselect' | 'tags'
  itemType?: string
  valueType?: string
  default: unknown
  min?: number
  max?: number
  step?: number
  placeholder?: string
  omitIfZero?: boolean
  omitIfEmpty?: boolean
  boolMap?: boolean
  visibleWhen?: Record<string, Array<string | number | boolean>>
  catalogRef?: string
  options?: OptionSchema[]
  risk: 'low' | 'high'
}

export interface StepDefinition {
  id: string
  version: number
  label: string
  description: string
  executor: 'device' | 'maa' | 'system'
  maaType: string
  preset?: string
  retrySafety: 'safe' | 'conditional' | 'manual'
  defaultEnabled: boolean
  riskLevel: 'low' | 'high'
  fixedParams?: Record<string, unknown>
  fields: FieldSchema[]
}

export interface StepInstance {
  id: string
  definitionId: string
  definitionVersion: number
  label?: string
  enabled: boolean
  params: Record<string, unknown>
}

export interface VisualTaskPayload {
  schemaVersion: number
  description?: string
  steps: StepInstance[]
  postAction: PostAction
}

export interface SingleTask {
  ephemeral?: boolean
  id: string
  name: string
  mode: TaskMode
  revision: number
  defaultLocalTime?: string
  visual?: VisualTaskPayload
  sourcePath?: string
  sourceContent?: string
  archived: boolean
  updatedAt: number
  refPlanCount?: number
}

export interface InsertedTaskSlot {
  id: string
  taskId: string
  localTime: string
}

export interface PlanEntryOverride {
  replaceBase?: boolean
  dailyPlanId?: string
  sourceWeekday?: number // 0=Sunday, preserved when a calendar day shifts
  insertedTasks?: InsertedTaskSlot[]
  compositeTasks?: InsertedTaskSlot[]
  timeOverrides?: Record<string, string> // entryId -> instance-local HH:MM
  removedSlotIds?: string[] // child entryIDs omitted on this weekly instance only
  trimmedWeekdays?: number[]
  displayName?: string
}

export interface PlanEntry {
  id: string
  planId: string
  position: number
  taskId?: string
  dailyPlanId?: string
  weekday?: number
  localTime?: string
  override?: PlanEntryOverride
}

export interface Plan {
  ephemeral?: boolean
  id: string
  kind: PlanKind
  name: string
  revision: number
  entries: PlanEntry[]
  updatedAt: number
}

export interface Schedule {
  id: string
  planId: string
  enabled: boolean
  timezone: string
  catchupSec: number
  lastExpandedAt: number
  revision: number
}

export interface PlanWithSchedule {
  plan: Plan
  schedule?: Schedule
}

export interface SequenceBlock {
  id: string
  position: number
  kind: SequenceBlockKind
  refId: string
  name: string
  repeatMode: RepeatMode
  startDate?: string
  endDate?: string
  localTime?: string
  weekday?: number
  status?: 'pending' | 'active' | 'completed'
  override?: PlanEntryOverride
  colorRatio?: number
}

export interface ActiveSequence {
  revision: number
  timezone: string
  repeatMode?: RepeatMode
  maxBlocks: number
  lastExpandedAt: number
  updatedAt: number
  blocks: SequenceBlock[]
}

export interface TimelinePoint {
  blockId: string
  blockName: string
  kind: SequenceBlockKind
  repeatMode: RepeatMode
  taskId: string
  taskName: string
  date: string
  localTime: string
  scheduledAt: number
}

export interface SequencePreview {
  sequence: ActiveSequence
  timeline: TimelinePoint[]
  warnings?: string[]
  exclusiveWindow?: ExclusiveWindowInfo
}

export interface ExclusiveWindowInfo {
  active: boolean
  blockId?: string
  blockName?: string
  kind?: string
  endsAt?: number
}

export interface StepResult {
  attemptId: string
  ordinal: number
  stepInstanceId: string
  taskType: string
  displayName: string
  status: StepStatus
  confidence: StepConfidence
  startedAt?: number
  finishedAt?: number
  resultJson?: string
}

export interface Attempt {
  id: string
  runId: string
  attemptNo: number
  bundleId: string
  operationId: string
  phase: string
  status: string
  startedAt: number
  finishedAt?: number
  exitCode?: number
  failureClass?: string
  evidencePath?: string
}

export interface LiveStepProgress {
  attemptId: string
  runId: string
  taskName: string
  ordinal: number
  totalSteps: number
  displayName: string
  taskType: string
  status: StepStatus
  confidence: StepConfidence
  startedAt: number
  elapsedSec: number
  steps: StepResult[]
}

export interface Run {
  id: string
  origin: RunOrigin
  scheduleId?: string
  entryPath?: string
  scheduledAt?: number
  expiresAt?: number
  requestKey?: string
  snapshotJson?: string
  snapshotHash: string
  status: RunStatus
  availableAt: number
  createdAt: number
  finishedAt?: number
}

export interface RunSummary {
  id: string
  taskName: string
  origin: RunOrigin
  status: RunStatus
  createdAt: number
  finishedAt?: number
  durationSec: number
  completedSteps: number
  totalSteps: number
  incidentId?: string
  latestAttempt?: Attempt
  steps?: StepResult[]
}

export interface PRTSStageDrop {
  stage: string
  material: string
  special?: string
}

export interface DailyTip {
  code: string
  title: string
  description: string
  source: string
  stageDrops?: PRTSStageDrop[]
}

export type PowerPolicy = 'screen_idle_10m' | 'panel_active' | 'always_on'

export interface DeviceStateRecord {
  stateVersion: number
  deviceState: DevicePowerState
  operation: OperationKind
  operationId?: string
  activeAttemptId?: string
  keepAlive: boolean
  powerPolicy?: PowerPolicy
  graceUntil?: number
  reconnectUntil?: number
  updatedAt: number
}

export interface MAAFileScope {
  id: string
  label: string
  relativeDir: string
  description: string
  usageHint: string
  allowedExts: string[]
  maxBytes: number
}

export interface MAAFileEntry {
  name: string
  relPath: string
  usagePath: string
  isDir: boolean
  size: number
  modTime: number
}

export interface MAAFileListResponse {
  scopes: MAAFileScope[]
  scope: string
  dir: string
  files: MAAFileEntry[]
}

export interface OverviewSnapshot {
  device: DeviceStateRecord
  capabilities: Capabilities
  activeLeaseCount: number
  graceRemainingSec: number
  liveProgress?: LiveStepProgress
  exclusiveWindow?: ExclusiveWindowInfo
  queuedCount: number
  recentRuns: RunSummary[]
  dailyTips: DailyTip[]
  serverTime: number
}

export interface LeaseInfo {
  leaseId: string
  clientId: string
  screenUrl: string
  createdAt: number
  expiresAt: number
  gameStarted: boolean
}

export interface Incident {
  id: string
  attemptId?: string
  updateId?: string
  category: string
  severity: string
  summary: string
  evidencePath?: string
  createdAt: number
  resolvedAt?: number
}

export interface Intervention {
  id: string
  attemptId?: string
  ordinal?: number
  kind: string
  occurredAt: number
}

export interface IncidentLayerMAA {
  stdout: string
  stderr: string
  inputToml: string
  truncated: boolean
}

export interface IncidentLayerAndroid {
  logcat: string
  truncated: boolean
}

export interface IncidentLayerVisual {
  hasScreenshot: boolean
  screenshotUrl: string
}

export interface IncidentDetail {
  incident: Incident
  attempt: Attempt | null
  steps: StepResult[]
  interventions: Intervention[]
  meta: unknown
  maa: IncidentLayerMAA
  android: IncidentLayerAndroid
  visual: IncidentLayerVisual
}

// ==================== Step 2A: Date Schedule & PRTS ====================

export interface DateScheduleEntry {
  id: string
  planId?: string
  position?: number
  date?: string // YYYY-MM-DD (optional for legacy PlanEntry rows)
  endDate?: string // optional YYYY-MM-DD for multi-day weekly span
  kind?: 'single' | 'daily' | 'weekly'
  taskId?: string
  dailyPlanId?: string
  weeklyPlanId?: string
  localTime?: string
  weekday?: number
  removedDates?: string[] // dates trimmed out of a weekly span
  override?: PlanEntryOverride
  dayOverrides?: Record<string, PlanEntryOverride> // YYYY-MM-DD -> per-day hybrid/time override
  colorRatio?: number
}

export interface DateScheduleInstance {
  id: string
  name: string
  startDate: string
  endDate: string
  entries: DateScheduleEntry[]
  consumed: boolean
  createdAt: number
}

export type PRTSCategory = 'sidestory' | 'vignette' | 'cc' | 'rerun' | 'banner' | 'maintenance' | 'other'
export type PRTSColor = 'blue' | 'amber' | 'emerald' | 'violet' | 'rose' | 'slate'
export type PRTSStatus = 'active' | 'planned' | 'ended'

export interface PRTSEvent {
  id: string
  title: string
  category: PRTSCategory
  startDate: string // YYYY-MM-DD
  endDate: string // YYYY-MM-DD
  color: PRTSColor
  status: PRTSStatus
  url?: string
  stageDrops?: PRTSStageDrop[]
}

export interface PRTSFeed {
  events: PRTSEvent[]
  source: 'live' | 'cache' | 'fallback'
  fetchedAt: number
  stale: boolean
  error?: string
}

// ==================== Update Center ====================

export interface UpdateCandidateInfo {
  id: string
  kind: 'maa' | 'apk' | string
  version: string
  identityHash: string
  firstSeenAt: number
  eligibleAt: number
  status: string
  error: string
  updatedAt: number
}

export interface UpdateTransferProgress {
  phase: 'downloading' | 'extracting' | 'verifying' | 'installing' | 'activating' | string
  downloadedBytes: number
  totalBytes: number
  percent: number
  bytesPerSec?: number
}

export interface MAAUpdateTrackState {
  kind: 'maa'
  autoUpdate: boolean
  delaySec: number
  currentVersion: string
  previousVersion: string
  canRollback: boolean
  status: string
  candidate: UpdateCandidateInfo | null
  skippedVersions: string[]
  lastCheckedAt: number
  lastError: string
  progress?: UpdateTransferProgress | null
}

export interface APKUploadProgress {
  loaded: number
  total: number
}

export interface APKUpdateTrackState {
  kind: 'apk'
  autoUpdate: boolean
  delaySec: number
  packageName: string
  probeState?: 'installed' | 'absent' | 'unknown'
  installedVersionCode: number
  installedVersionName: string
  status: string
  candidate: UpdateCandidateInfo | null
  lastCheckedAt: number
  lastError: string
  progress?: UpdateTransferProgress | null
}

export type UpdateHistoryItem = UpdateCandidateInfo

export interface PanelUpdateTrackState {
  currentVersion: string
  latestVersion: string
  state: 'idle' | 'checking' | 'up_to_date' | 'available' | 'downloading' | 'verifying' | 'waiting_idle' | 'applying' | 'failed'
  progress: UpdateTransferProgress | null
  helperAvailable: boolean
  message: string
  releaseUrl: string
  autoUpdate: boolean
}

export interface UpdateStatusSnapshot {
  panel: PanelUpdateTrackState
  maa: MAAUpdateTrackState
  apk: APKUpdateTrackState
  history: UpdateHistoryItem[]
}

export interface PanelSettings {
  panelAutoUpdate: boolean
  maaAutoUpdate: boolean
  maaUpdateDelaySec: number
  apkAutoUpdate: boolean
  apkUpdateDelaySec: number
  timezone: string
  graceShutdownSec: number
  maxSequenceBlocks: number
  webhookUrl: string
  notifications: {
    telegramToken: string
    telegramChatId: string
    smtpHost: string
    smtpFrom: string
    smtpTo: string
    smtpPassword: string
  }
  updateProxyUrl: string
}

export interface SettingsResponse {
  settings: PanelSettings
  capabilities: Capabilities
  version: string
  commit: string
  maaBundleId: string
}

export interface AuthStatus {
  initialized: boolean
  authenticated: boolean
  authDisabled: boolean
}

export interface SSEEvent<T = unknown> {
  seq: number
  type: string
  timestamp: number
  payload: T
}

export interface VolumeState {
  level: number
  max: number
  muted: boolean
}

export interface DeviceFileEntry {
  name: string
  path: string
  isDir: boolean
  size: number
  modTime?: number
}

export interface PanelEndpoint {
  id: string
  label: string
  origin: string // e.g., http://panel.example.org:8088
  basePath?: string // optional sub-path e.g., /maa
}

export const WEEKDAY_LABELS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'] as const

export const REPEAT_MODE_LABELS: Record<RepeatMode, string> = {
  loop: '循环',
  once: '单次',
  once_remove: '单次后删',
}

/**
 * Exact 2-character abbreviations specified in 前端提醒.md
 * (Note: RemainingSanity maps to '作战' in horizontal task block expansion).
 */
export const STEP_SHORT_NAME: Record<string, string> = {
  StartUp: '唤醒',
  Recruit: '公招',
  Infrast: '基建',
  Fight: '作战',
  Mall: '信用',
  Award: '领奖',
  RemainingSanity: '作战',
  Roguelike: '肉鸽',
  Reclamation: '生息',
  Copilot: '作业',
  SSSCopilot: '保全',
  ParadoxCopilot: '悖论',
  Depot: '仓库',
  OperBox: '干员',
  Custom: '自定',
  VideoRecognition: '视频',
  CloseDown: '关游',
}

/** Canonical 8-step order matching MAA PC 一键长草 screenshots */
export const CANONICAL_8_STEP_IDS = [
  'StartUp',
  'Recruit',
  'Infrast',
  'Fight',
  'Mall',
  'Award',
  'RemainingSanity',
  'Roguelike',
] as const

export interface CollapsedChainNode {
  label: string
  times: string[]
  isHybrid?: boolean
}

/** Collapses adjacent identical items in a chain into a single node listing multiple times/days. */
export function collapseAdjacentChain(items: Array<{ time: string; label: string; isHybrid?: boolean }>): CollapsedChainNode[] {
  const out: CollapsedChainNode[] = []
  for (const it of items) {
    const prev = out[out.length - 1]
    if (prev && prev.label === it.label && Boolean(prev.isHybrid) === Boolean(it.isHybrid)) {
      if (it.time) prev.times.push(it.time)
    } else {
      out.push({ label: it.label, times: it.time ? [it.time] : [], isHybrid: it.isHybrid })
    }
  }
  return out
}

export interface OnboardingStep {
  id: 'panel_service' | 'docker_env' | 'android_kernel' | 'redroid_image' | 'maa_env' | 'arknights_apk' | 'game_login' | 'first_test_run'
  title: string
  status: 'done' | 'action' | 'blocked'
  summary: string
  detail?: string
  hint?: string
  actionKind?: 'settings' | 'install' | 'login' | 'test'
}

export interface OnboardingStatus {
  completedCount: number
  totalCount: number
  allCompleted: boolean
  dismissed: boolean
  steps: OnboardingStep[]
  checkedAt: number
}

export interface OnboardingPatch {
  dismissed?: boolean
  arknightsInstalled?: boolean
  gameLoggedIn?: boolean
}

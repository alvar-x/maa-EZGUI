<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api, fetchPanel } from '@/api/client'
import type { FieldSchema, MAAFileEntry, StepDefinition } from '@/core/types'
import IosSelect from '@/components/IosSelect.vue'

const props = defineProps<{
  definition: StepDefinition
  params: Record<string, unknown>
}>()

const emit = defineEmits<{
  (e: 'update', key: string, value: unknown): void
}>()

const tagInput = ref<Record<string, string>>({})
const managedFiles = ref<Record<string, MAAFileEntry[]>>({})
const managedFilesLoading = ref<Record<string, boolean>>({})
const managedFilesError = ref<Record<string, string>>({})

interface InfrastPlanMeta {
  index: number
  name: string
  description: string
  period: string[]
}
interface InfrastScheduleMeta {
  title: string
  description: string
  plans: InfrastPlanMeta[]
}
const infrastSchedule = ref<InfrastScheduleMeta | null>(null)
let infrastScheduleSeq = 0

const activeInfrastFilename = computed(() => {
  if (props.definition.id !== 'Infrast') return ''
  const modeVal = props.params.mode ?? fieldByKey.value.get('mode')?.default
  if (Number(modeVal) !== 10000) return ''
  return String(props.params.filename ?? '').trim()
})

watch(
  activeInfrastFilename,
  async (filename) => {
    const seq = ++infrastScheduleSeq
    infrastSchedule.value = null
    if (!filename) return
    const relPath = filename.replace(/^\/+/, '')
    try {
      const resp = await fetchPanel(api.downloadMAAFileUrl('infrast', relPath))
      if (seq !== infrastScheduleSeq || !resp.ok) return
      const data = (await resp.json()) as {
        title?: unknown
        description?: unknown
        plans?: Array<{ name?: unknown; description?: unknown; period?: unknown }>
      }
      if (seq !== infrastScheduleSeq) return
      if (!data || !Array.isArray(data.plans) || !data.plans.length) return
      const plans: InfrastPlanMeta[] = data.plans.map((p, idx) => {
        const periods: string[] = []
        if (Array.isArray(p?.period)) {
          for (const pair of p.period) {
            if (Array.isArray(pair) && pair.length >= 2) {
              periods.push(`${String(pair[0])}–${String(pair[1])}`)
            }
          }
        }
        return {
          index: idx,
          name: typeof p?.name === 'string' && p.name.trim() ? p.name.trim() : `方案 #${idx}`,
          description: typeof p?.description === 'string' ? p.description.trim() : '',
          period: periods,
        }
      })
      infrastSchedule.value = {
        title: typeof data.title === 'string' ? data.title.trim() : '',
        description: typeof data.description === 'string' ? data.description.trim() : '',
        plans,
      }
      const curIdx = Number(props.params.plan_index ?? fieldByKey.value.get('plan_index')?.default ?? 0)
      if (!Number.isInteger(curIdx) || curIdx < 0 || curIdx >= plans.length) {
        emit('update', 'plan_index', 0)
      }
    } catch {
      // Keep manual numeric fallback if file isn't in managed infrast dir or isn't parseable.
    }
  },
  { immediate: true },
)

const infrastPlanOptions = computed(() =>
  (infrastSchedule.value?.plans ?? []).map((p) => ({
    value: p.index,
    label: p.period.length ? `${p.name}（${p.period.join(' / ')}）` : p.name,
  })),
)

const activeInfrastPlan = computed(() => {
  const plans = infrastSchedule.value?.plans
  if (!plans?.length) return null
  const idx = Number(props.params.plan_index ?? fieldByKey.value.get('plan_index')?.default ?? 0)
  return plans.find((p) => p.index === idx) ?? null
})

function managedFileScope(field: FieldSchema): 'infrast' | 'copilot' | null {
  if (field.key !== 'filename') return null
  if (props.definition.id === 'Infrast') return 'infrast'
  if (
    props.definition.id === 'Copilot' ||
    props.definition.id === 'SSSCopilot' ||
    props.definition.id === 'ParadoxCopilot'
  ) {
    return 'copilot'
  }
  return null
}

async function loadManagedFiles(scope: 'infrast' | 'copilot') {
  if (managedFilesLoading.value[scope]) return
  managedFilesLoading.value[scope] = true
  managedFilesError.value[scope] = ''
  try {
    const res = await api.listMAAFiles(scope)
    managedFiles.value[scope] = res.files.filter((f) => !f.isDir && f.name.toLowerCase().endsWith('.json'))
    if (!managedFiles.value[scope].length) {
      managedFilesError.value[scope] = '该安全目录下还没有 JSON 文件，可先在「扩展」或「设置 → MAA 文件管理」上传'
    }
  } catch (e) {
    managedFilesError.value[scope] = e instanceof Error ? e.message : String(e)
  } finally {
    managedFilesLoading.value[scope] = false
  }
}

function managedFileOptions(scope: 'infrast' | 'copilot', currentVal: string) {
  const list = managedFiles.value[scope] ?? []
  const opts = list.map((f) => ({ value: f.usagePath, label: f.relPath }))
  if (currentVal && !opts.some((o) => o.value === currentVal)) {
    opts.unshift({ value: currentVal, label: `${currentVal}（当前填写）` })
  }
  return opts
}

const fieldByKey = computed(() => {
  const m = new Map<string, FieldSchema>()
  for (const f of props.definition.fields) m.set(f.key, f)
  return m
})

function getVal(field: FieldSchema): unknown {
  return props.params[field.key] ?? field.default
}

function matchesCondition(actual: unknown, expected: unknown): boolean {
  if (typeof expected === 'boolean') return Boolean(actual) === expected
  if (typeof expected === 'number') return Number(actual) === expected
  return String(actual ?? '') === String(expected ?? '')
}

function isFieldVisible(field: FieldSchema): boolean {
  if (!field.visibleWhen) return true
  for (const [depKey, allowed] of Object.entries(field.visibleWhen)) {
    const depField = fieldByKey.value.get(depKey)
    const actual = depField ? getVal(depField) : props.params[depKey]
    if (!allowed.some((exp) => matchesCondition(actual, exp))) {
      return false
    }
  }
  return true
}

const visibleFields = computed(() => props.definition.fields.filter(isFieldVisible))

watch(
  visibleFields,
  (fields) => {
    for (const f of fields) {
      const scope = managedFileScope(f)
      if (scope && !managedFiles.value[scope] && !managedFilesLoading.value[scope]) {
        void loadManagedFiles(scope)
      }
    }
  },
  { immediate: true },
)

function toggleMulti(field: FieldSchema, optionVal: string | number) {
  const current = Array.isArray(getVal(field)) ? [...(getVal(field) as Array<string | number>)] : []
  const idx = current.indexOf(optionVal)
  if (idx >= 0) {
    current.splice(idx, 1)
  } else {
    current.push(optionVal)
  }
  emit('update', field.key, current)
}

function selectAllMulti(field: FieldSchema, all: boolean) {
  emit('update', field.key, all ? (field.options ?? []).map((o) => o.value) : [])
}

function addTag(field: FieldSchema) {
  const raw = (tagInput.value[field.key] ?? '').trim()
  if (!raw) return
  const current = Array.isArray(getVal(field)) ? [...(getVal(field) as string[])] : []
  if (!current.includes(raw)) {
    current.push(raw)
    emit('update', field.key, current)
  }
  tagInput.value[field.key] = ''
}

function removeTag(field: FieldSchema, idx: number) {
  const current = Array.isArray(getVal(field)) ? [...(getVal(field) as string[])] : []
  current.splice(idx, 1)
  emit('update', field.key, current)
}
</script>

<template>
  <div class="space-y-3.5">
    <div class="border-b border-[var(--border-subtle)] pb-2.5">
      <div class="flex items-center justify-between gap-2">
        <h3 class="text-sm font-bold text-[var(--text-primary)]">{{ definition.label }}</h3>
        <span class="rounded-md bg-[var(--accent-soft)] px-2 py-0.5 font-mono text-[11px] font-medium text-[var(--accent)]">
          {{ definition.maaType }}
        </span>
      </div>
      <p class="mt-1 text-xs leading-relaxed text-[var(--text-secondary)]">{{ definition.description }}</p>
    </div>

    <div class="space-y-3">
      <div
        v-if="visibleFields.length === 0"
        class="ez-card-subtle p-3 text-xs leading-relaxed text-[var(--text-secondary)]"
      >
        该步骤无需额外参数，勾选启用后将按 MAA 官方默认协议直接执行。
      </div>

      <div v-for="field in visibleFields" :key="field.key" class="space-y-1.5">
        <div class="flex items-center justify-between gap-2">
          <label class="text-xs font-medium text-[var(--text-primary)]">
            {{ field.label }}
            <span
              v-if="field.risk === 'high'"
              class="ml-1 rounded bg-[var(--warning-soft)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--warning)]"
            >
              敏感
            </span>
          </label>

          <!-- Slider live percentage -->
          <span
            v-if="field.type === 'slider'"
            class="font-mono text-xs font-semibold tabular-nums text-[var(--accent)]"
          >
            {{ Math.round(Number(getVal(field) ?? 0) * 100) }}%
          </span>

          <!-- Boolean switch -->
          <button
            v-else-if="field.type === 'boolean'"
            type="button"
            role="switch"
            :aria-checked="Boolean(getVal(field))"
            class="ez-press relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full"
            :class="Boolean(getVal(field)) ? 'bg-[var(--accent)]' : 'bg-[var(--border-strong)]'"
            @click="emit('update', field.key, !Boolean(getVal(field)))"
          >
            <span
              class="inline-block h-3.5 w-3.5 rounded-full bg-white shadow transition-transform duration-200"
              :class="Boolean(getVal(field)) ? 'translate-x-4.5' : 'translate-x-1'"
            />
          </button>
        </div>

        <!-- Slider (e.g., Infrast mood threshold 0%–100%) -->
        <input
          v-if="field.type === 'slider'"
          type="range"
          :value="Number(getVal(field) ?? 0.3)"
          :min="field.min ?? 0"
          :max="field.max ?? 1"
          :step="field.step ?? 0.05"
          class="h-1.5 w-full cursor-pointer accent-[var(--accent)]"
          @input="emit('update', field.key, parseFloat(($event.target as HTMLInputElement).value))"
        />

        <!-- String input (with managed-file picker for Infrast/Copilot filename, or optional datalist) -->
        <template v-else-if="field.type === 'string'">
          <template v-if="managedFileScope(field)">
            <div class="space-y-1.5">
              <div class="flex items-center gap-1.5">
                <div class="min-w-0 flex-1">
                  <IosSelect
                    v-if="(managedFiles[managedFileScope(field)!]?.length ?? 0) > 0"
                    :model-value="String(getVal(field) ?? '')"
                    :options="managedFileOptions(managedFileScope(field)!, String(getVal(field) ?? ''))"
                    full-width
                    placeholder="从文件管理选择 JSON"
                    @update:model-value="(v) => emit('update', field.key, String(v))"
                  />
                  <input
                    v-else
                    type="text"
                    :value="String(getVal(field) ?? '')"
                    :placeholder="field.placeholder ?? ''"
                    class="w-full rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] outline-none transition focus:border-[var(--accent)]"
                    @input="emit('update', field.key, ($event.target as HTMLInputElement).value)"
                  />
                </div>
                <button
                  type="button"
                  :disabled="managedFilesLoading[managedFileScope(field)!]"
                  class="ez-press shrink-0 cursor-pointer rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1 text-xs font-medium text-[var(--text-secondary)] transition hover:border-[var(--accent)] hover:text-[var(--accent)] disabled:opacity-50"
                  @click="loadManagedFiles(managedFileScope(field)!)"
                >
                  {{ managedFilesLoading[managedFileScope(field)!] ? '读取中…' : '从文件管理选择' }}
                </button>
              </div>
              <input
                v-if="(managedFiles[managedFileScope(field)!]?.length ?? 0) > 0"
                type="text"
                :value="String(getVal(field) ?? '')"
                :placeholder="field.placeholder ?? ''"
                class="w-full rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1 text-[11px] font-mono text-[var(--text-secondary)] outline-none transition focus:border-[var(--accent)] focus:text-[var(--text-primary)]"
                @input="emit('update', field.key, ($event.target as HTMLInputElement).value)"
              />
              <p v-if="managedFilesError[managedFileScope(field)!]" class="text-[11px] text-[var(--text-muted)]">
                {{ managedFilesError[managedFileScope(field)!] }}
              </p>
            </div>
          </template>
          <template v-else>
            <input
              type="text"
              :list="field.options?.length ? `dl-${definition.id}-${field.key}` : undefined"
              :value="String(getVal(field) ?? '')"
              :placeholder="field.placeholder ?? ''"
              class="w-full rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] outline-none transition focus:border-[var(--accent)]"
              @input="emit('update', field.key, ($event.target as HTMLInputElement).value)"
            />
            <datalist v-if="field.options?.length" :id="`dl-${definition.id}-${field.key}`">
              <option
                v-for="opt in field.options"
                :key="String(opt.value)"
                :value="String(opt.value)"
              >
                {{ opt.label }}
              </option>
            </datalist>
          </template>
        </template>

        <!-- Integer / Number input (with Shift / Plan selector for Infrast plan_index when JSON is loaded) -->
        <template v-else-if="field.type === 'integer' || field.type === 'number'">
          <div
            v-if="definition.id === 'Infrast' && field.key === 'plan_index' && infrastPlanOptions.length"
            class="space-y-1.5"
          >
            <IosSelect
              :model-value="Number(getVal(field) ?? 0)"
              :options="infrastPlanOptions"
              full-width
              placeholder="选择排班方案 (Shift)"
              @update:model-value="(v) => emit('update', field.key, Number(v))"
            />
            <div
              v-if="infrastSchedule?.title || activeInfrastPlan?.description || infrastSchedule?.description"
              class="space-y-0.5 rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-[11px] leading-relaxed text-[var(--text-secondary)]"
            >
              <div v-if="infrastSchedule?.title" class="font-medium text-[var(--text-primary)]">
                {{ infrastSchedule.title }}
              </div>
              <div v-if="activeInfrastPlan?.description" class="whitespace-pre-wrap">
                {{ activeInfrastPlan.description }}
              </div>
              <div v-else-if="infrastSchedule?.description" class="whitespace-pre-wrap">
                {{ infrastSchedule.description }}
              </div>
            </div>
          </div>
          <input
            v-else
            type="number"
            :value="Number(getVal(field) ?? 0)"
            :min="field.min"
            :max="field.max"
            :step="field.step ?? (field.type === 'integer' ? 1 : 0.1)"
            class="w-full rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs tabular-nums text-[var(--text-primary)] outline-none transition focus:border-[var(--accent)]"
            @change="
              emit(
                'update',
                field.key,
                field.type === 'integer'
                  ? parseInt(($event.target as HTMLInputElement).value || '0', 10)
                  : parseFloat(($event.target as HTMLInputElement).value || '0'),
              )
            "
          />
        </template>

        <!-- Select (Unified Apple-style IosSelect) -->
        <IosSelect
          v-else-if="field.type === 'select'"
          :model-value="field.valueType === 'integer' ? Number(getVal(field) ?? 0) : String(getVal(field) ?? '')"
          :options="(field.options ?? []).map((opt) => ({ value: field.valueType === 'integer' ? Number(opt.value) : String(opt.value), label: opt.label }))"
          full-width
          @update:model-value="
            emit(
              'update',
              field.key,
              field.valueType === 'integer' ? Number($event) : String($event),
            )
          "
        />

        <!-- Multiselect with MAA-PC style 全选 / 清空 bar when >= 4 options -->
        <div v-else-if="field.type === 'multiselect'" class="space-y-1.5">
          <div class="flex flex-wrap gap-1.5">
            <button
              v-for="opt in field.options ?? []"
              :key="String(opt.value)"
              type="button"
              class="ez-press cursor-pointer rounded-md border px-2.5 py-1 text-[11px] font-medium"
              :class="
                Array.isArray(getVal(field)) && (getVal(field) as Array<string | number>).includes(opt.value)
                  ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                  : 'border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]'
              "
              @click="toggleMulti(field, opt.value)"
            >
              {{ opt.label }}
            </button>
          </div>
          <div v-if="(field.options?.length ?? 0) >= 4" class="flex gap-1.5 pt-0.5">
            <button
              type="button"
              class="cursor-pointer rounded border border-[var(--border-subtle)] px-2 py-0.5 text-[10px] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]"
              @click="selectAllMulti(field, true)"
            >
              全选
            </button>
            <button
              type="button"
              class="cursor-pointer rounded border border-[var(--border-subtle)] px-2 py-0.5 text-[10px] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]"
              @click="selectAllMulti(field, false)"
            >
              清空
            </button>
          </div>
        </div>

        <!-- Tags list -->
        <div v-else-if="field.type === 'tags'" class="space-y-1.5">
          <div class="flex flex-wrap gap-1.5">
            <span
              v-for="(tag, idx) in (Array.isArray(getVal(field)) ? (getVal(field) as string[]) : [])"
              :key="`${tag}-${idx}`"
              class="inline-flex items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2 py-0.5 text-[11px] text-[var(--text-primary)]"
            >
              {{ tag }}
              <button
                type="button"
                class="cursor-pointer text-[var(--text-muted)] hover:text-[var(--danger)]"
                @click="removeTag(field, idx)"
              >
                ×
              </button>
            </span>
          </div>
          <div class="flex gap-1.5">
            <input
              v-model="tagInput[field.key]"
              type="text"
              :placeholder="field.placeholder || '输入条目后回车添加'"
              class="flex-1 rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
              @keydown.enter.prevent="addTag(field)"
            />
            <button
              type="button"
              class="ez-press cursor-pointer rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]"
              @click="addTag(field)"
            >
              添加
            </button>
          </div>
        </div>
      </div>

      <!-- MAA PC parity note for Mall -->
      <div
        v-if="definition.id === 'Mall'"
        class="ez-card-subtle space-y-1 p-2.5 text-[11px] text-[var(--text-muted)]"
      >
        <div class="font-medium text-[var(--text-secondary)]">以下功能需在「基建换班」中设置并执行：</div>
        <div>· 会客室信息板收取信用 · 进行线索交流 · 赠送多余线索</div>
      </div>
    </div>
  </div>
</template>

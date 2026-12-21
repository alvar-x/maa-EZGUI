<script setup lang="ts">
import { ref, computed } from 'vue'
import { api, fetchPanel } from '@/api/client'
import EzCheckbox from '@/components/EzCheckbox.vue'
import IosSelect from '@/components/IosSelect.vue'
import TaskActions from './TaskActions.vue'
import { download } from './model'
import {
  type Work,
  type Schedule,
  facilities,
  newPlan,
  normalize,
  contains,
  validate,
  parseWork,
} from './files'
const props = defineProps<{ scope: 'copilot' | 'infrast'; sim: boolean }>()
const infra = props.scope === 'infrast'
const products: Record<string, Record<string, string>> = {
  trading: { LMD: '龙门币', Orundum: '合成玉' },
  manufacture: { 'Pure Gold': '赤金', 'Battle Record': '作战记录', 'Originium Shard': '源石碎片' },
}
const code = ref(''),
  raw = ref(''),
  error = ref(''),
  notice = ref(''),
  busy = ref(false),
  files = ref<string[]>([]),
  remote = ref('')
const uploadInputRef = ref<HTMLInputElement | null>(null)
const dragOverUpload = ref(false)

function handleUploadDrop(e: DragEvent) {
  dragOverUpload.value = false
  if (busy.value) return
  const dropped = e.dataTransfer?.files
  if (!dropped || dropped.length === 0) return
  if (dropped.length > 1) {
    notice.value = ''
    error.value = '一次仅支持拖入 1 个 .json 文件'
    return
  }
  const file = dropped[0]
  if (!file.name.toLowerCase().endsWith('.json')) {
    notice.value = ''
    error.value = `仅支持上传 .json 文件（已拒绝：${file.name || '未知文件'}）`
    return
  }
  void load('upload', file)
}
const work = ref<Work>(),
  formation = ref(false),
  loops = ref(1)
const schedule = ref<Schedule>({ title: '自定义排班', plans: [newPlan(1)] })
const index = ref(0),
  roomType = ref('trading')
const plan = computed(() => schedule.value.plans[index.value])
const issue = computed(() => validate(schedule.value))
const facility = computed(() =>
  Object.keys(plan.value.rooms)
    .filter((k) => plan.value.rooms[k].length)
    .map((k) => facilities[k][1]),
)
const remoteOptions = computed(() => files.value.map((f) => ({ value: f, label: f })))
const facilityOptions = Object.entries(facilities).map(([k, v]) => ({ value: k, label: v[0] }))
function productOptions(key: string, current?: string) {
  const opts = [{ value: '', label: '不指定产物' }]
  if (current && !products[key]?.[current]) opts.push({ value: current, label: current })
  for (const [value, label] of Object.entries(products[key] ?? {})) opts.push({ value, label })
  return opts
}
function matchTime() {
  const time = new Date().toLocaleTimeString('en-GB', {
    timeZone: 'Asia/Shanghai',
    hour: '2-digit',
    minute: '2-digit',
  })
  const matches = schedule.value.plans.flatMap((p, i) =>
    p.period.some((pair) => contains(pair, time)) ? [i] : [],
  )
  error.value = matches.length === 1 ? '' : '北京时间 ' + time + ' 未匹配到唯一方案'
  if (matches.length === 1) index.value = matches[0]
}
async function load(source: 'code' | 'raw' | 'local' | 'remote' | 'list' | 'upload', file?: File) {
  error.value = ''
  notice.value = ''
  busy.value = true
  try {
    let value: unknown
    if (source === 'list') {
      files.value = (await api.listMAAFiles(props.scope)).files
        .filter((f) => !f.isDir && f.name.endsWith('.json'))
        .map((f) => f.relPath)
      remote.value = files.value[0] || ''
      if (!remote.value) throw Error('该目录下还没有 JSON 文件')
      return
    } else if (source === 'upload') {
      if (!file) return
      if (!file.name.toLowerCase().endsWith('.json')) throw Error(`仅支持上传 .json 文件（已拒绝：${file.name || '未知文件'}）`)
      if (file.size > 10 << 20) throw Error('文件超出 10 MiB')
      value = JSON.parse(await file.text())
      if (!value || typeof value !== 'object' || Array.isArray(value)) throw Error('文件内容必须是合法的 JSON 对象')
      if (infra) {
        const next = normalize(value)
        const uploaded = await api.uploadMAAFile(props.scope, '', file)
        files.value = (await api.listMAAFiles(props.scope)).files
          .filter((f) => !f.isDir && f.name.endsWith('.json'))
          .map((f) => f.relPath)
        remote.value = files.value.includes(uploaded.relPath) ? uploaded.relPath : files.value[0] || ''
        index.value = 0
        schedule.value = next
        notice.value = `已上传至文件管理（${uploaded.relPath}）并自动载入`
      } else {
        const parsed = parseWork(value)
        const uploaded = await api.uploadMAAFile(props.scope, '', file)
        files.value = (await api.listMAAFiles(props.scope)).files
          .filter((f) => !f.isDir && f.name.endsWith('.json'))
          .map((f) => f.relPath)
        remote.value = files.value.includes(uploaded.relPath) ? uploaded.relPath : files.value[0] || ''
        work.value = parsed
        notice.value = `已上传至文件管理（${uploaded.relPath}）并自动载入`
      }
      raw.value = ''
      return
    } else if (source === 'code') {
      const match = code.value
        .trim()
        .match(/^(?:(?:maa|prts):\/\/|https:\/\/prts\.maa\.plus\/(?:copilot|detail)\/)?([1-9]\d{0,17})\/?$/i)
      if (!match) throw Error('请输入单份作业编号或 maa://数字')
      value = await api.copilot(match[1])
    } else if (source === 'local') {
      if (!file) return
      if (file.size > 10 << 20) throw Error('文件超出 10 MiB')
      value = JSON.parse(await file.text())
    } else if (source === 'remote') {
      const response = await fetchPanel(api.downloadMAAFileUrl(props.scope, remote.value))
      if (!response.ok) throw Error('读取文件失败')
      value = await response.json()
    } else value = JSON.parse(raw.value)
    if (infra) {
      const next = normalize(value)
      index.value = 0
      schedule.value = next
    } else work.value = parseWork(value)
    raw.value = ''
  } catch (e) {
    error.value = String(e)
    if (!infra && source !== 'list' && source !== 'upload') work.value = undefined
  } finally {
    busy.value = false
  }
}
function addRoom() {
  const list = (plan.value.rooms[roomType.value] ??= [])
  list.push({ operators: [], skip: false, autofill: false })
}
function removePlan() {
  schedule.value.plans.splice(index.value, 1)
  index.value = 0
}
function addPlan(copy: boolean) {
  const n = schedule.value.plans.length + 1
  const p = copy ? JSON.parse(JSON.stringify(plan.value)) : newPlan(n)
  p.name = '方案 ' + n
  p.period = []
  schedule.value.plans.push(p)
  index.value = n - 1
}
</script>
<template>
  <div class="space-y-4">
    <div class="row">
      <h2 class="mr-auto">{{ infra ? '基建排班' : '自动抄作业' }}</h2>
      <a v-if="!infra" href="https://prts.maa.plus/" target="_blank" rel="noopener noreferrer"
        >打开作业站 ↗</a
      >
      <button
        v-if="infra || work"
        :disabled="infra && !!issue"
        @click="download(scope, infra ? schedule : work)"
      >
        导出 JSON
      </button>
    </div>
    <form v-if="!infra" class="row" @submit.prevent="load('code')">
      <input
        v-model="code"
        class="flex-1"
        aria-label="神秘代码"
        placeholder="maa://12345 或作业编号"
      /><button class="primary" :disabled="busy">获取作业</button>
    </form>
    <div class="row">
      <label class="cursor-pointer text-[var(--accent)]"
        >导入本地 JSON<input
          hidden
          type="file"
          accept=".json"
          :disabled="busy"
          @change="
            (e) => {
              const input = e.target as HTMLInputElement
              load('local', input.files?.[0])
              input.value = ''
            }
          "
      /></label>
      <button :disabled="busy" @click="load('list')">从文件管理选择</button>
      <div
        role="button"
        tabindex="0"
        class="upload-dropzone"
        :class="{ 'is-over': dragOverUpload, 'is-disabled': busy }"
        :title="infra ? '点击或拖入 .json 文件上传至基建自动排班安全目录并自动识别' : '点击或拖入 .json 文件上传至自动抄作业安全目录并自动识别'"
        @click="!busy && uploadInputRef?.click()"
        @keydown.enter.prevent="!busy && uploadInputRef?.click()"
        @keydown.space.prevent="!busy && uploadInputRef?.click()"
        @dragenter.prevent="!busy && (dragOverUpload = true)"
        @dragover.prevent="!busy && (dragOverUpload = true)"
        @dragleave.prevent="dragOverUpload = false"
        @drop.prevent="handleUploadDrop"
      >
        <span>{{ dragOverUpload ? '松开上传 JSON' : '上传 / 拖入 JSON' }}</span>
      </div>
      <input
        ref="uploadInputRef"
        hidden
        type="file"
        accept=".json,application/json"
        :disabled="busy"
        @change="
          (e) => {
            const input = e.target as HTMLInputElement
            load('upload', input.files?.[0])
            input.value = ''
          }
        "
      />
      <IosSelect
        v-if="files.length"
        :model-value="remote"
        :options="remoteOptions"
        placeholder="选择已托管文件"
        aria-label="已托管文件"
        @update:model-value="(v) => (remote = String(v))"
      /><button v-if="remote" :disabled="busy" @click="load('remote')">载入</button>
    </div>
    <details>
      <summary class="cursor-pointer">粘贴 JSON</summary>
      <textarea
        v-model="raw"
        class="my-2 w-full font-mono"
        rows="5"
        placeholder="粘贴完整 JSON 内容"
      /><button :disabled="busy" @click="load('raw')">校验并导入</button>
    </details>
    <p v-if="notice" class="hint" role="status">{{ notice }}</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <template v-if="infra">
      <div class="row">
        <input v-model="schedule.title" aria-label="排班标题" /><button @click="matchTime">
          匹配当前时段
        </button>
      </div>
      <div class="row">
        <button v-for="(p, i) in schedule.plans" :key="i" :aria-pressed="index === i" @click="index = i">
          {{ p.name || '未命名' }}
        </button>
        <button :disabled="schedule.plans.length >= 100" @click="addPlan(false)">＋ 方案</button>
        <button :disabled="schedule.plans.length >= 100" @click="addPlan(true)">复制本班</button>
      </div>
      <div class="ez-card-subtle space-y-3 p-3">
        <div class="row">
          <input v-model="plan.name" class="flex-1" aria-label="方案名称" /><button
            :disabled="schedule.plans.length === 1"
            @click="removePlan"
          >
            删除方案
          </button>
        </div>
        <div v-for="(pair, i) in plan.period" :key="i" class="row">
          <input v-model="pair[0]" type="time" aria-label="开始时间" />至<input
            v-model="pair[1]"
            type="time"
            aria-label="结束时间"
          /><button @click="plan.period.splice(i, 1)">移除时段</button>
        </div>
        <div class="row">
          <button @click="plan.period.push(['08:00', '15:59'])">＋ 时段</button
          ><span class="hint"
            >北京时间，含首尾分钟，支持跨夜。任务固定使用方案 #{{ index }}，定时轮换请分别保存并排程。</span
          >
        </div>
      </div>
      <div class="row">
        <IosSelect
          :model-value="roomType"
          :options="facilityOptions"
          aria-label="设施"
          @update:model-value="(v) => (roomType = String(v))"
        /><button :disabled="(plan.rooms[roomType]?.length || 0) >= facilities[roomType][2]" @click="addRoom">
          ＋ 添加房间
        </button>
      </div>
      <template v-for="(list, key) in plan.rooms" :key="key">
        <div v-for="(room, i) in list" :key="i" class="row ez-card-subtle p-3">
          <b>{{ facilities[key][0] }} {{ i + 1 }}</b>
          <input
            class="flex-1 basis-48"
            :value="room.operators.join('，')"
            placeholder="干员名，以逗号分隔"
            @change="
              room.operators = ($event.target as HTMLInputElement).value.split(/[,，、\s]+/).filter(Boolean)
            "
          />
          <IosSelect
            v-if="products[key]"
            :model-value="room.product || ''"
            :options="productOptions(key, room.product)"
            aria-label="产物"
            @update:model-value="(v) => (room.product = String(v) || undefined)"
          />
          <EzCheckbox v-model="room.autofill" label="自动填充" /><EzCheckbox
            v-model="room.skip"
            label="跳过"
          />
          <button @click="list.splice(i, 1)">删除</button>
        </div></template
      >
      <p v-if="issue" class="hint">{{ issue }}</p>
      <TaskActions
        :sim="sim"
        kind="Infrast"
        :title="schedule.title + ' · ' + plan.name"
        :params="{ mode: 10000, plan_index: index, facility }"
        :file="{ scope, data: schedule }"
        :disabled="busy || !!issue"
      />
    </template>
    <template v-else-if="work">
      <div class="ez-card-subtle space-y-2 p-4">
        <h2>{{ work.stage_name }} · {{ work.doc?.title || '作业预览' }}</h2>
        <p class="hint whitespace-pre-wrap">{{ work.doc?.details }}</p>
        <div class="row">
          <span v-for="o in work.opers" :key="o.name">{{ o.name }} · {{ o.skill || 1 }} 技能</span>
        </div>
        <p v-for="g in work.groups" :key="g.name">
          {{ g.name }} · {{ g.opers.map((o) => o.name).join(' / ') }}
        </p>
        <details>
          <summary class="cursor-pointer">行动序列 · {{ work.actions.length }} 步</summary>
          <ol class="max-h-72 overflow-auto">
            <li v-for="(a, i) in work.actions" :key="i">
              {{ i + 1 }}. {{ a.type || '部署' }} {{ a.name }} {{ a.location?.join(', ') }} {{ a.direction }}
              {{ a.kills ? '击杀 ' + a.kills : '' }}
            </li>
          </ol>
        </details>
      </div>
      <div class="row">
        <EzCheckbox v-model="formation" label="自动编队（修改当前队伍）" /><label
          >循环次数 <input v-model.number="loops" type="number" min="1" max="999" class="w-24"
        /></label>
      </div>
      <p class="hint">请核对作业来源，先进入对应关卡。执行可能消耗理智，不自动使用理智药。</p>
      <TaskActions
        :sim="sim"
        kind="Copilot"
        :title="'作业 · ' + work.stage_name"
        :file="{ scope, data: work }"
        :params="{ formation, loop_times: loops }"
        :disabled="busy || !Number.isInteger(loops) || loops < 1 || loops > 999"
      />
    </template>
    <p v-else class="hint">导入普通作业后，可预览编队、干员技能与战斗步骤。</p>
  </div>
</template>

<style scoped>
.upload-dropzone {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 36px;
  padding: 6px 14px;
  border: 1.5px dashed var(--border-strong);
  border-radius: var(--radius-control);
  background: var(--bg-surface-subtle);
  color: var(--text-secondary);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  user-select: none;
  transition:
    border-color var(--dur-state),
    background var(--dur-state),
    color var(--dur-state);
}
.upload-dropzone:hover:not(.is-disabled),
.upload-dropzone.is-over {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent);
}
.upload-dropzone.is-disabled {
  opacity: 0.5;
  cursor: default;
}
</style>

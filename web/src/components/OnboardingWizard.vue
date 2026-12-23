<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { Check, Circle, RefreshCw, X } from 'lucide-vue-next'
import { api } from '@/api/client'
import { appState, showToast } from '@/core/state'
import type { OnboardingPatch, OnboardingStatus } from '@/core/types'

defineEmits<{ test: [] }>()
const status = ref<OnboardingStatus>()
const busy = ref(false)
const failed = ref(false)
const showInstall = ref(false)
const labels = { done: '已完成', action: '待操作', blocked: '需排查' }

async function refresh(patch?: OnboardingPatch) {
  if (busy.value) return
  busy.value = true
  try {
    status.value = patch ? await api.updateOnboardingState(patch) : await api.getOnboardingStatus()
    failed.value = false
    if (patch?.dismissed) showToast('引导已隐藏，可在设置的节点能力诊断中重新打开', 'info')
  } catch {
    failed.value = true
    if (status.value) showToast('无法更新引导状态，请重试', 'error')
  } finally {
    busy.value = false
  }
}

onMounted(() => refresh())
watch(
  () => appState.overview?.recentRuns?.find((run) => run.status === 'succeeded')?.id,
  (id) => {
    if (id && status.value && !status.value.dismissed && status.value.steps.some((s) => s.actionKind === 'test')) {
      void refresh()
    }
  },
)
</script>

<template>
  <section v-if="status && !status.dismissed && !status.allCompleted" class="ez-card wizard space-y-3 p-4" :aria-busy="busy">
    <header class="flex flex-wrap items-center gap-x-3 gap-y-2">
      <h2 class="text-sm font-bold text-[var(--text-primary)]">欢迎使用 maa-EZGUI · 首次使用引导</h2>
      <span class="mr-auto text-xs font-semibold text-[var(--accent)] tabular-nums" aria-live="polite">
        已完成 {{ status.completedCount }} / {{ status.totalCount }}
      </span>
      <div class="flex gap-1">
        <button type="button" class="ez-press" :disabled="busy" @click="refresh()">
          <RefreshCw class="size-3.5" :class="{ 'animate-spin': busy }" />重新检测
        </button>
        <button type="button" class="ez-press" :disabled="busy" @click="refresh({ dismissed: true })">隐藏引导</button>
      </div>
    </header>
    <div
      class="h-1.5 overflow-hidden rounded-full bg-[var(--bg-surface-hover)]"
      role="progressbar" aria-label="首次引导进度" :aria-valuenow="status.completedCount" :aria-valuemax="status.totalCount"
    >
      <div class="h-full rounded-full bg-[var(--accent)] transition-[width] duration-300"
        :style="{ width: status.completedCount / status.totalCount * 100 + '%' }" />
    </div>
    <p class="text-xs text-[var(--text-secondary)]">建议先验证单次任务。随后在「任务与排程」应用生效序列，面板会在后台按时运行，关闭浏览器也不受影响。</p>
    <ol class="grid gap-2 md:grid-cols-2 xl:grid-cols-4">
      <li v-for="step in status.steps" :key="step.id" class="ez-card-subtle flex min-w-0 items-start gap-2.5 p-3">
        <span class="mt-0.5 grid size-5 shrink-0 place-items-center rounded-full"
          :class="{
            'bg-[var(--success-soft)] text-[var(--success)]': step.status === 'done',
            'bg-[var(--danger-soft)] text-[var(--danger)]': step.status === 'blocked',
            'text-[var(--accent)]': step.status === 'action',
          }">
          <span class="sr-only">{{ labels[step.status] }}</span>
          <Check v-if="step.status === 'done'" class="size-3.5" :stroke-width="3" />
          <X v-else-if="step.status === 'blocked'" class="size-3.5" :stroke-width="3" />
          <Circle v-else class="size-3.5" />
        </span>
        <div class="min-w-0 flex-1 text-xs leading-5 text-[var(--text-secondary)]">
          <h3 class="font-semibold text-[var(--text-primary)]">{{ step.title }}</h3>
          <p>{{ step.summary }}</p>
          <p v-if="step.detail">{{ step.detail }}</p>
          <p v-if="step.hint" class="mt-1 break-words text-[var(--text-muted)]">{{ step.hint }}</p>
          <div v-if="step.actionKind" class="mt-1.5 flex flex-wrap gap-1.5">
            <RouterLink v-if="step.actionKind === 'settings'" to="/settings" class="ez-press">检查 MAA 更新</RouterLink>
            <template v-else-if="step.actionKind === 'install'">
              <button type="button" class="ez-press" :aria-expanded="showInstall" @click="showInstall = !showInstall">
                {{ showInstall ? '收起说明' : '安装指南' }}
              </button>
              <button type="button" class="ez-press" :disabled="busy" @click="refresh({ arknightsInstalled: true })">我已安装</button>
              <p v-if="showInstall" class="basis-full pt-1">
                在「设置」的 B 服 APK 区域点击「立即更新 APK」下载安装，或点「上传本地 APK」安装最大 4 GiB 的安装包。「屏幕」的普通文件上传上限为 256 MiB。
              </p>
            </template>
            <template v-else-if="step.actionKind === 'login'">
              <RouterLink to="/screen" class="ez-press">打开投屏</RouterLink>
              <button type="button" class="ez-press" :disabled="busy" @click="refresh({ gameLoggedIn: true })">已完成登录</button>
            </template>
            <button v-else-if="step.actionKind === 'test'" type="button" class="ez-press" @click="$emit('test')">去测试</button>
          </div>
        </div>
      </li>
    </ol>
  </section>
  <button v-else-if="failed && !status" class="ez-press text-xs text-[var(--accent)]" :disabled="busy" @click="refresh()">
    无法读取首次引导，点击重试
  </button>
</template>

<style scoped>
.wizard .ez-press {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.325rem 0.625rem;
  border-radius: var(--radius-control);
  color: var(--accent);
  background: var(--bg-surface);
  font-size: 0.75rem;
  font-weight: 500;
  cursor: pointer;
}
.wizard header .ez-press { color: var(--text-secondary); }
.wizard .ez-press:hover { background: var(--bg-surface-hover); }
.wizard .ez-press:disabled { opacity: 0.55; cursor: wait; }
</style>

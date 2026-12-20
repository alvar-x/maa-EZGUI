<script setup lang="ts">
import { ref } from 'vue'
import { Lock, ShieldCheck } from 'lucide-vue-next'
import { api, ApiError } from '@/api/client'
import { appState, bootstrapData } from '@/core/state'

const password = ref('')
const confirmPassword = ref('')
const submitting = ref(false)
const errorText = ref('')

async function handleSubmit() {
  errorText.value = ''
  if (!password.value) {
    errorText.value = '请输入访问密码'
    return
  }
  if (!appState.auth.initialized && password.value.length < 8) {
    errorText.value = '访问密码至少需要 8 位字符'
    return
  }
  if (!appState.auth.initialized && password.value !== confirmPassword.value) {
    errorText.value = '两次输入的密码不一致'
    return
  }
  submitting.value = true
  try {
    if (!appState.auth.initialized) {
      await api.authSetup(password.value)
    } else {
      await api.authLogin(password.value)
    }
    appState.auth = { initialized: true, authenticated: true, authDisabled: false }
    await bootstrapData()
  } catch (err) {
    if (err instanceof ApiError) {
      errorText.value = err.status === 401 ? '密码错误，请重试' : err.message
    } else {
      errorText.value = '请求失败，请检查网络连接'
    }
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="flex min-h-screen items-center justify-center p-4">
    <div class="ez-card w-full max-w-sm p-6">
      <div class="mb-6 flex items-center gap-3">
        <div class="flex h-11 w-11 items-center justify-center rounded-xl bg-[var(--accent-soft)] text-[var(--accent)]">
          <ShieldCheck v-if="!appState.auth.initialized" class="h-6 w-6" />
          <Lock v-else class="h-5 w-5" />
        </div>
        <div>
          <h1 class="text-lg font-bold tracking-tight text-[var(--text-primary)]">maa-EZGUI</h1>
          <p class="text-xs text-[var(--text-secondary)]">
            {{ appState.auth.initialized ? '登录方舟 HomeLab 控制面（14 天免重登）' : '首次访问：请设置控制面主密码' }}
          </p>
        </div>
      </div>

      <form class="space-y-4" @submit.prevent="handleSubmit">
        <div class="space-y-1.5">
          <label class="text-xs font-medium text-[var(--text-secondary)]">访问密码</label>
          <input
            v-model="password"
            type="password"
            autocomplete="current-password"
            placeholder="至少 8 位字符"
            class="w-full rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 text-sm text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
          />
        </div>

        <div v-if="!appState.auth.initialized" class="space-y-1.5">
          <label class="text-xs font-medium text-[var(--text-secondary)]">确认密码</label>
          <input
            v-model="confirmPassword"
            type="password"
            autocomplete="new-password"
            placeholder="再次输入密码"
            class="w-full rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 text-sm text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
          />
        </div>

        <p v-if="errorText" class="rounded-lg bg-[var(--danger-soft)] px-3 py-2 text-xs text-[var(--danger)]">
          {{ errorText }}
        </p>

        <button
          type="submit"
          :disabled="submitting"
          class="w-full cursor-pointer rounded-[var(--radius-control)] bg-[var(--accent)] px-4 py-2.5 text-sm font-semibold text-[var(--accent-fg)] transition hover:bg-[var(--accent-hover)] disabled:opacity-60"
        >
          {{ submitting ? '处理中…' : appState.auth.initialized ? '进入控制面' : '初始化并登录' }}
        </button>
      </form>
    </div>
  </div>
</template>

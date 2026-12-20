<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ text: string; compact?: boolean }>()
const rules = [
  [/login[ _-]?(expired|invalid)|please log in again/i, '登录可能失效'],
  [/mandatory update|client version (is )?too old|game[ _-]?update[ _-]?required/i, '请检查游戏更新'],
  [/no space left|disk full/i, '磁盘空间不足'],
  [/permission denied|operation not permitted|unauthorized/i, '权限不足或未授权'],
  [/device offline|adb offline|no devices|device not found|device not ready/i, '设备未就绪，检查 ADB'],
  [/connection refused|failed to connect|connection reset/i, '连接失败，检查服务状态'],
  [/redroid dns|no such host|name resolution/i, '检查网络和域名解析'],
  [/deadline exceeded|timed out|\btimeout\b/i, '等待超时，检查设备响应'],
  [/no such file|executable file not found|failed to load/i, '检查文件和运行依赖'],
  [/missing maa step completion|maa incomplete \(exit/i, 'MAA 步骤未完成'],
  [/task failure|task failed|taskchainerror|maa task(?:_summary)? \(exit/i, '任务失败，检查游戏状态'],
  [/interrupted active attempt|context canceled|signal: killed/i, '执行中断，检查重启记录'],
  [/maa setup \(exit|invalid bundle id|invalid release target/i, '检查 MAA 安装和版本'],
  [/maa (?:process|execution) \(exit|exit status [1-9]|fatal exception|process crashed/i, '进程异常退出'],
] as const

const hints = computed(() => {
  const matches = []
  for (const [pattern, label] of rules) {
    if (!pattern.test(props.text)) continue
    matches.push(label)
    if (props.compact || matches.length === 3) break
  }
  return matches
})
</script>

<template>
  <span v-if="hints.length" class="inline-flex select-none flex-wrap gap-1 align-middle font-sans">
    <span
      v-for="hint in hints"
      :key="hint"
      class="rounded bg-[var(--warning-soft)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--warning)]"
    >{{ hint }}</span>
  </span>
</template>

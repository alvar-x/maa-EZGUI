<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  AlertTriangle,
  CalendarClock,
  Blocks,
  LayoutDashboard,
  Monitor,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Settings,
  Sun,
} from 'lucide-vue-next'
import {
  appState,
  initUIState,
  refreshAuth,
  refreshOnNavigate,
  refreshUpdateStatus,
  releaseActiveLease,
  showToast,
  stopSSE,
  toggleSidebar,
  toggleTheme,
} from '@/core/state'
import { api } from '@/api/client'
import { followPanelRestart } from '@/core/panelRestart'
import ScreenView from '@/pages/ScreenView.vue'
import LoginView from '@/pages/LoginView.vue'
import MobileTaskStatus from '@/components/MobileTaskStatus.vue'
import SidebarSequence from '@/components/SidebarSequence.vue'
import EndpointSwitcher from '@/components/EndpointSwitcher.vue'
import VersionMenu from '@/components/VersionMenu.vue'
import FaultBadgeIcon from '@/components/icons/FaultBadgeIcon.vue'

const appIconUrl = '/app-icon.png'
const openIncidentCount = computed(() => appState.incidents.filter((i) => !i.resolvedAt).length)

const route = useRoute()
const router = useRouter()

watch(() => route.fullPath, () => {
  if (!appState.authLoading) void refreshOnNavigate()
})

// Watch at app level so collapsing the sidebar never cancels a pending restart.
let stopRestart: (() => void) | undefined
watch(
  () => appState.updateStatus?.panel?.state,
  (state) => {
    const target = appState.updateStatus?.panel?.latestVersion
    if (state === 'failed') stopRestart?.()
    if (state !== 'applying' || !target) return
    stopRestart?.()
    stopRestart = followPanelRestart(
      target,
      api.panelReadiness,
      () => window.location.reload(),
      () => {
        showToast('面板重启超时，请检查服务状态和当前版本', 'error')
        void refreshUpdateStatus()
      },
    )
  },
)

function navigate(path: string) {
  if (route.path === path) void refreshOnNavigate()
  else void router.push(path)
}

const navItems = [
  { path: '/', label: '总览', icon: LayoutDashboard },
  { path: '/screen', label: '屏幕', icon: Monitor },
  { path: '/tasks', label: '任务与排程', icon: CalendarClock },
  { path: '/extensions', label: '扩展', icon: Blocks },
  { path: '/incidents', label: '故障中心', icon: AlertTriangle, reservedBadgeSlot: true },
  { path: '/settings', label: '设置', icon: Settings },
]

const MOBILE_DEVICE_STATES = {
  off: { label: '设备休眠', color: 'var(--text-muted)' },
  booting: { label: '设备唤醒中', color: 'var(--warning)' },
  ready: { label: '设备在线', color: 'var(--success)' },
  stopping: { label: '设备关机中', color: 'var(--warning)' },
  fault: { label: '设备异常', color: 'var(--danger)' },
} as const

const mobileDeviceStatus = computed(() => MOBILE_DEVICE_STATES[appState.overview?.device.deviceState ?? 'off'])

async function handleQuickExitLease() {
  await releaseActiveLease()
  showToast('已关闭屏幕；将按启动策略自动休眠', 'info')
}

onMounted(() => {
  initUIState()
  void refreshAuth()
})

onBeforeUnmount(() => {
  stopRestart?.()
  stopSSE()
})
</script>

<template>
  <div v-if="appState.authLoading" class="flex min-h-screen items-center justify-center text-xs text-[var(--text-secondary)]">
    正在连接 maa-EZGUI…
  </div>

  <div v-else-if="appState.authStatusError" class="flex min-h-screen items-center justify-center p-4">
    <div class="ez-card w-full max-w-sm space-y-4 p-6">
      <h1 class="text-lg font-bold text-[var(--text-primary)]">maa-EZGUI</h1>
      <p role="alert" class="text-sm text-[var(--text-secondary)]">暂时无法获取登录状态，请检查网络和面板服务后重试。</p>
      <button
        type="button"
        class="w-full rounded-[var(--radius-control)] bg-[var(--accent)] py-2.5 text-sm font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
        @click="refreshAuth"
      >
        重新连接
      </button>
    </div>
  </div>

  <LoginView v-else-if="!appState.auth.authenticated" />

  <div v-else class="flex min-h-screen flex-col lg:flex-row">
    <!-- Grounded Square Left Sidebar (0px border-radius, Zashboard-style collapsible rail) -->
    <aside
      class="ez-shell-square hidden border-r transition-[width] duration-300 lg:sticky lg:top-0 lg:z-40 lg:flex lg:h-screen lg:shrink-0 lg:flex-col lg:justify-between"
      :class="appState.sidebarCollapsed ? 'lg:w-[68px]' : 'lg:w-[232px]'"
      style="transition-timing-function: var(--ease-drawer)"
    >
      <!-- Top Brand + Nav -->
      <div class="space-y-4 p-3">
        <!-- Brand -->
        <div
          class="flex items-center gap-2.5 px-1 pt-0.5"
          :class="appState.sidebarCollapsed ? 'justify-center' : ''"
        >
          <img
            :src="appIconUrl"
            alt="maa-EZGUI"
            class="h-8 w-8 shrink-0 rounded-lg object-cover shadow-xs"
          />
          <div v-if="!appState.sidebarCollapsed" class="min-w-0 overflow-hidden">
            <div class="truncate text-[15px] font-extrabold tracking-tight text-[var(--text-primary)]">
              maa-EZGUI
            </div>
            <div class="truncate text-[10px] text-[var(--text-muted)]">Arknights Control Plane</div>
          </div>
        </div>

        <!-- Navigation Items (with hover Tooltip when collapsed) -->
        <nav class="space-y-1">
          <div v-for="item in navItems" :key="item.path" class="group relative">
            <button
              type="button"
              class="ez-press flex w-full cursor-pointer items-center rounded-[var(--radius-control)] py-2.5 text-xs font-semibold transition-colors"
              :class="[
                appState.sidebarCollapsed ? 'justify-center px-0' : 'justify-between px-3',
                route.path === item.path
                  ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                  : 'text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]',
              ]"
              @click="navigate(item.path)"
            >
              <span class="flex items-center gap-2.5">
                <component :is="item.icon" class="h-4 w-4 shrink-0" />
                <span v-if="!appState.sidebarCollapsed" class="truncate">{{ item.label }}</span>
              </span>

              <FaultBadgeIcon
                v-if="!appState.sidebarCollapsed && item.reservedBadgeSlot"
                :count="openIncidentCount"
              />
              <span
                v-else-if="!appState.sidebarCollapsed && item.path === '/screen' && appState.activeLease"
                class="h-2 w-2 rounded-full bg-[var(--success)]"
              />
            </button>

            <!-- Hover Tooltip when Sidebar is Collapsed -->
            <div
              v-if="appState.sidebarCollapsed"
              class="pointer-events-none absolute top-1/2 left-full z-50 ml-2.5 -translate-y-1/2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1 text-xs font-semibold whitespace-nowrap text-[var(--text-primary)] opacity-0 shadow-lg transition-opacity duration-150 group-hover:opacity-100"
            >
              {{ item.label }}
            </div>
          </div>
        </nav>
      </div>

      <!-- Bottom Area: Reserved Slot -> Synced Vertical Active Sequence -> Zashboard Footer Box -->
      <div class="space-y-2.5 p-3">
        <!-- Reserved extensible slot above IP/device box (for user's upcoming feature) -->
        <div v-if="!appState.sidebarCollapsed" class="min-h-[4px]" data-slot="sidebar-pre-footer-reserved" />

        <!-- Synced Vertical Active Sequence Timeline -->
        <SidebarSequence :collapsed="appState.sidebarCollapsed" />

        <!-- Zashboard-style Node / IP Footer Box -->
        <div class="ez-card-subtle space-y-2 p-2">
          <!-- Interactive Private IP:Port Switcher -->
          <EndpointSwitcher :collapsed="appState.sidebarCollapsed" />

          <!-- Collapse/Expand Sidebar Button + VersionMenu (with Logout inside) + Theme Toggle -->
          <div
            class="flex items-center gap-1.5 border-t border-[var(--border-subtle)] pt-1.5"
            :class="appState.sidebarCollapsed ? 'justify-center' : 'justify-between'"
          >
            <div class="flex min-w-0 flex-1 items-center gap-1">
              <button
                type="button"
                :title="appState.sidebarCollapsed ? '展开侧边栏' : '收起侧边栏'"
                class="ez-press flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] hover:border-[var(--accent)] hover:text-[var(--text-primary)]"
                @click="toggleSidebar"
              >
                <PanelLeftOpen v-if="appState.sidebarCollapsed" class="h-3.5 w-3.5" />
                <PanelLeftClose v-else class="h-3.5 w-3.5" />
              </button>

              <!-- Interactive Version Info Button (shown only when expanded, truncated safely inside box) -->
              <VersionMenu v-if="!appState.sidebarCollapsed" :collapsed="false" class="min-w-0 flex-1" />
            </div>

            <div v-if="!appState.sidebarCollapsed" class="flex shrink-0 items-center gap-1">
              <button
                type="button"
                :title="appState.theme === 'dark' ? '切换浅色' : '切换深色'"
                class="ez-press flex h-7 w-7 cursor-pointer items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
                @click="toggleTheme"
              >
                <Sun v-if="appState.theme === 'dark'" class="h-3.5 w-3.5" />
                <Moon v-else class="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </div>
      </div>
    </aside>

    <!-- Mobile Grounded Square Top Header (0px border-radius) -->
    <header class="ez-shell-square sticky top-0 z-30 flex min-w-0 items-center gap-2 border-b px-3 py-2 lg:hidden">
      <div class="flex min-w-0 shrink-0 items-center gap-1.5">
        <img :src="appIconUrl" alt="maa-EZGUI" class="h-6 w-6 shrink-0 rounded-md object-cover shadow-xs" />
        <span class="hidden text-sm font-extrabold text-[var(--text-primary)] min-[350px]:inline">maa-EZGUI</span>
        <span
          class="inline-flex shrink-0 items-center gap-1 rounded-full bg-[var(--bg-surface-subtle)] px-2 py-0.5 text-[10px] font-medium text-[var(--text-secondary)]"
          :title="mobileDeviceStatus.label"
        >
          <span
            class="h-1.5 w-1.5 shrink-0 rounded-full"
            :style="{ backgroundColor: mobileDeviceStatus.color }"
          />
          <span class="hidden min-[400px]:inline">{{ mobileDeviceStatus.label }}</span>
        </span>
        <span class="rounded bg-[var(--bg-surface-hover)] px-1.5 py-0.5 text-[10px] text-[var(--text-secondary)]">
          {{ route.meta.title }}
        </span>
      </div>
      <MobileTaskStatus />
      <button
        type="button"
        :aria-label="appState.theme === 'dark' ? '切换浅色' : '切换深色'"
        class="ez-press shrink-0 cursor-pointer rounded-lg p-2 text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]"
        @click="toggleTheme"
      >
        <Sun v-if="appState.theme === 'dark'" class="h-4 w-4" />
        <Moon v-else class="h-4 w-4" />
      </button>
    </header>

    <!-- Main Viewport -->
    <main class="flex min-w-0 flex-1 flex-col pb-20 lg:pb-0">
      <!-- Persistent Lease Banner when user leaves /screen without exiting -->
      <Transition name="ios-pop">
        <div
          v-if="appState.activeLease && route.path !== '/screen'"
          class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--accent)]/30 bg-[var(--accent-soft)] px-4 py-2 text-xs"
        >
          <span class="font-medium text-[var(--accent)]">投屏会话仍在后台保持中（离开页面不会自动停机）</span>
          <div class="flex items-center gap-2">
            <button
              type="button"
              class="ez-press cursor-pointer rounded-md bg-[var(--accent)] px-2.5 py-1 text-[11px] font-semibold text-[var(--accent-fg)]"
              @click="router.push('/screen')"
            >
              返回屏幕
            </button>
            <button
              type="button"
              class="ez-press cursor-pointer rounded-md border border-[var(--border-strong)] bg-[var(--bg-surface)] px-2.5 py-1 text-[11px] font-medium text-[var(--text-primary)]"
              @click="handleQuickExitLease"
            >
              退出屏幕
            </button>
          </div>
        </div>
      </Transition>

      <!-- Moving an iframe into KeepAlive storage would reload the stream. -->
      <ScreenView v-if="route.name === 'screen' || appState.activeLease" v-show="route.name === 'screen'" />
      <RouterView v-slot="{ Component }">
        <KeepAlive include="TasksView">
          <component :is="Component" v-if="route.name !== 'screen'" />
        </KeepAlive>
      </RouterView>
    </main>

    <!-- Mobile Grounded Square Bottom Navigation -->
    <nav
      class="ez-shell-square fixed right-0 bottom-0 left-0 z-30 grid grid-cols-6 border-t py-1.5 backdrop-blur lg:hidden"
    >
      <button
        v-for="item in navItems"
        :key="item.path"
        type="button"
        class="ez-press flex cursor-pointer flex-col items-center gap-0.5 py-1 text-[10px] font-medium"
        :class="route.path === item.path ? 'text-[var(--accent)]' : 'text-[var(--text-secondary)]'"
        @click="navigate(item.path)"
      >
        <component :is="item.icon" class="h-4 w-4" />
        <span>{{ item.label }}</span>
      </button>
    </nav>

    <!-- iOS Toast -->
    <Transition name="ios-pop">
      <div
        v-if="appState.toast"
        class="fixed top-3 left-3 z-[9995] pointer-events-none max-w-[min(calc(100vw-24px),360px)] rounded-xl px-4 py-2.5 text-xs font-semibold"
        style="box-shadow: var(--shadow-popover)"
        :class="
          appState.toast.type === 'error'
            ? 'bg-[var(--danger)] text-white'
            : appState.toast.type === 'success'
              ? 'bg-[var(--success)] text-white'
              : 'bg-[var(--bg-surface)] text-[var(--text-primary)] ring-1 ring-[var(--border-strong)]'
        "
      >
        {{ appState.toast.text }}
      </div>
    </Transition>
  </div>
</template>

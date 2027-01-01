import { createRouter, createWebHistory } from 'vue-router'
import OverviewView from '@/pages/OverviewView.vue'
import ScreenView from '@/pages/ScreenView.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'overview', component: OverviewView, meta: { title: '总览' } },
    { path: '/screen', name: 'screen', component: ScreenView, meta: { title: '屏幕' } },
    { path: '/tasks', name: 'tasks', component: () => import('@/pages/TasksView.vue'), meta: { title: '任务与排程' } },
    { path: '/extensions', name: 'extensions', component: () => import('@/pages/ExtensionsView.vue'), meta: { title: '扩展' } },
    { path: '/incidents', name: 'incidents', component: () => import('@/pages/IncidentsView.vue'), meta: { title: '故障中心' } },
    { path: '/settings', name: 'settings', component: () => import('@/pages/SettingsView.vue'), meta: { title: '设置' } },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

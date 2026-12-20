import { createRouter, createWebHistory } from 'vue-router'
import OverviewView from '@/pages/OverviewView.vue'
import ScreenView from '@/pages/ScreenView.vue'
import TasksView from '@/pages/TasksView.vue'
import IncidentsView from '@/pages/IncidentsView.vue'
import SettingsView from '@/pages/SettingsView.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'overview', component: OverviewView, meta: { title: '总览' } },
    { path: '/screen', name: 'screen', component: ScreenView, meta: { title: '屏幕' } },
    { path: '/tasks', name: 'tasks', component: TasksView, meta: { title: '任务与排程' } },
    { path: '/extensions', name: 'extensions', component: () => import('@/pages/ExtensionsView.vue'), meta: { title: '扩展' } },
    { path: '/incidents', name: 'incidents', component: IncidentsView, meta: { title: '故障中心' } },
    { path: '/settings', name: 'settings', component: SettingsView, meta: { title: '设置' } },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

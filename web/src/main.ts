import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createWebHashHistory } from 'vue-router'
import App from './app/App.vue'
import Login from './app/Login.vue'
import { api, useAuth, HttpError, notify } from './api'
import type { Session, Role } from './api/types'
import './style.css'
const phones = () => import('./features/Phones.vue'),
  orders = () => import('./features/Orders.vue')
const routes = [
  { path: '/login', component: Login, meta: { title: '登录' } },
  { path: '/phones', component: phones, meta: { role: 'tenant', title: '我的云手机' } },
  { path: '/watch', component: phones, meta: { role: 'viewer', title: '授权实例' } },
  { path: '/orders', component: orders, meta: { role: 'tenant', title: '月卡与订单' } },
  {
    path: '/admin/hosts',
    component: () => import('./features/Hosts.vue'),
    meta: { role: 'admin', title: '主机管理' },
  },
  { path: '/admin/instances', component: phones, meta: { role: 'admin', title: '实例管理' } },
  {
    path: '/admin/rentals',
    component: () => import('./features/Rentals.vue'),
    meta: { role: 'admin', title: '库存与租约' },
  },
  { path: '/admin/billing', component: orders, meta: { role: 'admin', title: '月卡与收款' } },
  {
    path: '/admin/users',
    component: () => import('./features/Users.vue'),
    meta: { role: 'admin', title: '账号与授权' },
  },
  {
    path: '/admin/audit',
    component: () => import('./features/Audit.vue'),
    meta: { role: 'admin', title: '操作日志' },
  },
  { path: '/:pathMatch(.*)*', redirect: '/login' },
]
const app = createApp(App).use(createPinia())
const router = createRouter({ history: createWebHashHistory(), routes, scrollBehavior: () => ({ top: 0 }) })
const auth = useAuth()
const home: Record<Role, string> = { tenant: '/phones', viewer: '/watch', admin: '/admin/hosts' }
router.beforeEach((to) => {
  const u = auth.user
  if (!u) return to.path === '/login' || { path: '/login', query: { next: to.path } }
  if (to.meta.role !== u.role) return home[u.role]
})
router.afterEach((to) => {
  document.title = to.meta.title + ' · MuMu 云管平台'
})
async function start() {
  try {
    auth.user = await api<Session>('/session')
  } catch (e) {
    if (!(e instanceof HttpError && e.status === 401)) notify('无法恢复会话，请重新登录', true)
  }
  app.use(router)
  await router.isReady()
  app.mount('#app')
}
void start()

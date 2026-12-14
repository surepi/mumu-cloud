<script setup lang="ts">
import { watch, computed } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import {
  Server,
  Smartphone,
  ReceiptText,
  Users,
  LogOut,
  Layers,
  Cloud,
  ChevronRight,
  X,
  CheckCircle2,
  AlertCircle,
} from 'lucide-vue-next'
import { api, useAuth, notice, failed, useAction } from '../api'
const auth = useAuth(),
  router = useRouter(),
  route = useRoute()
const { busy, run } = useAction()
const icons: Record<string, typeof Server> = {
  hosts: Server,
  instances: Smartphone,
  phones: Smartphone,
  watch: Smartphone,
  orders: ReceiptText,
  rentals: Layers,
  billing: ReceiptText,
  users: Users,
}
const links = computed(() => router.options.routes.filter((r) => r.meta?.role === auth.user?.role))
const roles = { admin: '管理员', tenant: '租户', viewer: '观看者' }
watch(
  () => auth.user,
  (u, old) => {
    if (!u && old) {
      notice.value = ''
      void router.replace('/login')
    }
  },
)
watch(
  () => route.path,
  () => {
    notice.value = ''
  },
)
function logout() {
  void run(async () => {
    await api('/logout', 'POST')
    auth.user = null
  })
}
</script>
<template>
  <div v-if="notice" role="status" class="toast" :class="{ bad: failed }">
    <AlertCircle v-if="failed" />
    <CheckCircle2 v-else />
    {{ notice }}
    <button aria-label="关闭提示" @click="notice = ''"><X /></button>
  </div>
  <div v-if="auth.user && route.path !== '/login'" class="workspace">
    <aside>
      <div class="brand">
        <b><Cloud /></b>
        MuMu 云管
      </div>
      <p class="navTitle">工作空间</p>
      <nav>
        <RouterLink v-for="r in links" :key="r.path" :to="r.path">
          <component :is="icons[r.path.split('/').pop()!]" />
          {{ r.meta?.title }}
        </RouterLink>
      </nav>
      <div class="profile">
        <span class="avatar">{{ auth.user.username[0]?.toUpperCase() }}</span>
        <div>
          <strong>{{ auth.user.username }}</strong>
          <small>{{ roles[auth.user.role] }}</small>
        </div>
        <button aria-label="退出登录" title="退出登录" :disabled="busy" @click="logout"><LogOut /></button>
      </div>
    </aside>
    <main>
      <header>
        <span>控制台</span>
        <ChevronRight />
        {{ route.meta.title }}
      </header>
      <div class="content"><RouterView :key="route.path" /></div>
    </main>
  </div>
  <RouterView v-else-if="route.path === '/login'" />
</template>

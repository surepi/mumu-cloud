<script setup lang="ts">
import { watch, computed, ref, nextTick } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import {
  Server,
  ShieldCheck,
  ScrollText,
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
import AdminAlerts from '../features/AdminAlerts.vue'
import AccountSecurity from '../features/AccountSecurity.vue'
const navigation = ref<HTMLElement>()
const security = ref(false)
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
  audit: ScrollText,
}
const links = computed(() => router.options.routes.filter((r) => r.meta?.role === auth.user?.role))
const roles = { admin: '管理员', tenant: '租户', viewer: '观看者' }
watch(
  () => auth.user,
  (u, old) => {
    if (!u && old) {
      security.value = false
      notice.value = ''
      void router.replace('/login')
    }
  },
)
watch(
  () => route.path,
  async () => {
    notice.value = ''
    await nextTick()
    const nav = navigation.value
    const item = nav?.querySelector<HTMLElement>('[aria-current="page"]')
    if (nav && item && nav.scrollWidth > nav.clientWidth) {
      const left = item.getBoundingClientRect().left - nav.getBoundingClientRect().left
      if (left < 0 || left + item.offsetWidth > nav.clientWidth)
        nav.scrollLeft += left - (nav.clientWidth - item.offsetWidth) / 2
    }
  },
  { immediate: true },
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
      <nav ref="navigation" aria-label="工作空间">
        <RouterLink v-for="r in links" :key="r.path" :to="r.path">
          <component :is="icons[r.path.split('/').pop()!]" />
          {{ r.meta?.title }}
        </RouterLink>
        <button class="link" @click="security = true">
          <ShieldCheck />
          账号安全
        </button>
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
    <AccountSecurity v-if="security" @close="security = false" />
    <main>
      <header>
        <span>控制台</span>
        <ChevronRight />
        {{ route.meta.title }}
      </header>
      <div class="content">
        <AdminAlerts v-if="auth.user.role === 'admin'" />
        <RouterView :key="route.path" />
      </div>
    </main>
  </div>
  <RouterView v-else-if="route.path === '/login'" />
</template>

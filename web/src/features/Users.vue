<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { UserPlus } from 'lucide-vue-next'
import { api, useAction, useData } from '../api'
import type { User, Tenant } from '../api/types'
import Pager from '../shared/Pager.vue'
import { date } from '../shared/format'
import TenantEditor from './TenantEditor.vue'
import TenantLease from './TenantLease.vue'
import Page from '../shared/Page.vue'
import AccountSecurity from './AccountSecurity.vue'
import TenantDetail from './TenantDetail.vue'
const { busy, run } = useAction()
const security = ref<Tenant>(),
  tenant = ref<Tenant>(),
  editing = ref<Tenant | null>(),
  leasing = ref<Tenant>()
const page = ref(1),
  size = 20,
  state = ref(''),
  search = ref(''),
  term = ref('')
const query = computed(() =>
  new URLSearchParams({
    page: String(page.value),
    size: String(size),
    state: state.value,
    q: term.value,
  }).toString(),
)
const { data, error, pending, refresh } = useData(async (signal) => {
  const key = query.value
  return {
    ...(await api<{ items: Tenant[]; total: number }>('/admin/tenants?' + key, 'GET', undefined, signal)),
    key,
  }
})
watch(search, (value, _, cleanup) => {
  const timer = setTimeout(() => {
    term.value = value.trim()
  }, 250)
  cleanup(() => clearTimeout(timer))
})
watch([state, term], () => {
  page.value = 1
})
watch(query, () => void refresh())
watch(data, (d) => {
  if (d && d.key === query.value) page.value = Math.min(page.value, Math.max(1, Math.ceil(d.total / size)))
})
function leased() {
  leasing.value = undefined
  void refresh()
}
function saved(name: string) {
  const old = query.value
  search.value = term.value = name
  state.value = ''
  page.value = 1
  if (old === query.value) void refresh()
}
function restriction(u: Tenant) {
  return u.leases.length ? '租约结束后可删除' : u.pending_order ? '处理待确认订单后可删除' : ''
}
function archive(u: Tenant) {
  const restore = !!u.deleted_at
  if (
    !confirm(
      restore
        ? '恢复 ' + u.username + '？恢复后账号仍停用，仅观看，需手动启用。'
        : '将 ' + u.username + ' 移入回收站？立即下线并关闭操控，保留历史记录和用户名。',
    )
  )
    return
  void run(
    async () => {
      await api('/admin/tenants/' + u.id + (restore ? '/restore' : ''), restore ? 'POST' : 'DELETE')
      await refresh()
    },
    restore ? '已恢复，请在已停用列表中启用账号' : '已移入回收站',
  )
}
function control(u: User) {
  const enabled = !u.tenant_control
  if (
    !confirm(
      enabled
        ? '允许 ' + u.username + ' 操控当前及以后租用的所有云手机，并读写剪贴板？不含开关机和重启。'
        : '关闭 ' + u.username + ' 的屏幕操控和双向剪贴板？该租户仍可观看。',
    )
  )
    return
  void run(
    async () => {
      await api('/admin/users/' + u.id + '/control', 'PUT', { enabled })
      await refresh()
    },
    enabled ? '已允许操控' : '已切换为仅观看',
  )
}
function toggle(u: User) {
  if (
    confirm(
      '确认' +
        (u.enabled ? '停用' : '启用') +
        ' ' +
        u.username +
        '？' +
        (u.enabled ? '该用户会话将立即结束。' : ''),
    )
  )
    void run(async () => {
      await api('/admin/users/' + u.id + '/enabled', 'PUT', { enabled: !u.enabled })
      await refresh()
    })
}
</script>
<template>
  <Page
    :error="error"
    :pending="pending"
    :ready="!!data"
    subtitle="租户默认仅观看。开启屏幕操控时，双向剪贴板一并开放。"
    @refresh="refresh"
  >
    <template #actions>
      <button class="primary" @click="editing = null">
        <UserPlus />
        新建租户
      </button>
    </template>

    <div class="card">
      <div class="filters actions">
        <input
          type="search"
          aria-label="搜索租户"
          maxlength="120"
          placeholder="搜索用户名、昵称、联系方式、备注或实例"
          v-model="search"
        />
        <select v-model="state" aria-label="租户筛选">
          <option value="">全部租户</option>
          <option value="leased">有租约</option>
          <option value="idle">已启用 · 无租约</option>
          <option value="disabled">已停用</option>
          <option value="deleted">回收站</option>
        </select>
        <button v-if="search || state" class="link" @click="search = term = state = ''">重置</button>
        <small v-if="data?.key === query">共 {{ data.total }} 位</small>
      </div>
      <div v-if="data && data.key === query" class="scroll">
        <table class="records users">
          <thead>
            <tr>
              <th>用户名 / 昵称</th>
              <th>{{ state === 'deleted' ? '删除时间' : '云手机 / 到期时间' }}</th>
              <th>状态</th>
              <th v-if="state !== 'deleted'">屏幕操控</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="u in data.items" :key="u.id">
              <td data-label="用户名">
                <div class="identity">
                  <strong>{{ u.username }}</strong>
                  <small v-if="u.nickname">{{ u.nickname }}</small>
                </div>
              </td>
              <td v-if="u.deleted_at" data-label="删除时间">
                <span>{{ date(u.deleted_at) }}</span>
              </td>
              <td v-else data-label="云手机">
                <span v-if="!u.leases.length">暂无租约</span>
                <div v-for="(l, i) in u.leases" :key="i" class="identity">
                  {{ l.host_name }} / #{{ l.vm_index }}
                  <small>到期 {{ date(l.ends_at) }}</small>
                </div>
              </td>
              <td data-label="状态">
                <span :class="['tag', u.enabled ? 'ok' : '']">{{ u.enabled ? '已启用' : '已停用' }}</span>
              </td>
              <td v-if="!u.deleted_at" data-label="屏幕操控">
                <button
                  role="switch"
                  :aria-label="u.username + ' 屏幕操控'"
                  :aria-checked="!!u.tenant_control"
                  :disabled="busy || (!u.enabled && !u.tenant_control)"
                  class="permission"
                  @click="control(u)"
                >
                  <span aria-hidden="true"></span>
                  {{ u.tenant_control ? '允许操控' : '仅观看' }}
                </button>
              </td>
              <td data-label="操作">
                <div class="actions">
                  <button class="link" @click="tenant = u">租户详情</button>
                  <button v-if="u.deleted_at" class="link" :disabled="busy" @click="archive(u)">恢复</button>
                  <template v-else>
                    <button class="link" @click="editing = u">编辑</button>
                    <button class="link" :disabled="!u.enabled || busy" @click="leasing = u">发租</button>
                    <button class="link" @click="security = u">账号安全</button>
                    <button :class="{ danger: u.enabled }" :disabled="busy" @click="toggle(u)">
                      {{ u.enabled ? '停用' : '启用' }}
                    </button>
                    <button class="link danger" :disabled="busy || !!restriction(u)" @click="archive(u)">
                      删除
                    </button>
                    <small v-if="restriction(u)">{{ restriction(u) }}</small>
                  </template>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="!data.total" class="empty">
          {{ search ? '未找到匹配的租户' : state === 'deleted' ? '回收站为空' : '暂无租户' }}
        </p>
        <Pager v-model="page" :total="data.total" :size="size" />
      </div>
      <p v-else-if="pending" class="empty">正在加载…</p>
    </div>
  </Page>
  <TenantEditor
    v-if="editing !== undefined"
    :tenant="editing ?? undefined"
    @close="editing = undefined"
    @saved="saved"
  />
  <TenantLease v-if="leasing" :tenant="leasing" @close="leasing = undefined" @saved="leased" />
  <AccountSecurity v-if="security" :key="security.id" :account="security" @close="security = undefined" />
  <TenantDetail v-if="tenant" :key="tenant.id" :tenant="tenant" @close="tenant = undefined" />
</template>
<style scoped>
.filters input {
  flex: 1;
  max-width: 420px;
}
.identity {
  overflow-wrap: anywhere;
  white-space: normal;
  max-width: 220px;
}
.identity + .identity {
  margin-top: 8px;
}
.users .actions {
  gap: 4px 12px;
  max-width: 320px;
  white-space: normal;
}
.users .actions small {
  flex-basis: 100%;
}
@media (max-width: 700px) {
  .filters input {
    flex-basis: 100%;
    min-width: 0;
  }
}
</style>

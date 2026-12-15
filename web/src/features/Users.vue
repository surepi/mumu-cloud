<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { UserPlus } from 'lucide-vue-next'
import { api, useAction, useData } from '../api'
import type { User, Listing } from '../api/types'
import Modal from '../shared/Modal.vue'
import Page from '../shared/Page.vue'
import Pager from '../shared/Pager.vue'
import AccountSecurity from './AccountSecurity.vue'
import TenantDetail from './TenantDetail.vue'
const { busy, run } = useAction()
const adding = ref(false),
  username = ref(''),
  password = ref(''),
  role = ref('tenant'),
  page = ref(1),
  security = ref<User>(),
  tenant = ref<User>(),
  viewer = ref<User>()
const { data, error, pending, refresh } = useData(async (signal) => {
  const id = viewer.value?.id
  const [users, grants, list] = await Promise.all([
    api<User[]>('/admin/users', 'GET', undefined, signal),
    id ? api<string[]>('/admin/users/' + id + '/grants', 'GET', undefined, signal) : [],
    id ? api<Listing>('/instances?page=' + page.value + '&size=12', 'GET', undefined, signal) : undefined,
  ])
  return {
    users: users.filter((u) => u.role !== 'admin'),
    id,
    grants: new Set(grants),
    list,
    page: page.value,
  }
})
watch([viewer, page], () => void refresh())
const selected = computed(() =>
  viewer.value && data.value?.id === viewer.value.id && data.value.page === page.value
    ? data.value
    : undefined,
)
function close() {
  adding.value = false
  username.value = ''
  password.value = ''
}
function create() {
  void run(async () => {
    await api('/admin/users', 'POST', {
      username: username.value,
      password: password.value,
      role: role.value,
    })
    close()
    await refresh()
  }, '账号已添加')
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
function grant(id: string, remove: boolean) {
  if (!viewer.value || !selected.value || (remove && !confirm('确认撤销当前实例的观看授权？'))) return
  void run(async () => {
    await api('/admin/users/' + viewer.value!.id + '/grants/' + id, remove ? 'DELETE' : 'PUT')
    await refresh()
  })
}
function manage(u: User) {
  viewer.value = u
  page.value = 1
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
      <button class="primary" @click="adding = true">
        <UserPlus />
        添加账号
      </button>
    </template>
    <div class="card scroll">
      <table class="records users">
        <thead>
          <tr>
            <th>用户名</th>
            <th>账号类型</th>
            <th>状态</th>
            <th>屏幕操控</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="u in data?.users" :key="u.id">
            <td data-label="用户名">
              <strong>{{ u.username }}</strong>
            </td>
            <td data-label="账号类型">{{ u.role === 'tenant' ? '租户' : '观看者' }}</td>
            <td data-label="状态">
              <span :class="['tag', u.enabled ? 'ok' : '']">{{ u.enabled ? '已启用' : '已停用' }}</span>
            </td>
            <td data-label="屏幕操控">
              <button
                v-if="u.role === 'tenant'"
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
              <small v-else>仅观看</small>
            </td>
            <td data-label="操作">
              <div class="actions">
                <button v-if="u.role === 'tenant'" class="link" @click="tenant = u">租户详情</button>
                <button v-if="u.role === 'viewer'" class="link" @click="manage(u)">实例授权</button>
                <button class="link" @click="security = u">账号安全</button>
                <button :class="{ danger: u.enabled }" :disabled="busy" @click="toggle(u)">
                  {{ u.enabled ? '停用' : '启用' }}
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-if="!data?.users.length" class="empty">暂无租户或观看者</p>
    </div>
  </Page>
  <AccountSecurity v-if="security" :key="security.id" :account="security" @close="security = undefined" />
  <TenantDetail v-if="tenant" :key="tenant.id" :tenant="tenant" @close="tenant = undefined" />
  <Modal v-if="adding" title="添加账号" :busy="busy" @close="close">
    <form class="stack" @submit.prevent="create">
      <label>
        账号类型
        <select v-model="role">
          <option value="tenant">租户</option>
          <option value="viewer">观看者</option>
        </select>
      </label>
      <label>
        用户名
        <input required v-model="username" maxlength="80" pattern="[a-zA-Z0-9._\-]+" autocomplete="off" />
      </label>
      <label>
        初始密码
        <input
          type="password"
          required
          minlength="12"
          maxlength="256"
          placeholder="至少 12 个字符"
          autocomplete="new-password"
          v-model="password"
        />
      </label>
      <button class="primary" :disabled="busy">确认添加</button>
    </form>
  </Modal>
  <Modal v-if="viewer" :title="'实例授权 · ' + viewer.username" @close="viewer = undefined" :busy="busy">
    <template v-if="selected?.list">
      <div class="row grant" v-for="d in selected.list.items" :key="d.id">
        <div>
          #{{ d.vm_index }} {{ d.name }}
          <small>{{ d.host_name }} {{ d.pooled ? ' · 按租约分配' : '' }}</small>
        </div>
        <button
          class="link"
          v-if="!d.pooled || selected.grants.has(d.id)"
          :disabled="busy"
          @click="grant(d.id, selected.grants.has(d.id))"
        >
          {{ selected.grants.has(d.id) ? '撤销授权' : '授权' }}
        </button>
      </div>
      <Pager v-model="page" :total="selected.list.total" :size="12" />
      <p v-if="!selected.list.total">暂无实例</p>
    </template>
    <p v-else>{{ error || '正在加载…' }}</p>
  </Modal>
</template>

<style scoped>
.permission {
  white-space: nowrap;
  align-items: center;
}
.permission span {
  display: inline-flex;
  padding: 3px;
  width: 32px;
  background: #697689;
  border-radius: 14px;
}
.permission span::before {
  content: '';
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: white;
}
.permission[aria-checked='true'] span {
  justify-content: flex-end;
  background: #147457;
}
</style>

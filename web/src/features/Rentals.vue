<script setup lang="ts">
import { computed, ref } from 'vue'
import { Plus } from 'lucide-vue-next'
import { api, useData, useAction } from '../api'
import type { Host, Stock, User } from '../api/types'
import { date, states, templates, active, fault, stockState } from '../shared/format'
import Page from '../shared/Page.vue'
import Modal from '../shared/Modal.vue'
import BatchOperations from './BatchOperations.vue'
import RentalService from './RentalService.vue'
import Provision from '../shared/Provision.vue'
const { data, error, pending, refresh } = useData(async (signal) => {
  const [pool, hosts, users] = await Promise.all([
    api<Stock[]>('/admin/rental-pool', 'GET', undefined, signal),
    api<Host[]>('/admin/hosts', 'GET', undefined, signal),
    api<User[]>('/admin/users', 'GET', undefined, signal),
  ])
  return {
    pool,
    hosts: new Map(hosts.map((h) => [h.id, h])),
    tenants: users.filter((u) => u.role === 'tenant' && u.enabled),
  }
})
const { busy, run } = useAction()
const labels: Record<string, string> = {
  unlisted: '未入池',
  cleaning: '待清理',
  template: '模板专用',
  available: '空闲',
  leased: '已出租',
  retired: '已退役',
}
const service = ref<{ source: Stock; action: 'transfer' | 'compensate' | 'maintenance' }>()
const filter = ref(''),
  search = ref(''),
  editing = ref<Stock>(),
  issuing = ref(false),
  device = ref('auto'),
  tenant = ref(''),
  deadline = ref(''),
  rebuild = ref<{ host: Host; device: Stock }>()
const title = (d: Stock) => d.host_name + ' / #' + d.vm_index + ' ' + d.name
const rows = computed(
  () =>
    data.value?.pool.filter(
      (d) =>
        (!filter.value ||
          filter.value === stockState(d) ||
          (filter.value === 'maintenance' && d.maintenance_reason) ||
          (filter.value === 'due' && d.reminder_days) ||
          (filter.value === 'today' && d.reminder_days === 1)) &&
        [title(d), d.tenant, d.host_id, data.value?.hosts.get(d.host_id)?.alias]
          .join(' ')
          .toLowerCase()
          .includes(search.value.trim().toLowerCase()),
    ) ?? [],
)
const available = computed(
  () => data.value?.pool.filter((d) => d.state === 'available' && d.ready && !d.reserved) ?? [],
)
const canIssue = computed(
  () =>
    !!data.value?.tenants.length &&
    available.value.some((d) => device.value === 'auto' || d.id === device.value),
)
const checked = ref<string[]>([])
const selection = computed(() => rows.value.filter((d) => checked.value.includes(d.id)))
const batch = ref<Stock[]>()
function toggleAll() {
  checked.value = selection.value.length === rows.value.length ? [] : rows.value.map((d) => d.id)
}
function closeBatch() {
  batch.value = undefined
  checked.value = []
  void refresh()
}
function open(d?: Stock, selected = 'auto') {
  editing.value = d
  issuing.value = true
  deadline.value = d?.ends_at ? date(d.ends_at).replace(' ', 'T') : ''
  device.value = selected
  tenant.value = ''
}
function submit() {
  if (!editing.value && !canIssue.value) return
  const d = editing.value,
    ends = new Date(deadline.value)
  if (!(ends.getTime() > Date.now())) {
    alert('到期时间必须在将来')
    return
  }
  if (
    !confirm(
      '确认' + (d ? '修改 ' + title(d) + ' 的到期时间' : '发出租约') + '？截止 ' + date(ends.toISOString()),
    )
  )
    return
  void run(async () => {
    const ends_at = ends.toISOString()
    if (d)
      await api('/admin/rentals/' + d.rental_id + '/ends-at', 'PUT', { ends_at, expected_ends_at: d.ends_at })
    else await api('/admin/rentals', 'POST', { instance_id: device.value, tenant_id: tenant.value, ends_at })
    issuing.value = false
    await refresh()
  }, '租约已保存')
}
function change(d: Stock, action: 'enroll' | 'confirm-cleanup' | 'return') {
  const confirmText = {
    enroll: '入池后实例进入待清理。',
    'confirm-cleanup': '此操作不会清除数据。请确认已经清理租户数据并可重新出租。',
    return: '结束租约将立即撤销访问权限。',
  }
  if (!confirm(title(d) + ' · ' + confirmText[action] + '确认继续？')) return
  void run(async () => {
    await api(
      action === 'return'
        ? '/rentals/' + d.rental_id + '/return'
        : '/admin/rental-pool/' + d.id + '/' + action,
      'POST',
      action === 'confirm-cleanup' ? { cleaned: true } : undefined,
    )
    await refresh()
  }, '库存状态已更新')
}
function rebuilt() {
  rebuild.value = undefined
  void refresh()
}
function serviceSaved() {
  service.value = undefined
  void refresh()
}
</script>
<template>
  <Page
    :pending="pending"
    :ready="!!data"
    :error="error"
    subtitle="管理入池、发租和到期回收，自动回收策略在主机设置中配置。"
    @refresh="refresh"
  >
    <template #actions>
      <button class="bordered" :disabled="!selection.length || busy" @click="batch = selection">
        批量操作（{{ selection.length }}）
      </button>
      <button class="primary" @click="open()" :disabled="!data">
        <Plus />
        发出租约
      </button>
    </template>
    <article class="card" v-if="data">
      <div class="row filters">
        <div class="actions">
          <input v-model="search" placeholder="搜索主机、实例或租户" aria-label="搜索" />
          <select v-model="filter" aria-label="库存状态">
            <option value="">全部状态</option>
            <option value="due">72 小时内到期</option>
            <option value="today">24 小时内到期</option>
            <option value="maintenance">维护中</option>
            <option v-for="(label, k) in labels" :value="k" :key="k">{{ label }}</option>
          </select>
        </div>
        <small>共 {{ rows.length }} 台</small>
      </div>
      <div class="scroll">
        <table class="records rentals">
          <thead>
            <tr>
              <th>
                <label class="select-all">
                  <input
                    type="checkbox"
                    aria-label="全选当前筛选结果"
                    :checked="!!rows.length && selection.length === rows.length"
                    @change="toggleAll"
                  />
                  <span>全选筛选结果</span>
                </label>
              </th>
              <th>实例 / 主机</th>
              <th>库存状态</th>
              <th>设备状态</th>
              <th>租户</th>
              <th>到期时间</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="d in rows" :key="d.id">
              <td data-label="选择">
                <input type="checkbox" v-model="checked" :value="d.id" :aria-label="'选择 ' + title(d)" />
              </td>
              <td data-label="实例 / 主机">
                <strong>#{{ d.vm_index }} {{ d.name }}</strong>
                <small>{{ d.host_name }}</small>
                <small v-if="d.maintenance_reason">
                  维护中 · {{ d.maintenance_reason }} · {{ d.maintenance_by }} {{ date(d.maintenance_at) }}
                </small>
              </td>
              <td data-label="库存状态">
                <span
                  :class="[
                    'tag',
                    d.reserved
                      ? ''
                      : d.state === 'available' && d.ready
                        ? 'ok'
                        : d.state === 'cleaning'
                          ? 'warn'
                          : '',
                  ]"
                >
                  {{ d.reserved && d.rental_id ? '到期转模板' : labels[stockState(d)] }}
                </span>
              </td>
              <td data-label="设备状态">
                {{ fault(d, data.hosts.get(d.host_id)) || states[d.device_state] }}
              </td>
              <td data-label="租户">{{ d.tenant || '—' }}</td>
              <td data-label="到期时间">
                {{ date(d.ends_at) }}
                <small v-if="d.reminder_days" class="tag warn">{{ d.reminder_days * 24 }} 小时内到期</small>
              </td>
              <td data-label="操作">
                <fieldset class="actions" :disabled="busy" v-if="!d.reserved">
                  <button
                    v-if="d.state !== 'retired'"
                    class="link"
                    @click="service = { source: d, action: 'maintenance' }"
                  >
                    {{ d.maintenance_reason ? '解除维护' : '维护' }}
                  </button>
                  <button class="link" v-if="d.state === 'unlisted'" @click="change(d, 'enroll')">
                    加入实例池
                  </button>
                  <button
                    v-if="d.state === 'available'"
                    class="link"
                    :disabled="!d.ready"
                    @click="open(undefined, d.id)"
                  >
                    绑定租户
                  </button>
                  <template v-if="d.rental_id">
                    <button class="link" @click="service = { source: d, action: 'transfer' }">换机</button>
                    <button class="link" @click="service = { source: d, action: 'compensate' }">
                      故障补偿
                    </button>
                    <button class="link" @click="open(d)">修改到期时间</button>
                    <button class="danger" @click="change(d, 'return')">结束租约</button>
                  </template>
                  <template v-if="d.state === 'cleaning' && !d.maintenance_reason">
                    <button class="link" :disabled="!d.ready" @click="change(d, 'confirm-cleanup')">
                      确认清理并回池
                    </button>
                    <button
                      v-if="data.hosts.get(d.host_id)?.online && templates(data.hosts.get(d.host_id)).length"
                      :disabled="active(data.hosts.get(d.host_id)?.job_status)"
                      @click="rebuild = { host: data.hosts.get(d.host_id)!, device: d }"
                    >
                      模板重建
                    </button>
                  </template>
                </fieldset>
                <span v-else>—</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="!rows.length" class="empty">没有匹配的实例</p>
    </article>
  </Page>
  <BatchOperations v-if="batch" :selection="batch" @close="closeBatch" @refresh="refresh" />
  <RentalService
    v-if="service && data"
    v-bind="service"
    :pool="data.pool"
    @close="service = undefined"
    @saved="serviceSaved"
  />
  <Modal
    v-if="issuing && data"
    :busy="busy"
    :title="editing ? '修改到期时间' : '发出租约'"
    @close="issuing = false"
  >
    <form class="stack" @submit.prevent="submit">
      <p v-if="editing">{{ title(editing) }} · {{ editing.tenant }}</p>
      <template v-else>
        <p v-if="!available.length" role="status" class="alert">暂无可分配实例，请先确认库存和设备状态。</p>
        <p v-else-if="!data.tenants.length" role="status" class="alert">暂无可用租户，请先添加或启用账号。</p>
        <label>
          空闲实例
          <select v-model="device" required>
            <option value="auto">跨主机自动分配</option>
            <option v-for="d in available" :key="d.id" :value="d.id">
              {{ title(d) }}
            </option>
          </select>
        </label>
        <label>
          租户
          <select v-model="tenant" required>
            <option value="">选择租户</option>
            <option v-for="u in data.tenants" :key="u.id" :value="u.id">{{ u.username }}</option>
          </select>
        </label>
      </template>
      <label>
        到期时间（本地时间）
        <input v-model="deadline" type="datetime-local" step="1" required />
      </label>
      <button class="primary" :disabled="busy || (!editing && !canIssue)">确认保存</button>
    </form>
  </Modal>
  <Provision v-if="rebuild" v-bind="rebuild" @close="rebuild = undefined" @done="rebuilt()" />
</template>

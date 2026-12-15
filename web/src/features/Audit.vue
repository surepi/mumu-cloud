<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, useData } from '../api'
import { date } from '../shared/format'
import Pager from '../shared/Pager.vue'
import Page from '../shared/Page.vue'
interface Entry {
  id: number
  occurred: string
  actor: string
  action: string
  target: string
  accounts: string | null
  hosts: string | null
  devices: string | null
}
const blank = () => ({
  from: '',
  to: '',
  actor: '',
  action: '',
  tenant: '',
  host: '',
  instance: '',
  target: '',
})
const expanded = ref(false)
const filters = ref(blank()),
  page = ref(1),
  query = ref(''),
  size = 25
const groups: Record<string, string> = {
  rental: '租约',
  order: '订单',
  plan: '套餐',
  maintenance: '维护',
  power: '实例电源',
  host_job: '主机任务',
  host: '主机',
  agent: 'Agent',
  pool: '库存',
  password: '密码',
  session: '会话',
  tenant: '租户',
  viewer: '观看者',
  grant: '授权',
}
const actions: Record<string, string> = {
  control_enabled: '允许屏幕操控和双向剪贴板',
  control_disabled: '关闭屏幕操控和双向剪贴板',
  edited: '编辑资料',
  renamed: '修改登录名',
  archived: '移入回收站',
  restored: '恢复账号',
  issued: '发租',
  transferred: '换机',
  compensated: '故障补偿',
  expiry_changed: '改期',
  returned: '归还',
  terminated: '结束',
  expired: '到期',
  confirmed: '确认收款',
  created: '创建',
  cancelled: '取消',
  enabled: '启用',
  disabled: '停用',
  started: '开始',
  ended: '结束',
  launch: '开机',
  shutdown: '关机',
  restart: '重启',
  queued: '已排队',
  succeeded: '成功',
  failed: '失败',
  uncertain: '待核实',
  changed: '修改',
  reset: '重置',
  revoked: '撤销',
  added: '添加',
  cleaned: '清理回池',
  enrolled: '入池',
  auto_enrolled: '自动入池',
  provision: '模板交付',
  check_requested: '检查更新',
}
function actionName(code: string) {
  return code
    .split('.')
    .map((s, i) => (i === 0 ? groups[s] : actions[s]) || s)
    .join(' · ')
}
const { data, error, pending, refresh } = useData(
  (signal) =>
    api<{ items: Entry[]; total: number }>(
      '/admin/audit?page=' + page.value + '&size=' + size + '&' + query.value,
      'GET',
      undefined,
      signal,
    ),
  false,
)
watch(page, () => void refresh())
function apply() {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(filters.value)) {
    if (value.trim())
      params.set(key, key === 'from' || key === 'to' ? new Date(value).toISOString() : value.trim())
  }
  query.value = params.toString()
  expanded.value = false
  if (page.value === 1) void refresh()
  else page.value = 1
}
function clear() {
  filters.value = blank()
  apply()
}
</script>
<template>
  <Page
    :error="error"
    :ready="!!data"
    :pending="pending"
    subtitle="按本地时间查询。复制目标中的任务编号，可追踪请求和执行结果。"
    @refresh="refresh"
  >
    <article class="card">
      <button
        class="audit-toggle bordered"
        :aria-expanded="expanded"
        aria-controls="audit-filters"
        @click="expanded = !expanded"
      >
        {{ expanded ? '收起筛选' : '筛选日志' }}{{ query ? ' · 已筛选' : '' }}
      </button>
      <form id="audit-filters" class="actions filters" :class="{ expanded }" @submit.prevent="apply">
        <label>
          开始
          <input type="datetime-local" v-model="filters.from" />
        </label>
        <label>
          结束前
          <input type="datetime-local" v-model="filters.to" />
        </label>
        <input aria-label="操作者" placeholder="操作者" v-model="filters.actor" />
        <input aria-label="租户" placeholder="租户名或 ID" v-model="filters.tenant" />
        <input aria-label="主机" placeholder="设备名、别名或主机 ID" v-model="filters.host" />
        <input aria-label="实例" placeholder="实例编号、名称或 ID" v-model="filters.instance" />
        <input aria-label="目标" placeholder="任务或目标编号" v-model="filters.target" />
        <input
          aria-label="操作类型"
          placeholder="操作类型或代码"
          list="audit-actions"
          v-model="filters.action"
        />
        <datalist id="audit-actions">
          <option v-for="(name, code) in groups" :key="code" :value="code">{{ name }}</option>
        </datalist>
        <button class="primary" :disabled="pending">查询</button>
        <button class="bordered" type="button" @click="clear">清空</button>
      </form>
      <div class="scroll" v-if="data">
        <table class="records audit">
          <thead>
            <tr>
              <th>时间</th>
              <th>操作者</th>
              <th>操作</th>
              <th>关联账号 / 设备</th>
              <th>目标编号</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="e in data.items" :key="e.id">
              <td data-label="时间">{{ date(e.occurred) }}</td>
              <td data-label="操作者">{{ e.actor }}</td>
              <td data-label="操作">
                {{ actionName(e.action) }}
                <small>{{ e.action }}</small>
              </td>
              <td data-label="账号与设备">
                {{ e.accounts || '—' }}
                <small>{{ e.devices || e.hosts }}</small>
              </td>
              <td data-label="目标编号" class="target">{{ e.target }}</td>
            </tr>
          </tbody>
        </table>
        <p class="empty" v-if="!data.total">没有匹配的操作记录</p>
        <Pager v-model="page" :size="size" :total="data.total" />
      </div>
    </article>
  </Page>
</template>
<style scoped>
.audit-toggle {
  display: none;
}
@media (max-width: 850px) {
  .audit-toggle {
    display: flex;
    width: 100%;
    margin-bottom: 12px;
  }
  #audit-filters:not(.expanded) {
    display: none;
  }
  #audit-filters button {
    flex: 1;
  }
}
td.target {
  white-space: normal;
  overflow-wrap: anywhere;
  min-width: 14rem;
  max-width: 22rem;
}
</style>

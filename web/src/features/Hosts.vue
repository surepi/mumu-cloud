<script setup lang="ts">
import { ref, computed } from 'vue'
import {
  Server,
  Plus,
  Copy,
  ArrowUpCircle,
  Cpu,
  MemoryStick,
  HardDrive,
  Activity,
  CheckCircle,
  ShieldAlert,
  MonitorSmartphone,
} from 'lucide-vue-next'
import ElProgress from 'element-plus/es/components/progress/index.mjs'
import 'element-plus/es/components/progress/style/css'
import { api, useData, useAction, notify } from '../api'
import type { Host, Stock } from '../api/types'
import {
  date,
  stats,
  active,
  jobs,
  fault,
  faultKinds,
  templates,
  templateName,
  states,
} from '../shared/format'
import Page from '../shared/Page.vue'
import Modal from '../shared/Modal.vue'
import AgentOperations from './AgentOperations.vue'
import Provision from '../shared/Provision.vue'
const { data, error, pending, refresh } = useData(async (signal) => {
  const [hosts, pool] = await Promise.all([
    api<Host[]>('/admin/hosts', 'GET', undefined, signal),
    api<Stock[]>('/admin/rental-pool', 'GET', undefined, signal),
  ])
  return hosts.map((h) => {
    const list = pool.filter((x) => x.host_id === h.id)
    return {
      ...h,
      stock: stats(list, h),
      incidents: list
        .filter((d) => fault(d, h) || d.fault_at)
        .sort((a, b) => Number(!!fault(b, h)) - Number(!!fault(a, h))),
    }
  })
})
const clipboard = navigator.clipboard
const labels = ['可分配', '出租中', '待清理', '故障']
const summary = computed(() => labels.map((_, i) => data.value?.reduce((sum, h) => sum + h.stock[i], 0) ?? 0))
const updates: Record<string, string> = {
  current: '已是最新',
  ahead: '高于发布版',
  pending: '待更新',
  checking: '等待检查',
  updating: '更新中',
  failed: '更新失败',
  unknown: '版本未知',
}
const { busy, run } = useAction()
const operations = ref<Host>()
const adding = ref(false),
  name = ref(''),
  token = ref(''),
  provision = ref<Host>()
function create() {
  void run(async () => {
    const v = await api<{ token: string }>('/admin/hosts', 'POST', { name: name.value.trim() })
    token.value = v.token
    adding.value = false
    name.value = ''
    await refresh()
  })
}
function command(h: Host, path: string, label: string, body?: object, method = 'POST') {
  if (!confirm(h.name + ' · ' + label)) return
  void run(async () => {
    const value = await api<{ token?: string } | undefined>('/admin/hosts/' + h.id + '/' + path, method, body)
    if (value?.token) token.value = value.token
    await refresh()
  }, '操作已提交')
}
function metrics(h: Host) {
  const m = h.ops.metrics
  if (!m) return []
  return [
    { name: 'CPU', icon: Cpu, v: m.cpu_percent },
    {
      name: '内存',
      icon: MemoryStick,
      v: m.memory_total ? (100 * m.memory_used) / m.memory_total : undefined,
    },
    { name: '磁盘', icon: HardDrive, v: m.disk_total ? (100 * m.disk_used) / m.disk_total : undefined },
  ]
}
function created() {
  provision.value = undefined
  void refresh()
}
</script>
<template>
  <Page
    :pending="pending"
    :ready="!!data"
    :error="error"
    :subtitle="
      '共 ' +
      (data?.length ?? 0) +
      ' 台 Windows 主机，' +
      (data?.filter((h) => h.online).length ?? 0) +
      ' 台在线'
    "
    @refresh="refresh"
  >
    <template #actions>
      <button class="primary" @click="adding = true">
        <Plus />
        添加主机
      </button>
    </template>
    <div class="metrics">
      <div v-for="(name, i) in labels" :key="name" class="card stat">
        <span class="symbol">
          <component :is="[CheckCircle, MonitorSmartphone, Activity, ShieldAlert][i]" />
        </span>
        <div>
          <small>{{ name }}</small>
          <strong>{{ summary[i] }}</strong>
        </div>
      </div>
    </div>
    <p v-if="!data?.length" class="card empty">暂无主机，添加主机后可获取 Agent 接入令牌。</p>
    <article v-for="h in data" :key="h.id" class="card host">
      <div class="row">
        <div class="actions">
          <span class="symbol"><Server /></span>
          <div>
            <h2>{{ h.name }}</h2>
            <small v-if="h.alias && h.alias !== h.name">别名 {{ h.alias }}</small>
            <small>最近心跳 {{ date(h.last_seen) }}</small>
          </div>
        </div>
        <span :class="['tag', h.online && h.discovery_ok ? 'ok' : 'warn']">
          {{ !h.enabled ? '已撤销' : !h.online ? '离线' : h.discovery_ok ? '在线' : '扫描失败' }}
        </span>
      </div>
      <div class="hostgrid">
        <div>
          <h3>主机资源</h3>
          <p v-if="!h.ops.metrics">暂无资源数据</p>
          <div v-for="m in metrics(h)" :key="m.name" class="meter">
            <component :is="m.icon" />
            {{ m.name }}
            <ElProgress
              :percentage="Math.min(100, Math.round(m.v ?? 0))"
              :show-text="false"
              :color="(m.v ?? 0) > 89 ? '#e88b35' : '#4867ef'"
            />
            <strong>{{ m.v == null ? '—' : Math.round(m.v) + '%' }}</strong>
          </div>
        </div>
        <div>
          <h3>
            Agent 更新
            <span :class="['tag', h.update_state === 'current' ? 'ok' : 'warn']">
              {{ updates[h.update_state] }}
            </span>
          </h3>
          <p>当前 {{ h.version || '—' }} · 最新 {{ h.latest_version || '—' }}</p>
          <small>
            最近更新 {{ date(h.version_changed_at) }}
            <br />
            最近检查 {{ date(h.update_checked_at) }}
          </small>
          <p v-if="h.update_detail" class="error">{{ h.update_detail }}</p>
          <button
            class="link"
            v-if="h.enabled && h.manual_update"
            :disabled="
              busy || !h.online || !h.latest_version || ['checking', 'updating'].includes(h.update_state)
            "
            @click="command(h, 'check-update', '立即检查更新？有新版时将等待空闲再安装。')"
          >
            <ArrowUpCircle />
            立即检查更新
          </button>
          <small v-else-if="h.enabled">手动检查需要 Windows Agent 0.7.1 或更高版本</small>
        </div>
        <div>
          <h3>实例库存</h3>
          <div class="stock">
            <div v-for="(l, i) in labels" :key="l">
              <small>{{ l }}</small>
              <strong>{{ h.stock[i] }}</strong>
            </div>
          </div>
          <RouterLink :to="{ path: '/admin/instances', query: { host: h.id } }">查看实例 →</RouterLink>
        </div>
      </div>
      <p v-if="h.job_status" class="alert">
        最近任务 · {{ jobs[h.job_kind!] }} {{ jobs[h.job_status] }} {{ h.job_detail }}
      </p>
      <details class="section" :open="h.stock[3] > 0">
        <summary>故障与恢复记录 · 当前 {{ h.stock[3] }} 台异常</summary>
        <p v-if="!h.incidents.length">暂无故障记录</p>
        <p v-if="h.incidents.some((d) => d.fault_kind === 'adb_server' && fault(d, h))" class="alert">
          Windows 本机 ADB 服务异常，请检查 5037 端口和 Agent 日志。
        </p>
        <div v-if="h.incidents.length" class="scroll">
          <table>
            <thead>
              <tr>
                <th>实例</th>
                <th>状态</th>
                <th>最近错误</th>
                <th>最后出现</th>
                <th>恢复时间</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="d in h.incidents" :key="d.id">
                <td>#{{ d.vm_index }} {{ d.name }}</td>
                <td>
                  {{
                    fault(d, h) ||
                    (d.state === 'retired' ? '已退役' : d.recovered_at ? '已恢复' : states[d.device_state])
                  }}
                </td>
                <td class="wrap">{{ faultKinds[d.fault_kind] }} {{ d.last_fault }}</td>
                <td>{{ date(d.fault_at) }}</td>
                <td>{{ date(d.recovered_at) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </details>
      <details class="section">
        <summary>主机设置与运维</summary>
        <button class="bordered" @click="operations = h">Agent 日志与配置</button>
        <fieldset :disabled="busy">
          <div class="actions">
            <button
              v-if="h.ops.auto_discover || h.auto_pool"
              class="bordered"
              @click="
                command(
                  h,
                  'auto-pool',
                  h.auto_pool
                    ? '关闭自动入池？'
                    : '开启后新发现且 ADB 就绪的实例可直接出租，请确认数据已清理。',
                  { enabled: !h.auto_pool },
                  'PUT',
                )
              "
            >
              {{ h.auto_pool ? '关闭' : '开启' }}自动入池
            </button>
            <button
              v-if="h.online && templates(h).length"
              class="bordered"
              :disabled="active(h.job_status)"
              @click="provision = h"
            >
              模板创建
            </button>
            <button
              v-if="h.recycle_template"
              class="bordered"
              @click="command(h, 'recycle', '关闭自动回收？', { template: '' }, 'PUT')"
            >
              关闭回收 · {{ templateName(h.recycle_template) }}
            </button>
            <template v-else>
              <button
                v-for="t in templates(h).filter((t) => h.tested_templates?.includes(t))"
                :key="t"
                class="bordered"
                @click="
                  command(
                    h,
                    'recycle',
                    '确认模板干净并已通过测试？将自动替换此主机后续到期并成功停机的实例。',
                    { template: t },
                    'PUT',
                  )
                "
              >
                启用回收 · {{ templateName(t) }}
              </button>
              <small v-if="!templates(h).some((t) => h.tested_templates?.includes(t))">
                {{
                  h.ops.templates?.some((t) => t.startsWith('clone-0-')) && !h.template_ready
                    ? '等待 0 号租约结束并停机'
                    : templates(h).length
                      ? '需先在专用实例完成模板重建'
                      : '未登记回收模板'
                }}
              </small>
            </template>
          </div>
          <div class="actions">
            <button @click="command(h, 'rotate', '换发后原令牌立即失效，需重新配置 Agent。确认继续？')">
              {{ h.enabled ? '换发令牌' : '启用令牌' }}
            </button>
            <button
              class="danger"
              v-if="h.enabled"
              @click="command(h, 'token', '撤销令牌会中断主机连接。确认继续？', undefined, 'DELETE')"
            >
              撤销令牌
            </button>
            <button v-if="!h.online && h.wake" @click="command(h, 'wake', '发送网络唤醒请求？')">
              网络唤醒
            </button>
            <template v-if="h.online && h.ops.power">
              <button
                v-for="k in ['restart', 'shutdown']"
                :key="k"
                class="danger"
                :disabled="active(h.job_status)"
                @click="command(h, 'jobs', '确认整机' + jobs[k] + '？所有实例都会中断。', { kind: k })"
              >
                整机{{ jobs[k] }}
              </button>
            </template>
          </div>
        </fieldset>
      </details>
    </article>
  </Page>
  <Modal v-if="adding" title="添加 Windows 主机" :busy="busy" @close="adding = false">
    <form class="stack" @submit.prevent="create">
      <label>
        主机别名（选填）
        <input v-model="name" maxlength="120" placeholder="接入后优先显示 Windows 计算机名" />
      </label>
      <button class="primary" :disabled="busy">添加主机</button>
    </form>
  </Modal>
  <Modal v-if="token" title="主机接入令牌" @close="token = ''">
    <p>仅显示一次，请保存到对应主机的 agent.json。</p>
    <textarea readonly :value="token" />
    <button
      class="primary"
      @click="
        run(async () => {
          await clipboard.writeText(token)
          notify('已复制')
        })
      "
    >
      <Copy />
      复制
    </button>
  </Modal>
  <AgentOperations v-if="operations" :host="operations" @close="operations = undefined" />
  <Provision v-if="provision" :host="provision" @close="provision = undefined" @done="created()" />
</template>

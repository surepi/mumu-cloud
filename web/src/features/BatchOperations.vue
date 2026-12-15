<script setup lang="ts">
import { computed, ref, onBeforeUnmount } from 'vue'
import { api, HttpError, message } from '../api'
import type { Stock } from '../api/types'
import { date, jobs } from '../shared/format'
import Modal from '../shared/Modal.vue'
const props = defineProps<{ selection: Stock[] }>()
const emit = defineEmits(['close', 'refresh'])
const labels = {
  launch: '开机',
  shutdown: '关机',
  restart: '重启',
  enroll: '加入实例池',
  deadline: '修改到期时间',
}
type Action = keyof typeof labels
const action = ref<Action>('launch'),
  deadline = ref(''),
  busy = ref(false),
  started = ref(false),
  stop = ref(false)
type Result = { state: 'pending' | 'running' | 'done' | 'failed' | 'uncertain' | 'skipped'; text: string }
const results = ref<Record<string, Result>>({})
const selected = props.selection
const power = computed(() => !['deadline', 'enroll'].includes(action.value))
function skip(d: Stock) {
  if (d.reserved) return '保留模板'
  if (d.state === 'retired') return '已退役'
  if (action.value === 'deadline') return d.rental_id ? '' : '没有生效租约'
  if (d.maintenance_reason) return '维护中'
  if (action.value === 'enroll') return d.state === 'unlisted' ? '' : '已入池'
  if (!d.power_available) return '电源操作不可用或忙碌'
  if (action.value === 'launch') return d.device_state === 'stopped' ? '' : '非关机状态'
  return ['ready', 'unknown'].includes(d.device_state) ? '' : '设备未运行或正在启动'
}
const ready = computed(() =>
  selected.filter((d) => (started.value ? results.value[d.id]?.state === 'failed' : !skip(d))),
)
onBeforeUnmount(() => {
  stop.value = true
})
async function execute(d: Stock): Promise<Result> {
  if (action.value === 'enroll') await api('/admin/rental-pool/' + d.id + '/enroll', 'POST')
  else if (action.value === 'deadline')
    await api('/admin/rentals/' + d.rental_id + '/ends-at', 'PUT', {
      ends_at: new Date(deadline.value).toISOString(),
      expected_ends_at: d.ends_at,
    })
  else {
    const path = '/admin/instances/' + d.id + '/power'
    const task = await api<{ id: string }>(path, 'POST', {
      action: action.value,
      batch: { binding_identity: d.binding_identity, rental_id: d.rental_id || '' },
    })
    const expires = Date.now() + 135000
    while (!stop.value && Date.now() < expires) {
      await new Promise((resolve) => setTimeout(resolve, 2000))
      if (stop.value) break
      const r = await api<{ status: string; detail: string }>(path + '/' + task.id).catch(() => null)
      if (!r) return { state: 'uncertain', text: '任务已下发，未能读取回执，请核对' }
      if (r.status === 'queued' || r.status === 'running') {
        results.value[d.id] = { state: 'running', text: jobs[r.status] }
        continue
      }
      return {
        state: r.status === 'succeeded' ? 'done' : r.status === 'failed' ? 'failed' : 'uncertain',
        text: (jobs[r.status] || r.status) + ' ' + r.detail,
      }
    }
    return { state: 'uncertain', text: '已下发，请核对执行结果' }
  }
  return { state: 'done', text: '成功' }
}
async function submit() {
  const targets = ready.value
  if (busy.value || !targets.length) return
  if (action.value === 'deadline' && !(new Date(deadline.value).getTime() > Date.now())) {
    alert('到期时间必须在将来')
    return
  }
  const label = labels[action.value] + (action.value === 'deadline' ? '至 ' + date(deadline.value) : '')
  if (
    !confirm(
      '确认对 ' +
        targets.length +
        ' 台实例执行' +
        label +
        '？' +
        (action.value === 'enroll'
          ? '原观看授权将暂停，实例进入待清理。'
          : power.value
            ? '可能中断租户使用。'
            : ''),
    )
  )
    return
  busy.value = true
  stop.value = false
  started.value = true
  for (const d of targets) results.value[d.id] = { state: 'pending', text: '等待下发' }
  const groups = new Map<string, Stock[]>()
  for (const d of targets) {
    const list = groups.get(d.host_id) ?? []
    list.push(d)
    groups.set(d.host_id, list)
  }
  const queue = [...groups.values()]
  async function worker() {
    while (queue.length) {
      const group = queue.shift()!
      let uncertain = false
      for (const d of group) {
        if (stop.value || uncertain) {
          results.value[d.id] = { state: 'skipped', text: '未下发' }
          continue
        }
        results.value[d.id] = { state: 'running', text: '执行中' }
        try {
          results.value[d.id] = await execute(d)
        } catch (e) {
          results.value[d.id] = {
            state: e instanceof HttpError && e.status < 500 ? 'failed' : 'uncertain',
            text: message(e),
          }
        }
        if (results.value[d.id].state === 'uncertain') uncertain = true
      }
    }
  }
  try {
    await Promise.all(Array.from({ length: Math.min(4, queue.length) }, worker))
  } finally {
    busy.value = false
    emit('refresh')
  }
}
</script>
<template>
  <Modal title="批量操作" :busy="busy" @close="emit('close')">
    <form class="stack" @submit.prevent="submit">
      <label>
        操作
        <select v-model="action" :disabled="started">
          <option v-for="(label, k) in labels" :key="k" :value="k">{{ label }}</option>
        </select>
      </label>
      <label v-if="action === 'deadline'">
        统一到期时间
        <input type="datetime-local" required v-model="deadline" :disabled="started" />
      </label>
      <small>
        共 {{ selected.length }} 台 · 同一主机逐台执行。关闭页面会停止后续下发，已提交任务继续执行。
      </small>
      <div class="grant" v-for="d in selected" :key="d.id">
        <strong>{{ d.host_name }} / #{{ d.vm_index }} {{ d.name }}</strong>
        <small v-if="d.tenant">{{ d.tenant }} · {{ date(d.ends_at) }}</small>
        <span :class="['tag', results[d.id]?.state === 'done' ? 'ok' : 'warn']">
          {{ results[d.id]?.text || (skip(d) ? '跳过 · ' + skip(d) : '待确认') }}
        </span>
      </div>
      <button v-if="busy" type="button" class="danger" :disabled="stop" @click="stop = true">
        停止后续下发
      </button>
      <button v-else class="primary" :disabled="!ready.length">
        {{ started ? '仅重试失败项' : '确认执行' }}（{{ ready.length }}）
      </button>
    </form>
  </Modal>
</template>

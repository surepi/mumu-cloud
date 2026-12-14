<script setup lang="ts">
import { ref, computed } from 'vue'
import { api, useAction } from '../api'
import type { Stock } from '../api/types'
import { date } from '../shared/format'
import Modal from '../shared/Modal.vue'

const props = defineProps<{
  source: Stock
  pool: Stock[]
  action: 'transfer' | 'compensate' | 'maintenance'
}>()
const emit = defineEmits(['close', 'saved'])
const { busy, run } = useAction()
const titles = {
  transfer: '换机',
  compensate: '故障补偿',
  maintenance: props.source.maintenance_reason ? '解除维护' : '开始维护',
}
const target = ref(''),
  amount = ref(1),
  unit = ref(1),
  reason = ref('')
const candidates = computed(() => props.pool.filter((d) => d.state === 'available' && d.ready && !d.reserved))
const selected = computed(() => candidates.value.find((d) => d.id === target.value))
const title = (d: Stock) => d.host_name + ' / #' + d.vm_index + ' ' + d.name
const hours = computed(() => amount.value * unit.value)
const until = computed(() => new Date(props.source.ends_at || '').getTime() + hours.value * 3600000)
const requestId = crypto.randomUUID().replaceAll('-', '')
function submit() {
  const { source: d, action } = props
  let message = titles[action] + ' · ' + title(d)
  if (action === 'transfer') {
    if (!selected.value) return
    message += ' → ' + title(selected.value) + '。原机将立即撤权，数据不会迁移。'
  } else if (action === 'compensate') {
    if (!Number.isSafeInteger(hours.value) || hours.value <= 0) return
    message += ' · ' + hours.value + ' 小时'
  }
  if (!confirm(message + ' 确认继续？')) return
  void run(async () => {
    if (action === 'maintenance')
      await api('/admin/instances/' + d.id + '/maintenance', 'PUT', {
        enabled: !d.maintenance_reason,
        reason: reason.value.trim(),
      })
    else
      await api(
        '/admin/rentals/' + d.rental_id + '/' + action,
        'POST',
        action === 'transfer'
          ? { instance_id: target.value }
          : { hours: hours.value, reason: reason.value.trim(), request_id: requestId },
      )
    emit('saved')
  }, titles[action] + '已完成')
}
</script>
<template>
  <Modal :title="titles[action]" :busy="busy" @close="emit('close')">
    <form class="stack" @submit.prevent="submit">
      <strong>{{ title(source) }}</strong>
      <p v-if="source.rental_id">{{ source.tenant }} · 到期 {{ date(source.ends_at) }}</p>
      <template v-if="action === 'transfer'">
        <p>保留到期时间，不迁移应用和数据。旧机进入待清理，待确认续费单转到新机。</p>
        <label>
          目标实例
          <select v-model="target" required>
            <option value="">选择空闲实例</option>
            <option v-for="d in candidates" :value="d.id" :key="d.id">{{ title(d) }}</option>
          </select>
        </label>
        <small v-if="!candidates.length">暂无可用空闲实例</small>
      </template>
      <template v-else-if="action === 'compensate'">
        <label>
          补偿时长
          <input type="number" v-model.number="amount" required min="1" step="1" />
        </label>
        <label>
          单位
          <select v-model="unit">
            <option :value="1">小时</option>
            <option :value="24">天（24 小时）</option>
          </select>
        </label>
        <small>预计到期 {{ date(until / 1000) }} · 按提交时的最新期限顺延</small>
      </template>
      <p v-else-if="source.maintenance_reason">
        维护原因：{{ source.maintenance_reason }}。解除后保留现有租约，待清理实例需确认清理后才能出租。
      </p>
      <p v-else>
        维护期间暂停分配，已有租约和到期停机保持不变。空闲和未入池实例转为待清理，原观看授权将暂停。
      </p>
      <label v-if="action === 'compensate' || (action === 'maintenance' && !source.maintenance_reason)">
        原因
        <textarea v-model="reason" required maxlength="300"></textarea>
      </label>
      <button class="primary" :disabled="busy || (action === 'transfer' && !selected)">
        确认{{ titles[action] }}
      </button>
    </form>
  </Modal>
</template>

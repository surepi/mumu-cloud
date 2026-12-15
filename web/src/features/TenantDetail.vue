<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { api, useData } from '../api'
import type { Tenant, Order } from '../api/types'
import { date, money, states } from '../shared/format'
import Modal from '../shared/Modal.vue'
import Pager from '../shared/Pager.vue'

const props = defineProps<{ tenant: Tenant }>()
defineEmits(['close'])
interface Detail {
  enabled: boolean
  rentals: {
    id: string
    name: string
    vm_index: string
    host_name: string
    state: string
    ends_at: string
    remaining_seconds: number
    reserved: boolean
  }[]
  compensations?: {
    created_at: string
    actor: string
    reason: string
    hours: number
    previous_end: string
    new_end: string
    host_name: string
    vm_index: string
  }[]
  total: number
  orders: (Pick<
    Order,
    'id' | 'created_at' | 'confirmed_at' | 'cancelled_at' | 'receipt' | 'renew_id' | 'cents' | 'vm_index'
  > & {
    host_name: string | null
    name: string
    days: number
    granted_until: string | null
  })[]
}
const page = ref(1),
  renewals = ref(false),
  size = 10
const query = computed(
  () => '?size=' + size + '&page=' + page.value + (renewals.value ? '&history=renewals' : ''),
)
const { data, error, refresh } = useData(async (signal) => {
  const key = query.value
  const detail = await api<Detail>('/admin/tenants/' + props.tenant.id + key, 'GET', undefined, signal)
  return { ...detail, key }
})
watch(query, () => void refresh())
function remaining(seconds: number) {
  if (seconds < 60) return '不足 1 分钟'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor(seconds / 3600) % 24
  return days ? days + ' 天 ' + hours + ' 小时' : hours + ' 小时 ' + (Math.floor(seconds / 60) % 60) + ' 分钟'
}
function toggleHistory() {
  page.value = 1
  renewals.value = !renewals.value
}
</script>
<template>
  <Modal :title="'租户详情 · ' + tenant.username" @close="$emit('close')">
    <p v-if="error" role="alert" class="alert error">{{ error }}</p>
    <template v-if="data">
      <div class="grant" v-if="tenant.nickname || tenant.contact || tenant.note">
        <strong>客户资料 · 仅管理员可见</strong>
        <small v-if="tenant.nickname">昵称　{{ tenant.nickname }}</small>
        <small v-if="tenant.contact">联系方式　{{ tenant.contact }}</small>
        <small class="note" v-if="tenant.note">内部备注　{{ tenant.note }}</small>
      </div>
      <p v-if="tenant.deleted_at" class="alert">已于 {{ date(tenant.deleted_at) }} 移入回收站。</p>
      <p v-else-if="!data.enabled" class="alert">账号已停用，租约仍按原期限计算。</p>
      <h3>在租实例 · {{ data.rentals.length }}</h3>
      <p v-if="!data.rentals.length">暂无生效租约</p>
      <div class="grant" v-for="d in data.rentals" :key="d.id">
        <strong>{{ d.host_name }} / #{{ d.vm_index }} {{ d.name }}</strong>
        <small>
          {{ states[d.state] }} · 剩余 {{ remaining(d.remaining_seconds)
          }}{{ d.reserved ? ' · 到期转模板' : '' }}
        </small>
        <small>到期 {{ date(d.ends_at) }}</small>
      </div>
      <details v-if="data.compensations?.length">
        <summary>故障补偿（最近 20 条）</summary>
        <div v-for="c in data.compensations" :key="c.created_at" class="grant">
          <strong>{{ c.host_name }} / #{{ c.vm_index }} · 补偿 {{ c.hours }} 小时</strong>
          <small>{{ date(c.previous_end) }} → {{ date(c.new_end) }}</small>
          <small>{{ date(c.created_at) }} · {{ c.actor }} · {{ c.reason }}</small>
        </div>
      </details>
      <div class="row">
        <h3>{{ renewals ? '已续费记录' : '历史订单' }}</h3>
        <button class="link" @click="toggleHistory">
          {{ renewals ? '全部订单' : '只看已续费' }}
        </button>
      </div>
      <template v-if="data.key === query">
        <p v-if="!data.total">暂无记录</p>
        <div class="grant" v-for="o in data.orders" :key="o.id">
          <strong>
            {{ o.renew_id ? '续费' : '新购' }}{{ o.name }} · {{ o.days }} 天 · {{ money(o.cents) }}
          </strong>
          <span class="tag">{{ o.confirmed_at ? '已开通' : o.cancelled_at ? '已取消' : '待确认' }}</span>
          <small v-if="o.vm_index != null">{{ o.host_name }} / #{{ o.vm_index }}</small>
          <small>下单 {{ date(o.created_at) }} · {{ o.id }}</small>
          <small v-if="o.confirmed_at">确认 {{ date(o.confirmed_at) }} · 流水 {{ o.receipt }}</small>
          <small v-if="o.granted_until">本次开通至 {{ date(o.granted_until) }}</small>
        </div>
        <Pager v-model="page" :total="data.total" :size="size" />
      </template>
      <p v-else-if="!error">正在加载…</p>
    </template>
    <p v-else-if="!error">正在加载…</p>
  </Modal>
</template>

<style scoped>
.grant {
  overflow-wrap: anywhere;
}
.note {
  white-space: pre-wrap;
}
</style>

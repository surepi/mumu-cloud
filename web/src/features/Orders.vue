<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { CreditCard, Plus } from 'lucide-vue-next'
import { api, useAuth, useAction, useData, notify } from '../api'
import type { Shop, Rental, Order, Plan, Stock } from '../api/types'
import Page from '../shared/Page.vue'
import Modal from '../shared/Modal.vue'
import { money, date } from '../shared/format'
const admin = useAuth().user?.role === 'admin',
  route = useRoute()
const { busy, run } = useAction()
const { data, error, pending, refresh } = useData(async (signal) => {
  const [shop, rentals, stock] = await Promise.all([
    api<Shop>('/shop', 'GET', undefined, signal),
    admin ? [] : api<Rental[]>('/rentals', 'GET', undefined, signal),
    admin && order.value && !order.value.renew_id
      ? api<Stock[]>('/admin/rental-pool', 'GET', undefined, signal)
      : [],
  ])
  return {
    ...shop,
    stock: stock.filter((d) => d.state === 'available' && d.ready && !d.reserved),
    rentals: rentals.filter((r) => !r.reserved),
  }
})
const plan = computed(() => data.value?.plans.find((p) => p.enabled))
const renew = ref(String(route.query.renew || '')),
  price = ref<number>(),
  instructions = ref(''),
  publishing = ref(false),
  device = ref('auto'),
  order = ref<Order>(),
  receipt = ref('')
const requests = new Map<string, string>()
const valid = computed(() => !renew.value || data.value?.rentals.some((r) => r.id === renew.value))
function place(p: Plan) {
  if (!valid.value) return
  const target = renew.value
  const label = target
    ? '续费 ' + data.value?.rentals.find((r) => r.id === target)?.instance_name
    : '新购一台云手机'
  if (!confirm('确认' + label + ' 30 天，金额 ' + money(p.cents) + '？')) return
  const key = p.id + '/' + target
  if (!requests.has(key)) requests.set(key, crypto.randomUUID().replaceAll('-', ''))
  void run(async () => {
    await api('/orders', 'POST', { plan_id: p.id, renew_id: target, request_id: requests.get(key) })
    requests.delete(key)
    await refresh()
  }, '已提交订单，请按付款说明操作')
}
function publish() {
  const cents = Math.round((price.value || 0) * 100)
  if (!confirm('发布 30 天月卡 ' + money(cents) + '？现有月卡将下架。')) return
  void run(async () => {
    await api('/admin/plans', 'POST', { cents, instructions: instructions.value })
    publishing.value = false
    price.value = undefined
    instructions.value = ''
    await refresh()
  }, '月卡已发布')
}
function toggle(p: Plan) {
  if (!confirm(p.enabled ? '确认下架当前月卡？' : '确认重新上架此月卡并下架其他月卡？')) return
  void run(async () => {
    await api('/admin/plans/' + p.id, 'PUT', { enabled: !p.enabled })
    await refresh()
  })
}
function cancel(o: Order) {
  if (!confirm('确认订单 ' + o.id + ' 尚未付款并取消？')) return
  void run(async () => {
    await api('/orders/' + o.id + '/cancel', 'POST')
    await refresh()
  }, '订单已取消')
}
function collect() {
  if (
    !order.value ||
    !receipt.value.trim() ||
    !confirm('已核实到账 ' + money(order.value.cents) + '，确认开通？')
  )
    return
  void run(async () => {
    await api('/admin/orders/' + order.value!.id + '/confirm', 'POST', {
      receipt: receipt.value.trim(),
      instance_id: order.value!.renew_id ? undefined : device.value,
    })
    order.value = undefined
    receipt.value = ''
    await refresh()
  }, '已确认到账并开通')
}
watch(data, (shop) => {
  if (order.value && shop?.orders.find((o) => o.id === order.value?.id)?.confirmed_at) {
    order.value = undefined
    receipt.value = ''
  }
})
function showReceipt(value?: Order) {
  device.value = 'auto'
  order.value = value
  if (value && !value.renew_id) void refresh()
  receipt.value = ''
}
</script>
<template>
  <Page
    :pending="pending"
    :ready="!!data"
    :error="error"
    :subtitle="admin ? '管理月卡价格、付款说明与到账确认。' : '按月购买或续费，管理员确认到账后自动开通。'"
    @refresh="refresh"
  >
    <template #actions>
      <button v-if="admin" class="primary" @click="publishing = true">
        <Plus />
        发布月卡
      </button>
    </template>
    <template v-if="data">
      <div v-if="admin" class="card">
        <h2>月卡方案</h2>
        <div class="row grant" v-for="p in data.plans" :key="p.id">
          <div>
            <strong>{{ money(p.cents) }} / 30 天</strong>
            <span :class="['tag', p.enabled ? 'ok' : '']">{{ p.enabled ? '在售' : '已下架' }}</span>
            <p>{{ p.instructions }}</p>
          </div>
          <button class="bordered" :disabled="busy" @click="toggle(p)">
            {{ p.enabled ? '下架' : '重新上架' }}
          </button>
        </div>
        <p v-if="!data.plans.length" class="empty">尚未发布月卡</p>
      </div>
      <div v-else-if="plan" class="card offer flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2>
            <CreditCard />
            云手机月卡
          </h2>
          <strong>{{ money(plan.cents) }}</strong>
          / 30 天
          <p>新购不预留库存。续费从原到期时间顺延。</p>
        </div>
        <form class="stack" @submit.prevent="place(plan)">
          <select v-model="renew" aria-label="购买或续费">
            <option value="">新购一台云手机</option>
            <option v-for="r in data.rentals" :key="r.id" :value="r.id">
              续费 #{{ r.vm_index }} {{ r.instance_name }} · {{ date(r.ends_at) }}
            </option>
          </select>
          <small v-if="!valid">原租约无法续费，请重新选择</small>
          <button class="primary" :disabled="busy || !valid">提交订单</button>
        </form>
      </div>
      <p v-else class="card empty">月卡暂未上架</p>
      <div class="card">
        <h2>{{ admin ? '收款记录' : '我的订单' }}</h2>
        <p class="empty" v-if="!data.orders.length">暂无订单</p>
        <article v-for="o in data.orders" :key="o.id" class="orderRow">
          <div>
            <strong>
              {{ admin ? o.username + ' · ' : '' }}{{ o.renew_id ? '续费' : '新购' }}月卡
              {{ o.vm_index != null ? '#' + o.vm_index : '' }} · {{ money(o.cents) }}
            </strong>
            <small>{{ date(o.created_at) }} · 订单号 {{ o.id }}</small>
            <p v-if="admin && o.receipt">流水号 {{ o.receipt }}</p>
            <p v-if="o.confirmed_at && o.ends_at">到期时间 {{ date(o.ends_at) }}</p>
            <p v-if="!admin && !o.confirmed_at && !o.cancelled_at">
              {{ o.instructions }} · 付款请备注订单号，等待管理员核实。
            </p>
          </div>
          <div class="actions">
            <span :class="['tag', o.confirmed_at ? 'ok' : o.cancelled_at ? '' : 'warn']">
              {{ o.confirmed_at ? '已开通' : o.cancelled_at ? '已取消' : '待确认收款' }}
            </span>
            <template v-if="!o.cancelled_at && !o.confirmed_at">
              <button class="primary" v-if="admin" @click="showReceipt(o)">确认到账</button>
              <button :disabled="busy" @click="cancel(o)">取消订单</button>
            </template>
          </div>
        </article>
      </div>
    </template>
  </Page>
  <Modal v-if="publishing" :busy="busy" title="发布月卡" @close="publishing = false">
    <form class="stack" @submit.prevent="publish">
      <label>
        30 天价格（元）
        <input type="number" step=".01" required min=".01" max="1000000" v-model="price" />
      </label>
      <label>
        付款说明
        <textarea v-model="instructions" required maxlength="500" />
      </label>
      <button class="primary" :disabled="busy">确认发布</button>
    </form>
  </Modal>
  <Modal v-if="order" :busy="busy" title="确认到账" @close="showReceipt()">
    <form class="stack" @submit.prevent="collect">
      <p>
        {{ order.username }} · {{ money(order.cents) }}
        <br />
        {{ order.id }}
      </p>
      <label v-if="!order.renew_id">
        绑定空闲实例
        <select v-model="device" required>
          <option value="auto">从现有库存自动分配</option>
          <option v-for="d in data?.stock" :key="d.id" :value="d.id">
            {{ d.host_name }} / #{{ d.vm_index }} {{ d.name }}
          </option>
        </select>
        <small v-if="!pending && !data?.stock.length">暂无可用库存，请补充后再确认。</small>
      </label>
      <label>
        唯一交易流水号
        <input v-model="receipt" required maxlength="128" autocomplete="off" />
      </label>
      <button class="primary" :disabled="busy || (!order.renew_id && !data?.stock.length)">确认开通</button>
    </form>
  </Modal>
</template>

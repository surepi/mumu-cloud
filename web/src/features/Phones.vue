<script setup lang="ts">
import { ref, watch, computed, nextTick } from 'vue'
import { useRoute } from 'vue-router'
import { Play, Power, RotateCw, X } from 'lucide-vue-next'
import { api, HttpError, notify, useData, useAuth, useAction } from '../api'
import type { Listing, Rental, Device } from '../api/types'
import { states, jobs, active, date, phoneTitle } from '../shared/format'
import PhoneSummary from './PhoneSummary.vue'
import Page from '../shared/Page.vue'
import Pager from '../shared/Pager.vue'
import Preview from './preview/Preview.vue'
const role = useAuth().user!.role,
  tenant = role === 'tenant'
const page = ref(1),
  host = ref(tenant ? '' : String(useRoute().query.host || '')),
  state = ref(''),
  size = 24
const phoneStates = { ...states, ready: '运行中' }
const watching = ref<Device[]>([])
const previews = ref<HTMLElement>()
const { busy, run } = useAction()
const { data, error, pending, refresh } = useData(async (signal) => {
  const params = new URLSearchParams({
    page: String(page.value),
    size: String(size),
    host: host.value,
    state: state.value,
  })
  const [listing, rentals] = await Promise.all([
    api<Listing>('/instances?' + params, 'GET', undefined, signal),
    tenant ? api<Rental[]>('/rentals', 'GET', undefined, signal) : Promise.resolve([]),
  ])
  // An open preview may belong to a filtered-out row or another page.
  const visible = new Map(listing.items.map((d) => [d.id, d]))
  const hidden = tenant
    ? watching.value.filter((d) => !visible.has(d.id) && rentals.some((r) => r.instance_id === d.id))
    : []
  await Promise.all(
    hidden.map(async (d) => {
      try {
        visible.set(d.id, await api<Device>('/instances/' + d.id, 'GET', undefined, signal))
      } catch (e) {
        if (!(e instanceof HttpError && e.status === 404)) throw e
      }
    }),
  )
  return { ...listing, rentals, visible, hidden: new Set(hidden.map((d) => d.id)) }
})
const reminders = computed(() => data.value?.rentals.filter((r) => r.reminder_days) ?? [])
const leases = computed(() => new Map(data.value?.rentals.map((r) => [r.instance_id, r])))
watch([host, state], () => {
  if (page.value !== 1) page.value = 1
  else void refresh()
})
watch(page, () => void refresh())
watch(data, (value, previous) => {
  if (!value) return
  // Initial loads and repeated polls also carry the last successful task.
  const completed = value.items.filter((d) => {
    const last = previous?.visible.get(d.id)
    return (
      d.power_status === 'succeeded' && active(last?.power_status) && last?.power_action === d.power_action
    )
  })
  if (completed.length)
    notify(
      completed
        .map((d) => d.host_name + ' / #' + d.vm_index + ' ' + jobs[d.power_action!] + '成功')
        .join('、'),
    )
  page.value = Math.min(page.value, Math.max(1, Math.ceil(value.total / size)))
  watching.value = watching.value
    .filter(
      (d) => !tenant || (leases.value.has(d.id) && (!value.hidden.has(d.id) || value.visible.has(d.id))),
    )
    .map((d) => value.visible.get(d.id) ?? d)
})
function close(id: string) {
  watching.value = watching.value.filter((x) => x.id !== id)
}
function toggle(d: Device) {
  if (watching.value.some((x) => x.id === d.id)) return close(d.id)
  watching.value.unshift(d)
  void nextTick(() => previews.value?.scrollIntoView({ block: 'start' }))
}
function power(d: Device, action: string) {
  if (role !== 'admin' || !d.power_control) return
  if (!confirm('确认' + jobs[action] + ' ' + d.host_name + ' / ' + phoneTitle(d.vm_index, d.name) + '？'))
    return
  void run(async () => {
    await api('/admin/instances/' + d.id + '/power', 'POST', { action })
    notify('已提交电源任务')
    await refresh()
  })
}
function giveBack(d: Device) {
  const r = leases.value.get(d.id)
  if (
    !r ||
    r.reserved ||
    !confirm('归还 ' + phoneTitle(d.vm_index, d.name) + ' 后将立即失去访问权。确认归还？')
  )
    return
  void run(async () => {
    await api('/rentals/' + r.id + '/return', 'POST')
    close(d.id)
    await refresh()
  }, '已归还')
}
</script>
<template>
  <Page
    :error="error"
    :pending="pending"
    :ready="!!data"
    :subtitle="
      tenant ? '查看租期和实时画面，操控权限由管理员开通。' : '按主机和运行状态筛选实例，支持同时预览。'
    "
    @refresh="refresh"
  >
    <template #actions><RouterLink v-if="tenant" to="/orders" class="primary">购买月卡</RouterLink></template>
    <template v-if="data">
      <div v-if="tenant && reminders.length" class="card" aria-live="polite">
        <h2>即将到期</h2>
        <div class="row grant" v-for="r in reminders" :key="r.id">
          <div>
            <strong>{{ phoneTitle(r.vm_index, r.instance_name) }}</strong>
            <small>{{ r.reminder_days === 1 ? '24' : '72' }} 小时内到期 · {{ date(r.ends_at) }}</small>
          </div>
          <span v-if="r.reserved">到期转模板，不可续费</span>
          <RouterLink v-else :to="{ path: '/orders', query: { renew: r.id } }">续费月卡</RouterLink>
        </div>
      </div>
      <section v-if="watching.length" ref="previews" class="preview-section">
        <div class="row">
          <h2>正在预览 · {{ watching.length }}</h2>
          <button @click="watching = []">
            <X />
            关闭全部
          </button>
        </div>
        <div class="previews">
          <Preview v-for="d in watching" :key="d.id" :device="d" @close="close(d.id)" />
        </div>
      </section>
      <div class="row filters">
        <div class="actions">
          <select v-if="!tenant" aria-label="主机" v-model="host">
            <option value="">全部主机</option>
            <option v-for="h in data.hosts" :key="h.id" :value="h.id">{{ h.name }}</option>
          </select>
          <select aria-label="实例状态" v-model="state">
            <option value="">全部状态</option>
            <option v-for="(name, k) in phoneStates" :key="k" :value="k">{{ name }}</option>
          </select>
        </div>
        <span>共 {{ data.total }} 台</span>
      </div>
      <div class="phones grid gap-4">
        <article v-for="d in data.items" :key="d.id" class="card phone">
          <PhoneSummary :device="d" :lease="leases.get(d.id)" :role="role" />
          <details v-if="!tenant">
            <summary>设备详情</summary>
            <small>模拟器名称 {{ d.name }}</small>
            <small>
              主机在线 {{ date(d.host_seen) }}
              <br />
              实例上报 {{ date(d.instance_seen) }}
              <br />
              画面更新 {{ date(d.frame_at) }} ·
              {{
                d.capture_state === 'error'
                  ? '采集失败'
                  : d.capture_state === 'capturing'
                    ? '采集中'
                    : d.capture_state === 'waiting'
                      ? '等待采集'
                      : '空闲'
              }}
            </small>
            <small v-if="d.power_status === 'succeeded'">
              最近任务 {{ jobs[d.power_action!] }}成功 · {{ d.power_detail }}
            </small>
          </details>
          <small v-if="d.power_status && d.power_status !== 'succeeded'" role="status">
            {{ jobs[d.power_action!] }} · {{ jobs[d.power_status] }} {{ d.power_detail }}
          </small>
          <div class="actions">
            <button class="primary" @click="toggle(d)">
              <Play />
              {{
                watching.some((x) => x.id === d.id)
                  ? '关闭预览'
                  : tenant
                    ? d.input_control
                      ? '操控云手机'
                      : '观看云手机'
                    : '实时预览'
              }}
            </button>
            <template v-if="role === 'admin' && d.power_control">
              <button
                v-for="a in d.state === 'stopped' ? ['launch'] : ['restart', 'shutdown']"
                :key="a"
                :title="jobs[a]"
                :aria-label="jobs[a]"
                class="bordered"
                :disabled="busy || active(d.power_status)"
                @click="power(d, a)"
              >
                <RotateCw v-if="a === 'restart'" />
                <Power v-else />
              </button>
            </template>
          </div>
          <div class="row" v-if="leases.has(d.id) && !leases.get(d.id)?.reserved">
            <RouterLink :to="{ path: '/orders', query: { renew: leases.get(d.id)?.id } }">
              续费月卡
            </RouterLink>
            <details>
              <summary>更多</summary>
              <button class="danger" :disabled="busy" @click="giveBack(d)">归还实例</button>
            </details>
          </div>
        </article>
      </div>
      <p v-if="!data.items.length" class="empty card">
        {{
          host || state
            ? '没有匹配的实例'
            : tenant
              ? '暂无生效租约，可前往月卡与订单购买。'
              : '暂无可查看的实例'
        }}
      </p>
      <Pager v-model="page" :total="data.total" :size="size" />
    </template>
  </Page>
</template>

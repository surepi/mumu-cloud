<script setup lang="ts">
import { ref } from 'vue'
import { api, useAuth, useAction, useData, notify } from '../api'
import type { User } from '../api/types'
import { date } from '../shared/format'
import Modal from '../shared/Modal.vue'

const props = defineProps<{ account?: User }>()
const emit = defineEmits(['close'])
interface Login {
  id: string
  device: string
  current: boolean
  created_at: string | null
  expires: string
}
const auth = useAuth()
const root = props.account ? '/admin/users/' + props.account.id : '/account'
const { data, error, refresh } = useData((signal) =>
  api<Login[]>(root + '/sessions', 'GET', undefined, signal),
)
const { busy, run } = useAction()
const old = ref(''),
  password = ref(''),
  repeat = ref('')
function change() {
  if (password.value !== repeat.value) {
    notify('两次输入的密码不一致', true)
    return
  }
  if (!confirm('确认更改密码？该账号的所有设备将立即退出，正在进行的预览也会关闭。')) return
  void run(
    async () => {
      await api(root + '/password', 'PUT', {
        current_password: props.account ? undefined : old.value,
        new_password: password.value,
      })
      old.value = password.value = repeat.value = ''
      emit('close')
      if (!props.account) auth.user = null
    },
    props.account ? '密码已重置' : '密码已修改，请重新登录',
  )
}
function revoke(session?: Login) {
  const label = session ? session.device : props.account ? '全部设备' : '其他设备'
  if (!confirm('确认下线' + label + '？对应的实时预览会立即关闭。')) return
  void run(async () => {
    await api(root + '/sessions/' + (session?.id ?? (props.account ? 'all' : 'others')), 'DELETE')
    await refresh()
  }, '已下线')
}
</script>
<template>
  <Modal
    :title="'账号安全 · ' + (account?.username ?? auth.user?.username)"
    :busy="busy"
    @close="emit('close')"
  >
    <h3>登录设备</h3>
    <p v-if="error" class="alert error" role="alert">{{ error }}</p>
    <p v-if="data && !data.length">当前没有登录设备</p>
    <div v-for="s in data" :key="s.id" class="row grant">
      <div>
        <strong>{{ s.device }}</strong>
        <small>登录 {{ date(s.created_at) }} · 失效 {{ date(s.expires) }}</small>
      </div>
      <span class="tag ok" v-if="s.current">当前设备</span>
      <button v-else class="danger" :disabled="busy" @click="revoke(s)">下线</button>
    </div>
    <button v-if="data?.some((s) => !s.current)" class="bordered" :disabled="busy" @click="revoke()">
      {{ account ? '全部下线' : '退出其他设备' }}
    </button>
    <h3>{{ account ? '重置密码' : '修改密码' }}</h3>
    <form class="stack" @submit.prevent="change">
      <label v-if="!account">
        当前密码
        <input type="password" v-model="old" autocomplete="current-password" required maxlength="256" />
      </label>
      <label>
        新密码
        <input
          type="password"
          v-model="password"
          autocomplete="new-password"
          required
          minlength="12"
          maxlength="256"
          placeholder="至少 12 个字符"
        />
      </label>
      <label>
        再次输入新密码
        <input
          type="password"
          v-model="repeat"
          autocomplete="new-password"
          required
          minlength="12"
          maxlength="256"
        />
      </label>
      <button class="primary" :disabled="busy">
        {{ account ? '重置密码并下线' : '修改密码并重新登录' }}
      </button>
    </form>
  </Modal>
</template>

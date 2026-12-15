<script setup lang="ts">
import { ref } from 'vue'
import { Copy, RefreshCw } from 'lucide-vue-next'
import { api, useAction, notify } from '../api'
import type { Tenant } from '../api/types'
import Modal from '../shared/Modal.vue'
const props = defineProps<{ tenant?: Tenant }>()
const emit = defineEmits(['close', 'saved'])
const original = props.tenant
const username = ref(original?.username ?? ''),
  nickname = ref(original?.nickname ?? ''),
  contact = ref(original?.contact ?? ''),
  note = ref(original?.note ?? '')
const password = ref(''),
  created = ref(false),
  copyState = ref('')
const { busy, run } = useAction()
function generate() {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789-_'
  const limit = 256 - (256 % chars.length)
  let value = ''
  while (value.length < 20) {
    for (const n of crypto.getRandomValues(new Uint8Array(32))) {
      if (n < limit) value += chars[n % chars.length]
      if (value.length === 20) break
    }
  }
  password.value = value
}
if (!original) generate()
function save() {
  if (
    original &&
    original.username !== username.value &&
    !confirm(
      '将登录名从 ' +
        original.username +
        ' 改为 ' +
        username.value +
        '？当前会话和预览将结束，密码、订单和租约保持不变。',
    )
  )
    return
  void run(async () => {
    const profile = {
      username: username.value,
      nickname: nickname.value,
      contact: contact.value,
      note: note.value,
    }
    if (original) {
      await api('/admin/tenants/' + original.id, 'PUT', {
        ...profile,
        profile_version: original.profile_version,
      })
      emit('saved', username.value)
      emit('close')
      notify('租户资料已保存')
    } else {
      await api('/admin/users', 'POST', { ...profile, password: password.value })
      created.value = true
      emit('saved', username.value)
    }
  })
}
const url = location.origin + '/#/login'
async function copy() {
  try {
    await navigator.clipboard.writeText(
      [url, '用户名 ' + username.value, '初始密码 ' + password.value].join('\n'),
    )
    copyState.value = '已复制登录信息'
  } catch {
    copyState.value = '浏览器未允许复制，请手动复制上方信息。'
  }
}
</script>
<template>
  <Modal
    :title="created ? '租户已创建' : original ? '编辑租户' : '新建租户'"
    :busy="busy"
    @close="emit('close')"
  >
    <div v-if="created" class="stack">
      <p>请通过安全渠道交付登录信息，关闭后无法再次查看初始密码。</p>
      <div class="credentials">
        <small>登录地址</small>
        <p>{{ url }}</p>
        <small>用户名</small>
        <strong>{{ username }}</strong>
        <small>初始密码</small>
        <code>{{ password }}</code>
      </div>
      <small role="status" v-if="copyState">{{ copyState }}</small>
      <div class="actions">
        <button class="primary" @click="copy">
          <Copy />
          复制登录信息
        </button>
        <button class="bordered" @click="emit('close')">完成</button>
      </div>
    </div>
    <form v-else class="stack" @submit.prevent="save">
      <fieldset class="stack" :disabled="busy">
        <label>
          用户名
          <input
            v-model.trim="username"
            required
            pattern="[a-zA-Z0-9._\-]+"
            maxlength="80"
            autocomplete="off"
            placeholder="英文字母、数字、点、下划线或短横线"
          />
        </label>
        <div v-if="!original">
          <label>
            初始密码
            <input
              type="password"
              v-model="password"
              required
              minlength="12"
              maxlength="256"
              autocomplete="new-password"
            />
          </label>
          <div class="row">
            <small>默认随机生成，可自行修改</small>
            <button type="button" class="link" @click="generate">
              <RefreshCw />
              重新生成
            </button>
          </div>
        </div>
        <small v-if="original && username !== original.username">
          修改登录名将下线现有会话，母机租约名称随下次同步更新。
        </small>
        <div class="private">
          <h3>客户资料</h3>
          <small>仅管理员可见，以下均为选填</small>
        </div>
        <label>
          客户昵称
          <input v-model.trim="nickname" maxlength="80" placeholder="支持中文" />
        </label>
        <label>
          联系方式
          <input v-model.trim="contact" maxlength="160" autocomplete="off" placeholder="手机号、微信或邮箱" />
        </label>
        <label>
          内部备注
          <textarea v-model="note" maxlength="500" rows="3" placeholder="可记录交付要求，请勿填写密码" />
        </label>
        <button class="primary" :disabled="busy">{{ original ? '保存修改' : '确认创建' }}</button>
      </fieldset>
    </form>
  </Modal>
</template>
<style scoped>
.private {
  border-top: 1px solid var(--line);
  padding-top: 14px;
}
.private h3 {
  margin: 0;
}
.credentials {
  background: #f5f7fc;
  border-radius: 12px;
  padding: 16px;
  overflow-wrap: anywhere;
  user-select: text;
}
.credentials small:not(:first-child) {
  margin-top: 12px;
}
.credentials code {
  white-space: pre-wrap;
}
</style>

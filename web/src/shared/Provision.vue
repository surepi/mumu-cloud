<script setup lang="ts">
import { ref } from 'vue'
import { api, useAction } from '../api'
import type { Host, Stock } from '../api/types'
import { templates, templateName } from './format'
import Modal from './Modal.vue'
const props = defineProps<{ host: Host; device?: Stock }>()
const emit = defineEmits(['close', 'done'])
const template = ref(''),
  { busy, run } = useAction()
function submit() {
  if (
    !confirm(
      '确认使用已清理的 ' +
        templateName(template.value) +
        (props.device ? ' 重建 #' + props.device.vm_index + '？旧实例将停机退役。' : ' 创建新实例？'),
    )
  )
    return
  void run(async () => {
    await api('/admin/hosts/' + props.host.id + '/jobs', 'POST', {
      kind: 'provision',
      template: template.value,
      replace_instance_id: props.device?.id || '',
    })
    emit('done')
  }, '模板任务已提交')
}
</script>
<template>
  <Modal :title="device ? '模板重建' : '从模板创建实例'" :busy="busy" @close="emit('close')">
    <form class="stack" @submit.prevent="submit">
      <p>{{ host.name }} {{ device ? ' / #' + device.vm_index + ' ' + device.name : '' }}</p>
      <label>
        干净模板
        <select v-model="template" required>
          <option value="">请选择模板</option>
          <option v-for="t in templates(host)" :key="t" :value="t">{{ templateName(t) }}</option>
        </select>
      </label>
      <button class="primary" :disabled="busy">提交任务</button>
    </form>
  </Modal>
</template>

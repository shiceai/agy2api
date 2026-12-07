<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api, errorMessage, type Account, type WarmupResponse } from '@/api/client'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import BaseDialog from '@/components/BaseDialog.vue'
import UnitInput from '@/components/settings/UnitInput.vue'
import { fromWarmupForm, toWarmupForm, warmupAccount, warmupProblem, type WarmupForm } from '@/lib/warmup'

// 开始（或重新开始）一个账号的养号：从现在起计时，参数预填默认参数（设置 → 养号），可以只改这个账号的。
const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ account: Account }>()
const emit = defineEmits<{ changed: [account: Account] }>()

const form = ref<WarmupForm | null>(null)
const error = ref('')
const saving = ref(false)
const restart = computed(() => !!props.account.warmup)
const problem = computed(() => (form.value ? warmupProblem(form.value) : ''))

watch(open, async (o) => {
  if (!o) return
  form.value = null
  error.value = ''
  try {
    form.value = toWarmupForm((await api.get<WarmupResponse>('/api/admin/settings/warmup')).settings)
  } catch (e) {
    error.value = errorMessage(e)
  }
})

async function submit() {
  if (!form.value || problem.value) return
  saving.value = true
  error.value = ''
  try {
    const account = await warmupAccount(props.account.id, 'start', fromWarmupForm(form.value))
    open.value = false
    emit('changed', account)
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseDialog
    v-model:open="open"
    :title="restart ? '重新开始养号' : '开始养号'"
    :description="restart ? '从现在起重新计时，原来的进度作废' : '从现在起计时，参数只用于这个账号'"
  >
    <form v-if="form" id="warmup-start" class="grid grid-cols-[auto_1fr] items-center gap-x-4 gap-y-3" novalidate @submit.prevent="submit">
      <Label for="ws-days">观察天数</Label>
      <UnitInput id="ws-days" v-model="form.days" unit="天" :min="0.01" :max="365" :step="0.01" />
      <Label for="ws-initial-conc">初始并发</Label>
      <UnitInput id="ws-initial-conc" v-model="form.initialConc" unit="个" :min="1" :max="64" />
      <Label for="ws-target-conc">目标并发</Label>
      <div class="flex items-center gap-2">
        <UnitInput id="ws-target-conc" v-model="form.targetConc" unit="个" :min="0" :max="64" />
        <span class="text-xs text-muted-foreground">0 跟随账号上限</span>
      </div>
      <Label for="ws-initial-sec">初始请求间隔</Label>
      <UnitInput id="ws-initial-sec" v-model="form.initialSec" unit="秒" :min="0" :max="600" :step="0.001" />
      <Label for="ws-target-sec">目标请求间隔</Label>
      <UnitInput id="ws-target-sec" v-model="form.targetSec" unit="秒" :min="0" :max="600" :step="0.001" />
    </form>
    <p v-if="problem || error" class="mt-3 text-sm text-destructive">{{ problem || error }}</p>
    <template #footer>
      <Button variant="outline" @click="open = false">取消</Button>
      <Button type="submit" form="warmup-start" :disabled="!form || !!problem || saving">{{ restart ? '重新开始' : '开始养号' }}</Button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Account, WarmupState } from '@/api/client'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { fmtRemaining, fmtShortTime } from '@/lib/utils'
import { fmtInterval, warmupAccount, type WarmupAction } from '@/lib/warmup'
import { toastError } from '@/lib/toast'
import DotBadge from './DotBadge.vue'

// 养号中：蓝点标签"养号 N%"，点开看进度、预计完成、此刻和目标的并发上限、请求间隔，底部可以提前完成或取消
// （点击而不是悬停，手机上也能看）。已完成、已取消的不显示。进度向下取整，没养完不会显示 100%。
const props = defineProps<{ state: WarmupState; accountId: number }>()
const emit = defineEmits<{ changed: [account: Account] }>()

const percent = computed(() => Math.floor(props.state.progress * 100))
const open = ref(false)
const busy = ref(false)

async function act(action: WarmupAction) {
  busy.value = true
  try {
    const account = await warmupAccount(props.accountId, action)
    open.value = false
    emit('changed', account)
  } catch (e) {
    toastError(action === 'complete' ? '提前完成养号失败' : '取消养号失败', e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Popover v-if="state.status === 'warming'" v-model:open="open">
    <PopoverTrigger as-child>
      <button
        type="button"
        class="rounded-4xl outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
        :aria-label="`养号中，进度 ${percent}%，点开查看`"
      >
        <DotBadge tone="info" class="cursor-pointer hover:bg-muted">养号 {{ percent }}%</DotBadge>
      </button>
    </PopoverTrigger>
    <PopoverContent align="start" class="w-auto max-w-[calc(100vw-2rem)] gap-0 p-0">
      <div class="border-b px-3 py-2 text-sm font-semibold">养号中</div>
      <table class="text-xs">
        <tbody>
          <tr class="border-b">
            <td class="py-1.5 pr-4 pl-3 whitespace-nowrap text-muted-foreground">进度</td>
            <td class="py-1.5 pr-3 whitespace-nowrap tabular-nums">{{ percent }}%（{{ fmtShortTime(state.started_at) }} 开始）</td>
          </tr>
          <tr class="border-b">
            <td class="py-1.5 pr-4 pl-3 whitespace-nowrap text-muted-foreground">预计完成</td>
            <td class="py-1.5 pr-3 whitespace-nowrap tabular-nums">{{ fmtShortTime(state.finish_at) }}（{{ fmtRemaining(state.finish_at) }}后）</td>
          </tr>
          <tr class="border-b">
            <td class="py-1.5 pr-4 pl-3 whitespace-nowrap text-muted-foreground">并发上限</td>
            <td class="py-1.5 pr-3 whitespace-nowrap tabular-nums">{{ state.limit }}（目标 {{ state.target_limit }}）</td>
          </tr>
          <tr class="border-b">
            <td class="py-1.5 pr-4 pl-3 whitespace-nowrap text-muted-foreground">请求间隔</td>
            <td class="py-1.5 pr-3 whitespace-nowrap tabular-nums">{{ fmtInterval(state.interval_ms) }}（目标 {{ fmtInterval(state.target_interval_ms) }}）</td>
          </tr>
        </tbody>
      </table>
      <div class="flex justify-end gap-2 px-3 py-2">
        <Button variant="ghost" size="sm" :disabled="busy" @click="act('cancel')">取消养号</Button>
        <Button variant="outline" size="sm" :disabled="busy" @click="act('complete')">提前完成</Button>
      </div>
    </PopoverContent>
  </Popover>
</template>

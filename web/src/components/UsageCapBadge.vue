<script setup lang="ts">
import { computed } from 'vue'
import type { UsageState } from '@/api/client'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { fmtRemaining, fmtShortTime, fmtTokens } from '@/lib/utils'
import { fmtCompact } from '@/lib/keys'
import DotBadge from './DotBadge.vue'

// 单号用量上限：账号最近 24 小时的用量达到上限时显示橙点标签"已达上限"，点开看用量、上限和恢复时间
// （点击而不是悬停，手机上也能看）。没达到上限时不显示。
const props = defineProps<{ usage: UsageState; cap: number }>()

const until = computed(() => props.usage.capped_until ?? 0)
</script>

<template>
  <Popover v-if="until">
    <PopoverTrigger as-child>
      <button
        type="button"
        class="rounded-4xl outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
        aria-label="24 小时用量达到上限，点开查看"
      >
        <DotBadge tone="warning" class="cursor-pointer hover:bg-muted">已达上限</DotBadge>
      </button>
    </PopoverTrigger>
    <PopoverContent align="start" class="w-auto max-w-[calc(100vw-2rem)] gap-0 p-0">
      <div class="border-b px-3 py-2 text-sm font-semibold">24 小时用量达到上限</div>
      <table class="text-xs">
        <tbody>
          <tr class="border-b">
            <td class="py-1.5 pr-4 pl-3 whitespace-nowrap text-muted-foreground">用量</td>
            <td class="py-1.5 pr-3 whitespace-nowrap tabular-nums">{{ fmtTokens(usage.tokens) }} / {{ fmtCompact(cap) }}</td>
          </tr>
          <tr class="border-b">
            <td class="py-1.5 pr-4 pl-3 whitespace-nowrap text-muted-foreground">恢复</td>
            <td class="py-1.5 pr-3 whitespace-nowrap tabular-nums">{{ fmtShortTime(until) }}（{{ fmtRemaining(until) }}后）</td>
          </tr>
        </tbody>
      </table>
      <div class="px-3 py-2 text-xs text-muted-foreground">期间不接新请求，绑定的对话换号</div>
    </PopoverContent>
  </Popover>
</template>

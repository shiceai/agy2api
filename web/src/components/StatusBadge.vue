<script setup lang="ts">
import { computed } from 'vue'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import DotBadge from './DotBadge.vue'

// 启用/停用状态：启用为绿点，手动停用为灰点。系统自动停用的（带原因）按原因写成短名称（已封禁、令牌失效等），
// 表示要人处理：多是红点，需要验证（封禁解除后要在浏览器里完成验证）是橙点；悬停显示完整原因。
// 原因是后端 relay 记下的原文，这里按其中的上游错误码认。
const props = defineProps<{ enabled: boolean; reason?: string }>()

const autoLabels: [code: string, label: string, tone: 'danger' | 'warning'][] = [
  ['TOS_VIOLATION', '已封禁', 'danger'],
  ['VALIDATION_REQUIRED', '需要验证', 'warning'],
  ['invalid_grant', '令牌失效', 'danger'],
  ['User location', '地区不支持', 'danger'],
]

const auto = computed(() => {
  const r = props.reason
  if (props.enabled || !r) return null
  const hit = autoLabels.find(([code]) => r.includes(code))
  return { label: hit?.[1] ?? '自动停用', tone: hit?.[2] ?? 'danger' }
})
</script>

<template>
  <Tooltip v-if="auto">
    <TooltipTrigger as-child>
      <DotBadge :tone="auto.tone" tabindex="0" class="cursor-help outline-none focus-visible:ring-2 focus-visible:ring-ring/50">{{ auto.label }}</DotBadge>
    </TooltipTrigger>
    <TooltipContent>停用原因：{{ reason }}</TooltipContent>
  </Tooltip>
  <DotBadge v-else :tone="enabled ? 'success' : 'muted'">{{ enabled ? '启用' : '停用' }}</DotBadge>
</template>

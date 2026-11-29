<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { CircleCheck, CircleX, Info, TriangleAlert } from '@lucide/vue'
import type { OpsCheck } from '@/api/client'
import { checkLabel, levelText, opsChecks, sortChecks } from '@/lib/ops'
import { Button } from '@/components/ui/button'

// 体检结果：一项一行（名称、说明，放不下时说明折到名称下面），问题排在前面；内容区够宽时排成两列。
// 结论用图标加颜色表示（读屏读结论文字），有问题、能去处理的给"查看"按钮。
const props = defineProps<{ checks: OpsCheck[] }>()
const sorted = computed(() => sortChecks(props.checks))

const icons = { ok: CircleCheck, info: Info, warn: TriangleAlert, error: CircleX }
const colors = {
  ok: 'text-emerald-600 dark:text-emerald-400',
  info: 'text-sky-600 dark:text-sky-400',
  warn: 'text-amber-600 dark:text-amber-400',
  error: 'text-destructive',
}
</script>

<template>
  <ul class="grid gap-x-10 @4xl/main:grid-cols-2">
    <li v-for="c in sorted" :key="c.id" class="flex min-h-11 items-start gap-3 py-2.5">
      <component :is="icons[c.level]" :class="['mt-0.5 size-4 shrink-0', colors[c.level]]" aria-hidden="true" />
      <div class="flex min-w-0 flex-1 flex-wrap gap-x-4 gap-y-0.5 text-sm">
        <span class="w-20 shrink-0">{{ checkLabel(c) }}<span class="sr-only">：{{ levelText[c.level] }}</span></span>
        <span :class="['min-w-0 flex-1 basis-56 break-words', c.level === 'ok' && 'text-muted-foreground']">{{ c.detail }}</span>
      </div>
      <Button v-if="c.level !== 'ok' && opsChecks[c.id]?.to" variant="outline" size="xs" class="shrink-0" as-child>
        <RouterLink :to="opsChecks[c.id]!.to!">查看</RouterLink>
      </Button>
    </li>
  </ul>
</template>

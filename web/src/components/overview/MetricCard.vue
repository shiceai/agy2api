<script setup lang="ts">
import { computed, type Component } from 'vue'
import { ArrowDown, ArrowUp } from '@lucide/vue'
import { Card, CardContent } from '@/components/ui/card'

// 概览的指标卡：浅色色块里的图标和名称、主数字和较昨日的涨跌胶囊，右上是最近 12 小时的小趋势线（只看走向，
// 不带坐标；账号卡换成可用比例的小环形图），底部两格次级信息（标签在上、数值在下，中间竖线隔开）。
// 涨跌只用箭头和百分比、不着红绿：请求、Token、费用变多变少本身没有好坏。手机上卡片窄，小趋势线不显示。
export interface MetricDetail {
  label: string
  value: string
  tone?: 'good' | 'bad' // 可用为绿、不可用（大于 0 时）为红；其余用正文色
  title?: string // 悬停说明
}
export interface MetricDelta {
  pct: number // 较昨日同一时段的变化，0.12 表示多了 12%
  title: string
}
// 卡片的颜色：图标色块和小趋势线同色，取校验过的分类色（浅色、深色各有一组）。
export type MetricTone = 'blue' | 'green' | 'amber'
const props = defineProps<{
  title: string
  icon: Component
  tone: MetricTone
  value: string
  valueTitle?: string // 主数字的悬停说明（如费用是估算）
  delta?: MetricDelta | null
  details: [MetricDetail, MetricDetail]
  spark?: number[] // 最近几个小时的值，按时间升序
  ring?: { part: number; total: number } // 小环形图：part 占 total 的比例
}>()

// 类名写全，Tailwind 才扫描得到。
const tones: Record<MetricTone, { chip: string; line: string; area: string }> = {
  blue: { chip: 'bg-cat-1/12 text-cat-1', line: 'stroke-cat-1', area: 'fill-cat-1/12' },
  green: { chip: 'bg-cat-3/12 text-cat-3', line: 'stroke-cat-3', area: 'fill-cat-3/12' },
  amber: { chip: 'bg-cat-4/15 text-cat-4', line: 'stroke-cat-4', area: 'fill-cat-4/15' },
}
const detailTones = { good: 'text-emerald-700 dark:text-emerald-400', bad: 'text-destructive' }

function fmtPct(p: number): string {
  const v = Math.abs(p) * 100
  return v >= 100 ? `${Math.round(v)}%` : `${v.toFixed(v >= 10 ? 0 : 1)}%`
}

// 小趋势线：坐标系 100×40，按最大值缩放（全为 0 时贴底），上下各留 3 的边，线宽不随缩放变。
const W = 100
const H = 40
const sparkPaths = computed(() => {
  const vs = props.spark ?? []
  if (vs.length < 2) return null
  const max = Math.max(...vs)
  const pts = vs.map((v, i) => [(i / (vs.length - 1)) * W, H - 3 - (max ? (v / max) * (H - 6) : 0)] as const)
  const line = pts.map(([x, y], i) => `${i ? 'L' : 'M'}${x.toFixed(2)},${y.toFixed(2)}`).join('')
  return { line, area: `${line}L${W},${H}L0,${H}Z` }
})

// 小环形图：半径 20、线宽 6，part 段从 12 点钟方向顺时针画，其余是失败色（没有时是底色）。
const R = 20
const C = 2 * Math.PI * R
const ringFrac = computed(() => (props.ring && props.ring.total ? props.ring.part / props.ring.total : 0))
</script>

<template>
  <Card size="sm" class="min-w-0">
    <CardContent class="space-y-3">
      <div class="flex items-start justify-between gap-3">
        <div class="min-w-0 space-y-2.5">
          <div class="flex items-center gap-2">
            <span :class="['flex size-7 shrink-0 items-center justify-center rounded-lg', tones[tone].chip]" aria-hidden="true">
              <component :is="icon" class="size-4" />
            </span>
            <span class="truncate text-sm text-muted-foreground">{{ title }}</span>
          </div>
          <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <!-- 大号数字用比例数字，tabular-nums 只用于需要竖向对齐的地方 -->
            <span class="text-[1.75rem] leading-none font-semibold tracking-tight" :title="valueTitle">{{ value }}</span>
            <span
              v-if="delta && delta.pct !== 0"
              class="inline-flex items-center gap-0.5 rounded-full bg-muted px-1.5 py-0.5 text-xs text-muted-foreground tabular-nums"
              :title="delta.title"
            >
              <component :is="delta.pct > 0 ? ArrowUp : ArrowDown" class="size-3" aria-hidden="true" />
              <span class="sr-only">{{ delta.pct > 0 ? '较昨日多' : '较昨日少' }}</span>{{ fmtPct(delta.pct) }}
            </span>
          </div>
        </div>
        <!-- 右上：小趋势线（淡色面积加 2px 线），或小环形图 -->
        <svg
          v-if="sparkPaths"
          :viewBox="`0 0 ${W} ${H}`"
          preserveAspectRatio="none"
          class="mt-1 hidden h-12 w-24 shrink-0 @xl/main:block @5xl/main:w-20 @7xl/main:w-28"
          aria-hidden="true"
        >
          <path :d="sparkPaths.area" :class="tones[tone].area" />
          <path :d="sparkPaths.line" fill="none" stroke-width="2" vector-effect="non-scaling-stroke" stroke-linejoin="round" :class="tones[tone].line" />
        </svg>
        <svg v-else-if="ring" viewBox="0 0 52 52" class="mt-0.5 size-13 shrink-0" aria-hidden="true">
          <circle cx="26" cy="26" :r="R" fill="none" stroke-width="6" :class="ring.total > ring.part ? 'stroke-chart-failure' : 'stroke-muted'" />
          <circle
            v-if="ringFrac > 0"
            cx="26"
            cy="26"
            :r="R"
            fill="none"
            stroke-width="6"
            class="stroke-chart-success"
            :stroke-dasharray="`${ringFrac * C} ${C}`"
            transform="rotate(-90 26 26)"
          />
          <text x="26" y="26" text-anchor="middle" dominant-baseline="central" class="fill-foreground text-[11px] font-semibold tabular-nums">
            {{ Math.round(ringFrac * 100) }}%
          </text>
        </svg>
      </div>
      <!-- 底部两格：够宽时左右两格、标签在上数值在下，中间竖线；卡片窄（手机上两列）时上下两行、标签和数值同一行，
           不然数值放不下被截断 -->
      <dl class="grid grid-cols-1 divide-y rounded-lg bg-muted/60 text-xs @xl/main:grid-cols-2 @xl/main:divide-x @xl/main:divide-y-0">
        <div
          v-for="d in details"
          :key="d.label"
          class="flex min-w-0 items-baseline justify-between gap-2 px-2.5 py-1.5 @xl/main:block"
          :title="d.title"
        >
          <dt class="truncate text-muted-foreground">{{ d.label }}</dt>
          <dd :class="['truncate font-semibold tabular-nums @xl/main:mt-0.5 @xl/main:text-sm', d.tone && detailTones[d.tone]]">{{ d.value }}</dd>
        </div>
      </dl>
    </CardContent>
  </Card>
</template>

<script setup lang="ts">
import { computed, type Component } from 'vue'
import { RouterLink } from 'vue-router'
import { CircleCheck, CirclePause, Hourglass, TriangleAlert } from '@lucide/vue'
import type { AccountUsage, PoolStatus } from '@/api/client'
import { fmtAgo, fmtNum, fmtTokens } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardHeader, CardTitle } from '@/components/ui/card'

// 概览的"账号"卡，三块：
//   - 并发：进行中 / 能接请求的账号的并发上限之和，加默认并发、上限合计、空闲三个小格和调度方式；
//   - 今日账号用量：一行一个账号（首字母头像、名称、订阅档位、邮箱，右边请求、Token、最近使用），按请求数，最多 6 个；
//   - 号池状态：可用数（含有模型在冷却的，和指标卡一致）、分布条和四个状态小格（正常、冷却中、暂停、待处理）。
// 够宽时三块并排；中等宽度时并发和号池状态并排、账号用量占一整行；手机上从上到下排。
// 进行中的请求数用实时轮询（/live）的值，没取到时用概览接口的快照。
const props = defineProps<{ pool: PoolStatus; accounts: AccountUsage[]; liveInFlight: Record<string, number> | null; liveTotal: number | null }>()

const LIMIT = 6

const inFlight = computed(() => props.liveTotal ?? props.pool.in_flight)
const slotPct = computed(() => (props.pool.slots ? Math.min(100, (inFlight.value / props.pool.slots) * 100) : 0))
const strategyNames: Record<string, string> = { round_robin: '轮询', smart: '智能', reset_first: '重置优先' }
const stickyNames: Record<string, string> = { off: '关闭', preferred: '优先', strict: '严格' }

// 号池状态：四组互斥，颜色和分布条一致；颜色之外都有图标、名称和数字。
interface State {
  key: string
  label: string
  count: number
  desc: string
  icon: Component
  bar: string // 分布条的颜色
  chip: string // 图标底色和颜色
}
const states = computed<State[]>(() => {
  const p = props.pool
  const manual = p.disabled - p.banned - p.token_invalid
  const parts = [
    p.banned ? `被封 ${p.banned}` : '',
    p.token_invalid ? `令牌失效 ${p.token_invalid}` : '',
    manual > 0 ? `手动停用 ${manual}` : '',
    p.unsynced ? `未同步 ${p.unsynced}` : '',
  ].filter(Boolean)
  return [
    {
      key: 'ok',
      label: '正常',
      count: p.available + p.warming,
      desc: p.warming ? `能接请求，含预热中 ${p.warming}` : '能接请求，没有模型在冷却',
      icon: CircleCheck,
      bar: 'bg-status-good',
      chip: 'bg-status-good/12 text-status-good',
    },
    {
      key: 'cooling',
      label: '冷却中',
      count: p.cooling,
      desc: '有模型在冷却，其它模型照常可用',
      icon: Hourglass,
      bar: 'bg-chart-warning',
      chip: 'bg-chart-warning/15 text-chart-warning',
    },
    {
      key: 'paused',
      label: '暂停',
      count: p.paused,
      desc: '代理连不上或已停用，或没绑代理',
      icon: CirclePause,
      bar: 'bg-muted-foreground/50',
      chip: 'bg-muted-foreground/12 text-muted-foreground',
    },
    {
      key: 'pending',
      label: '待处理',
      count: p.disabled + p.unsynced,
      desc: parts.length ? parts.join(' · ') : '没有停用或未同步的账号',
      icon: TriangleAlert,
      bar: 'bg-chart-failure',
      chip: 'bg-chart-failure/12 text-chart-failure',
    },
  ]
})
// 可用 = 正常 + 冷却中（冷却按模型算，账号仍能接别的模型），和指标卡的"可用"一致。
const usable = computed(() => props.pool.available + props.pool.warming + props.pool.cooling)
const unusable = computed(() => props.pool.total - usable.value)

const rows = computed(() =>
  props.accounts.slice(0, LIMIT).map((a) => ({
    ...a,
    live: props.liveInFlight ? (props.liveInFlight[String(a.account_id)] ?? 0) : a.in_flight,
  })),
)
const more = computed(() => Math.max(0, props.accounts.length - LIMIT))
const nameOf = (a: AccountUsage) => a.name || `已删除 #${a.account_id}`
const initialOf = (a: AccountUsage) => (a.name || '#').trim().charAt(0).toUpperCase()
// 订阅档位简写：Google AI Pro → Pro，Google AI Ultra → Ultra；降到 Starter 时显示"已降档"。
const planOf = (a: AccountUsage) => (a.downgraded ? '已降档' : a.plan.replace(/^Google AI\s+/i, ''))
</script>

<template>
  <Card>
    <CardHeader>
      <CardTitle>账号</CardTitle>
      <CardAction>
        <Button variant="outline" size="sm" as-child><RouterLink to="/accounts">管理账号</RouterLink></Button>
      </CardAction>
    </CardHeader>
    <CardContent
      class="grid gap-6 @3xl/main:grid-cols-2 @6xl/main:grid-cols-[minmax(0,0.85fr)_minmax(0,1.35fr)_minmax(0,0.95fr)] @6xl/main:gap-8"
    >
      <!-- 并发 -->
      <section class="min-w-0 space-y-2.5" aria-label="并发">
        <h3 class="text-sm font-semibold">并发</h3>
        <div class="rounded-xl bg-muted/50 p-4">
          <div class="text-xs text-muted-foreground" title="进行中的请求 / 能接请求的账号的并发上限之和">进行中 / 上限合计</div>
          <div class="mt-1 flex items-baseline gap-1.5 tabular-nums">
            <span class="text-3xl leading-tight font-semibold">{{ fmtNum(inFlight) }}</span>
            <span class="text-lg text-muted-foreground">/ {{ fmtNum(pool.slots) }}</span>
          </div>
          <div class="mt-3 h-2 overflow-hidden rounded-full bg-background" aria-hidden="true">
            <div class="h-full rounded-full bg-cat-1 transition-[width]" :style="{ width: `${slotPct}%` }" />
          </div>
        </div>
        <dl class="grid grid-cols-3 gap-2.5">
          <div class="rounded-xl bg-muted/50 px-3 py-2.5" title="账号没有单独设置时的并发上限（设置 → 账号调度）">
            <dt class="text-xs text-muted-foreground">默认并发</dt>
            <dd class="mt-0.5 text-lg font-semibold tabular-nums">{{ fmtNum(pool.default_concurrency) }}</dd>
          </div>
          <div class="rounded-xl bg-muted/50 px-3 py-2.5" title="能接请求的账号的并发上限之和（预热中的按压低后的算）">
            <dt class="text-xs text-muted-foreground">上限合计</dt>
            <dd class="mt-0.5 text-lg font-semibold tabular-nums">{{ fmtNum(pool.slots) }}</dd>
          </div>
          <div class="rounded-xl bg-muted/50 px-3 py-2.5">
            <dt class="text-xs text-muted-foreground">空闲</dt>
            <dd class="mt-0.5 text-lg font-semibold tabular-nums">{{ fmtNum(Math.max(0, pool.slots - inFlight)) }}</dd>
          </div>
        </dl>
        <div class="rounded-xl bg-muted/50 px-3 py-2.5 text-sm">
          <span class="text-muted-foreground">选号</span> {{ strategyNames[pool.strategy] ?? pool.strategy }}
          <span class="mx-1.5 text-muted-foreground" aria-hidden="true">·</span>
          <span class="text-muted-foreground">会话粘性</span> {{ stickyNames[pool.sticky] ?? pool.sticky }}
        </div>
      </section>

      <!-- 今日账号用量：中等宽度时占一整行（排在最后） -->
      <section
        class="min-w-0 space-y-2.5 @3xl/main:order-last @3xl/main:col-span-2 @6xl/main:order-none @6xl/main:col-span-1"
        aria-label="今日账号用量"
      >
        <div class="flex items-baseline justify-between gap-2">
          <h3 class="text-sm font-semibold">今日账号用量</h3>
          <span class="text-xs text-muted-foreground">按请求数</span>
        </div>
        <ul v-if="rows.length" class="space-y-2">
          <li
            v-for="a in rows"
            :key="a.account_id"
            class="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-2 rounded-xl bg-muted/50 px-3 py-2.5 @xl/main:grid-cols-[auto_minmax(0,1fr)_auto]"
          >
            <span
              class="flex size-9 shrink-0 items-center justify-center rounded-full bg-background text-sm font-semibold ring-1 ring-border"
              aria-hidden="true"
            >
              {{ initialOf(a) }}
            </span>
            <div class="min-w-0">
              <div class="flex min-w-0 items-center gap-1.5">
                <span :class="['truncate text-sm font-semibold', !a.name && 'text-muted-foreground']" :title="nameOf(a)">{{ nameOf(a) }}</span>
                <Badge
                  v-if="a.plan || a.downgraded"
                  variant="secondary"
                  :class="['shrink-0 px-1.5 text-[11px]', a.downgraded && 'text-amber-700 dark:text-amber-400']"
                  :title="a.plan"
                >
                  {{ planOf(a) }}
                </Badge>
                <span v-if="a.live" class="shrink-0 text-xs text-muted-foreground tabular-nums">进行中 {{ a.live }}</span>
                <span v-if="a.errors" class="shrink-0 text-xs text-destructive tabular-nums">失败 {{ fmtNum(a.errors) }}</span>
              </div>
              <div v-if="a.email && a.email !== a.name" class="truncate text-xs text-muted-foreground" :title="a.email">{{ a.email }}</div>
            </div>
            <dl class="col-span-2 grid grid-cols-3 gap-4 text-right @xl/main:col-span-1 @xl/main:w-56">
              <div>
                <dt class="text-[11px] text-muted-foreground">请求</dt>
                <dd class="text-sm font-semibold tabular-nums">{{ fmtNum(a.requests) }}</dd>
              </div>
              <div>
                <dt class="text-[11px] text-muted-foreground">Token</dt>
                <dd class="text-sm font-semibold tabular-nums">{{ fmtTokens(a.total_tokens) }}</dd>
              </div>
              <div>
                <dt class="text-[11px] text-muted-foreground">最近</dt>
                <dd class="text-sm font-semibold whitespace-nowrap">{{ fmtAgo(a.last_at) }}</dd>
              </div>
            </dl>
          </li>
        </ul>
        <p v-else class="rounded-xl bg-muted/50 px-4 py-8 text-center text-sm text-muted-foreground">今天还没有请求</p>
        <p v-if="more" class="text-xs text-muted-foreground">另有 {{ more }} 个账号今天有请求</p>
      </section>

      <!-- 号池状态 -->
      <section class="min-w-0 space-y-2.5" aria-label="号池状态">
        <div class="flex items-baseline justify-between gap-2">
          <h3 class="text-sm font-semibold">号池状态</h3>
          <span class="text-sm tabular-nums" title="能接请求的账号，含有模型在冷却的">
            <span class="text-muted-foreground">可用</span>
            <span class="ml-1 text-xl font-semibold">{{ usable }}</span><span class="text-muted-foreground"> / {{ pool.total }}</span>
          </span>
        </div>
        <!-- 分布条：各段按账号数占宽，段间 2px 缝 -->
        <div v-if="pool.total" class="flex h-2.5 gap-0.5 overflow-hidden rounded-full" aria-hidden="true">
          <div
            v-for="s in states.filter((x) => x.count > 0)"
            :key="s.key"
            :class="['h-full first:rounded-l-full last:rounded-r-full', s.bar]"
            :style="{ flexGrow: s.count, flexBasis: 0 }"
          />
        </div>
        <div v-else class="h-2.5 rounded-full bg-muted" aria-hidden="true" />
        <p v-if="unusable" class="text-right text-xs text-destructive tabular-nums">不可用 {{ unusable }}</p>
        <ul class="space-y-2">
          <li v-for="s in states" :key="s.key" class="flex items-center gap-3 rounded-xl bg-muted/50 px-3 py-2.5">
            <span :class="['flex size-8 shrink-0 items-center justify-center rounded-full', s.chip]" aria-hidden="true">
              <component :is="s.icon" class="size-4" />
            </span>
            <div class="min-w-0 flex-1">
              <div class="text-sm font-semibold">{{ s.label }}</div>
              <div class="truncate text-xs text-muted-foreground" :title="s.desc">{{ s.desc }}</div>
            </div>
            <span :class="['text-lg font-semibold tabular-nums', !s.count && 'text-muted-foreground']">{{ s.count }}</span>
          </li>
        </ul>
      </section>
    </CardContent>
  </Card>
</template>

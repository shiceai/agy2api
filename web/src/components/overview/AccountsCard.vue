<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import type { AccountUsage, PoolStatus } from '@/api/client'
import { fmtAgo, fmtNum, fmtTokens } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table'

// 概览的"账号"卡：左边是号池状态（各状态账号数的分布条、并发占用、调度方式），右边是今日各账号的用量
// （按请求数，最多 8 个），够宽时并排，窄时上下排。进行中的请求数用实时轮询（/live）的值，没取到时用概览接口的快照。
const props = defineProps<{ pool: PoolStatus; accounts: AccountUsage[]; liveInFlight: Record<string, number> | null; liveTotal: number | null }>()

const LIMIT = 8

// 各状态互斥，顺序和分布条一致：能接请求的在前（可用、预热、冷却），接不了的在后。颜色之外都有文字和数字。
const states = computed(() => {
  const p = props.pool
  const disabledParts = [p.banned ? `被封 ${p.banned}` : '', p.token_invalid ? `令牌失效 ${p.token_invalid}` : ''].filter(Boolean)
  return [
    { key: 'available', label: '可用', count: p.available, color: 'bg-chart-success', title: '能接请求，没有模型在冷却' },
    { key: 'warming', label: '预热中', count: p.warming, color: 'bg-cat-3', title: '新号预热中，并发和请求节奏压低' },
    { key: 'cooling', label: '冷却中', count: p.cooling, color: 'bg-chart-warning', title: '有模型在冷却，其它模型照常可用' },
    { key: 'paused', label: '暂停', count: p.paused, color: 'bg-muted-foreground/60', title: '代理连不上或已停用，或只用绑定代理的账号时没绑代理' },
    {
      key: 'disabled',
      label: '停用',
      count: p.disabled,
      color: 'bg-chart-failure',
      title: disabledParts.length ? `其中${disabledParts.join('、')}` : '已停用',
    },
    { key: 'unsynced', label: '未同步', count: p.unsynced, color: 'bg-muted-foreground/25', title: '还没同步出项目，不能用' },
  ]
})
// 图例只列有账号的状态，"可用"总是列出。
const legend = computed(() => states.value.filter((s) => s.count > 0 || s.key === 'available'))

const inFlight = computed(() => props.liveTotal ?? props.pool.in_flight)
const slotPct = computed(() => (props.pool.slots ? Math.min(100, (inFlight.value / props.pool.slots) * 100) : 0))
const strategyNames: Record<string, string> = { round_robin: '轮询', smart: '智能', reset_first: '重置优先' }
const stickyNames: Record<string, string> = { off: '关闭', preferred: '优先', strict: '严格' }

const rows = computed(() =>
  props.accounts.slice(0, LIMIT).map((a) => ({
    ...a,
    live: props.liveInFlight ? (props.liveInFlight[String(a.account_id)] ?? 0) : a.in_flight,
  })),
)
const more = computed(() => Math.max(0, props.accounts.length - LIMIT))
const nameOf = (a: AccountUsage) => a.name || `已删除 #${a.account_id}`
</script>

<template>
  <Card>
    <CardHeader>
      <CardTitle>账号</CardTitle>
      <CardDescription>号池状态和今日各账号的用量</CardDescription>
      <CardAction>
        <Button variant="outline" size="sm" as-child><RouterLink to="/accounts">管理账号</RouterLink></Button>
      </CardAction>
    </CardHeader>
    <CardContent class="grid gap-6 @4xl/main:grid-cols-[minmax(0,20rem)_minmax(0,1fr)] @4xl/main:gap-8">
      <section class="min-w-0 space-y-4" aria-label="号池状态">
        <div>
          <div class="mb-2 flex items-baseline justify-between gap-2">
            <h3 class="text-sm font-semibold">号池状态</h3>
            <span class="text-xs text-muted-foreground tabular-nums">共 {{ pool.total }} 个</span>
          </div>
          <!-- 分布条：各段按账号数占宽，段间 2px 缝 -->
          <div v-if="pool.total" class="flex h-2.5 gap-0.5 overflow-hidden rounded-full" aria-hidden="true">
            <div
              v-for="s in states.filter((x) => x.count > 0)"
              :key="s.key"
              :class="['h-full first:rounded-l-full last:rounded-r-full', s.color]"
              :style="{ flexGrow: s.count, flexBasis: 0 }"
            />
          </div>
          <div v-else class="h-2.5 rounded-full bg-muted" aria-hidden="true" />
          <ul class="mt-3 grid grid-cols-2 gap-x-4 gap-y-1.5 text-sm @md/main:grid-cols-3 @4xl/main:grid-cols-2">
            <li v-for="s in legend" :key="s.key" class="flex items-center gap-2" :title="s.title">
              <span :class="['size-2.5 shrink-0 rounded-[3px]', s.color]" />
              <span class="text-muted-foreground">{{ s.label }}</span>
              <span class="ml-auto font-semibold tabular-nums">{{ s.count }}</span>
            </li>
          </ul>
        </div>

        <div>
          <div class="mb-2 flex items-baseline justify-between gap-2 text-sm">
            <span class="text-muted-foreground" title="进行中的请求 / 能接请求的账号的并发上限之和">并发占用</span>
            <span class="font-semibold tabular-nums">{{ fmtNum(inFlight) }} / {{ fmtNum(pool.slots) }}</span>
          </div>
          <div class="h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden="true">
            <div class="h-full rounded-full bg-chart-success transition-[width]" :style="{ width: `${slotPct}%` }" />
          </div>
        </div>

        <p class="text-sm text-muted-foreground">
          选号 <span class="text-foreground">{{ strategyNames[pool.strategy] ?? pool.strategy }}</span>
          <span class="mx-1.5" aria-hidden="true">·</span>
          会话粘性 <span class="text-foreground">{{ stickyNames[pool.sticky] ?? pool.sticky }}</span>
        </p>
      </section>

      <section class="min-w-0" aria-label="今日账号用量">
        <h3 class="mb-2 text-sm font-semibold">今日账号用量</h3>
        <!-- 窄屏：卡片列表 -->
        <div class="divide-y overflow-hidden rounded-lg border sm:hidden">
          <div v-for="a in rows" :key="a.account_id" class="space-y-1 p-3">
            <div class="truncate text-sm" :title="nameOf(a)">{{ nameOf(a) }}</div>
            <div class="flex flex-wrap gap-x-3 text-xs text-muted-foreground tabular-nums">
              <span>{{ fmtNum(a.requests) }} 次</span>
              <span>{{ fmtTokens(a.total_tokens) }} Token</span>
              <span :class="a.errors ? 'text-destructive' : ''">失败 {{ fmtNum(a.errors) }}</span>
              <span v-if="a.live">进行中 {{ a.live }}</span>
              <span>{{ fmtAgo(a.last_at) }}</span>
            </div>
          </div>
          <p v-if="!rows.length" class="px-4 py-8 text-center text-sm text-muted-foreground">今天还没有请求</p>
        </div>
        <div class="hidden overflow-hidden rounded-lg border sm:block">
          <Table class="text-[13px]">
            <TableHeader>
              <TableRow>
                <TableHead class="w-full pl-4">账号</TableHead>
                <TableHead class="text-right">请求</TableHead>
                <TableHead class="text-right">Token</TableHead>
                <TableHead class="text-right">失败</TableHead>
                <TableHead class="text-right">进行中</TableHead>
                <TableHead class="pr-4 text-right">最近</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow v-for="a in rows" :key="a.account_id">
                <TableCell class="max-w-0 truncate pl-4" :title="nameOf(a)">
                  <span :class="!a.name && 'text-muted-foreground'">{{ nameOf(a) }}</span>
                </TableCell>
                <TableCell class="text-right tabular-nums">{{ fmtNum(a.requests) }}</TableCell>
                <TableCell class="text-right tabular-nums">{{ fmtTokens(a.total_tokens) }}</TableCell>
                <TableCell :class="['text-right tabular-nums', a.errors ? 'text-destructive' : 'text-muted-foreground']">{{ fmtNum(a.errors) }}</TableCell>
                <TableCell :class="['text-right tabular-nums', !a.live && 'text-muted-foreground']">{{ a.live }}</TableCell>
                <TableCell class="pr-4 text-right whitespace-nowrap text-muted-foreground">{{ fmtAgo(a.last_at) }}</TableCell>
              </TableRow>
              <TableEmpty v-if="!rows.length" :colspan="6">今天还没有请求</TableEmpty>
            </TableBody>
          </Table>
        </div>
        <p v-if="more" class="mt-2 text-xs text-muted-foreground">另有 {{ more }} 个账号今天有请求</p>
      </section>
    </CardContent>
  </Card>
</template>

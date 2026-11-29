<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { RefreshCw } from '@lucide/vue'
import { api, errorMessage, type OpsStorage } from '@/api/client'
import { dataFiles, dbTables, fmtPercent } from '@/lib/ops'
import { fmtAgo, fmtBytes, fmtNum, fmtShortTime, fmtTime } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import LoadError from '@/components/LoadError.vue'
import PageActions from '@/components/PageActions.vue'

// 运维页"存储"：数据目录所在磁盘、数据目录里的文件、库里各表的占用。各表的统计要扫一遍库文件，服务端缓存 5 分钟，
// 刷新按钮让它重新统计。
const data = ref<OpsStorage | null>(null)
const error = ref('')
const loading = ref(false)

async function load(refresh = false) {
  loading.value = true
  try {
    data.value = await api.get<OpsStorage>(`/api/admin/ops/storage${refresh ? '?refresh=1' : ''}`)
    error.value = ''
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}
onMounted(() => load())

// 磁盘的情况，和服务端体检的阈值一样：剩余不到 2% 或 200 MB 快用完，不到 10% 或 1 GB 不足。
const GB = 2 ** 30
const disk = computed(() => {
  const d = data.value?.disk
  if (!d || d.total <= 0) return null
  const ratio = d.avail / d.total
  const level = ratio < 0.02 || d.avail < 200 * 2 ** 20 ? 'critical' : ratio < 0.1 || d.avail < GB ? 'low' : 'ok'
  const color = { ok: 'var(--chart-success)', low: 'var(--chart-warning)', critical: 'var(--chart-failure)' }[level]
  return { ...d, used: d.total - d.avail, usedPct: ((d.total - d.avail) / d.total) * 100, level, color }
})

const dbBytes = computed(() =>
  (data.value?.files ?? []).filter((f) => f.name.startsWith('agy2api.db')).reduce((n, f) => n + f.bytes, 0),
)
const freeBytes = computed(() => (data.value ? data.value.pages.free_pages * data.value.pages.page_size : 0))
// 数据目录：认识的排前面（按 dataFiles 的顺序），其余按名称。
const order = Object.keys(dataFiles)
const files = computed(() =>
  [...(data.value?.files ?? [])].sort((a, b) => {
    const ia = order.indexOf(a.name)
    const ib = order.indexOf(b.name)
    return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib) || a.name.localeCompare(b.name)
  }),
)
</script>

<template>
  <div class="space-y-6">
    <PageActions>
      <Tooltip>
        <TooltipTrigger as-child>
          <Button variant="outline" size="icon-sm" aria-label="重新统计" :aria-busy="loading" :disabled="loading" @click="load(true)">
            <RefreshCw :class="loading && 'animate-spin'" />
          </Button>
        </TooltipTrigger>
        <TooltipContent>重新统计</TooltipContent>
      </Tooltip>
    </PageActions>

    <LoadError v-if="error" :message="error" />

    <template v-if="data">
      <div class="grid gap-6 @5xl/main:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>磁盘</CardTitle>
            <CardDescription>数据目录所在的磁盘，不足时发通知</CardDescription>
          </CardHeader>
          <CardContent class="space-y-3">
            <p v-if="!disk" class="text-sm text-muted-foreground">读不到数据目录所在磁盘的容量</p>
            <template v-else>
              <div class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
                <div class="text-2xl font-semibold tracking-tight">剩余 {{ fmtBytes(disk.avail) }}</div>
                <div class="text-sm text-muted-foreground tabular-nums">已用 {{ fmtPercent(disk.usedPct) }}，共 {{ fmtBytes(disk.total) }}</div>
              </div>
              <!-- 已用比例：轨道是同色浅色，颜色随剩余空间变（旁边有数字，不只靠颜色） -->
              <span
                class="relative block h-1.5 overflow-hidden rounded-full"
                :style="{ background: `color-mix(in oklab, ${disk.color} 22%, transparent)` }"
                aria-hidden="true"
              >
                <span class="absolute inset-y-0 left-0 rounded-full" :style="{ width: `${disk.usedPct}%`, background: disk.color }" />
              </span>
              <p v-if="disk.level !== 'ok'" class="text-sm text-amber-700 dark:text-amber-400">
                {{ disk.level === 'critical' ? '空间快用完了' : '空间不足' }}：用完后数据库写不进去，用量记录和设置会保存失败
              </p>
              <p class="text-sm break-all text-muted-foreground">{{ disk.path }}</p>
            </template>
          </CardContent>
        </Card>

        <Card class="gap-0 pb-0">
          <CardHeader class="pb-4">
            <CardTitle>数据目录</CardTitle>
            <CardDescription>备份时连同加密密钥一起保管</CardDescription>
          </CardHeader>
          <CardContent class="border-t px-0">
            <ul class="divide-y">
              <li v-for="f in files" :key="f.name" class="flex items-start gap-3 px-6 py-3 text-sm">
                <div class="min-w-0 flex-1">
                  <div>{{ dataFiles[f.name] ?? f.name }}</div>
                  <div class="text-xs break-all text-muted-foreground">
                    {{ f.name }}{{ f.dir ? `/，${fmtNum(f.files ?? 0)} 个文件` : '' }}
                    <template v-if="f.name === 'agy2api.key'"> · 没有它解不开库里的凭据</template>
                  </div>
                </div>
                <div class="shrink-0 text-right tabular-nums">
                  <div>{{ f.dir && !f.files ? '—' : fmtBytes(f.bytes) }}</div>
                  <div class="text-xs text-muted-foreground" :title="fmtTime(f.mtime)">{{ fmtAgo(f.mtime) }}</div>
                </div>
              </li>
            </ul>
          </CardContent>
        </Card>
      </div>

      <Card class="gap-0 pb-0">
        <CardHeader class="pb-4">
          <CardTitle>数据库</CardTitle>
          <CardDescription>
            库文件 {{ fmtBytes(dbBytes) }}<template v-if="freeBytes">，其中 {{ fmtBytes(freeBytes) }} 是删数据后空出来的，会被新数据复用</template>
          </CardDescription>
          <CardAction class="text-xs text-muted-foreground tabular-nums">统计于 {{ fmtShortTime(data.tables_at) }}</CardAction>
        </CardHeader>
        <CardContent class="border-t px-0">
          <!-- 窄：卡片列表；宽：表格 -->
          <div class="divide-y @3xl/main:hidden">
            <div v-for="t in data.tables" :key="t.name" class="flex items-start gap-3 px-6 py-3 text-sm">
              <div class="min-w-0 flex-1">
                <div>{{ dbTables[t.name] ?? t.name }}</div>
                <div class="text-xs text-muted-foreground tabular-nums">{{ t.name }} · {{ fmtNum(t.rows) }} 条</div>
              </div>
              <div class="shrink-0 text-right tabular-nums">
                <div>{{ fmtBytes(t.bytes + t.index_bytes) }}</div>
                <div class="text-xs text-muted-foreground">索引 {{ fmtBytes(t.index_bytes) }}</div>
              </div>
            </div>
          </div>
          <div class="hidden @3xl/main:block">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead class="w-full pl-6">表</TableHead>
                  <TableHead class="text-right">条数</TableHead>
                  <TableHead class="text-right">数据</TableHead>
                  <TableHead class="text-right">索引</TableHead>
                  <TableHead class="pr-6 text-right">合计</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                <TableRow v-for="t in data.tables" :key="t.name">
                  <TableCell class="pl-6">
                    {{ dbTables[t.name] ?? t.name }}<span class="ml-2 text-xs text-muted-foreground">{{ t.name }}</span>
                  </TableCell>
                  <TableCell class="text-right tabular-nums">{{ fmtNum(t.rows) }}</TableCell>
                  <TableCell class="text-right tabular-nums">{{ fmtBytes(t.bytes) }}</TableCell>
                  <TableCell class="text-right tabular-nums">{{ fmtBytes(t.index_bytes) }}</TableCell>
                  <TableCell class="pr-6 text-right tabular-nums">{{ fmtBytes(t.bytes + t.index_bytes) }}</TableCell>
                </TableRow>
              </TableBody>
            </Table>
          </div>
          <p class="border-t px-6 py-3 text-xs text-muted-foreground">
            用量记录{{ data.retention.enabled ? `保留 ${data.retention.days} 天` : '一直保留' }}，在
            <RouterLink :to="{ path: '/settings', query: { tab: 'data' } }" class="underline underline-offset-4 hover:text-foreground">设置 → 数据</RouterLink>
            修改
          </p>
        </CardContent>
      </Card>
    </template>
  </div>
</template>

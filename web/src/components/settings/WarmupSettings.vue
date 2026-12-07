<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api, errorMessage, type BanAge, type WarmupParams, type WarmupResponse } from '@/api/client'
import { Button } from '@/components/ui/button'
import SettingGrid from './SettingGrid.vue'
import SettingCard from './SettingCard.vue'
import SettingRow from './SettingRow.vue'
import UnitInput from './UnitInput.vue'
import UnsavedBar from './UnsavedBar.vue'
import { toastError } from '@/lib/toast'
import { fmtSpan } from '@/lib/utils'
import { fromWarmupForm, toWarmupForm, warmupProblem, type WarmupForm } from '@/lib/warmup'

const form = ref<WarmupForm | null>(null)
const defaults = ref<WarmupParams | null>(null)
const banAge = ref<BanAge | null>(null)
const saved = ref('') // 库里当前的默认参数（序列化后），用来判断是否有改动
const error = ref('')
const saving = ref(false)

const dirty = computed(() => !!form.value && JSON.stringify(fromWarmupForm(form.value)) !== saved.value)
const isDefault = computed(() => !!form.value && !!defaults.value && JSON.stringify(fromWarmupForm(form.value)) === JSON.stringify(defaults.value))
const problem = computed(() => (form.value ? warmupProblem(form.value) : ''))

function apply(res: WarmupResponse) {
  form.value = toWarmupForm(res.settings)
  defaults.value = res.defaults
  banAge.value = res.ban_age
  saved.value = JSON.stringify(res.settings)
}

onMounted(async () => {
  try {
    apply(await api.get<WarmupResponse>('/api/admin/settings/warmup'))
  } catch (e) {
    error.value = errorMessage(e)
  }
})

async function save() {
  if (!form.value || problem.value) return
  saving.value = true
  try {
    apply(await api.put<WarmupResponse>('/api/admin/settings/warmup', fromWarmupForm(form.value)))
  } catch (e) {
    toastError('保存养号默认参数失败', e)
  } finally {
    saving.value = false
  }
}

function discard() {
  form.value = toWarmupForm(JSON.parse(saved.value))
}

function restoreDefaults() {
  if (defaults.value) form.value = toWarmupForm(defaults.value)
}

// 中位存活：没有样本时写横杠。
const medianText = (g: { count: number; median_ms: number }) => (g.count ? fmtSpan(g.median_ms) : '—')
</script>

<!-- 设置页"养号"标签：新导入账号的默认养号参数，和养过号、没养过号的账号各自多久被封。 -->
<template>
  <div v-if="form" class="space-y-6">
    <p v-if="error" class="text-sm text-destructive">{{ error }}</p>

    <SettingGrid>
      <SettingCard title="默认参数" description="新导入的账号和开始养号时用">
        <template #info>
          <p>新导入的账号自动开始养号：在观察天数里，并发从初始值线性放到目标值，同一账号两次请求的最小间隔从初始值降到目标值，让上游看到渐进的使用曲线，而不是导入就满载。</p>
          <p>进度只按开始以来的自然时间算，不看成功次数，没有请求、服务停机时也照样计时，不额外产生请求。养完的账号一直保持目标并发和目标间隔，取消养号才回到普通调度。</p>
          <p>参数在开始养号时定下，改这里不影响已经在养的账号；要用新参数可以在账号详情里重新开始。并发都不超过账号自己的并发上限。</p>
          <p>严格粘性下，绑定账号的间隔还剩 5 秒以内时先等它，更久的直接临时借别的账号。</p>
        </template>
        <SettingRow label="观察天数" description="并发和间隔在这段时间里到达目标" input-id="wu-days">
          <UnitInput id="wu-days" v-model="form.days" unit="天" :min="0.01" :max="365" :step="0.01" />
        </SettingRow>
        <SettingRow label="初始并发" input-id="wu-initial-conc">
          <UnitInput id="wu-initial-conc" v-model="form.initialConc" unit="个" :min="1" :max="64" />
        </SettingRow>
        <SettingRow label="目标并发" description="0 表示跟随账号的并发上限" input-id="wu-target-conc">
          <UnitInput id="wu-target-conc" v-model="form.targetConc" unit="个" :min="0" :max="64" />
        </SettingRow>
        <SettingRow label="初始请求间隔" description="同一账号两次请求之间至少隔多久" input-id="wu-initial-sec">
          <UnitInput id="wu-initial-sec" v-model="form.initialSec" unit="秒" :min="0" :max="600" :step="0.001" />
        </SettingRow>
        <SettingRow label="目标请求间隔" description="养完后一直保持" input-id="wu-target-sec">
          <UnitInput id="wu-target-sec" v-model="form.targetSec" unit="秒" :min="0" :max="600" :step="0.001" />
        </SettingRow>
      </SettingCard>

      <SettingCard v-if="banAge" title="封号时长" description="从导入到被封隔了多久" raw content-class="px-0">
        <template #info>
          <p>只统计因条款封禁停用的账号：被封时间取用量记录里第一次条款封禁 403 的时间，记录被清理掉的算作找不到。</p>
          <p>按账号有没有登记过养号分两列，对比养号有没有用。这个功能上线前导入的账号都算没养过号。</p>
        </template>
        <table class="w-full text-[13px]">
          <thead>
            <tr class="border-b text-muted-foreground">
              <th class="px-6 py-2 text-left font-normal">时长</th>
              <th class="px-6 py-2 text-right font-normal">养过号</th>
              <th class="px-6 py-2 text-right font-normal">没养过号</th>
            </tr>
          </thead>
          <tbody class="tabular-nums">
            <tr v-for="b in banAge.buckets" :key="b.label" class="border-b">
              <td class="px-6 py-1.5">{{ b.label }}</td>
              <td :class="['px-6 py-1.5 text-right', !b.warmed && 'text-muted-foreground']">{{ b.warmed }}</td>
              <td :class="['px-6 py-1.5 text-right', !b.never && 'text-muted-foreground']">{{ b.never }}</td>
            </tr>
            <tr>
              <td class="px-6 py-1.5">中位存活</td>
              <td class="px-6 py-1.5 text-right">{{ medianText(banAge.warmed) }}</td>
              <td class="px-6 py-1.5 text-right">{{ medianText(banAge.never) }}</td>
            </tr>
          </tbody>
        </table>
        <p v-if="banAge.missing" class="px-6 pt-2 text-xs text-muted-foreground">另有 {{ banAge.missing }} 个被封账号找不到被封时间</p>
      </SettingCard>
    </SettingGrid>

    <!-- 恢复默认值只改表单，和其他修改一样要保存才生效 -->
    <div>
      <Button variant="outline" :disabled="isDefault" @click="restoreDefaults">恢复默认值</Button>
    </div>

    <UnsavedBar :dirty="dirty" :saving="saving" :problem="problem" @save="save" @discard="discard" />
  </div>
</template>

<script setup lang="ts">
import { Folder } from '@lucide/vue'
import type { Account } from '@/api/client'
import FilterButton from '@/components/FilterButton.vue'

// 账号的分组和标签，放在账号列表的邮箱下面（表格和手机卡片共用）：点分组、标签按它筛选，再点一次取消。
// 都没有时不占地方。group 是分组名称（未分组为空）。
defineProps<{ account: Account; group: string }>()
defineEmits<{ group: []; tag: [tag: string] }>()
</script>

<template>
  <div v-if="group || account.tags?.length" class="flex flex-wrap items-center gap-1.5 text-xs">
    <span v-if="group" class="inline-flex min-w-0 items-center gap-1 text-muted-foreground">
      <Folder class="size-3.5 shrink-0" />
      <FilterButton :label="group" dimension="分组" @click="$emit('group')" />
    </span>
    <FilterButton
      v-for="t in account.tags"
      :key="t"
      :label="t"
      dimension="标签"
      class="rounded-md bg-secondary px-1.5 py-0.5"
      @click="$emit('tag', t)"
    />
  </div>
</template>

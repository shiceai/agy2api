import type { RouteLocationRaw } from 'vue-router'
import type { OpsCheck, OpsCheckLevel } from '@/api/client'

// 运维页的文案：体检项、后台任务、数据目录里的文件。接口只给 id，名称和链接在这里，演示站和正式站共用。

// 体检项：名称和"去处理"的链接（没有链接的不显示）。
export const opsChecks: Record<string, { label: string; to?: RouteLocationRaw }> = {
  database: { label: '数据库' },
  disk: { label: '磁盘空间', to: { path: '/ops', query: { tab: 'storage' } } },
  accounts: { label: '账号', to: '/accounts' },
  pool_pause: { label: '号池暂停', to: '/' },
  proxies: { label: '代理', to: '/proxies' },
  tasks: { label: '后台任务', to: { path: '/ops', query: { tab: 'tasks' } } },
  notify: { label: '通知', to: { path: '/settings', query: { tab: 'notify' } } },
  admin_auth: { label: '管理口令' },
  migrations: { label: '数据库结构' },
}

export const checkLabel = (c: OpsCheck) => opsChecks[c.id]?.label ?? c.id

// 结论的排序（问题在前）和名称。
const levelRank: Record<OpsCheckLevel, number> = { error: 0, warn: 1, info: 2, ok: 3 }
export const levelText: Record<OpsCheckLevel, string> = { error: '错误', warn: '警告', info: '提示', ok: '正常' }
export const sortChecks = (list: OpsCheck[]) => [...list].sort((a, b) => levelRank[a.level] - levelRank[b.level])
// 需要处理的：警告和错误（提示不算）。
export const problems = (list: OpsCheck[]) => sortChecks(list.filter((c) => c.level === 'warn' || c.level === 'error'))

// 后台任务：名称、一行说明、对应的设置（有的才给）。
export const opsTasks: Record<string, { label: string; description: string; to?: RouteLocationRaw }> = {
  quota_refresh: { label: '额度刷新', description: '拉取各账号的模型额度和订阅', to: { path: '/settings', query: { tab: 'scheduling' } } },
  proxy_check: { label: '代理测试', description: '重测 24 小时内没测过的启用代理', to: '/proxies' },
  usage_purge: { label: '用量清理', description: '删除超过保留期的用量记录', to: { path: '/settings', query: { tab: 'data' } } },
  price_sync: { label: '价格同步', description: '从官方价格页同步模型价格', to: { path: '/settings', query: { tab: 'prices' } } },
  update_check: { label: '新版本检查', description: '查 GitHub 上的新版本' },
  hub_version: { label: '官方版本检查', description: '刷新 UA 构建表，查官方客户端版本' },
}

// 数据目录里认识的文件和目录。
export const dataFiles: Record<string, string> = {
  'agy2api.db': '数据库',
  'agy2api.db-wal': '数据库预写日志（WAL）',
  'agy2api.db-shm': 'WAL 索引',
  'agy2api.key': '加密密钥',
  backups: '升级前的数据库备份',
  upgrade: '在线升级的程序',
}

// 数据库里认识的表。
export const dbTables: Record<string, string> = {
  usage_records: '用量记录',
  request_bodies: '失败请求的正文',
  accounts: '账号',
  account_cooldowns: '账号冷却',
  api_keys: '密钥',
  proxies: '代理',
  model_prices: '模型价格',
  rejected_contexts: '被拒上下文',
  notify_channels: '通知渠道',
  settings: '设置',
  schema_migrations: '迁移记录',
}

export const deploymentText: Record<string, string> = { docker: 'Docker', systemd: 'systemd', binary: '直接运行' }

// fmtPercent 写百分比：小于 10 保留一位小数。null 写"不可用"。
export function fmtPercent(v: number | null | undefined): string {
  if (v == null) return '不可用'
  return v < 10 ? `${v.toFixed(1)}%` : `${Math.round(v)}%`
}

import { api, type Account, type WarmupParams, type WarmupState, type WarmupStatus } from '@/api/client'

// 新号养号：观察天数里按自然时间放开并发、拉近请求间隔，养完保持目标值，取消后回到普通调度。规则见后端 pool/warmup.go。

export const warmupStatusLabels: Record<WarmupStatus, string> = { warming: '养号中', completed: '已完成', cancelled: '已取消' }

// warmupLimited：养号中和已完成的账号受养号限制（已完成保持目标值），已取消的不受。
export function warmupLimited(w: WarmupState | undefined): w is WarmupState {
  return !!w && w.status !== 'cancelled'
}

// fmtInterval 是请求间隔的写法：0 写不限，不到 1 秒写毫秒，其余写秒（最多一位小数）。
export function fmtInterval(ms: number): string {
  if (ms <= 0) return '不限'
  if (ms < 1000) return `${ms} 毫秒`
  const s = ms / 1000
  return `${Number.isInteger(s) ? s : s.toFixed(1)} 秒`
}

// fmtDays 是观察天数的写法：整天写天，不足一天写小时。
export function fmtDays(days: number): string {
  if (days >= 1) return `${Number.isInteger(days) ? days : days.toFixed(1)} 天`
  return `${Math.round(days * 24 * 10) / 10} 小时`
}

export type WarmupAction = 'start' | 'complete' | 'cancel' | 'resume'

// warmupAccount 对单个账号做养号操作，返回最新的账号。start 不带参数时用默认参数。
export async function warmupAccount(id: number, action: WarmupAction, params?: WarmupParams): Promise<Account> {
  return (await api.post<{ account: Account }>(`/api/admin/accounts/${id}/warmup`, { action, params })).account
}

// WarmupForm 是养号参数在界面上的写法：间隔用秒（可带小数），接口用毫秒。
export interface WarmupForm {
  days: number
  initialConc: number
  targetConc: number
  initialSec: number
  targetSec: number
}

export function toWarmupForm(p: WarmupParams): WarmupForm {
  return {
    days: p.observation_days,
    initialConc: p.initial_concurrency,
    targetConc: p.target_concurrency,
    initialSec: p.initial_interval_ms / 1000,
    targetSec: p.target_interval_ms / 1000,
  }
}

export function fromWarmupForm(f: WarmupForm): WarmupParams {
  return {
    observation_days: f.days,
    initial_concurrency: Math.round(f.initialConc),
    target_concurrency: Math.round(f.targetConc),
    initial_interval_ms: Math.round(f.initialSec * 1000),
    target_interval_ms: Math.round(f.targetSec * 1000),
  }
}

// warmupProblem 和服务端的取值范围一致，先在界面上提示；没问题时为空串。
export function warmupProblem(f: WarmupForm): string {
  const ok = (v: number, lo: number, hi: number) => Number.isFinite(v) && v >= lo && v <= hi
  const checks: [boolean, string][] = [
    [ok(f.days, 0.01, 365), '观察天数应在 0.01～365 天'],
    [ok(f.initialConc, 1, 64), '初始并发应在 1～64'],
    [ok(f.targetConc, 0, 64), '目标并发应在 0～64，0 表示跟随账号的并发上限'],
    [!f.targetConc || f.targetConc >= f.initialConc, '目标并发不能小于初始并发'],
    [ok(f.initialSec, 0, 600) && ok(f.targetSec, 0, 600), '请求间隔应在 0～600 秒'],
    [f.targetSec <= f.initialSec, '目标间隔不能大于初始间隔'],
  ]
  return checks.find(([pass]) => !pass)?.[1] ?? ''
}

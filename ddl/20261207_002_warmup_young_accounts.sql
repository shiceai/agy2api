-- 升级时号龄不足 3 天（默认观察天数）的启用账号接着养号：起点取导入时间，参数用默认值（3 天里并发从 1 放到账号的上限，
-- 请求间隔从 30 秒降到 1 秒）。更老的账号保持未养号，不受养号限制。
UPDATE accounts
SET warmup_status = 'warming',
    warmup_started_at = created_at,
    warmup_config = '{"observation_days":3,"initial_concurrency":1,"target_concurrency":0,"initial_interval_ms":30000,"target_interval_ms":1000}'
WHERE status = 'enabled'
  AND warmup_status = ''
  AND created_at > CAST(strftime('%s', 'now') AS INTEGER) * 1000 - 3 * 86400000;

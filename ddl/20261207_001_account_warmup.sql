-- 新号养号（按观察天数逐步放开并发、拉近请求间隔）。warmup_status 是养号状态：'' 未养号，'warming' 养号中（满观察天数后
-- 按已完成算，不改这一列），'completed' 提前完成，'cancelled' 已取消。warmup_started_at 是观察起点（Unix 毫秒），
-- warmup_config 是开始养号时定下的参数（JSON：observation_days、initial_concurrency、target_concurrency、
-- initial_interval_ms、target_interval_ms）。
ALTER TABLE accounts ADD COLUMN warmup_status TEXT NOT NULL DEFAULT '';
ALTER TABLE accounts ADD COLUMN warmup_started_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE accounts ADD COLUMN warmup_config TEXT NOT NULL DEFAULT '';

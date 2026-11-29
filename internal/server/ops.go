package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/shiceai/agy2api/internal/config"
	"github.com/shiceai/agy2api/internal/notify"
	"github.com/shiceai/agy2api/internal/ops"
	"github.com/shiceai/agy2api/internal/store"
)

// 运维页：体检（逐项检查给结论）、服务和进程、主机指标、存储占用、后台任务。只在管理端打开运维页时读，
// 不碰请求的热路径；指标由后台每 opsSampleInterval 采样一次，最近一小时留在内存里。

// 后台任务的名称，也是运维页任务列表的顺序。
const (
	taskQuotaRefresh = "quota_refresh"
	taskProxyCheck   = "proxy_check"
	taskUsagePurge   = "usage_purge"
	taskPriceSync    = "price_sync"
	taskUpdateCheck  = "update_check"
	taskHubVersion   = "hub_version"
)

var taskOrder = []string{taskQuotaRefresh, taskProxyCheck, taskUsagePurge, taskPriceSync, taskUpdateCheck, taskHubVersion}

// taskNames 是体检说明里任务的写法。
var taskNames = map[string]string{
	taskQuotaRefresh: "额度刷新",
	taskProxyCheck:   "代理测试",
	taskUsagePurge:   "用量清理",
	taskPriceSync:    "价格同步",
	taskUpdateCheck:  "新版本检查",
	taskHubVersion:   "官方版本检查",
}

// alertTasks 是失败会影响服务的任务：连续失败 taskFailStreak 次时体检给警告。其余（连外网的价格同步、版本检查）
// 失败不影响请求，体检只给提示：受限的网络里它们常年连不上。
var alertTasks = map[string]bool{taskQuotaRefresh: true, taskProxyCheck: true, taskUsagePurge: true}

const (
	opsSampleInterval = 10 * time.Second
	opsSampleKeep     = 360 // 一小时
	taskFailStreak    = 2
	taskRunTimeout    = time.Minute

	// 磁盘剩余不到 10% 或不到 1 GB 时警告并通知（每天最多一次），不到 2% 或不到 200 MB 时体检给错误。
	diskLowRatio      = 0.10
	diskLowBytes      = 1 << 30
	diskCriticalRatio = 0.02
	diskCriticalBytes = 200 << 20
	diskThrottle      = 24 * time.Hour

	// 数据库读一次超过这么久算慢。
	dbSlow = time.Second
	// 这段时间内有用量写入失败时体检给警告（之后又写成功了也提示）。
	usageFailWindow = 24 * time.Hour

	// 存储页的表统计要扫一遍库文件，缓存 storageStatsMaxAge；手动刷新 storageRefreshMin 内不重复扫。
	storageStatsMaxAge = 5 * time.Minute
	storageRefreshMin  = 10 * time.Second
	storageStatsLimit  = 30 * time.Second
)

// 体检结论：正常、提示（不影响服务，知道一下）、警告、错误。
const (
	checkOK    = "ok"
	checkInfo  = "info"
	checkWarn  = "warn"
	checkError = "error"
)

// opsCheck 是一项体检。名称和"去处理"的链接由管理端按 ID 给。
type opsCheck struct {
	ID     string `json:"id"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
}

// startOps 登记后台任务、启动指标采样。在 NewService 里、各后台任务启动之前调用。
func (s *Service) startOps(ctx context.Context) {
	s.startedAt = time.Now()
	s.prices.SetTask(ctx, s.tasks.Get(taskPriceSync))
	if !s.cfg.PriceSync {
		s.tasks.Get(taskPriceSync).SetDisabled("已关闭价格同步（AGY2API_PRICE_SYNC=off）")
	}
	s.tasks.Get(taskPriceSync).SetRun(func(ctx context.Context) error {
		_, err := s.prices.Sync(ctx)
		return err
	})
	s.upgrade.SetTask(s.tasks.Get(taskUpdateCheck))
	s.tasks.Get(taskUpdateCheck).SetRun(func(ctx context.Context) error { return s.upgrade.Check(ctx, 10*time.Second) })
	hub := s.tasks.Get(taskHubVersion)
	hub.SetInterval(hubVersionCheckInterval)
	hub.SetRun(func(context.Context) error { return s.runHubCheck() })
	s.tasks.Get(taskProxyCheck).SetInterval(egressRecheck)
	s.restorePurgeTask(ctx)

	s.sampler = ops.NewSampler(s.cfg.DataDir, opsSampleInterval, opsSampleKeep, func(snap ops.Snapshot) { s.checkDiskSpace(snap.Disk) })
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		s.sampler.Run(s.bgStop)
	}()
}

// diskLevel 判断磁盘剩余空间：正常、不足（警告）、快用完（错误）。
func diskLevel(d *ops.Disk) string {
	if d == nil || d.Total <= 0 {
		return checkOK
	}
	ratio := float64(d.Avail) / float64(d.Total)
	switch {
	case ratio < diskCriticalRatio || d.Avail < diskCriticalBytes:
		return checkError
	case ratio < diskLowRatio || d.Avail < diskLowBytes:
		return checkWarn
	}
	return checkOK
}

// checkDiskSpace 在每次采样后检查磁盘空间，不足时通知（同一件事每天最多一次，由通知限频保证）。
func (s *Service) checkDiskSpace(d *ops.Disk) {
	if diskLevel(d) == checkOK {
		return
	}
	s.notifier.Notify(notify.Message{
		Event: notify.EventDiskLow, Title: "磁盘空间不足",
		Fields: []notify.Field{
			{Label: "数据目录", Value: d.Path},
			{Label: "剩余", Value: diskText(d)},
			{Label: "影响", Value: "空间用完后数据库写不进去，用量记录和设置会保存失败"},
		},
		Key: notify.EventDiskLow, Throttle: diskThrottle,
	})
}

// diskText 写成"1.2 GB（共 20 GB 的 6%）"。
func diskText(d *ops.Disk) string {
	return fmt.Sprintf("%s（共 %s 的 %.0f%%）", bytesText(d.Avail), bytesText(d.Total), float64(d.Avail)/float64(d.Total)*100)
}

// bytesText 把字节数写成 KB、MB、GB、TB，保留一位小数。
func bytesText(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v, i := float64(n)/unit, 0
	for v >= unit && i < 3 {
		v /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", v, []string{"KB", "MB", "GB", "TB"}[i])
}

// opsChecks 逐项体检。各项只读内存或小表（账号、代理、通知渠道），能在每次打开概览时跑。
func (s *Service) opsChecks(ctx context.Context) []opsCheck {
	return []opsCheck{
		s.checkOpsDatabase(ctx),
		s.checkOpsDisk(),
		s.checkOpsAccounts(ctx),
		s.checkOpsPoolPause(),
		s.checkOpsProxies(ctx),
		s.checkOpsTasks(),
		s.checkOpsNotify(ctx),
		s.checkOpsAdminAuth(),
		s.checkOpsMigrations(),
	}
}

func (s *Service) checkOpsDatabase(ctx context.Context) opsCheck {
	c := opsCheck{ID: "database", Level: checkOK}
	start := time.Now()
	if err := s.store.Ping(ctx); err != nil {
		c.Level, c.Detail = checkError, "读不了数据库："+err.Error()
		return c
	}
	took := time.Since(start)
	w := s.relay.UsageWriteStatus()
	switch {
	case !w.LastErrorAt.IsZero() && w.LastErrorAt.After(w.LastOKAt):
		c.Level, c.Detail = checkError, "用量记录写入失败："+w.LastError
	case !w.LastErrorAt.IsZero() && time.Since(w.LastErrorAt) < usageFailWindow:
		c.Level, c.Detail = checkWarn, fmt.Sprintf("启动以来有 %d 条用量记录没写进去，最近一次：%s", w.Failed+w.Dropped, w.LastError)
	case took > dbSlow:
		c.Level, c.Detail = checkWarn, fmt.Sprintf("数据库响应慢：读一次用了 %.1f 秒", took.Seconds())
	default:
		c.Detail = fmt.Sprintf("读取 %d ms", max(took.Milliseconds(), 1))
		if !w.LastOKAt.IsZero() {
			c.Detail += "，用量记录写入正常"
		}
	}
	return c
}

func (s *Service) checkOpsDisk() opsCheck {
	c := opsCheck{ID: "disk", Level: checkOK}
	d := s.sampler.LatestDisk()
	if d == nil {
		c.Level, c.Detail = checkInfo, "读不到数据目录所在磁盘的容量"
		return c
	}
	switch c.Level = diskLevel(d); c.Level {
	case checkError:
		c.Detail = "磁盘空间快用完了：剩余 " + diskText(d)
	case checkWarn:
		c.Detail = "磁盘空间不足：剩余 " + diskText(d)
	default:
		c.Detail = "剩余 " + diskText(d)
	}
	return c
}

func (s *Service) checkOpsAccounts(ctx context.Context) opsCheck {
	c := opsCheck{ID: "accounts", Level: checkOK}
	accounts, err := s.store.ListAccounts(ctx, s.enc)
	if err != nil {
		c.Level, c.Detail = checkError, "读取账号失败："+err.Error()
		return c
	}
	ready := 0
	for _, a := range accounts {
		if a.Enabled() && a.ProjectID != "" {
			ready++
		}
	}
	switch {
	case len(accounts) == 0:
		c.Level, c.Detail = checkError, "还没有账号，请求都会失败"
	case ready == 0:
		c.Level, c.Detail = checkError, fmt.Sprintf("没有可用账号：%d 个账号都已停用或没同步", len(accounts))
	default:
		c.Detail = fmt.Sprintf("可用 %d 个，共 %d 个", ready, len(accounts))
	}
	return c
}

func (s *Service) checkOpsPoolPause() opsCheck {
	c := opsCheck{ID: "pool_pause", Level: checkOK}
	if p := s.relay.PoolPause(); p != nil {
		c.Level, c.Detail = checkWarn, "账号被条款封禁后号池暂停中，所有请求返回 503"
		return c
	}
	if s.relay.Policy().TOSPause {
		c.Detail = "未暂停，封禁保护已开启"
	} else {
		c.Detail = "未暂停"
	}
	return c
}

func (s *Service) checkOpsProxies(ctx context.Context) opsCheck {
	c := opsCheck{ID: "proxies", Level: checkOK}
	proxies, err := s.store.ListProxies(ctx, s.enc)
	if err != nil {
		c.Level, c.Detail = checkError, "读取代理失败："+err.Error()
		return c
	}
	var enabled int
	var failed []string
	for _, p := range proxies {
		if p.Status != store.StatusEnabled {
			continue
		}
		enabled++
		if p.CheckError != "" {
			failed = append(failed, proxyLabel(p))
		}
	}
	switch {
	case enabled == 0:
		c.Detail = "没有启用的代理"
	case len(failed) > 0:
		c.Level, c.Detail = checkWarn, fmt.Sprintf("%d 个代理最近测试没通过：%s", len(failed), joinNames(failed, 3))
	default:
		c.Detail = fmt.Sprintf("%d 个启用的代理最近测试都通过了", enabled)
	}
	return c
}

// joinNames 用顿号连起前 n 个名称，多的写"等"。
func joinNames(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, "、")
	}
	return strings.Join(names[:n], "、") + " 等"
}

func (s *Service) checkOpsTasks() opsCheck {
	c := opsCheck{ID: "tasks", Level: checkOK, Detail: "运行正常"}
	var warn, info []string
	for _, v := range s.tasks.Views() {
		if v.Disabled != "" || v.Streak == 0 {
			continue
		}
		name := taskNames[v.Name]
		if alertTasks[v.Name] && v.Streak >= taskFailStreak {
			warn = append(warn, fmt.Sprintf("%s连续失败 %d 次：%s", name, v.Streak, v.LastError))
		} else if !alertTasks[v.Name] {
			info = append(info, name)
		}
	}
	switch {
	case len(warn) > 0:
		c.Level, c.Detail = checkWarn, strings.Join(warn, "；")
	case len(info) > 0:
		c.Level, c.Detail = checkInfo, strings.Join(info, "、")+"最近失败，不影响请求"
	}
	return c
}

func (s *Service) checkOpsNotify(ctx context.Context) opsCheck {
	c := opsCheck{ID: "notify", Level: checkOK}
	channels, err := s.store.ListNotifyChannels(ctx, s.enc)
	if err != nil {
		c.Level, c.Detail = checkError, "读取通知渠道失败："+err.Error()
		return c
	}
	var enabled int
	var failing []string
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		enabled++
		if ch.LastError != "" {
			failing = append(failing, ch.Name)
		}
	}
	switch {
	case enabled == 0 && s.relay.Policy().TOSPause:
		c.Level, c.Detail = checkWarn, "开了封禁保护但没有启用的通知渠道：号池暂停时收不到通知"
	case enabled == 0:
		c.Level, c.Detail = checkInfo, "没有启用的通知渠道：账号被封、没号可用时收不到通知"
	case len(failing) > 0:
		c.Level, c.Detail = checkWarn, fmt.Sprintf("%s 最近一次发送失败", joinNames(failing, 3))
	default:
		c.Detail = fmt.Sprintf("%d 个渠道，最近发送正常", enabled)
	}
	return c
}

func (s *Service) checkOpsAdminAuth() opsCheck {
	c := opsCheck{ID: "admin_auth", Level: checkOK}
	switch {
	case s.cfg.AllowNoAdminAuth:
		c.Level, c.Detail = checkWarn, "管理端没有口令（AGY2API_ALLOW_NO_ADMIN_AUTH），只适合本机开发"
	case config.AdminPasswordWeakness(s.cfg.AdminPassword) != "":
		c.Level, c.Detail = checkWarn, "管理口令太弱："+config.AdminPasswordWeakness(s.cfg.AdminPassword)
	case len(s.adminAllow) > 0:
		c.Detail = "已设置管理口令，只允许白名单地址访问"
	default:
		c.Detail = "已设置管理口令"
	}
	return c
}

func (s *Service) checkOpsMigrations() opsCheck {
	c := opsCheck{ID: "migrations", Level: checkOK, Detail: "数据库结构和当前程序一致"}
	if unknown := s.store.UnknownMigrations(); len(unknown) > 0 {
		c.Level = checkError
		c.Detail = fmt.Sprintf("数据库被更新的版本改过结构（%d 个当前程序不认识的迁移），当前程序可能不兼容", len(unknown))
	}
	return c
}

// opsServiceView 是服务信息。
type opsServiceView struct {
	Version     string   `json:"version"`
	BaseVersion string   `json:"base_version,omitempty"`
	Deployment  string   `json:"deployment"`
	StartedAt   int64    `json:"started_at"`
	GoVersion   string   `json:"go_version"`
	OS          string   `json:"os"`
	Arch        string   `json:"arch"`
	PID         int      `json:"pid"`
	DataDir     string   `json:"data_dir"`
	Addrs       []string `json:"addrs"`
	GOMAXPROCS  int      `json:"gomaxprocs"`
}

// opsStatusView 是运维页"状态"标签的数据。
type opsStatusView struct {
	Checks           []opsCheck     `json:"checks"`
	Service          opsServiceView `json:"service"`
	Metrics          ops.Snapshot   `json:"metrics"`
	History          []ops.Point    `json:"history"`
	SampleIntervalMs int64          `json:"sample_interval_ms"`
}

func (s *Service) adminOpsStatus(w http.ResponseWriter, r *http.Request) {
	up := s.upgrade.View()
	dir, err := filepath.Abs(s.cfg.DataDir)
	if err != nil {
		dir = s.cfg.DataDir
	}
	snap, history := s.sampler.Latest()
	writeJSON(w, http.StatusOK, opsStatusView{
		Checks: s.opsChecks(r.Context()),
		Service: opsServiceView{
			Version: up.Version, BaseVersion: up.BaseVersion, Deployment: up.Deployment,
			StartedAt: s.startedAt.UnixMilli(), GoVersion: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH,
			PID: os.Getpid(), DataDir: dir, Addrs: s.cfg.Addrs, GOMAXPROCS: runtime.GOMAXPROCS(0),
		},
		Metrics:          snap,
		History:          history,
		SampleIntervalMs: s.sampler.Interval().Milliseconds(),
	})
}

// adminOpsChecks 只返回体检结果，概览页用它判断要不要提示。
func (s *Service) adminOpsChecks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"checks": s.opsChecks(r.Context())})
}

// opsFile 是数据目录里的一项：文件给大小，子目录（升级备份、在线升级的程序）给里面文件的合计。
type opsFile struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Bytes int64  `json:"bytes"`
	Files int    `json:"files,omitempty"`
	MTime int64  `json:"mtime"`
}

// opsStorageView 是运维页"存储"标签的数据。
type opsStorageView struct {
	Disk      *ops.Disk         `json:"disk"`
	Files     []opsFile         `json:"files"`
	Pages     store.PageStats   `json:"pages"`
	Tables    []store.TableStat `json:"tables"`
	TablesAt  int64             `json:"tables_at"`
	Retention retentionSettings `json:"retention"`
}

// storageStats 缓存表统计（要扫一遍库文件）。
type storageStats struct {
	mu     sync.Mutex
	at     time.Time
	tables []store.TableStat
}

// tableStats 返回表统计：缓存超过 storageStatsMaxAge，或要求刷新且距上次超过 storageRefreshMin 时重新扫。
func (s *Service) tableStats(ctx context.Context, refresh bool) ([]store.TableStat, time.Time, error) {
	c := &s.storage
	c.mu.Lock()
	defer c.mu.Unlock()
	age := time.Since(c.at)
	if c.tables != nil && age < storageStatsMaxAge && (!refresh || age < storageRefreshMin) {
		return c.tables, c.at, nil
	}
	ctx, cancel := context.WithTimeout(ctx, storageStatsLimit)
	defer cancel()
	tables, err := s.store.TableStats(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	c.tables, c.at = tables, time.Now()
	return c.tables, c.at, nil
}

// dataDirFiles 列出数据目录第一层：文件给大小，子目录给里面所有文件的合计。
func dataDirFiles(dir string) ([]opsFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]opsFile, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		f := opsFile{Name: e.Name(), Dir: e.IsDir(), MTime: info.ModTime().UnixMilli()}
		if e.IsDir() {
			_ = filepath.WalkDir(filepath.Join(dir, e.Name()), func(_ string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if fi, err := d.Info(); err == nil {
					f.Bytes += fi.Size()
					f.Files++
				}
				return nil
			})
		} else {
			f.Bytes = info.Size()
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) adminOpsStorage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	files, err := dataDirFiles(s.cfg.DataDir)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "读取数据目录失败："+err.Error())
		return
	}
	pages, err := s.store.Pages(ctx)
	if err != nil {
		adminError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tables, at, err := s.tableStats(ctx, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		adminError(w, http.StatusInternalServerError, "统计各表占用失败："+err.Error())
		return
	}
	disk := s.sampler.LatestDisk()
	writeJSON(w, http.StatusOK, opsStorageView{Disk: disk, Files: files, Pages: pages, Tables: tables, TablesAt: at.UnixMilli(),
		Retention: s.retentionSettings(ctx)})
}

func (s *Service) adminOpsTasks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tasks": s.tasks.Views()})
}

// adminRunOpsTask 立即运行一个任务（价格同步、新版本检查、官方版本检查），等它跑完返回任务列表；
// 任务自己的失败写在任务的结果里，不当作接口错误。
func (s *Service) adminRunOpsTask(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	task := s.tasks.Get(name)
	if task == nil {
		adminError(w, http.StatusNotFound, "没有这个任务")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), taskRunTimeout)
	defer cancel()
	if err := task.Run(ctx); err != nil {
		if errors.Is(err, ops.ErrTaskRunning) {
			adminError(w, http.StatusConflict, err.Error())
			return
		}
		if !task.View().CanRun {
			adminError(w, http.StatusBadRequest, err.Error())
			return
		}
		slog.WarnContext(ctx, "手动运行后台任务失败", "task", name, "err", err)
	}
	s.adminOpsTasks(w, r)
}

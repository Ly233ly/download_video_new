package service

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Ly233ly/download_video_new/internal/adapter"
	"github.com/Ly233ly/download_video_new/internal/diagnostics"
)

// 站点适配器列表（[04 §3.2] 的 `SitesList` → `SiteRuleView[]`、[09 §3.5] 的「站点适配器」卡片）。
//
// 核对状态的判定规则以 [14] 为准、界面不另定阈值（[09 §3.5]）：
// 无 `updatedFor` = 尚未核对；距今超过 [adapterStaleMonths] 个月 = 可能过期；其余 = 已核对。
// 三个取值直接用 [internal/diagnostics] 的投影常量——同一套事实只有一处定义。

// adapterStaleMonths 是「可能过期」的期限（[14 §12] SA4 的口径，2026-12-13 定为 12 个月）。
const adapterStaleMonths = 12

// SiteRuleView 是一个适配器的只读投影（[04 §3.3]）。
//
// **不含声明文件路径**（[09 §3.5] 的「明确不显示」列），也不含主机清单本身——
// 只给主机规则**数量**。
type SiteRuleView struct {
	// ID 是适配器 id（等于它的目录名）。
	ID string `json:"id"`
	// Name 是界面展示名。
	Name string `json:"name"`
	// UpdatedFor 是最后按真实页面核对的时间（`YYYY-MM`）；从未核对为 null。
	UpdatedFor *string `json:"updatedFor"`
	// IsGeneric 表示它是不是通用兜底声明。
	IsGeneric bool `json:"isGeneric"`
	// HostRuleCount 是 `match.hosts` 的条数。
	HostRuleCount int `json:"hostRuleCount"`
	// ReviewStatus 取 `reviewed` / `unreviewed` / `maybe_stale`。
	ReviewStatus string `json:"reviewStatus"`
}

var (
	// updatedForMonth 匹配 `YYYY-MM`。
	updatedForMonth = regexp.MustCompile(`^(\d{4})-(\d{2})$`)
	// updatedForDay 匹配 `YYYY-MM-DD`（容忍有人写了完整日期）。
	updatedForDay = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// SitesList 返回全部站点适配器的核对投影（[04 §3.2]）。
//
// 适配器集合未装配时**明确报错**：返回空列表会被界面读成「一个适配器都没有」，
// 与「本机根本没加载到声明」是两回事（[12 §3.3] 的不静默降级）。
func (s *Service) SitesList(_ context.Context) ([]SiteRuleView, error) {
	if s.adapters == nil {
		return nil, &Error{Code: CodeInternal, Message: "站点适配器未接入"}
	}

	decls := s.adapters.All()
	now := s.now()
	views := make([]SiteRuleView, 0, len(decls))
	for i := range decls {
		decl := &decls[i]
		views = append(views, SiteRuleView{
			ID:            decl.ID,
			Name:          decl.Name,
			UpdatedFor:    decl.UpdatedFor,
			IsGeneric:     decl.ID == adapter.GenericID,
			HostRuleCount: len(decl.Match.Hosts),
			ReviewStatus:  adapterReviewStatus(decl.UpdatedFor, now),
		})
	}
	return views, nil
}

// adapterReviewStatus 按 [14] 判定核对状态（[09 §3.5]：界面不另定阈值）。
func adapterReviewStatus(updatedFor *string, now time.Time) string {
	if updatedFor == nil {
		return diagnostics.AdapterUnreviewed
	}
	checked, ok := parseUpdatedFor(strings.TrimSpace(*updatedFor))
	if !ok {
		// 写法不认识就不猜：按「尚未核对」呈现，宁可保守也不谎报「已核对」。
		return diagnostics.AdapterUnreviewed
	}
	months := (now.Year()-checked.Year())*12 + int(now.Month()) - int(checked.Month())
	if months > adapterStaleMonths {
		return diagnostics.AdapterMaybeStale
	}
	return diagnostics.AdapterReviewed
}

// parseUpdatedFor 解析 `updatedFor`（`YYYY-MM` 或 `YYYY-MM-DD`）。
//
// `YYYY-MM` 按**月末**算：核对发生在那个月的任意一天，按月初算会让「本月刚核对」
// 立刻变成「可能过期」。解析不出来返回 false。
func parseUpdatedFor(value string) (time.Time, bool) {
	if matched := updatedForMonth.FindStringSubmatch(value); matched != nil {
		year, yearErr := strconv.Atoi(matched[1])
		month, monthErr := strconv.Atoi(matched[2])
		if yearErr != nil || monthErr != nil || month < 1 || month > 12 {
			return time.Time{}, false
		}
		// time.Date 会把越界的日归一化：(month+1, 0) 即该月最后一天。
		return time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.Local), true
	}
	if updatedForDay.MatchString(value) {
		parsed, err := time.ParseInLocation("2006-01-02", value, time.Local)
		if err != nil {
			return time.Time{}, false
		}
		return parsed, true
	}
	return time.Time{}, false
}

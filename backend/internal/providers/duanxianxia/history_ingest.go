package duanxianxia

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"easy-stock/backend/internal/foundation"
)

// RotationFetcher retrieves the complete multi-day Kaipanla theme ranking matrix.
type RotationFetcher interface {
	FetchRotation(ctx context.Context) (Rotation, error)
}

// LeadersFetcher retrieves one theme's leader stocks across all reported dates.
type LeadersFetcher interface {
	FetchLeaders(ctx context.Context, plateCode string) (map[string][]Leader, error)
}

// IndustryHistorySource reconstructs historical industry board metrics.
type IndustryHistorySource interface {
	IndustryHistory(ctx context.Context, tradeDates []string) (map[string][]foundation.MarketIndustryMomentum, error)
}

type HistoryIngestConfig struct {
	Days        int
	Date        string
	Force       bool
	Concurrency int
	Now         func() time.Time
	Location    *time.Location
}

type HistoryDayFailure struct {
	TradeDate string   `json:"trade_date"`
	Reasons   []string `json:"reasons"`
}

type HistoryIngestSummary struct {
	Requested  int                 `json:"requested"`
	Targets    []string            `json:"targets"`
	Skipped    []string            `json:"skipped"`
	Unsealed   []string            `json:"unsealed"`
	Complete   []string            `json:"complete"`
	Incomplete []HistoryDayFailure `json:"incomplete"`
}

func (summary HistoryIngestSummary) HasFailures() bool {
	return len(summary.Incomplete) > 0
}

const (
	DefaultHistoryDays        = 20
	MaxHistoryDays            = 20
	DefaultHistoryConcurrency = 4
	historyCloseMinute        = 15*60 + 30
)

// IngestHistory persists the latest N closed Kaipanla trading days into the
// theme history table. Existing complete days are skipped; incomplete days
// reuse any previously loaded themes or industry rows and retry the gaps.
func IngestHistory(
	ctx context.Context,
	rotationFetcher RotationFetcher,
	leadersFetcher LeadersFetcher,
	industry IndustryHistorySource,
	store *Store,
	config HistoryIngestConfig,
) (HistoryIngestSummary, error) {
	days := config.Days
	if days <= 0 {
		days = DefaultHistoryDays
	}
	if days > MaxHistoryDays {
		return HistoryIngestSummary{}, fmt.Errorf("days must be between 1 and %d: upstream only provides %d trading days", MaxHistoryDays, MaxHistoryDays)
	}
	concurrency := config.Concurrency
	if concurrency <= 0 {
		concurrency = DefaultHistoryConcurrency
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	location := config.Location
	if location == nil {
		location = foundation.AStockLocation
	}
	if rotationFetcher == nil || leadersFetcher == nil || store == nil {
		return HistoryIngestSummary{}, fmt.Errorf("history ingest requires rotation, leaders, and store")
	}

	rotation, err := rotationFetcher.FetchRotation(ctx)
	if err != nil {
		return HistoryIngestSummary{}, err
	}
	requestedDate := strings.TrimSpace(config.Date)
	force := config.Force || requestedDate != ""
	dates := append([]string(nil), rotation.TradeDates...)
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	summary := HistoryIngestSummary{Requested: days}
	if requestedDate != "" {
		if _, err := time.Parse(time.DateOnly, requestedDate); err != nil {
			return summary, fmt.Errorf("invalid history trade date %q", requestedDate)
		}
		if _, ok := rotation.themesOn(requestedDate); !ok {
			return summary, fmt.Errorf("trade date %s is not in the latest %d-day rotation matrix", requestedDate, MaxHistoryDays)
		}
		dates = []string{requestedDate}
		summary.Requested = 1
	} else if len(dates) > days {
		dates = dates[:days]
	}

	status, err := store.HistoryStatus(ctx)
	if err != nil {
		return summary, err
	}
	currentTime := now()
	targets := make([]string, 0, len(dates))
	for _, date := range dates {
		closed, closedErr := historyDateClosed(date, currentTime, location)
		if closedErr != nil {
			return summary, closedErr
		}
		if !closed {
			summary.Unsealed = append(summary.Unsealed, date)
			continue
		}
		if !force && status[date] {
			summary.Skipped = append(summary.Skipped, date)
			continue
		}
		targets = append(targets, date)
	}
	summary.Targets = targets
	if len(targets) == 0 {
		return summary, nil
	}

	existing := map[string]HistoryDay{}
	existingThemes := map[string]map[string]Theme{}
	if !force {
		for _, date := range targets {
			if _, present := status[date]; !present {
				continue
			}
			day, _, exists, loadErr := store.LoadHistoryDay(ctx, date)
			if loadErr != nil {
				return summary, loadErr
			}
			if exists {
				existing[date] = day
				existingThemes[date] = map[string]Theme{}
				for _, theme := range day.Themes {
					existingThemes[date][theme.Code] = theme
				}
			}
		}
	}

	rotationThemes := map[string][]Theme{}
	for _, date := range targets {
		themes, ok := rotation.themesOn(date)
		if !ok {
			rotationThemes[date] = nil
			continue
		}
		rotationThemes[date] = themes
	}

	leaderCodes := map[string]struct{}{}
	for _, date := range targets {
		for _, theme := range rotationThemes[date] {
			loadedTheme, ok := existingThemes[date][theme.Code]
			if ok && loadedTheme.LeadersLoaded {
				continue
			}
			leaderCodes[theme.Code] = struct{}{}
		}
	}
	codes := make([]string, 0, len(leaderCodes))
	for code := range leaderCodes {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	leadersByTheme := map[string]map[string][]Leader{}
	leaderErrors := map[string]error{}
	if len(codes) > 0 {
		var mu sync.Mutex
		var wg sync.WaitGroup
		semaphore := make(chan struct{}, min(concurrency, len(codes)))
		for _, code := range codes {
			code := code
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case semaphore <- struct{}{}:
					defer func() { <-semaphore }()
				case <-ctx.Done():
					mu.Lock()
					leaderErrors[code] = ctx.Err()
					mu.Unlock()
					return
				}
				result, fetchErr := leadersFetcher.FetchLeaders(ctx, code)
				mu.Lock()
				defer mu.Unlock()
				if fetchErr != nil {
					leaderErrors[code] = fetchErr
					return
				}
				leadersByTheme[code] = result
			}()
		}
		wg.Wait()
	}

	industryDates := make([]string, 0, len(targets))
	for _, date := range targets {
		if len(existing[date].Industry) == 0 {
			industryDates = append(industryDates, date)
		}
	}
	fetchedIndustry := map[string][]foundation.MarketIndustryMomentum{}
	var industryErr error
	if len(industryDates) > 0 {
		if industry == nil {
			industryErr = fmt.Errorf("industry history source is unavailable")
		} else {
			fetchedIndustry, industryErr = industry.IndustryHistory(ctx, industryDates)
		}
	}

	for _, date := range targets {
		themes := rotationThemes[date]
		reasons := []string{}
		if themes == nil {
			reasons = append(reasons, fmt.Sprintf("轮动矩阵缺少 %s 的题材数据", date))
		}
		hydrated := make([]Theme, 0, len(themes))
		for _, theme := range themes {
			clone := theme
			if stored, ok := existingThemes[date][theme.Code]; ok && stored.LeadersLoaded {
				clone.Leaders = stored.Leaders
				clone.LeadersLoaded = true
				clone.NoLeaders = len(stored.Leaders) == 0
				hydrated = append(hydrated, clone)
				continue
			}
			if fetchErr, failed := leaderErrors[theme.Code]; failed {
				reasons = append(reasons, fmt.Sprintf("题材 %s(%s) 龙一至龙五拉取失败: %v", theme.Name, theme.Code, fetchErr))
				clone.LeadersLoaded = false
				hydrated = append(hydrated, clone)
				continue
			}
			leaders, present := leadersByTheme[theme.Code][date]
			if !present {
				reasons = append(reasons, fmt.Sprintf("题材 %s(%s) 缺少 %s 的龙一至龙五", theme.Name, theme.Code, date))
				clone.LeadersLoaded = false
				hydrated = append(hydrated, clone)
				continue
			}
			clone.Leaders = leaders
			clone.LeadersLoaded = true
			clone.NoLeaders = len(leaders) == 0
			hydrated = append(hydrated, clone)
		}

		industryItems := existing[date].Industry
		if len(industryItems) == 0 {
			if industryErr != nil {
				reasons = append(reasons, fmt.Sprintf("行业指标拉取失败: %v", industryErr))
			} else if items := fetchedIndustry[date]; len(items) > 0 {
				industryItems = items
			} else {
				reasons = append(reasons, "行业指标为空")
			}
		}

		day := HistoryDay{
			TradeDate: date,
			FetchedAt: currentTime,
			Themes:    hydrated,
			Industry:  industryItems,
		}
		complete := len(reasons) == 0 && len(hydrated) > 0
		if len(hydrated) == 0 {
			reasons = append(reasons, "当日题材榜为空")
		}
		if force && !complete && status[date] {
			// Never downgrade a previously complete row after a failed forced refresh.
			summary.Incomplete = append(summary.Incomplete, HistoryDayFailure{TradeDate: date, Reasons: append([]string{"强制重抓失败，保留原有完整数据"}, reasons...)})
			continue
		}
		if saveErr := store.SaveHistoryDay(ctx, day, complete); saveErr != nil {
			return summary, saveErr
		}
		if complete {
			summary.Complete = append(summary.Complete, date)
		} else {
			summary.Incomplete = append(summary.Incomplete, HistoryDayFailure{TradeDate: date, Reasons: reasons})
		}
	}
	return summary, nil
}

func historyDateClosed(date string, now time.Time, location *time.Location) (bool, error) {
	day, err := time.ParseInLocation(time.DateOnly, date, location)
	if err != nil {
		return false, fmt.Errorf("invalid history trade date %q", date)
	}
	local := now.In(location)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	if day.Before(today) {
		return true, nil
	}
	if day.After(today) {
		return false, nil
	}
	return local.Hour()*60+local.Minute() >= historyCloseMinute, nil
}

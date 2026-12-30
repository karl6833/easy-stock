package sector

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"easy-stock/backend/internal/foundation"
	"easy-stock/backend/internal/providers/duanxianxia"
)

var ErrHistoryUnavailable = errors.New("theme history is not available")

// RadarHistorySource exposes persisted per-day theme history rows.
type RadarHistorySource interface {
	HistoricalDay(ctx context.Context, tradeDate string) (duanxianxia.HistoryDay, bool, bool, error)
	HistoryDates(ctx context.Context, limit int) ([]string, error)
}

// RadarHistoryKLineProvider supplies daily bars used to reconstruct
// historical leader quotes as of a selected trade date.
type RadarHistoryKLineProvider interface {
	KLine(ctx context.Context, symbol string, period string, limit int) ([]foundation.KLine, error)
}

// HistoryDates returns the most recent persisted historical trade dates.
func (p *RadarProvider) HistoryDates(ctx context.Context, limit int) ([]string, error) {
	history, ok := p.source.(RadarHistorySource)
	if !ok {
		return nil, nil
	}
	return history.HistoryDates(ctx, limit)
}

// HistoricalOverviews replays one persisted historical trade date from the
// local history table. It never triggers upstream refreshes and never writes
// to the live progression cache.
func (p *RadarProvider) HistoricalOverviews(ctx context.Context, tradeDate string) ([]foundation.ThemeOverview, foundation.SourceMeta, error) {
	start := time.Now()
	tradeDate = strings.TrimSpace(tradeDate)
	if _, err := time.Parse(time.DateOnly, tradeDate); err != nil {
		return nil, foundation.SourceMeta{}, fmt.Errorf("invalid trade_date %q", tradeDate)
	}
	history, ok := p.source.(RadarHistorySource)
	if !ok {
		return nil, foundation.SourceMeta{}, ErrHistoryUnavailable
	}
	day, complete, exists, err := history.HistoricalDay(ctx, tradeDate)
	if err != nil {
		return nil, foundation.SourceMeta{}, err
	}
	if !exists {
		return nil, foundation.SourceMeta{}, fmt.Errorf("%w: %s 尚未入库，请先运行 theme-history-ingest", ErrHistoryUnavailable, tradeDate)
	}
	if len(day.Themes) == 0 {
		return nil, foundation.SourceMeta{}, fmt.Errorf("%w: %s 题材数据为空", ErrHistoryUnavailable, tradeDate)
	}
	snapshot := duanxianxia.Snapshot{
		ID:        duanxianxia.HistoricalSnapshotID(tradeDate),
		TradeDate: day.TradeDate,
		FetchedAt: day.FetchedAt,
		Themes:    day.Themes,
	}
	themes := append([]duanxianxia.Theme(nil), day.Themes...)
	sort.SliceStable(themes, func(i, j int) bool { return themes[i].Rank < themes[j].Rank })
	quotes := p.historicalQuoteLookup(ctx, themes, tradeDate)
	kaipanlaItems := p.buildKaipanlaRadarOverviews(snapshot, themes, quotes, nil, 0)

	industryItems := []foundation.ThemeOverview{}
	if len(day.Industry) > 0 {
		industryMeta := foundation.SourceMeta{
			Source:          "tencent:industry-history",
			AvailableFields: []string{"change_percent", "five_day_change_percent", "twenty_day_change_percent"},
			FetchedAt:       day.FetchedAt,
			TradeDate:       tradeDate,
		}
		industryItems = buildIndustryRadarOverviews(day.Industry, industryMeta, p.now())
	}
	items := rankAndSelectRadarOverviews(mergeRadarOverviews(industryItems, kaipanlaItems), p.fallbackFill)
	notes := []string{"历史回放：当日/5日强度按开盘啦排名、强度与上榜持续性计算，不含实时成分股强度"}
	if len(day.Industry) == 0 {
		notes = append(notes, "行业指标缺失")
	}
	if !complete {
		notes = append(notes, "该交易日历史数据尚未完整入库")
	}
	meta := foundation.SourceMeta{
		Source:         "theme-radar:history",
		SourceURL:      duanxianxia.RotationPageURL,
		FetchedAt:      time.Now(),
		TradeDate:      tradeDate,
		SnapshotID:     snapshot.ID,
		FallbackReason: strings.Join(notes, "；"),
		LatencyMS:      time.Since(start).Milliseconds(),
	}
	if len(items) == 0 {
		return nil, meta, fmt.Errorf("%w: %s 历史题材数据不可用", ErrHistoryUnavailable, tradeDate)
	}
	return items, meta, nil
}

func (p *RadarProvider) historicalQuoteLookup(ctx context.Context, themes []duanxianxia.Theme, tradeDate string) map[string]foundation.Quote {
	result := map[string]foundation.Quote{}
	if p.historyKLine == nil {
		return result
	}
	seen := map[string]struct{}{}
	symbols := make([]string, 0, len(themes)*5)
	for _, theme := range themes {
		for _, leader := range theme.Leaders {
			if leader.Symbol == "" {
				continue
			}
			if _, exists := seen[leader.Symbol]; exists {
				continue
			}
			seen[leader.Symbol] = struct{}{}
			symbols = append(symbols, leader.Symbol)
		}
	}
	if len(symbols) == 0 {
		return result
	}
	sort.Strings(symbols)
	var mu sync.Mutex
	var wg sync.WaitGroup
	semaphore := make(chan struct{}, min(6, len(symbols)))
	for _, symbol := range symbols {
		symbol := symbol
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				return
			}
			lines, err := p.historyKLine.KLine(ctx, symbol, "day", 80)
			if err != nil || len(lines) == 0 {
				return
			}
			quote, ok := historicalQuoteFromLines(symbol, lines, tradeDate)
			if !ok {
				return
			}
			mu.Lock()
			result[symbol] = quote
			mu.Unlock()
		}()
	}
	wg.Wait()
	return result
}

func historicalQuoteFromLines(symbol string, lines []foundation.KLine, tradeDate string) (foundation.Quote, bool) {
	sorted := append([]foundation.KLine(nil), lines...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })
	for index := len(sorted) - 1; index >= 0; index-- {
		if sorted[index].Time.Format(time.DateOnly) != tradeDate {
			continue
		}
		line := sorted[index]
		if line.Close <= 0 {
			return foundation.Quote{}, false
		}
		previousClose := line.PreviousClose
		if previousClose <= 0 && index > 0 {
			previousClose = sorted[index-1].Close
		}
		change := 0.0
		changePercent := line.ChangePercent
		if previousClose > 0 {
			change = line.Close - previousClose
			changePercent = (line.Close/previousClose - 1) * 100
		}
		return foundation.Quote{
			Symbol:        symbol,
			Price:         line.Close,
			PreviousClose: previousClose,
			Change:        change,
			ChangePercent: changePercent,
			TradeTime:     line.Time,
			Meta:          line.Meta,
		}, true
	}
	return foundation.Quote{}, false
}

// sanitizeHistoricalSectorMap strips live quote and limit-up fields from a
// historical sector map so current market data never leaks into a replay.
func sanitizeHistoricalSectorMap(result *foundation.SectorMap, tradeDate string) {
	if result == nil {
		return
	}
	result.Meta.TradeDate = tradeDate
	result.Meta.CarryForward = false
	result.Meta.Stale = false
	if !strings.Contains(result.Meta.FallbackReason, "历史回放") {
		note := "历史回放：实时行情与连板字段已剔除，个股行情由前端按所选交易日 K 线重算"
		if strings.TrimSpace(result.Meta.FallbackReason) == "" {
			result.Meta.FallbackReason = note
		} else {
			result.Meta.FallbackReason = strings.TrimSpace(result.Meta.FallbackReason) + "；" + note
		}
	}
	for groupIndex := range result.Groups {
		for nodeIndex := range result.Groups[groupIndex].Nodes {
			node := &result.Groups[groupIndex].Nodes[nodeIndex]
			node.ChangePercent = 0
			node.MainNetInflow = 0
			for stockIndex := range node.Stocks {
				stock := &node.Stocks[stockIndex]
				stock.Price = 0
				stock.Change = 0
				stock.ChangePercent = 0
				stock.FiveDayChangePercent = 0
				stock.Volume = 0
				stock.Amount = 0
				stock.TotalMarketCap = 0
				stock.FloatMarketCap = 0
				stock.MainNetInflow = 0
				stock.LimitUpStreak = 0
				stock.LimitUpDays = 0
				stock.LimitUpCount = 0
				stock.FirstLimitTime = ""
				stock.LastLimitTime = ""
				stock.FirstLimitDate = ""
				stock.LastLimitDate = ""
				stock.LimitRegime = ""
				stock.Meta.TradeDate = tradeDate
				stock.Meta.CarryForward = false
				stock.Meta.Stale = false
			}
		}
	}
}

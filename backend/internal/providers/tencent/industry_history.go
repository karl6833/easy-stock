package tencent

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"easy-stock/backend/internal/foundation"
)

const (
	industryHistoryBoardLimit  = 150
	industryHistoryKLineLimit  = 80
	industryHistoryConcurrency = 8
)

// IndustryHistory reconstructs Tencent industry board daily, five-day, and
// twenty-day change metrics for historical trade dates from board daily K-lines.
// Board breadth and leader fields are intentionally absent from the result.
func (c *Client) IndustryHistory(ctx context.Context, tradeDates []string) (map[string][]foundation.MarketIndustryMomentum, error) {
	result := map[string][]foundation.MarketIndustryMomentum{}
	dates := make([]string, 0, len(tradeDates))
	seen := map[string]struct{}{}
	for _, date := range tradeDates {
		date = anyString(date)
		if date == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return nil, fmt.Errorf("invalid industry history trade date %q", date)
		}
		if _, exists := seen[date]; exists {
			continue
		}
		seen[date] = struct{}{}
		dates = append(dates, date)
	}
	if len(dates) == 0 {
		return result, nil
	}
	sort.Strings(dates)

	boards, _, err := c.IndustryMomentum(ctx, industryHistoryBoardLimit)
	if err != nil {
		return nil, fmt.Errorf("tencent industry board list: %w", err)
	}
	if len(boards) == 0 {
		return nil, fmt.Errorf("tencent industry board list is empty")
	}

	type boardHistory struct {
		code   string
		name   string
		closes map[string]float64
		dates  []string
	}
	histories := make([]boardHistory, len(boards))
	failures := []string{}
	var mu sync.Mutex
	semaphore := make(chan struct{}, min(industryHistoryConcurrency, len(boards)))
	var wg sync.WaitGroup
	for index, board := range boards {
		if board.Code == "" || board.Name == "" {
			continue
		}
		index, board := index, board
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				mu.Lock()
				failures = append(failures, board.Code+": "+ctx.Err().Error())
				mu.Unlock()
				return
			}
			lines, loadErr := c.industryHistoryKLine(ctx, board.Code, industryHistoryKLineLimit)
			if loadErr != nil {
				mu.Lock()
				failures = append(failures, board.Code+": "+loadErr.Error())
				mu.Unlock()
				return
			}
			closes := make(map[string]float64, len(lines))
			ordered := make([]string, 0, len(lines))
			for _, line := range lines {
				key := line.Time.Format(time.DateOnly)
				closes[key] = line.Close
				ordered = append(ordered, key)
			}
			histories[index] = boardHistory{code: board.Code, name: board.Name, closes: closes, dates: ordered}
		}()
	}
	wg.Wait()
	if len(failures) > 0 {
		sort.Strings(failures)
		summary := strings.Join(failures[:min(3, len(failures))], "; ")
		if len(failures) > 3 {
			summary = fmt.Sprintf("%s; 另有 %d 个板块失败", summary, len(failures)-3)
		}
		return nil, fmt.Errorf("tencent industry history failed: %s", summary)
	}

	availableFields := []string{"change_percent", "five_day_change_percent", "twenty_day_change_percent"}
	now := time.Now()
	for _, date := range dates {
		items := make([]foundation.MarketIndustryMomentum, 0, len(histories))
		for _, history := range histories {
			if history.code == "" {
				continue
			}
			position := -1
			for index, candidate := range history.dates {
				if candidate == date {
					position = index
					break
				}
			}
			if position < 20 {
				continue
			}
			closeToday := history.closes[history.dates[position]]
			if closeToday <= 0 {
				continue
			}
			daily := percentChange(closeToday, history.closes[history.dates[position-1]])
			fiveDay := percentChange(closeToday, history.closes[history.dates[position-5]])
			twentyDay := percentChange(closeToday, history.closes[history.dates[position-20]])
			if math.IsNaN(daily) || math.IsNaN(fiveDay) || math.IsNaN(twentyDay) {
				continue
			}
			items = append(items, foundation.MarketIndustryMomentum{
				Code:                 history.code,
				Name:                 history.name,
				ChangePercent:        daily,
				FiveDayChangePercent: fiveDay,
				TwentyDayChange:      twentyDay,
				Score:                tencentIndustryScore(daily, fiveDay, twentyDay),
				Meta: foundation.SourceMeta{
					Source:          "tencent:industry-history",
					AvailableFields: availableFields,
					FetchedAt:       now,
					TradeDate:       date,
				},
			})
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].ChangePercent != items[j].ChangePercent {
				return items[i].ChangePercent > items[j].ChangePercent
			}
			return items[i].Code < items[j].Code
		})
		result[date] = items
	}
	return result, nil
}

func percentChange(current, previous float64) float64 {
	if current <= 0 || previous <= 0 {
		return math.NaN()
	}
	return (current/previous - 1) * 100
}

func (c *Client) industryHistoryKLine(ctx context.Context, boardCode string, limit int) ([]foundation.KLine, error) {
	if limit <= 0 {
		limit = industryHistoryKLineLimit
	}
	params := url.Values{"param": {boardCode + ",day,,," + strconv.Itoa(limit) + ",qfq"}}
	baseURL := c.klineBaseURL
	if baseURL == "https://web.ifzq.gtimg.cn/appstock/app/fqkline/get" {
		baseURL = "https://web.ifzq.gtimg.cn/appstock/app/newfqkline/get"
	}
	requestURL := baseURL + "?" + params.Encode()
	var payload struct {
		Code int `json:"code"`
		Data map[string]struct {
			QFQDay [][]any `json:"qfqday"`
			Day    [][]any `json:"day"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, requestURL, &payload); err != nil {
		return nil, err
	}
	entry, ok := payload.Data[boardCode]
	if payload.Code != 0 || !ok {
		return nil, fmt.Errorf("tencent industry kline unavailable")
	}
	rows := entry.QFQDay
	if len(rows) == 0 {
		rows = entry.Day
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("tencent industry kline empty")
	}
	location := foundation.AStockLocation
	lines := make([]foundation.KLine, 0, len(rows))
	for _, row := range rows {
		if len(row) < 6 {
			return nil, fmt.Errorf("invalid tencent industry bar")
		}
		day, parseErr := time.ParseInLocation(time.DateOnly, anyString(row[0]), location)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid tencent industry bar date: %w", parseErr)
		}
		closePrice := parseFloat(anyString(row[2]))
		if closePrice <= 0 {
			return nil, fmt.Errorf("invalid tencent industry close")
		}
		lines = append(lines, foundation.KLine{Symbol: boardCode, Time: day, Close: closePrice})
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].Time.Before(lines[j].Time) })
	return lines, nil
}

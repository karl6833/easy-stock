package sector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"easy-stock/backend/internal/foundation"
	"easy-stock/backend/internal/providers/duanxianxia"
)

type fakeRadarHistorySource struct {
	day   duanxianxia.HistoryDay
	dates []string
}

func (f fakeRadarHistorySource) Snapshot(context.Context) (duanxianxia.Snapshot, duanxianxia.FetchMeta, error) {
	return duanxianxia.Snapshot{}, duanxianxia.FetchMeta{}, nil
}

func (f fakeRadarHistorySource) SnapshotByID(ctx context.Context, id string) (duanxianxia.Snapshot, bool, error) {
	if date, ok := duanxianxia.ParseHistoricalSnapshotID(id); ok {
		if date != f.day.TradeDate {
			return duanxianxia.Snapshot{}, false, nil
		}
		return duanxianxia.Snapshot{ID: id, TradeDate: f.day.TradeDate, FetchedAt: f.day.FetchedAt, Themes: f.day.Themes}, true, nil
	}
	return duanxianxia.Snapshot{}, false, nil
}

func (f fakeRadarHistorySource) HistoricalDay(context.Context, string) (duanxianxia.HistoryDay, bool, bool, error) {
	if f.day.TradeDate == "" {
		return duanxianxia.HistoryDay{}, false, false, nil
	}
	return f.day, true, true, nil
}

func (f fakeRadarHistorySource) HistoryDates(context.Context, int) ([]string, error) {
	return f.dates, nil
}

type fakeRadarHistoryKLines struct {
	lines map[string][]foundation.KLine
	calls int
}

func (f *fakeRadarHistoryKLines) KLine(_ context.Context, symbol string, _ string, _ int) ([]foundation.KLine, error) {
	f.calls++
	return append([]foundation.KLine(nil), f.lines[symbol]...), nil
}

type countingRadarQuotes struct {
	calls int
}

func (f *countingRadarQuotes) Realtime(context.Context, []string) ([]foundation.Quote, error) {
	f.calls++
	return nil, nil
}

func sampleHistoryDay() duanxianxia.HistoryDay {
	fetchedAt := time.Date(2026, 8, 7, 15, 30, 0, 0, foundation.AStockLocation)
	return duanxianxia.HistoryDay{
		TradeDate: "2026-08-07",
		FetchedAt: fetchedAt,
		Themes: []duanxianxia.Theme{
			{
				Code: "801001", Name: "芯片", Rank: 1, Strength: 9800, ChangePercent: 1.2,
				History:       []duanxianxia.RankPoint{{TradeDate: "2026-08-07", Rank: 1, Strength: 9800}},
				Leaders:       []duanxianxia.Leader{{Rank: 1, Role: "龙一", Symbol: "000001.SZ", Name: "平安银行"}},
				LeadersLoaded: true,
			},
			{
				Code: "803023", Name: "AI应用", Rank: 2, Strength: 8600, ChangePercent: 0.4,
				History: []duanxianxia.RankPoint{{TradeDate: "2026-08-07", Rank: 2, Strength: 8600}},
			},
		},
		Industry: []foundation.MarketIndustryMomentum{
			{
				Code: "pt01801095", Name: "银行", ChangePercent: 2.5, FiveDayChangePercent: 3.5, TwentyDayChange: 5.5, Score: 78,
				Meta: foundation.SourceMeta{
					Source: "tencent:industry-history", TradeDate: "2026-08-07",
					AvailableFields: []string{"change_percent", "five_day_change_percent", "twenty_day_change_percent"},
				},
			},
		},
	}
}

func TestHistoricalOverviewsReplaysPersistedDayWithoutLiveStrength(t *testing.T) {
	now := time.Date(2026, 12, 30, 20, 0, 0, 0, foundation.AStockLocation)
	source := fakeRadarHistorySource{day: sampleHistoryDay(), dates: []string{"2026-08-07"}}
	klines := &fakeRadarHistoryKLines{lines: map[string][]foundation.KLine{
		"000001.SZ": {
			{Symbol: "000001.SZ", Time: time.Date(2026, 8, 6, 0, 0, 0, 0, foundation.AStockLocation), Close: 10},
			{Symbol: "000001.SZ", Time: time.Date(2026, 8, 7, 15, 0, 0, 0, foundation.AStockLocation), Close: 11},
			{Symbol: "000001.SZ", Time: time.Date(2026, 8, 10, 15, 0, 0, 0, foundation.AStockLocation), Close: 12},
		},
	}}
	quotes := &countingRadarQuotes{}
	provider := NewRadarProvider(source, fakeRadarFallback{}, quotes, RadarProviderConfig{
		Now:          func() time.Time { return now },
		HistoryKLine: klines,
	})
	items, meta, err := provider.HistoricalOverviews(context.Background(), "2026-08-07")
	if err != nil {
		t.Fatalf("HistoricalOverviews: %v", err)
	}
	if quotes.calls != 0 {
		t.Fatalf("historical overview must not fetch realtime quotes: calls=%d", quotes.calls)
	}
	if meta.TradeDate != "2026-08-07" || meta.SnapshotID != "kpl-hist-2026-08-07" || !strings.Contains(meta.FallbackReason, "历史回放") {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	var chip foundation.ThemeOverview
	for _, item := range items {
		if item.Name == "芯片" {
			chip = item
		}
	}
	if chip.Theme != "kpl:801001" {
		t.Fatalf("chip overview missing: %+v", items)
	}
	if chip.ChangePercent < 9.9 || chip.ChangePercent > 10.1 {
		t.Fatalf("leader quote was not reconstructed from K-line at %s: %+v", "2026-08-07", chip.ChangePercent)
	}
	if chip.CarryForward || chip.TradeDate != "2026-08-07" {
		t.Fatalf("historical overview should not carry forward: %+v", chip)
	}
	if chip.DailyStrengthScore == 0 || chip.FiveDayStrengthScore == 0 {
		t.Fatalf("historical score should still be derived from rank/strength/persistence: %+v", chip)
	}
	if _, ok := findRadarOverview(items, "银行"); !ok {
		t.Fatalf("persisted industry overview missing: %+v", items)
	}
	dates, err := provider.HistoryDates(context.Background(), 20)
	if err != nil || len(dates) != 1 || dates[0] != "2026-08-07" {
		t.Fatalf("HistoryDates: %+v err=%v", dates, err)
	}
}

func TestHistoricalOverviewsReportsMissingDay(t *testing.T) {
	source := fakeRadarHistorySource{day: duanxianxia.HistoryDay{}}
	provider := NewRadarProvider(source, fakeRadarFallback{}, nil, RadarProviderConfig{})
	_, _, err := provider.HistoricalOverviews(context.Background(), "2026-08-07")
	if !errors.Is(err, ErrHistoryUnavailable) {
		t.Fatalf("expected ErrHistoryUnavailable, got %v", err)
	}
	if _, _, err := provider.HistoricalOverviews(context.Background(), "bad-date"); err == nil {
		t.Fatal("invalid trade date was accepted")
	}
}

func TestBuildSnapshotHistoricalStripsLiveFieldsAndQuotes(t *testing.T) {
	quotes := &countingRadarQuotes{}
	source := fakeRadarHistorySource{day: sampleHistoryDay()}
	fallback := fakeRadarFallback{sectorMap: foundation.SectorMap{
		Groups: []foundation.SectorMapGroup{{ID: "fallback", Name: "映射", Nodes: []foundation.SectorMapNode{{
			ID: "fallback_mapped", Name: "映射节点", ChangePercent: 4.2, MainNetInflow: 100,
			Stocks: []foundation.BoardStock{{Symbol: "000001.SZ", Name: "平安银行", Price: 12, ChangePercent: 5.5, Amount: 999, LimitUpStreak: 2}},
		}}}},
	}}
	provider := NewRadarProvider(source, fallback, quotes, RadarProviderConfig{})
	result, err := provider.BuildSnapshot(context.Background(), "kpl:801001", "kpl-hist-2026-08-07")
	if err != nil {
		t.Fatalf("BuildSnapshot historical: %v", err)
	}
	if quotes.calls != 0 {
		t.Fatalf("historical snapshot must not fetch realtime quotes: calls=%d", quotes.calls)
	}
	if !strings.Contains(result.Meta.FallbackReason, "历史回放") || result.Meta.CarryForward || result.Meta.Stale {
		t.Fatalf("historical meta not marked: %+v", result.Meta)
	}
	for _, group := range result.Groups {
		for _, node := range group.Nodes {
			if node.ChangePercent != 0 || node.MainNetInflow != 0 {
				t.Fatalf("historical node kept live values: %+v", node)
			}
			for _, stock := range node.Stocks {
				if stock.Price != 0 || stock.ChangePercent != 0 || stock.Amount != 0 || stock.LimitUpStreak != 0 || stock.FiveDayChangePercent != 0 {
					t.Fatalf("historical stock kept live values: %+v", stock)
				}
			}
			if group.ID == "kaipanla" && node.ID == "kaipanla_leaders" {
				if len(node.Stocks) != 1 || node.Stocks[0].RankRole != "龙一" || node.Stocks[0].RankScore == 0 {
					t.Fatalf("historical leader rank fields were lost: %+v", node.Stocks)
				}
			}
		}
	}
}

func TestBuildSnapshotHistoricalMissingDayReturnsHistoryUnavailable(t *testing.T) {
	source := fakeRadarHistorySource{day: sampleHistoryDay()}
	provider := NewRadarProvider(source, fakeRadarFallback{}, nil, RadarProviderConfig{})
	_, err := provider.BuildSnapshot(context.Background(), "kpl:801001", "kpl-hist-2026-08-06")
	if !errors.Is(err, ErrHistoryUnavailable) {
		t.Fatalf("expected ErrHistoryUnavailable, got %v", err)
	}
}

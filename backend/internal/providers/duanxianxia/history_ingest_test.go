package duanxianxia

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"easy-stock/backend/internal/foundation"
)

type fakeRotationFetcher struct {
	rotation Rotation
	err      error
	calls    int
}

func (f *fakeRotationFetcher) FetchRotation(context.Context) (Rotation, error) {
	f.calls++
	return f.rotation, f.err
}

type fakeLeadersFetcher struct {
	mu    sync.Mutex
	data  map[string]map[string][]Leader
	errs  map[string]error
	calls map[string]int
}

func (f *fakeLeadersFetcher) FetchLeaders(_ context.Context, code string) (map[string][]Leader, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[code]++
	if err := f.errs[code]; err != nil {
		return nil, err
	}
	result := map[string][]Leader{}
	for date, leaders := range f.data[code] {
		result[date] = leaders
	}
	return result, nil
}

func (f *fakeLeadersFetcher) totalCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for _, count := range f.calls {
		total += count
	}
	return total
}

type fakeIndustryHistory struct {
	mu    sync.Mutex
	data  map[string][]foundation.MarketIndustryMomentum
	err   error
	calls int
}

func (f *fakeIndustryHistory) IndustryHistory(_ context.Context, dates []string) (map[string][]foundation.MarketIndustryMomentum, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	result := map[string][]foundation.MarketIndustryMomentum{}
	for _, date := range dates {
		result[date] = f.data[date]
	}
	return result, nil
}

func sampleRotation() Rotation {
	return Rotation{
		TradeDates: []string{"2026-08-07", "2026-08-06", "2026-08-05"},
		Days: []RotationDay{
			{TradeDate: "2026-08-07", Themes: []Theme{
				{Code: "A", Name: "算力", Rank: 1, Strength: 12000, ChangePercent: 3.1},
				{Code: "B", Name: "芯片", Rank: 2, Strength: -35, ChangePercent: -1.2},
			}},
			{TradeDate: "2026-08-06", Themes: []Theme{
				{Code: "C", Name: "通信", Rank: 1, Strength: 9000, ChangePercent: 0.8},
				{Code: "A", Name: "算力", Rank: 2, Strength: 7000, ChangePercent: 2.5},
			}},
			{TradeDate: "2026-08-05", Themes: []Theme{
				{Code: "C", Name: "通信", Rank: 1, Strength: 5000, ChangePercent: 0.5},
			}},
		},
	}
}

func sampleLeaders() map[string]map[string][]Leader {
	return map[string]map[string][]Leader{
		"A": {
			"2026-08-07": {{Rank: 1, Role: "龙一", Symbol: "603629.SH", Name: "利通电子"}},
			"2026-08-06": {},
			"2026-08-05": {},
		},
		"B": {
			"2026-08-07": {{Rank: 1, Role: "龙一", Symbol: "000001.SZ", Name: "平安银行"}},
			"2026-08-06": {},
			"2026-08-05": {},
		},
		"C": {
			"2026-08-07": {},
			"2026-08-06": {{Rank: 1, Role: "龙一", Symbol: "600000.SH", Name: "浦发银行"}},
			"2026-08-05": {},
		},
	}
}

func sampleIndustry() map[string][]foundation.MarketIndustryMomentum {
	return map[string][]foundation.MarketIndustryMomentum{
		"2026-08-07": {{Code: "pt1", Name: "电池", ChangePercent: 3.15, FiveDayChangePercent: 1.96, TwentyDayChange: -0.64, Score: 85}},
		"2026-08-06": {{Code: "pt1", Name: "电池", ChangePercent: 1.1, FiveDayChangePercent: 2.2, TwentyDayChange: 3.3, Score: 70}},
	}
}

func TestIngestHistoryPersistsDaysAndSkipsCompleteOnRerun(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 8, 8, 10, 0, 0, 0, foundation.AStockLocation)
	rotation := &fakeRotationFetcher{rotation: sampleRotation()}
	leaders := &fakeLeadersFetcher{data: sampleLeaders()}
	industry := &fakeIndustryHistory{data: sampleIndustry()}
	config := HistoryIngestConfig{Days: 2, Now: func() time.Time { return now }}

	summary, err := IngestHistory(ctx, rotation, leaders, industry, store, config)
	if err != nil {
		t.Fatalf("IngestHistory: %v", err)
	}
	if len(summary.Targets) != 2 || len(summary.Complete) != 2 || len(summary.Incomplete) != 0 || len(summary.Skipped) != 0 || len(summary.Unsealed) != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if leaders.totalCalls() != 3 || industry.calls != 1 {
		t.Fatalf("unexpected upstream calls: leaders=%d industry=%d", leaders.totalCalls(), industry.calls)
	}
	day, complete, exists, err := store.LoadHistoryDay(ctx, "2026-08-06")
	if err != nil || !exists || !complete {
		t.Fatalf("day 08-06 missing or incomplete: complete=%v exists=%v err=%v", complete, exists, err)
	}
	if len(day.Themes) != 2 || day.Themes[0].Code != "C" || day.Themes[1].Code != "A" {
		t.Fatalf("unexpected sorted themes: %+v", day.Themes)
	}
	if len(day.Themes[0].History) != 2 || day.Themes[0].History[0].TradeDate != "2026-08-06" || day.Themes[0].History[1].TradeDate != "2026-08-05" {
		t.Fatalf("unexpected theme history: %+v", day.Themes[0].History)
	}
	if len(day.Themes[1].History) != 1 || day.Themes[1].History[0].TradeDate != "2026-08-06" {
		t.Fatalf("future history leaked into 08-06: %+v", day.Themes[1].History)
	}
	if !day.Themes[1].LeadersLoaded || !day.Themes[1].NoLeaders || len(day.Themes[1].Leaders) != 0 {
		t.Fatalf("explicit no-leader theme was not preserved: %+v", day.Themes[1])
	}
	if len(day.Industry) != 1 || day.Industry[0].Code != "pt1" {
		t.Fatalf("industry metrics not persisted: %+v", day.Industry)
	}

	second, err := IngestHistory(ctx, rotation, leaders, industry, store, config)
	if err != nil {
		t.Fatalf("second IngestHistory: %v", err)
	}
	if len(second.Targets) != 0 || len(second.Skipped) != 2 || len(second.Complete) != 0 {
		t.Fatalf("complete days were not skipped: %+v", second)
	}
	if leaders.totalCalls() != 3 || industry.calls != 1 {
		t.Fatalf("complete days were refetched: leaders=%d industry=%d", leaders.totalCalls(), industry.calls)
	}
}

func TestIngestHistoryRetriesIncompleteDayReusingLeaders(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 8, 8, 10, 0, 0, 0, foundation.AStockLocation)
	rotation := &fakeRotationFetcher{rotation: sampleRotation()}
	leaders := &fakeLeadersFetcher{data: sampleLeaders()}
	industry := &fakeIndustryHistory{data: sampleIndustry(), err: context.DeadlineExceeded}
	config := HistoryIngestConfig{Days: 2, Now: func() time.Time { return now }}

	summary, err := IngestHistory(ctx, rotation, leaders, industry, store, config)
	if err != nil {
		t.Fatalf("first IngestHistory: %v", err)
	}
	if len(summary.Complete) != 0 || len(summary.Incomplete) != 2 || !summary.HasFailures() {
		t.Fatalf("industry failure should leave both days incomplete: %+v", summary)
	}
	day, complete, exists, err := store.LoadHistoryDay(ctx, "2026-08-07")
	if err != nil || !exists || complete || len(day.Themes) != 2 || !day.Themes[0].LeadersLoaded || len(day.Industry) != 0 {
		t.Fatalf("partial day was not saved with themes and leaders: day=%+v complete=%v exists=%v err=%v", day, complete, exists, err)
	}
	leaderCallsAfterFirst := leaders.totalCalls()
	if leaderCallsAfterFirst != 3 {
		t.Fatalf("expected leaders for all target themes, got %d", leaderCallsAfterFirst)
	}

	industry.err = nil
	summary, err = IngestHistory(ctx, rotation, leaders, industry, store, config)
	if err != nil {
		t.Fatalf("second IngestHistory: %v", err)
	}
	if len(summary.Targets) != 2 || len(summary.Complete) != 2 || len(summary.Incomplete) != 0 {
		t.Fatalf("incomplete days were not completed: %+v", summary)
	}
	if leaders.totalCalls() != leaderCallsAfterFirst {
		t.Fatalf("previously loaded leaders were refetched: before=%d after=%d", leaderCallsAfterFirst, leaders.totalCalls())
	}
	if industry.calls != 2 {
		t.Fatalf("industry retry expected, calls=%d", industry.calls)
	}
	day, complete, _, err = store.LoadHistoryDay(ctx, "2026-08-07")
	if err != nil || !complete || len(day.Industry) != 1 {
		t.Fatalf("retried day not completed with industry: complete=%v day=%+v err=%v", complete, day, err)
	}
}

func TestIngestHistorySkipsUnsealedLatestDay(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 8, 7, 10, 0, 0, 0, foundation.AStockLocation)
	rotation := &fakeRotationFetcher{rotation: sampleRotation()}
	leaders := &fakeLeadersFetcher{data: sampleLeaders()}
	industry := &fakeIndustryHistory{data: sampleIndustry()}
	config := HistoryIngestConfig{Days: 2, Now: func() time.Time { return now }}

	summary, err := IngestHistory(ctx, rotation, leaders, industry, store, config)
	if err != nil {
		t.Fatalf("IngestHistory: %v", err)
	}
	if len(summary.Unsealed) != 1 || summary.Unsealed[0] != "2026-08-07" {
		t.Fatalf("unsealed day not reported: %+v", summary)
	}
	if len(summary.Targets) != 1 || summary.Targets[0] != "2026-08-06" || len(summary.Complete) != 1 {
		t.Fatalf("unexpected targets: %+v", summary)
	}
	if leaders.totalCalls() != 2 {
		t.Fatalf("unsealed day themes should not be requested: calls=%d", leaders.totalCalls())
	}
	if _, complete, exists, err := store.LoadHistoryDay(ctx, "2026-08-06"); err != nil || !complete || !exists {
		t.Fatalf("sealed day not stored: complete=%v exists=%v err=%v", complete, exists, err)
	}
}

func TestIngestHistoryLeaderFailureMarksOnlyAffectedDayIncomplete(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 8, 8, 10, 0, 0, 0, foundation.AStockLocation)
	rotation := &fakeRotationFetcher{rotation: sampleRotation()}
	leaders := &fakeLeadersFetcher{data: sampleLeaders(), errs: map[string]error{"B": context.DeadlineExceeded}}
	industry := &fakeIndustryHistory{data: sampleIndustry()}
	summary, err := IngestHistory(ctx, rotation, leaders, industry, store, HistoryIngestConfig{Days: 2, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("IngestHistory: %v", err)
	}
	if len(summary.Complete) != 1 || summary.Complete[0] != "2026-08-06" {
		t.Fatalf("unexpected complete days: %+v", summary)
	}
	if len(summary.Incomplete) != 1 || summary.Incomplete[0].TradeDate != "2026-08-07" || len(summary.Incomplete[0].Reasons) == 0 {
		t.Fatalf("leader failure should leave only 08-07 incomplete: %+v", summary)
	}
	if _, complete, exists, err := store.LoadHistoryDay(ctx, "2026-08-07"); err != nil || !exists || complete {
		t.Fatalf("affected day should be stored incomplete: complete=%v exists=%v err=%v", complete, exists, err)
	}
}

func TestIngestHistoryForceDateReingestsAndRefreshesData(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Date(2026, 8, 8, 10, 0, 0, 0, foundation.AStockLocation)
	rotation := &fakeRotationFetcher{rotation: sampleRotation()}
	leaders := &fakeLeadersFetcher{data: sampleLeaders()}
	industry := &fakeIndustryHistory{data: sampleIndustry()}
	base := HistoryIngestConfig{Days: 2, Now: func() time.Time { return now }}
	if _, err := IngestHistory(ctx, rotation, leaders, industry, store, base); err != nil {
		t.Fatal(err)
	}
	leaderCallsAfterFirst := leaders.totalCalls()
	leaders.data["A"]["2026-08-07"] = []Leader{{Rank: 1, Role: "龙一", Symbol: "603629.SH", Name: "新领涨股"}}

	forced := base
	forced.Date = "2026-08-07"
	summary, err := IngestHistory(ctx, rotation, leaders, industry, store, forced)
	if err != nil {
		t.Fatalf("forced IngestHistory: %v", err)
	}
	if len(summary.Targets) != 1 || summary.Targets[0] != "2026-08-07" || len(summary.Complete) != 1 || len(summary.Skipped) != 0 {
		t.Fatalf("explicit date should force re-ingest: %+v", summary)
	}
	if leaders.totalCalls() != leaderCallsAfterFirst+2 || industry.calls != 2 {
		t.Fatalf("forced date upstream calls: leaders=%d industry=%d", leaders.totalCalls(), industry.calls)
	}
	day, complete, _, err := store.LoadHistoryDay(ctx, "2026-08-07")
	if err != nil || !complete || len(day.Themes) != 2 {
		t.Fatalf("forced day not reloaded: complete=%v day=%+v err=%v", complete, day, err)
	}
	if day.Themes[0].Code != "A" || len(day.Themes[0].Leaders) != 1 || day.Themes[0].Leaders[0].Name != "新领涨股" {
		t.Fatalf("forced refresh did not overwrite leaders: %+v", day.Themes[0])
	}

	// A failed forced refresh must not downgrade a previously complete day.
	industry.err = context.DeadlineExceeded
	failed := base
	failed.Date = "2026-08-06"
	summary, err = IngestHistory(ctx, rotation, leaders, industry, store, failed)
	if err != nil {
		t.Fatalf("failed forced IngestHistory: %v", err)
	}
	if len(summary.Incomplete) != 1 || !summary.HasFailures() {
		t.Fatalf("failed forced refresh should report incomplete: %+v", summary)
	}
	_, complete, _, err = store.LoadHistoryDay(ctx, "2026-08-06")
	if err != nil || !complete {
		t.Fatalf("previously complete day was downgraded: complete=%v err=%v", complete, err)
	}
}

func TestIngestHistoryRejectsInvalidExplicitDate(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 8, 8, 10, 0, 0, 0, foundation.AStockLocation)
	rotation := &fakeRotationFetcher{rotation: sampleRotation()}
	leaders := &fakeLeadersFetcher{data: sampleLeaders()}
	industry := &fakeIndustryHistory{data: sampleIndustry()}
	if _, err := IngestHistory(context.Background(), rotation, leaders, industry, store, HistoryIngestConfig{Date: "2026-08-01", Now: func() time.Time { return now }}); err == nil {
		t.Fatal("date outside rotation matrix was accepted")
	}
	if _, err := IngestHistory(context.Background(), rotation, leaders, industry, store, HistoryIngestConfig{Date: "bad-date", Now: func() time.Time { return now }}); err == nil {
		t.Fatal("malformed date was accepted")
	}
}

func TestIngestHistoryRejectsDaysBeyondUpstreamWindow(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rotation := &fakeRotationFetcher{rotation: sampleRotation()}
	leaders := &fakeLeadersFetcher{data: sampleLeaders()}
	industry := &fakeIndustryHistory{data: sampleIndustry()}
	if _, err := IngestHistory(context.Background(), rotation, leaders, industry, store, HistoryIngestConfig{Days: 21}); err == nil {
		t.Fatal("days beyond upstream window was accepted")
	}
	if rotation.calls != 0 {
		t.Fatalf("invalid days should fail before fetching rotation: calls=%d", rotation.calls)
	}
}

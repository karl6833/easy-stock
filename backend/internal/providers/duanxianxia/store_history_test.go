package duanxianxia

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"easy-stock/backend/internal/foundation"
)

func TestStoreThemeHistoryRoundTripAndStatus(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "theme-radar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	fetchedAt := time.Date(2026, 8, 7, 16, 30, 0, 0, foundation.AStockLocation)
	dayOne := HistoryDay{
		TradeDate: "2026-08-07",
		FetchedAt: fetchedAt,
		Themes: []Theme{{
			Code: "801807", Name: "算力", Rank: 1, Strength: 12000, ChangePercent: 3.1,
			History: []RankPoint{{TradeDate: "2026-08-07", Rank: 1, Strength: 12000}},
			Leaders: []Leader{{Rank: 1, Role: "龙一", Symbol: "603629.SH", Name: "利通电子"}}, LeadersLoaded: true,
		}},
		Industry: []foundation.MarketIndustryMomentum{{
			Code: "pt01801737", Name: "电池", ChangePercent: 3.15, FiveDayChangePercent: 1.96, TwentyDayChange: -0.64, Score: 85,
		}},
	}
	if err := store.SaveHistoryDay(ctx, dayOne, false); err != nil {
		t.Fatalf("SaveHistoryDay incomplete: %v", err)
	}
	loaded, complete, exists, err := store.LoadHistoryDay(ctx, "2026-08-07")
	if err != nil || !exists || complete || len(loaded.Themes) != 1 || loaded.Themes[0].ChangePercent != 3.1 || len(loaded.Industry) != 1 {
		t.Fatalf("unexpected incomplete row: day=%+v complete=%v exists=%v err=%v", loaded, complete, exists, err)
	}
	if err := store.SaveHistoryDay(ctx, dayOne, true); err != nil {
		t.Fatalf("SaveHistoryDay complete: %v", err)
	}
	if err := store.SaveHistoryDay(ctx, HistoryDay{TradeDate: "2026-08-06", FetchedAt: fetchedAt.Add(-24 * time.Hour)}, true); err != nil {
		t.Fatalf("SaveHistoryDay day two: %v", err)
	}
	if _, complete, _, err := store.LoadHistoryDay(ctx, "2026-08-07"); err != nil || !complete {
		t.Fatalf("complete flag not updated: complete=%v err=%v", complete, err)
	}
	if _, _, exists, err := store.LoadHistoryDay(ctx, "2026-08-05"); err != nil || exists {
		t.Fatalf("missing row reported: exists=%v err=%v", exists, err)
	}
	status, err := store.HistoryStatus(ctx)
	if err != nil || len(status) != 2 || !status["2026-08-07"] || !status["2026-08-06"] {
		t.Fatalf("unexpected status: %+v err=%v", status, err)
	}
	dates, err := store.RecentHistoryDates(ctx, 1)
	if err != nil || len(dates) != 1 || dates[0] != "2026-08-07" {
		t.Fatalf("unexpected recent dates: %+v err=%v", dates, err)
	}
}

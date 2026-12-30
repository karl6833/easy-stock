package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"easy-stock/backend/internal/foundation"
	"easy-stock/backend/internal/sector"
)

type fakeThemeHistoryProvider struct {
	items         []foundation.ThemeOverview
	meta          foundation.SourceMeta
	dates         []string
	err           error
	requestedDate string
}

func (f *fakeThemeHistoryProvider) Overviews(context.Context) ([]foundation.ThemeOverview, foundation.SourceMeta, error) {
	return f.items, f.meta, nil
}

func (f *fakeThemeHistoryProvider) HistoricalOverviews(_ context.Context, tradeDate string) ([]foundation.ThemeOverview, foundation.SourceMeta, error) {
	f.requestedDate = tradeDate
	if f.err != nil {
		return nil, foundation.SourceMeta{}, f.err
	}
	return f.items, f.meta, nil
}

func (f *fakeThemeHistoryProvider) HistoryDates(context.Context, int) ([]string, error) {
	return f.dates, nil
}

func TestThemeOverviewReturnsHistoryDatesAndHistoricalReplay(t *testing.T) {
	provider := &fakeThemeHistoryProvider{
		items: []foundation.ThemeOverview{{Theme: "kpl:801001", Name: "芯片", TradeDate: "2026-08-07"}},
		meta:  foundation.SourceMeta{Source: "theme-radar:history", TradeDate: "2026-08-07", SnapshotID: "kpl-hist-2026-08-07", FallbackReason: "历史回放"},
		dates: []string{"2026-08-07", "2026-08-06"},
	}
	server := NewServer(Config{ThemeOverview: provider})

	live := httptest.NewRecorder()
	server.ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/api/v1/themes/overview", nil))
	if live.Code != http.StatusOK {
		t.Fatalf("live overview status=%d body=%s", live.Code, live.Body.String())
	}
	var liveBody struct {
		Data       []foundation.ThemeOverview `json:"data"`
		Meta       foundation.SourceMeta      `json:"meta"`
		TradeDates []string                   `json:"trade_dates"`
	}
	if err := json.Unmarshal(live.Body.Bytes(), &liveBody); err != nil {
		t.Fatalf("decode live overview: %v", err)
	}
	if len(liveBody.TradeDates) != 2 || liveBody.TradeDates[0] != "2026-08-07" {
		t.Fatalf("live overview trade_dates=%+v", liveBody.TradeDates)
	}

	historical := httptest.NewRecorder()
	server.ServeHTTP(historical, httptest.NewRequest(http.MethodGet, "/api/v1/themes/overview?trade_date=2026-08-07", nil))
	if historical.Code != http.StatusOK {
		t.Fatalf("historical overview status=%d body=%s", historical.Code, historical.Body.String())
	}
	if provider.requestedDate != "2026-08-07" {
		t.Fatalf("historical provider requested date=%q", provider.requestedDate)
	}
	var historicalBody struct {
		Data       []foundation.ThemeOverview `json:"data"`
		Meta       foundation.SourceMeta      `json:"meta"`
		TradeDates []string                   `json:"trade_dates"`
	}
	if err := json.Unmarshal(historical.Body.Bytes(), &historicalBody); err != nil {
		t.Fatalf("decode historical overview: %v", err)
	}
	if len(historicalBody.Data) != 1 || historicalBody.Data[0].Theme != "kpl:801001" {
		t.Fatalf("historical data=%+v", historicalBody.Data)
	}
	if historicalBody.Meta.SnapshotID != "kpl-hist-2026-08-07" || len(historicalBody.TradeDates) != 2 {
		t.Fatalf("historical meta=%+v trade_dates=%+v", historicalBody.Meta, historicalBody.TradeDates)
	}
}

func TestThemeOverviewHistoricalErrors(t *testing.T) {
	provider := &fakeThemeHistoryProvider{dates: []string{"2026-08-07"}}
	server := NewServer(Config{ThemeOverview: provider})

	bad := httptest.NewRecorder()
	server.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/api/v1/themes/overview?trade_date=bad-date", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid date status=%d", bad.Code)
	}

	provider.err = fmt.Errorf("%w: 2026-08-07 尚未入库", sector.ErrHistoryUnavailable)
	missing := httptest.NewRecorder()
	server.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/api/v1/themes/overview?trade_date=2026-08-07", nil))
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "尚未入库") {
		t.Fatalf("missing history status=%d body=%s", missing.Code, missing.Body.String())
	}
}

func TestOrderHistoricalThemeCandidatesKeepsLeadersFirst(t *testing.T) {
	items := []themeCandidate{
		{Stock: foundation.BoardStock{Symbol: "000002.SZ", Name: "跟风"}},
		{Stock: foundation.BoardStock{Symbol: "000003.SZ", RankRole: "龙二", RankScore: 88}},
		{Stock: foundation.BoardStock{Symbol: "000001.SZ", Name: "龙头"}},
		{Stock: foundation.BoardStock{Symbol: "000004.SZ", RankRole: "龙一", RankScore: 96}},
	}
	orderHistoricalThemeCandidates(items)
	got := []string{items[0].Stock.Symbol, items[1].Stock.Symbol, items[2].Stock.Symbol, items[3].Stock.Symbol}
	want := []string{"000004.SZ", "000003.SZ", "000001.SZ", "000002.SZ"}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("order=%v want %v", got, want)
		}
	}
}

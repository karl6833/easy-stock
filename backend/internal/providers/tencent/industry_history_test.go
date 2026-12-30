package tencent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIndustryHistoryReconstructsMetricsFromBoardKLine(t *testing.T) {
	baseDay := time.Date(2026, 7, 1, 0, 0, 0, 0, time.FixedZone("CST", 8*60*60))
	dateAt := func(index int) string { return baseDay.AddDate(0, 0, index).Format(time.DateOnly) }
	targetDate := dateAt(29)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mktHs/rank":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"bd_code": "pt1", "bd_name": "电池", "bd_zxj": "1", "bd_zdf": "0", "bd_zdf5": "0", "bd_zdf20": "0"},
					{"bd_code": "pt2", "bd_name": "芯片", "bd_zxj": "1", "bd_zdf": "0", "bd_zdf5": "0", "bd_zdf20": "0"},
					{"bd_code": "pt3", "bd_name": "新建板块", "bd_zxj": "1", "bd_zdf": "0", "bd_zdf5": "0", "bd_zdf20": "0"},
				},
			})
		case "/appstock/app/newfqkline/get":
			param := r.URL.Query().Get("param")
			code := strings.Split(param, ",")[0]
			bars := [][]any{}
			count := 30
			if code == "pt3" {
				count = 10
			}
			for index := 0; index < count; index++ {
				closeValue := 100 + float64(index)
				if code == "pt2" {
					closeValue = 100 + 2*float64(index)
				}
				bars = append(bars, []any{dateAt(index), "1", fmt.Sprintf("%.4f", closeValue), "2", "0.5", "100"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{code: map[string]any{"day": bars}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := NewClient(
		WithIndustryBaseURL(server.URL+"/mktHs/rank"),
		WithKLineBaseURL(server.URL+"/appstock/app/newfqkline/get"),
	)
	result, err := client.IndustryHistory(context.Background(), []string{targetDate})
	if err != nil {
		t.Fatalf("IndustryHistory: %v", err)
	}
	items := result[targetDate]
	if len(items) != 2 {
		t.Fatalf("expected boards with full history only, got %+v", items)
	}
	if items[0].Code != "pt2" || items[1].Code != "pt1" {
		t.Fatalf("items not sorted by daily change: %+v", items)
	}
	checkNear := func(label string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Fatalf("%s=%v want %v", label, got, want)
		}
	}
	closePt2 := 100 + 2*float64(29)
	wantDaily := (closePt2/(closePt2-2) - 1) * 100
	wantFive := (closePt2/(closePt2-10) - 1) * 100
	wantTwenty := (closePt2/(closePt2-40) - 1) * 100
	checkNear("daily", items[0].ChangePercent, wantDaily)
	checkNear("five", items[0].FiveDayChangePercent, wantFive)
	checkNear("twenty", items[0].TwentyDayChange, wantTwenty)
	checkNear("score", items[0].Score, tencentIndustryScore(wantDaily, wantFive, wantTwenty))
	if items[0].Name != "芯片" || items[0].Meta.TradeDate != targetDate || items[0].Meta.Source != "tencent:industry-history" {
		t.Fatalf("unexpected item metadata: %+v", items[0])
	}
	if len(items[0].Meta.AvailableFields) != 3 {
		t.Fatalf("unexpected available fields: %+v", items[0].Meta.AvailableFields)
	}
	if items[0].RisingCount != 0 || items[0].LeaderName != "" {
		t.Fatalf("historical industry breadth/leader should stay empty: %+v", items[0])
	}
}

func TestIndustryHistoryFailsOnBoardKLineError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mktHs/rank":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{{"bd_code": "pt1", "bd_name": "电池", "bd_zxj": "1", "bd_zdf": "0", "bd_zdf5": "0", "bd_zdf20": "0"}},
			})
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	client := NewClient(
		WithIndustryBaseURL(server.URL+"/mktHs/rank"),
		WithKLineBaseURL(server.URL+"/appstock/app/newfqkline/get"),
	)
	if _, err := client.IndustryHistory(context.Background(), []string{"2026-07-30"}); err == nil || !strings.Contains(err.Error(), "tencent industry history failed") {
		t.Fatalf("expected aggregated industry history error, got %v", err)
	}
}

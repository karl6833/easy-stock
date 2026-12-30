package duanxianxia

import (
	"context"
	"strings"
	"time"
)

const historicalSnapshotPrefix = "kpl-hist-"

// HistoricalSnapshotID returns the deterministic snapshot identifier used to
// serve a persisted historical trade date through the existing snapshot APIs.
func HistoricalSnapshotID(tradeDate string) string {
	return historicalSnapshotPrefix + strings.TrimSpace(tradeDate)
}

// ParseHistoricalSnapshotID parses a kpl-hist-YYYY-MM-DD snapshot identifier.
func ParseHistoricalSnapshotID(id string) (string, bool) {
	value := strings.TrimSpace(id)
	if !strings.HasPrefix(value, historicalSnapshotPrefix) {
		return "", false
	}
	date := strings.TrimPrefix(value, historicalSnapshotPrefix)
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return "", false
	}
	return date, true
}

// IsHistoricalSnapshotID reports whether id refers to a persisted history day.
func IsHistoricalSnapshotID(id string) bool {
	_, ok := ParseHistoricalSnapshotID(id)
	return ok
}

// HistoricalDay reads one persisted history row. complete=false means the row
// exists but still has missing themes, leaders, or industry metrics.
func (s *Service) HistoricalDay(ctx context.Context, tradeDate string) (HistoryDay, bool, bool, error) {
	return s.store.LoadHistoryDay(ctx, tradeDate)
}

// HistoryDates returns the most recent persisted history trade dates.
func (s *Service) HistoryDates(ctx context.Context, limit int) ([]string, error) {
	return s.store.RecentHistoryDates(ctx, limit)
}

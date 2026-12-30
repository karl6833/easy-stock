package duanxianxia

import (
	"time"

	"easy-stock/backend/internal/foundation"
)

const (
	DefaultBaseURL  = "https://api.duanxianxia.com"
	websiteURL      = "https://duanxianxia.com/"
	RotationPageURL = websiteURL + "#/home/web/platerotat"
	SourceID        = "duanxianxia:kaipanla"
)

type RankPoint struct {
	TradeDate string  `json:"trade_date"`
	Rank      int     `json:"rank"`
	Strength  float64 `json:"strength"`
}

type Leader struct {
	Rank   int    `json:"rank"`
	Role   string `json:"role"`
	Symbol string `json:"symbol"`
	Name   string `json:"name"`
}

type Theme struct {
	Code          string      `json:"code"`
	Name          string      `json:"name"`
	Rank          int         `json:"rank"`
	Strength      float64     `json:"strength"`
	ChangePercent float64     `json:"change_percent,omitempty"`
	History       []RankPoint `json:"history,omitempty"`
	Leaders       []Leader    `json:"leaders,omitempty"`
	LeadersLoaded bool        `json:"leaders_loaded,omitempty"`
	NoLeaders     bool        `json:"no_leaders,omitempty"`
}

// Rotation is the complete 20-trading-day Kaipanla theme ranking matrix.
type Rotation struct {
	TradeDates []string      `json:"trade_dates"`
	Days       []RotationDay `json:"days"`
}

type RotationDay struct {
	TradeDate string  `json:"trade_date"`
	Themes    []Theme `json:"themes"`
}

// HistoryDay is one persisted trading day of the theme radar history table.
type HistoryDay struct {
	TradeDate string                              `json:"trade_date"`
	FetchedAt time.Time                           `json:"fetched_at"`
	Themes    []Theme                             `json:"themes"`
	Industry  []foundation.MarketIndustryMomentum `json:"industry,omitempty"`
}

type Snapshot struct {
	ID        string    `json:"id"`
	TradeDate string    `json:"trade_date"`
	FetchedAt time.Time `json:"fetched_at"`
	Themes    []Theme   `json:"themes"`
}

type LimitUpPoolSnapshot struct {
	ID         string                    `json:"id"`
	TradeDate  string                    `json:"trade_date"`
	FetchedAt  time.Time                 `json:"fetched_at"`
	ModifiedAt time.Time                 `json:"modified_at,omitempty"`
	SourceURL  string                    `json:"source_url"`
	ETag       string                    `json:"etag,omitempty"`
	Events     []foundation.LimitUpEvent `json:"events"`
}

func (s Snapshot) FindTheme(code string) (Theme, bool) {
	for _, theme := range s.Themes {
		if theme.Code == code {
			return theme, true
		}
	}
	return Theme{}, false
}

type SyncState struct {
	LastAttemptAt time.Time
	NextAllowedAt time.Time
	LastSuccessAt time.Time
	LastError     string
}

type FetchMeta struct {
	LastAttemptAt time.Time
	NextAllowedAt time.Time
	LastSuccessAt time.Time
	RefreshError  string
	Refreshed     bool
	FromCache     bool
}

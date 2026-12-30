package duanxianxia

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"easy-stock/backend/internal/foundation"
)

type rotationResponse struct {
	First string   `json:"first"`
	Dates []string `json:"dates"`
	Rows  []struct {
		Rank  int `json:"rank"`
		Cells []struct {
			Code     string      `json:"code"`
			Name     string      `json:"name"`
			Strength json.Number `json:"strong"`
			Change   json.Number `json:"zf"`
		} `json:"cells"`
	} `json:"rows"`
}

func (rotation rotationResponse) themes() (string, []Theme, error) {
	if len(rotation.Dates) == 0 {
		return "", nil, fmt.Errorf("rotation has no trade dates")
	}
	var current []Theme
	history := make(map[string][]RankPoint)
	for column, date := range rotation.Dates {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return "", nil, fmt.Errorf("invalid rotation trade date %q", date)
		}
		for _, row := range rotation.Rows {
			if row.Rank <= 0 || column >= len(row.Cells) {
				continue
			}
			cell := row.Cells[column]
			code, name := strings.TrimSpace(cell.Code), strings.TrimSpace(cell.Name)
			if code == "" || name == "" {
				continue
			}
			strength, err := cell.Strength.Float64()
			if err != nil {
				return "", nil, fmt.Errorf("invalid rotation strength for %s on %s: %w", code, date, err)
			}
			history[code] = append(history[code], RankPoint{TradeDate: date, Rank: row.Rank, Strength: strength})
			if column == 0 {
				current = append(current, Theme{Code: code, Name: name, Rank: row.Rank, Strength: strength})
			}
		}
	}
	if len(current) == 0 {
		return "", nil, fmt.Errorf("rotation has no current themes")
	}
	sort.SliceStable(current, func(i, j int) bool { return current[i].Rank < current[j].Rank })
	if rotation.First != "" && current[0].Code != rotation.First {
		return "", nil, fmt.Errorf("rotation first code %s does not match rank one %s", rotation.First, current[0].Code)
	}
	for i := range current {
		current[i].History = history[current[i].Code]
	}
	return rotation.Dates[0], current, nil
}

// matrix converts the upstream rotation table into one ranking row per trade date.
func (rotation rotationResponse) matrix() (Rotation, error) {
	if len(rotation.Dates) == 0 {
		return Rotation{}, fmt.Errorf("rotation has no trade dates")
	}
	result := Rotation{TradeDates: append([]string(nil), rotation.Dates...)}
	themesByColumn := make([][]Theme, len(rotation.Dates))
	for column, date := range rotation.Dates {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return Rotation{}, fmt.Errorf("invalid rotation trade date %q", date)
		}
		for _, row := range rotation.Rows {
			if row.Rank <= 0 || column >= len(row.Cells) {
				continue
			}
			cell := row.Cells[column]
			code, name := strings.TrimSpace(cell.Code), strings.TrimSpace(cell.Name)
			if code == "" || name == "" {
				continue
			}
			strength, err := cell.Strength.Float64()
			if err != nil {
				return Rotation{}, fmt.Errorf("invalid rotation strength for %s on %s: %w", code, date, err)
			}
			change := 0.0
			if raw := strings.TrimSpace(cell.Change.String()); raw != "" {
				parsed, err := cell.Change.Float64()
				if err != nil {
					return Rotation{}, fmt.Errorf("invalid rotation change for %s on %s: %w", code, date, err)
				}
				change = parsed
			}
			themesByColumn[column] = append(themesByColumn[column], Theme{Code: code, Name: name, Rank: row.Rank, Strength: strength, ChangePercent: change})
		}
	}
	for column, date := range rotation.Dates {
		themes := themesByColumn[column]
		if len(themes) == 0 {
			return Rotation{}, fmt.Errorf("rotation has no themes on %s", date)
		}
		sort.SliceStable(themes, func(i, j int) bool { return themes[i].Rank < themes[j].Rank })
		result.Days = append(result.Days, RotationDay{TradeDate: date, Themes: themes})
	}
	return result, nil
}

// themesOn returns one trade date's themes with rank history clipped to dates on or before it.
func (rotation Rotation) themesOn(tradeDate string) ([]Theme, bool) {
	var day *RotationDay
	for index := range rotation.Days {
		if rotation.Days[index].TradeDate == tradeDate {
			day = &rotation.Days[index]
			break
		}
	}
	if day == nil {
		return nil, false
	}
	history := map[string][]RankPoint{}
	for _, candidate := range rotation.Days {
		if candidate.TradeDate > tradeDate {
			continue
		}
		for _, theme := range candidate.Themes {
			history[theme.Code] = append(history[theme.Code], RankPoint{TradeDate: candidate.TradeDate, Rank: theme.Rank, Strength: theme.Strength})
		}
	}
	for code := range history {
		points := history[code]
		sort.SliceStable(points, func(i, j int) bool { return points[i].TradeDate > points[j].TradeDate })
		history[code] = points
	}
	themes := make([]Theme, 0, len(day.Themes))
	for _, theme := range day.Themes {
		clone := theme
		clone.History = history[theme.Code]
		themes = append(themes, clone)
	}
	sort.SliceStable(themes, func(i, j int) bool { return themes[i].Rank < themes[j].Rank })
	return themes, true
}

type leaderStock struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Role string `json:"long"`
}

type leadersResponse struct {
	Result string `json:"result"`
	Data   []struct {
		Date   string        `json:"date"`
		Stocks []leaderStock `json:"stocks"`
	} `json:"data"`
}

func parseLeaderStocks(stocks []leaderStock) ([]Leader, error) {
	leaders := make([]Leader, 0, len(stocks))
	for i, stock := range stocks {
		symbol, err := foundation.NormalizeSymbol(stock.Code)
		if err != nil {
			return nil, fmt.Errorf("normalize leader symbol %q: %w", stock.Code, err)
		}
		name := strings.TrimSpace(stock.Name)
		if name == "" {
			return nil, fmt.Errorf("missing leader name for %s", stock.Code)
		}
		role := strings.TrimSpace(stock.Role)
		if role == "" {
			role = fmt.Sprintf("龙%d", i+1)
		}
		leaders = append(leaders, Leader{Rank: i + 1, Role: role, Symbol: symbol.Canonical, Name: name})
	}
	return leaders, nil
}

func (response leadersResponse) leadersOn(date string) ([]Leader, error) {
	if response.Result != "success" {
		return nil, fmt.Errorf("unexpected leader result %q", response.Result)
	}
	for _, day := range response.Data {
		if day.Date != date {
			continue
		}
		if day.Stocks == nil {
			return nil, fmt.Errorf("missing leader stocks for %s", date)
		}
		return parseLeaderStocks(day.Stocks)
	}
	return nil, fmt.Errorf("leader response has no entry for %s", date)
}

// leadersByDate returns every explicitly reported trade date; dates with nil stocks stay absent.
func (response leadersResponse) leadersByDate() (map[string][]Leader, error) {
	if response.Result != "success" {
		return nil, fmt.Errorf("unexpected leader result %q", response.Result)
	}
	result := make(map[string][]Leader, len(response.Data))
	for _, day := range response.Data {
		date := strings.TrimSpace(day.Date)
		if date == "" || day.Stocks == nil {
			continue
		}
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return nil, fmt.Errorf("invalid leader trade date %q", date)
		}
		leaders, err := parseLeaderStocks(day.Stocks)
		if err != nil {
			return nil, fmt.Errorf("leaders on %s: %w", date, err)
		}
		result[date] = leaders
	}
	return result, nil
}

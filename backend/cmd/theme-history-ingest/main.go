// Command theme-history-ingest backfills Kaipanla theme history into the
// theme-radar SQLite database. Run it manually or from crontab; the backend
// service never schedules or triggers historical ingestion itself.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"easy-stock/backend/internal/providers/duanxianxia"
	"easy-stock/backend/internal/providers/tencent"
)

type options struct {
	days        int
	date        string
	force       bool
	dbPath      string
	baseURL     string
	concurrency int
}

func main() {
	var opts options
	flag.IntVar(&opts.days, "days", duanxianxia.DefaultHistoryDays, "number of latest trading days to backfill (1-20)")
	flag.StringVar(&opts.date, "date", "", "re-ingest one trade date (YYYY-MM-DD, forces refresh of that day)")
	flag.BoolVar(&opts.force, "force", false, "re-ingest selected days even when already complete")
	flag.StringVar(&opts.dbPath, "db", "", "theme-radar.db path (defaults to A_STOCK_THEME_RADAR_DB or the server data directory)")
	flag.StringVar(&opts.baseURL, "base-url", "", "duanxianxia base URL (defaults to A_STOCK_DUANXIANXIA_BASE_URL or the public host)")
	flag.IntVar(&opts.concurrency, "concurrency", duanxianxia.DefaultHistoryConcurrency, "parallel leader and industry requests")
	flag.Parse()

	if opts.days < 1 || opts.days > duanxianxia.MaxHistoryDays {
		log.Fatalf("days must be between 1 and %d: upstream only provides %d trading days", duanxianxia.MaxHistoryDays, duanxianxia.MaxHistoryDays)
	}
	if opts.concurrency <= 0 {
		opts.concurrency = 1
	}
	dbPath, err := resolveDBPath(opts.dbPath)
	if err != nil {
		log.Fatal(err)
	}
	baseURL := strings.TrimSpace(opts.baseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("A_STOCK_DUANXIANXIA_BASE_URL"))
	}
	store, err := duanxianxia.OpenStore(dbPath)
	if err != nil {
		log.Fatalf("open theme radar database %s: %v", dbPath, err)
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := duanxianxia.NewClient(duanxianxia.ClientConfig{BaseURL: baseURL})
	summary, err := duanxianxia.IngestHistory(ctx, client, client, tencent.NewClient(), store, duanxianxia.HistoryIngestConfig{
		Days:        opts.days,
		Date:        opts.date,
		Force:       opts.force,
		Concurrency: opts.concurrency,
	})
	if err != nil {
		log.Fatalf("ingest theme history: %v", err)
	}
	fmt.Printf("theme history: db=%s days=%d targets=%d complete=%d incomplete=%d skipped=%d unsealed=%d\n",
		dbPath, opts.days, len(summary.Targets), len(summary.Complete), len(summary.Incomplete), len(summary.Skipped), len(summary.Unsealed))
	for _, failure := range summary.Incomplete {
		fmt.Printf("  incomplete %s: %s\n", failure.TradeDate, strings.Join(failure.Reasons, "；"))
	}
	if summary.HasFailures() {
		os.Exit(1)
	}
}

func resolveDBPath(flagValue string) (string, error) {
	if value := strings.TrimSpace(flagValue); value != "" {
		return value, nil
	}
	if value := strings.TrimSpace(os.Getenv("A_STOCK_THEME_RADAR_DB")); value != "" {
		return value, nil
	}
	if configDir, err := os.UserConfigDir(); err == nil {
		dataDir := preferredDataDir(configDir)
		if dataDir != "" {
			return filepath.Join(dataDir, "theme-radar.db"), nil
		}
	}
	return "", fmt.Errorf("unable to resolve theme-radar.db path; pass -db or set A_STOCK_THEME_RADAR_DB")
}

func preferredDataDir(configDir string) string {
	current := filepath.Join(configDir, "easy-stock")
	if isFile(filepath.Join(current, "settings.json")) {
		return current
	}
	legacy := filepath.Join(configDir, "a-stock-ai")
	if isFile(filepath.Join(legacy, "settings.json")) {
		return legacy
	}
	return current
}

func isFile(filePath string) bool {
	info, err := os.Stat(filePath)
	return err == nil && !info.IsDir()
}

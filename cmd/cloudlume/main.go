// Command cloudlume is a k9s-style TUI that maps cloud resources found via
// local credentials into one organized dashboard.
package main

import (
	"context"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/config"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/provider/aws"
	"github.com/steamedeo/cloudlume/internal/store"
	"github.com/steamedeo/cloudlume/internal/tui"
	"github.com/steamedeo/cloudlume/internal/usage"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "cloudlume: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	dbPath, err := store.DefaultPath()
	if err != nil {
		return err
	}
	// Before Open, so the copy predates any schema migration. Failing to
	// back up is no reason to refuse to start.
	if err := store.Backup(ctx, dbPath, cfg.Backups); err != nil {
		fmt.Fprintf(os.Stderr, "cloudlume: %v\n", err)
	}
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("open local database %s: %w", dbPath, err)
	}
	defer func() { _ = db.Close() }()

	settingsRepo := db.Settings()
	saved, err := settingsRepo.Load(ctx)
	if err != nil {
		return err
	}

	linksRepo := db.Links()
	manualLinks, err := linksRepo.List(ctx)
	if err != nil {
		return err
	}

	snapshots := db.Snapshots()
	// The last saved scan of every account is shown until live scans land.
	// A failure here only costs the instant start, so it is not fatal.
	cached, err := snapshots.Latest(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cloudlume: could not load saved resources: %v\n", err)
	}

	provider.Register(aws.New(cfg))
	providers := provider.All()

	// Scope providers to the saved regions before the first scan starts.
	provider.ApplyRegions(providers, saved.Regions)

	meter := usage.NewMeter(db.Usage())
	// Starts the count from what was already used today.
	if err := meter.Flush(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "cloudlume: %v\n", err)
	}
	provider.ApplyRecorder(providers, meter)

	m := tui.New(tui.Options{
		Usage:        meter,
		Providers:    providers,
		Settings:     saved,
		SettingsRepo: settingsRepo,
		Snapshots:    snapshots,
		Cached:       cached,
		LinksRepo:    linksRepo,
		Links:        manualLinks,
	})

	_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
	// A scan cut short by quitting has not saved its calls yet.
	if ferr := meter.Flush(ctx); ferr != nil {
		fmt.Fprintf(os.Stderr, "cloudlume: %v\n", ferr)
	}
	return err
}

// Command telliebot runs the Discord bot.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	_ "time/tzdata" // time zones for notifications, even without a system zoneinfo

	"github.com/elliepup/telliebot/internal/anilist"
	"github.com/elliepup/telliebot/internal/backup"
	"github.com/elliepup/telliebot/internal/bot"
	"github.com/elliepup/telliebot/internal/config"
	"github.com/elliepup/telliebot/internal/logging"
	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
	"github.com/elliepup/telliebot/internal/tmdb"
)

// version is set at build time (-ldflags "-X main.version=v1.2.0").
var version = "dev"

func main() {
	slog.SetDefault(logging.New(os.Stderr))
	slog.Info("starting telliebot", "version", version)
	cfg, err := config.Load()
	if err != nil {
		slog.Error("load config", "err", err)
		os.Exit(1)
	}

	store, err := storage.Open(cfg.DBPath)
	if err != nil {
		slog.Error("open database", "path", cfg.DBPath, "err", err)
		os.Exit(1)
	}
	defer store.Close()

	if cfg.BackupDir != "" {
		if err := backup.CheckDir(cfg.BackupDir); err != nil {
			slog.Error("backup folder", "dir", cfg.BackupDir, "err", err)
			os.Exit(1)
		}
	}

	sources := map[pick.Kind]pick.Source{
		pick.Anime: anilist.New(),
	}
	if cfg.TMDBAPIKey != "" {
		t := tmdb.New(cfg.TMDBAPIKey)
		sources[pick.Movie] = t.Movies()
		sources[pick.Show] = t.Shows()
	} else {
		slog.Info("TMDB_API_KEY not set; movies and shows are disabled")
	}

	b, err := bot.New(cfg.BotToken, cfg.GuildID, sources, store)
	if err != nil {
		slog.Error("create bot", "err", err)
		os.Exit(1)
	}
	if err := b.Open(); err != nil {
		slog.Error("start bot", "err", err)
		os.Exit(1)
	}
	defer b.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	backupsDone := make(chan struct{})
	if cfg.BackupDir != "" {
		slog.Info("daily backups on", "dir", cfg.BackupDir, "after", fmt.Sprintf("%02d:00 UTC", cfg.BackupHour), "keep", cfg.BackupKeep)
		go func() {
			defer close(backupsDone)
			backup.New(store, cfg.BackupDir, cfg.BackupHour, cfg.BackupKeep).Run(ctx)
		}()
	} else {
		close(backupsDone)
	}
	slog.Info("telliebot is running; press Ctrl+C to stop", "db", cfg.DBPath)
	<-ctx.Done()
	slog.Info("shutting down")
	<-backupsDone // don't close the database under a running backup
}

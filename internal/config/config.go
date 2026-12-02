// Package config loads telliebot's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// Config holds runtime settings.
type Config struct {
	// BotToken is the Discord bot token. Required.
	BotToken string
	// GuildID, if set, registers slash commands to a single server so they
	// show up instantly while developing. Empty means global commands.
	GuildID string
	// TMDBAPIKey enables movies and shows. Accepts either a v3 API key or a
	// v4 read access token. Empty disables TMDB.
	TMDBAPIKey string
	// DBPath is where the SQLite database (seen list, watchlist) lives.
	DBPath string
	// BackupDir, if set, turns on daily database backups into that folder.
	BackupDir string
	// BackupHour is the hour (0-23, UTC) after which each day's backup is
	// made.
	BackupHour int
	// BackupKeep is how many daily backups to keep.
	BackupKeep int
}

// Load reads configuration from the environment, falling back to a .env
// file in the working directory. Real environment variables take precedence.
func Load() (Config, error) {
	_ = godotenv.Load() // optional; missing .env is fine (e.g. in Docker)

	c := Config{
		BotToken:   strings.TrimPrefix(strings.TrimSpace(os.Getenv("BOT_TOKEN")), "Bot "),
		GuildID:    strings.TrimSpace(os.Getenv("GUILD_ID")),
		TMDBAPIKey: strings.TrimSpace(os.Getenv("TMDB_API_KEY")),
		DBPath:     strings.TrimSpace(os.Getenv("DB_PATH")),
	}
	if c.DBPath == "" {
		c.DBPath = "telliebot.db"
	}
	c.BackupDir = strings.TrimSpace(os.Getenv("BACKUP_DIR"))
	var err error
	if c.BackupHour, err = intEnv("BACKUP_HOUR", 3, 0, 23); err != nil {
		return c, err
	}
	if c.BackupKeep, err = intEnv("BACKUP_KEEP", 7, 1, 365); err != nil {
		return c, err
	}
	if c.BotToken == "" {
		return c, errors.New("BOT_TOKEN is not set")
	}
	return c, nil
}

// intEnv reads a whole number from the environment, or def if unset.
func intEnv(name string, def, lo, hi int) (int, error) {
	s := strings.TrimSpace(os.Getenv(name))
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return def, fmt.Errorf("%s must be a whole number from %d to %d, not %q", name, lo, hi, s)
	}
	return n, nil
}

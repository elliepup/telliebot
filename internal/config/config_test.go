package config

import "testing"

func TestBackupSettings(t *testing.T) {
	t.Setenv("BOT_TOKEN", "x")
	t.Setenv("BACKUP_DIR", "")
	t.Setenv("BACKUP_HOUR", "")
	t.Setenv("BACKUP_KEEP", "")
	c, err := Load()
	if err != nil || c.BackupDir != "" || c.BackupHour != 3 || c.BackupKeep != 7 {
		t.Fatalf("defaults: %+v %v", c, err)
	}

	t.Setenv("BACKUP_DIR", " /backups ")
	t.Setenv("BACKUP_HOUR", "23")
	t.Setenv("BACKUP_KEEP", "14")
	if c, err := Load(); err != nil || c.BackupDir != "/backups" || c.BackupHour != 23 || c.BackupKeep != 14 {
		t.Errorf("set: %+v %v", c, err)
	}

	for name, bad := range map[string]string{"BACKUP_HOUR": "24", "BACKUP_KEEP": "0"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, bad)
			if _, err := Load(); err == nil {
				t.Errorf("%s=%s should be refused", name, bad)
			}
		})
	}
	t.Setenv("BACKUP_HOUR", "3am")
	if _, err := Load(); err == nil {
		t.Error("not a number")
	}
}

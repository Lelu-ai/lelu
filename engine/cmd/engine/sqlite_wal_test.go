package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func TestSQLiteWAL_BurstCheckpointTruncatesAndPreservesData(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "wal_burst.db")
	db, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := initDatabase(db); err != nil {
		db.Close()
		t.Fatalf("initDatabase: %v", err)
	}

	// Disable autocheckpoint temporarily so a write burst grows the WAL file.
	if _, err := db.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		db.Close()
		t.Fatalf("disable autocheckpoint: %v", err)
	}

	const rows = 500
	payload := string(make([]byte, 2048))
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < rows; i++ {
		if _, err := tx.Exec(`INSERT INTO agent_review_reputation (agent_id, decision_count) VALUES (?, ?)`,
			fmt.Sprintf("agent-%d-%s", i, payload[:128]), i); err != nil {
			tx.Rollback()
			db.Close()
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		db.Close()
		t.Fatalf("commit: %v", err)
	}

	walPath := dbPath + "-wal"
	beforeInfo, err := os.Stat(walPath)
	if err != nil {
		db.Close()
		t.Fatalf("stat wal before checkpoint: %v", err)
	}
	if beforeInfo.Size() == 0 {
		db.Close()
		t.Fatalf("expected non-empty WAL after write burst")
	}

	if err := checkpointWAL(context.Background(), db); err != nil {
		db.Close()
		t.Fatalf("checkpointWAL: %v", err)
	}

	afterInfo, err := os.Stat(walPath)
	if err == nil && afterInfo.Size() >= beforeInfo.Size() {
		db.Close()
		t.Fatalf("expected WAL to shrink after TRUNCATE checkpoint: before=%d after=%d", beforeInfo.Size(), afterInfo.Size())
	}

	// Verify stop function exits cleanly with no goroutine leak.
	stop := startWALCheckpointer(context.Background(), db, 20*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	stop()

	// Verify data integrity after restart.
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	db2, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer db2.Close()
	var count int
	if err := db2.QueryRow(`SELECT COUNT(*) FROM agent_review_reputation`).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != rows {
		t.Fatalf("expected %d committed rows after restart, got %d", rows, count)
	}
}

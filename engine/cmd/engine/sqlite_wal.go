package main

import (
	"context"
	"database/sql"
	"log"
	"sync"
	"time"
)

const (
	// defaultWALJournalSizeLimit caps the SQLite WAL file at 16 MiB after
	// checkpoints so burst growth does not persist indefinitely on disk.
	defaultWALJournalSizeLimit = 16 * 1024 * 1024
	defaultWALCheckpointEvery  = 60 * time.Second
)

// checkpointWAL runs a PASSIVE checkpoint first and, when no frames are busy,
// follows up with TRUNCATE so the WAL file shrinks back to disk bounds.
// Never deletes the WAL file manually and treats busy readers gracefully.
func checkpointWAL(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	var busy, logFrames, checkpointed int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
		return err
	}
	if busy == 0 && logFrames > 0 {
		if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err != nil {
			return err
		}
	}
	return nil
}

// startWALCheckpointer periodically checkpoints and truncates the SQLite WAL
// file, and returns a stop function that cancels the loop and waits for it to
// exit cleanly (running one final TRUNCATE checkpoint before returning).
func startWALCheckpointer(parent context.Context, db *sql.DB, interval time.Duration) func() {
	if db == nil {
		return func() {}
	}
	if interval <= 0 {
		interval = defaultWALCheckpointEvery
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := checkpointWAL(ctx, db); err != nil && ctx.Err() == nil {
					log.Printf("warning: sqlite WAL checkpoint failed: %v", err)
				}
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			wg.Wait()
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutCancel()
			if err := checkpointWAL(shutCtx, db); err != nil {
				log.Printf("warning: final sqlite WAL checkpoint failed: %v", err)
			}
		})
	}
}

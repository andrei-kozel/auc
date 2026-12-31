package privacy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
)

// ErasureRecord is one durable record exported outside the primary database after an erasure
// transaction commits (m5-design §8.2, ADR-0013 §5). It holds participant and user IDs and timestamps
// only — never nicknames or messages — so a PITR or backup restore can replay erasures
// executed after the backup point before the restored database takes traffic.
type ErasureRecord struct {
	RequestID      string    `json:"requestId,omitempty"`
	ParticipantIDs []string  `json:"participantIds"`
	UserIDs        []string  `json:"userIds,omitempty"` // accounts whose login name was erased
	ExecutedAt     time.Time `json:"executedAt"`
}

// ErasureExporter persists completed erasure batches to a durable store independent of the
// primary database.
type ErasureExporter interface {
	Export(ctx context.Context, rec ErasureRecord) error
}

// FileErasureExporter appends one JSON-encoded ErasureRecord per line (NDJSON) to a file
// outside PostgreSQL (for example on a backup-synced volume) and fsyncs after each write.
type FileErasureExporter struct {
	path string
	mu   sync.Mutex
}

// NewFileErasureExporter returns an exporter writing to path.
func NewFileErasureExporter(path string) *FileErasureExporter {
	return &FileErasureExporter{path: path}
}

// Export appends rec as a single NDJSON line and syncs the file before returning.
func (f *FileErasureExporter) Export(ctx context.Context, rec ErasureRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(rec.ParticipantIDs) == 0 && len(rec.UserIDs) == 0 {
		return nil
	}
	rec.ParticipantIDs = slices.Clone(rec.ParticipantIDs)
	slices.Sort(rec.ParticipantIDs)
	rec.ExecutedAt = rec.ExecutedAt.UTC()
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("privacy: marshal erasure record: %w", err)
	}
	line = append(line, '\n')

	f.mu.Lock()
	defer f.mu.Unlock()
	if dir := filepath.Dir(f.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("privacy: create erasure log dir: %w", err)
		}
	}
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("privacy: open erasure log: %w", err)
	}
	if _, err := file.Write(line); err != nil {
		_ = file.Close()
		return fmt.Errorf("privacy: write erasure log: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("privacy: sync erasure log: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("privacy: close erasure log: %w", err)
	}
	return nil
}

// Replay re-applies every participant ID from an NDJSON stream of ErasureRecords against
// the database (restore runbook, ADR-0013 §5, m5-design §8.2). It does not re-export records.
func (e *Eraser) Replay(ctx context.Context, r io.Reader) (EraseResult, error) {
	var res EraseResult
	seen := map[string]struct{}{}
	var ids, users []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec ErasureRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return res, fmt.Errorf("privacy: replay line %d: %w", lineNo, err)
		}
		for _, id := range rec.UserIDs {
			if uuid.Validate(id) != nil {
				return res, fmt.Errorf("privacy: replay line %d: invalid user id %q", lineNo, id)
			}
			users = append(users, id)
		}
		for _, id := range rec.ParticipantIDs {
			id = strings.ToLower(strings.TrimSpace(id))
			if uuid.Validate(id) != nil {
				return res, fmt.Errorf("privacy: replay line %d: invalid participant id %q", lineNo, id)
			}
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return res, fmt.Errorf("privacy: read erasure log: %w", err)
	}
	slices.Sort(ids)
	for start := 0; start < len(ids); start += e.batch {
		batch := ids[start:min(start+e.batch, len(ids))]
		erased, err := e.eraseBatch(ctx, "", nil, batch, &res)
		if err != nil {
			return res, err
		}
		if e.notify != nil {
			for streamerID, pids := range erased {
				e.notify.ParticipantsErased(ctx, streamerID, pids)
			}
		}
	}
	if _, err := e.pool.Exec(ctx, eraseLoginSQL+` AND u.id = ANY($2::uuid[])`, auction.AnonymousNickname, users); err != nil {
		return res, fmt.Errorf("privacy: replay login names: %w", err)
	}
	e.logger.InfoContext(ctx, "privacy: erasure replay done", "input_ids", len(ids), "input_users", len(users),
		"participants", res.Participants, "renamed", res.Renamed, "messages", res.Messages)
	return res, nil
}

// ReplayFile opens path and replays its NDJSON erasure records.
func (e *Eraser) ReplayFile(ctx context.Context, path string) (EraseResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return EraseResult{}, fmt.Errorf("privacy: open erasure log: %w", err)
	}
	defer f.Close()
	return e.Replay(ctx, f)
}

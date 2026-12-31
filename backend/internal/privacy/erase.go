package privacy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/cdn"
	"auc/backend/internal/platform/db"
)

// EraseBatch is the most participants one erasure transaction touches (m5-design §8.2).
const EraseBatch = 200

// EraseMaxAttempts is how often River tries an erasure before the request turns failed.
const EraseMaxAttempts = 5

// ErasureNotifier tells running auctions that participants were erased (engine.
// ParticipantsErased; engineer A, M5 PR 15): each running actor of the streamer replaces the
// names in memory, re-snapshots its privileged subscribers and drops its public snapshot
// cache. app.go passes a no-op until PR 15 lands.
type ErasureNotifier interface {
	ParticipantsErased(ctx context.Context, streamerID string, participantIDs []string)
}

// EraseArgs is the privacy.erase job: erase the scope of one privacy request.
type EraseArgs struct {
	RequestID string `json:"requestId"`
}

// Kind implements river.JobArgs.
func (EraseArgs) Kind() string { return "privacy.erase" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (EraseArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: river.QueueDefault, MaxAttempts: EraseMaxAttempts}
}

// EraserOptions configure an Eraser.
type EraserOptions struct {
	Pool     *pgxpool.Pool
	Logger   *slog.Logger
	Notify   ErasureNotifier // nil = nobody to tell
	Exporter ErasureExporter // nil = no independent durable export
	Now      func() time.Time
	Batch    int // participants per transaction; 0 = EraseBatch
}

// Eraser runs erasures (m5-design §8.2, ADR-0013, V7): it edits participants, bid_texts and
// inbox.raw only, and writes erasure_log. Amounts, lots, events, snapshots and read models
// hold ids and stay as they are.
type Eraser struct {
	pool     *pgxpool.Pool
	logger   *slog.Logger
	notify   ErasureNotifier
	exporter ErasureExporter
	now      func() time.Time
	batch    int
}

// NewEraser returns an Eraser.
func NewEraser(o EraserOptions) *Eraser {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Batch <= 0 {
		o.Batch = EraseBatch
	}
	return &Eraser{pool: o.Pool, logger: o.Logger, notify: o.Notify, exporter: o.Exporter, now: o.Now, batch: o.Batch}
}

// EraseResult counts what one run did.
type EraseResult struct {
	Participants int // erasure_log rows written
	Renamed      int // participants that became "Anonymous" in this run
	Messages     int // bid texts deleted
}

// Erase erases the scope of request requestID when it is running and marks it done. A
// request in any other state is left alone (a late retry after done). Re-running is safe:
// already-erased participants still lose any texts left and get a log row.
func (e *Eraser) Erase(ctx context.Context, requestID string) (EraseResult, error) {
	var res EraseResult
	var status, twitchID string
	var scope []string
	var decidedBy *string
	err := e.pool.QueryRow(ctx, `SELECT status, COALESCE(scope::text[], '{}'), decided_by::text, COALESCE(twitch_user_id, '')
		FROM privacy_requests WHERE id = $1 AND kind = 'erasure'`, requestID).Scan(&status, &scope, &decidedBy, &twitchID)
	if db.IsNoRows(err) {
		return res, nil
	}
	if err != nil {
		return res, fmt.Errorf("privacy: load request: %w", err)
	}
	if status != "running" {
		return res, nil
	}
	for start := 0; start < len(scope); start += e.batch {
		ids := scope[start:min(start+e.batch, len(scope))]
		erased, err := e.eraseBatch(ctx, requestID, decidedBy, ids, &res)
		if err != nil {
			return res, err
		}
		if e.exporter != nil && len(erased) > 0 {
			var exported []string
			for _, pids := range erased {
				exported = append(exported, pids...)
			}
			if err := e.exporter.Export(ctx, ErasureRecord{
				RequestID:      requestID,
				ParticipantIDs: exported,
				ExecutedAt:     e.now().UTC(),
			}); err != nil {
				return res, fmt.Errorf("privacy: export erasure record: %w", err)
			}
		}
		if e.notify != nil {
			for streamerID, ids := range erased {
				e.notify.ParticipantsErased(ctx, streamerID, ids)
			}
		}
	}
	if twitchID != "" {
		if err := e.eraseLogin(ctx, requestID, twitchID); err != nil {
			return res, err
		}
	}
	if _, err := e.pool.Exec(ctx, `UPDATE privacy_requests SET status = 'done', closed_at = now()
		WHERE id = $1 AND status = 'running'`, requestID); err != nil {
		return res, fmt.Errorf("privacy: close request: %w", err)
	}
	e.logger.InfoContext(ctx, "privacy: erasure done", "request_id", requestID,
		"participants", res.Participants, "renamed", res.Renamed, "messages", res.Messages)
	return res, nil
}

// eraseLoginSQL replaces the login name of accounts nobody uses the site with: a viewer who only
// logged in to prove who they are. A streamer's, moderator's or admin's name stays, since their
// account shows it. Logging in again stores the name again.
const eraseLoginSQL = `UPDATE user_logins l SET display_name = $1 FROM users u
	WHERE u.id = l.user_id AND u.role <> 'admin'
	  AND NOT EXISTS (SELECT 1 FROM streamers s WHERE s.user_id = u.id)
	  AND NOT EXISTS (SELECT 1 FROM moderator_grants g WHERE g.user_id = u.id)`

// eraseLogin erases the login name of the requester a Twitch login identified, and exports the
// account's id for the restore replay (again on a re-run).
func (e *Eraser) eraseLogin(ctx context.Context, requestID, twitchID string) error {
	var userID string
	err := e.pool.QueryRow(ctx, eraseLoginSQL+` AND l.provider = $2 AND l.provider_user_id = $3 RETURNING u.id::text`,
		auction.AnonymousNickname, auth.ProviderTwitch, twitchID).Scan(&userID)
	if db.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("privacy: erase login name: %w", err)
	}
	if e.exporter == nil {
		return nil
	}
	if err := e.exporter.Export(ctx, ErasureRecord{RequestID: requestID, UserIDs: []string{userID}, ExecutedAt: e.now().UTC()}); err != nil {
		return fmt.Errorf("privacy: export erasure record: %w", err)
	}
	return nil
}

type erasedParticipant struct {
	id, streamerID, nickname string
	erased                   bool
}

// eraseBatch erases ids in one transaction and returns the erased participant ids per
// streamer.
func (e *Eraser) eraseBatch(ctx context.Context, requestID string, executedBy *string, ids []string, res *EraseResult) (map[string][]string, error) {
	out := map[string][]string{}
	var batch EraseResult
	err := db.InTx(ctx, e.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, streamer_id::text, nickname, erased_at IS NOT NULL
			FROM participants WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, ids)
		if err != nil {
			return err
		}
		ps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (erasedParticipant, error) {
			var p erasedParticipant
			err := row.Scan(&p.id, &p.streamerID, &p.nickname, &p.erased)
			return p, err
		})
		if err != nil {
			return err
		}
		if len(ps) == 0 {
			return nil // every participant is gone (the streamer deleted the account)
		}
		tag, err := tx.Exec(ctx, `UPDATE participants SET nickname = $2, erased_at = now(),
				source_user_key = CASE WHEN source_user_key LIKE 'name:%' THEN 'erased:' || id ELSE source_user_key END
			WHERE id = ANY($1::uuid[]) AND erased_at IS NULL`, ids, auction.AnonymousNickname)
		if err != nil {
			return err
		}
		batch.Renamed = int(tag.RowsAffected())
		deleted := map[string]int{}
		rows, err = tx.Query(ctx, `DELETE FROM bid_texts WHERE participant_id = ANY($1::uuid[]) RETURNING participant_id::text`, ids)
		if err != nil {
			return err
		}
		var pid string
		if _, err := pgx.ForEachRow(rows, []any{&pid}, func() error { deleted[pid]++; return nil }); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE inbox SET raw = NULL WHERE participant_id = ANY($1::uuid[]) AND raw IS NOT NULL`, ids); err != nil {
			return err
		}

		// Nickname reports at those streamers that name an erased nickname (As built, M5 PR
		// 17): the report row is not one of V7's tables, but it would keep the name for 12
		// months after closing.
		var streamers, names []string
		var logIDs, logParticipants, logStreamers []string
		var logCounts []int32
		for _, p := range ps {
			if !p.erased && p.nickname != auction.AnonymousNickname {
				streamers, names = append(streamers, p.streamerID), append(names, p.nickname)
			}
			logIDs = append(logIDs, uuid.Must(uuid.NewV7()).String())
			logParticipants, logStreamers = append(logParticipants, p.id), append(logStreamers, p.streamerID)
			logCounts = append(logCounts, int32(deleted[p.id]))
			batch.Messages += deleted[p.id]
			out[p.streamerID] = append(out[p.streamerID], p.id)
		}
		if len(names) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE reports r SET target_text = $3
				FROM unnest($1::uuid[], $2::text[]) AS n(streamer_id, nickname)
				WHERE r.target_kind = 'nickname' AND r.streamer_id = n.streamer_id
				  AND lower(r.target_text) = lower(n.nickname)`, streamers, names, auction.AnonymousNickname); err != nil {
				return err
			}
		}
		var reqArg *string
		if requestID != "" {
			reqArg = &requestID
		}
		if _, err := tx.Exec(ctx, `INSERT INTO erasure_log (id, request_id, participant_id, streamer_id, messages_deleted, executed_by)
			SELECT l.id, $1, l.participant_id, l.streamer_id, l.messages, $6
			FROM unnest($2::uuid[], $3::uuid[], $4::uuid[], $5::int[]) AS l(id, participant_id, streamer_id, messages)`,
			reqArg, logIDs, logParticipants, logStreamers, logCounts, executedBy); err != nil {
			return err
		}
		// V3: the streamers' public pages show the new names after a purge.
		if err := cdn.QueueStreamer(ctx, tx, logStreamers...); err != nil {
			return err
		}
		batch.Participants = len(ps)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("privacy: erase batch: %w", err)
	}
	res.Participants += batch.Participants
	res.Renamed += batch.Renamed
	res.Messages += batch.Messages
	return out, nil
}

// MarkFailed turns a running request failed (the job's last attempt failed). The admin
// queue shows it; executing it again is safe.
func (e *Eraser) MarkFailed(ctx context.Context, requestID string) error {
	_, err := e.pool.Exec(ctx, `UPDATE privacy_requests SET status = 'failed' WHERE id = $1 AND status = 'running'`, requestID)
	return err
}

type eraseWorker struct {
	river.WorkerDefaults[EraseArgs]
	eraser *Eraser
}

func (w *eraseWorker) Work(ctx context.Context, job *river.Job[EraseArgs]) error {
	_, err := w.eraser.Erase(ctx, job.Args.RequestID)
	if err == nil {
		return nil
	}
	w.eraser.logger.ErrorContext(ctx, "privacy: erasure failed", "request_id", job.Args.RequestID,
		"attempt", job.Attempt, "err", err)
	if job.Attempt >= job.MaxAttempts {
		if ferr := w.eraser.MarkFailed(context.WithoutCancel(ctx), job.Args.RequestID); ferr != nil {
			return errors.Join(err, ferr)
		}
	}
	return err
}

// AddEraseWorker registers privacy.erase.
func AddEraseWorker(w *river.Workers, e *Eraser) {
	river.AddWorker(w, &eraseWorker{eraser: e})
}

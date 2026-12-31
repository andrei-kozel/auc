package httpx

import (
	"context"
	"errors"
	"log/slog"
)

// QuietCanceled wraps a log handler: an error whose "err" is a cancelled context means that
// the browser went away or the server is stopping. It is logged as info, so alerts on errors
// stay meaningful.
func QuietCanceled(h slog.Handler) slog.Handler { return quietCanceled{h} }

type quietCanceled struct{ slog.Handler }

func (q quietCanceled) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		r.Attrs(func(a slog.Attr) bool {
			if err, ok := a.Value.Any().(error); ok && a.Key == "err" && errors.Is(err, context.Canceled) {
				r.Level = slog.LevelInfo
				return false
			}
			return true
		})
	}
	if !q.Enabled(ctx, r.Level) {
		return nil
	}
	return q.Handler.Handle(ctx, r)
}

func (q quietCanceled) WithAttrs(a []slog.Attr) slog.Handler {
	return quietCanceled{q.Handler.WithAttrs(a)}
}
func (q quietCanceled) WithGroup(n string) slog.Handler { return quietCanceled{q.Handler.WithGroup(n)} }

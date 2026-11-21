package db

import (
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"
)

// M0 L9 (nit in the M1 review): sub-millisecond timeouts round up instead of becoming "0"
// (no timeout), and negative ones are refused.
func TestMillis(t *testing.T) {
	for d, want := range map[time.Duration]string{
		5 * time.Second: "5000", time.Millisecond: "1", 500 * time.Microsecond: "1",
		1500 * time.Microsecond: "2", 0: "0",
	} {
		if got, err := millis(d); err != nil || got != want {
			t.Errorf("millis(%s) = %q, %v; want %q", d, got, err, want)
		}
	}
	if _, err := millis(-time.Second); err == nil {
		t.Error("negative timeout accepted")
	}
}

// M1 review M12: which database errors a retry may cure.
func TestIsTransient(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{&pgconn.PgError{Code: "08006"}, true},
		{&pgconn.PgError{Code: "53300"}, true},
		{&pgconn.PgError{Code: "57P01"}, true},
		{&pgconn.PgError{Code: "57014"}, true},
		{&pgconn.PgError{Code: "40001"}, true},
		{&pgconn.PgError{Code: "55P03"}, true},
		{&pgconn.PgError{Code: "23505"}, false},
		{&pgconn.PgError{Code: "22P05"}, false},
		{fmt.Errorf("x: %w", puddle.ErrClosedPool), true},
		{fmt.Errorf("x: %w", io.ErrUnexpectedEOF), true},
		{errors.New("decode: bad json"), false},
	} {
		if got := IsTransient(c.err); got != c.want {
			t.Errorf("IsTransient(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

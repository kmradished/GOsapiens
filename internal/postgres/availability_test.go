package postgres

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kmradished/GOsapiens/internal/domain"
	"io"
	"net"
	"testing"
)

func TestClassifyUnavailablePreservesCause(t *testing.T) {
	for _, cause := range []error{io.EOF, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, &pgconn.PgError{Code: "57P01"}, &pgconn.PgError{Code: "08006"}, &pgconn.PgError{Code: "42P01"}} {
		err := classify(cause)
		if !errors.Is(err, domain.ErrDatabaseUnavailable) || !errors.Is(err, cause) {
			t.Fatalf("cause=%v classified=%v", cause, err)
		}
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, errors.New("unrelated failure")} {
		if err := classify(cause); errors.Is(err, domain.ErrDatabaseUnavailable) || !errors.Is(err, cause) {
			t.Fatalf("unexpected classification: %v", err)
		}
	}
}

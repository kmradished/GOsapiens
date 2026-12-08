package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kmradished/GOsapiens/internal/domain"
)

func rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		slog.Error("rollback failed", "error", err)
	}
}

func classify(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		var connectErr *pgconn.ConnectError
		var networkErr net.Error
		if errors.As(err, &connectErr) || errors.As(err, &networkErr) ||
			errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, net.ErrClosed) || pgconn.SafeToRetry(err) {
			return fmt.Errorf("%w: %w", domain.ErrDatabaseUnavailable, err)
		}
		return err
	}
	if strings.HasPrefix(pgErr.Code, "08") {
		return fmt.Errorf("%w: %w", domain.ErrDatabaseUnavailable, err)
	}
	switch pgErr.Code {
	case "40001", "40P01":
		return fmt.Errorf("%w: %w", domain.ErrTransactionRetryable, err)
	case "57P01", "57P02", "57P03", "53300", "42P01", "42703":
		return fmt.Errorf("%w: %w", domain.ErrDatabaseUnavailable, err)
	case "23503":
		if pgErr.ConstraintName == "pairs_left_profile_fk" || pgErr.ConstraintName == "pairs_right_profile_fk" {
			return fmt.Errorf("%w: %w", domain.ErrProfileNotFound, err)
		}
	}
	return err
}

func commit(ctx context.Context, tx pgx.Tx) error {
	err := tx.Commit(ctx)
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) || errors.Is(err, pgx.ErrTxCommitRollback) {
		return classify(err)
	}
	// Нет подтверждения от сервера: нельзя обещать откат или слепо повторять.
	return fmt.Errorf("%w: %w", domain.ErrCommitUnconfirmed, err)
}

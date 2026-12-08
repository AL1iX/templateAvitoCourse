package trip

import (
	"context"
	"errors"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
)

func (r *Repository) LockCommand(ctx context.Context, id string) error {
	ctx, cancel := r.db.WithTimeout(ctx)
	defer cancel()

	const query = "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))"
	if _, err := r.db.Executor(ctx).Exec(ctx, query, id); err != nil {
		return fmt.Errorf("lock command: %w", err)
	}
	return nil
}

func (r *Repository) CommandProcessed(ctx context.Context, id string) (bool, error) {
	ctx, cancel := r.db.WithTimeout(ctx)
	defer cancel()

	query, args, err := sq.Select("1").From("processed_commands").
		Where(sq.Eq{"command_id": id}).PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return false, fmt.Errorf("build select processed command: %w", err)
	}
	var exists int
	err = r.db.Executor(ctx).QueryRow(ctx, query, args...).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find processed command: %w", err)
	}
	return true, nil
}

func (r *Repository) SaveProcessedCommand(ctx context.Context, id, tripID string) error {
	ctx, cancel := r.db.WithTimeout(ctx)
	defer cancel()

	query, args, err := sq.Insert("processed_commands").Columns("command_id", "trip_id").
		Values(id, tripID).PlaceholderFormat(sq.Dollar).ToSql()
	if err != nil {
		return fmt.Errorf("build insert processed command: %w", err)
	}
	if _, err := r.db.Executor(ctx).Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("insert processed command: %w", err)
	}
	return nil
}

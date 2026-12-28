package verify

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrTimeUp = errTimeUp

func ReadWithin(ctx context.Context, conn *pgx.Conn, c Column, limit time.Duration, yield func(Row) error) error {
	return PostgresSource(conn).(*postgresSource).readWithin(ctx, c, limit, yield)
}

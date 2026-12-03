package model

// merp fork, patch 9 (fork/README.md, merp#2374): a desired state that cannot
// be materialized names the object that failed. Materialize runs the plan from
// an empty state statement by statement, so the statement Postgres refused,
// and the object of the diff it belongs to, are known where the error is
// raised; the caller reads them as fields (cmd/plan/failure.go) instead of
// the sentence.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pgplex/pgschema/internal/diff"
)

// ObjectFailure is Postgres refusing the statement that creates one object
// of the desired state while it is materialized: the object's kind as the
// plan's steps name it (view, table, table.column, table.constraint, ...),
// its name without the schema, the SQLSTATE and Postgres's message. Its
// Error is the sentence the plan has always printed.
type ObjectFailure struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	SQLState string `json:"sqlstate"`
	Message  string `json:"message"`

	statement string
	err       error
}

func (f *ObjectFailure) Error() string {
	return fmt.Sprintf("materialize the desired state in pg_temp: %s: %v", head(f.statement), f.err)
}

func (f *ObjectFailure) Unwrap() error { return f.err }

// objectFailed is the error of statement, of d's object, which Postgres
// refused with err: an ObjectFailure when err is Postgres's own, the same
// sentence without fields otherwise (a lost connection names no object's
// fault).
func objectFailed(d diff.Diff, schema, statement string, err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return fmt.Errorf("materialize the desired state in pg_temp: %s: %w", head(statement), err)
	}
	return &ObjectFailure{
		Kind:      d.Type.String(),
		Name:      strings.TrimPrefix(d.Path, schema+"."),
		SQLState:  pgErr.Code,
		Message:   pgErr.Message,
		statement: statement,
		err:       err,
	}
}

// Package postgres guarda los comprobantes de Intio en PostgreSQL, a través de
// database/sql y con el driver que ya use el integrador.
package postgres

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/sunat"
)

// Schema crea las tablas intio_records, intio_events e intio_pauses si no
// existen. Sirve para copiarlo a las migraciones propias; si no, está Migrate.
//
//go:embed schema.sql
var Schema string

// Store es un intio.Store sobre PostgreSQL.
type Store struct{ db *sql.DB }

var _ intio.Store = (*Store)(nil)

// New usa db, que sigue siendo de quien la abrió.
func New(db *sql.DB) *Store { return &Store{db} }

// Migrate aplica Schema. Se puede llamar en cada arranque y desde varios
// procesos a la vez.
func (s *Store) Migrate(ctx context.Context) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('intio_schema'))"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, Schema)
		return err
	})
}

type txKey struct{}

// WithTx hace que las llamadas con el contexto devuelto usen tx. Así
// Engine.Submit guarda el comprobante en la misma transacción que la venta: o
// quedan los dos o ninguno. No debe usarse con Engine.Run.
func WithTx(ctx context.Context, tx *sql.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) querier(ctx context.Context) querier {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return tx
	}
	return s.db
}

func (s *Store) inTx(ctx context.Context, do func(*sql.Tx) error) error {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return do(tx)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("intio/postgres: %w", err)
	}
	defer tx.Rollback()
	if err := do(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("intio/postgres: %w", err)
	}
	return nil
}

const columns = `id, environment, company_id, key, fingerprint, ruc, type, series, number, digest, qr, xml, zip, state, code, message,
	observations, cdr, deadline, at_risk, ambiguous, attempts, duplicates, next_attempt, created_at, updated_at,
	voided, voids, reason, ticket, lease`

func scan(rows *sql.Rows) (r intio.Record, err error) {
	var observations string
	var deadline sql.NullTime
	var lease sql.NullString
	err = rows.Scan(&r.ID, &r.Environment, &r.CompanyID, &r.Key, &r.Fingerprint, &r.RUC, &r.Number.Type, &r.Number.Series, &r.Number.Number,
		&r.Digest, &r.QR, &r.XML, &r.ZIP, &r.State, &r.Code, &r.Message, &observations, &r.CDR, &deadline, &r.AtRisk, &r.Ambiguous,
		&r.Attempts, &r.Duplicates, &r.NextAttempt, &r.CreatedAt, &r.UpdatedAt,
		&r.Voided, &r.Voids, &r.Reason, &r.Ticket, &lease)
	if err != nil {
		return r, err
	}
	r.Deadline, r.Lease = deadline.Time, lease.String
	return r, json.Unmarshal([]byte(observations), &r.Observations)
}

func (s *Store) records(ctx context.Context, query string, args ...any) ([]intio.Record, error) {
	rows, err := s.querier(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("intio/postgres: %w", err)
	}
	defer rows.Close()
	var records []intio.Record
	for rows.Next() {
		record, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("intio/postgres: %w", err)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intio/postgres: %w", err)
	}
	return records, nil
}

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: !t.IsZero()} }

func encode(observations []string) (string, error) {
	encoded, err := json.Marshal(observations)
	return string(encoded), err
}

func (s *Store) Insert(ctx context.Context, r intio.Record) error {
	observations, err := encode(r.Observations)
	if err != nil {
		return err
	}
	// ON CONFLICT, y no el error de unicidad, para no abortar la transacción del
	// integrador.
	result, err := s.querier(ctx).ExecContext(ctx, `INSERT INTO intio_records (`+columns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,NULL)
		ON CONFLICT DO NOTHING`,
		r.ID, string(r.Environment), r.CompanyID, r.Key, r.Fingerprint, r.RUC, string(r.Number.Type), r.Number.Series, r.Number.Number,
		r.Digest, r.QR, r.XML, r.ZIP, string(r.State), r.Code, r.Message, observations, r.CDR, nullTime(r.Deadline), r.AtRisk, r.Ambiguous,
		r.Attempts, r.Duplicates, r.NextAttempt, r.CreatedAt, r.UpdatedAt,
		r.Voided, r.Voids, r.Reason, r.Ticket)
	if err != nil {
		return fmt.Errorf("intio/postgres: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("intio/postgres: %w", err)
	}
	if inserted == 1 {
		return nil
	}
	if _, err = s.ByKey(ctx, r.Environment, r.CompanyID, r.Key); err == nil {
		return intio.ErrKeyTaken
	} else if !errors.Is(err, intio.ErrNotFound) {
		return err
	}
	pending, err := s.number(ctx, `SELECT count(*) FROM intio_records WHERE voids = $1 AND voids <> '' AND state NOT IN ('rejected', 'expired')`, r.Voids)
	if err != nil {
		return err
	}
	if pending > 0 {
		return intio.ErrVoidPending
	}
	return intio.ErrNumberTaken
}

func (s *Store) LastNumber(ctx context.Context, environment sunat.Environment, ruc string, kind cpe.Type, series string) (int, error) {
	return s.number(ctx, `SELECT coalesce(max(number), 0) FROM intio_records WHERE environment = $1 AND ruc = $2 AND type = $3 AND series = $4`,
		string(environment), ruc, string(kind), series)
}

func (s *Store) number(ctx context.Context, query string, args ...any) (n int, err error) {
	if err := s.querier(ctx).QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("intio/postgres: %w", err)
	}
	return n, nil
}

func (s *Store) ByKey(ctx context.Context, environment sunat.Environment, companyID, key string) (intio.Record, error) {
	return s.one(ctx, environment, companyID, "key = $3", key)
}

func (s *Store) ByID(ctx context.Context, environment sunat.Environment, companyID, id string) (intio.Record, error) {
	return s.one(ctx, environment, companyID, "id = $3", id)
}

func (s *Store) ByNumber(ctx context.Context, environment sunat.Environment, companyID string, number cpe.ID) (intio.Record, error) {
	return s.one(ctx, environment, companyID, "type = $3 AND series = $4 AND number = $5", string(number.Type), number.Series, number.Number)
}

func (s *Store) LastVoid(ctx context.Context, environment sunat.Environment, companyID, recordID string) (intio.Record, error) {
	return s.one(ctx, environment, companyID, "voids = $3 AND voids <> '' ORDER BY created_at DESC, id DESC LIMIT 1", recordID)
}

// one lee un comprobante de la empresa; where usa sus args desde $3.
func (s *Store) one(ctx context.Context, environment sunat.Environment, companyID, where string, args ...any) (intio.Record, error) {
	records, err := s.records(ctx, `SELECT `+columns+` FROM intio_records WHERE environment = $1 AND company_id = $2 AND `+where,
		append([]any{string(environment), companyID}, args...)...)
	if err != nil {
		return intio.Record{}, err
	}
	if len(records) == 0 {
		return intio.Record{}, intio.ErrNotFound
	}
	records[0].Lease = ""
	return records[0], nil
}

func (s *Store) Claim(ctx context.Context, q intio.Query) ([]intio.Record, error) {
	var args []any
	arg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	lease, until, limit := arg(rand.Text()), arg(q.Now.Add(q.Lease)), arg(q.Limit)
	now := arg(q.Now)
	states := make([]string, len(q.States))
	for i, state := range q.States {
		states[i] = arg(string(state))
	}
	where := []string{
		"environment = " + arg(string(q.Environment)), "state IN (" + strings.Join(states, ", ") + ")",
		"(leased_until IS NULL OR leased_until <= " + now + ")",
	}
	if len(q.Types) > 0 {
		types := make([]string, len(q.Types))
		for i, kind := range q.Types {
			types[i] = arg(string(kind))
		}
		where = append(where, "type IN ("+strings.Join(types, ", ")+")")
	}
	switch {
	case q.ID != "":
		where = append(where, "id = "+arg(q.ID), "company_id = "+arg(q.CompanyID))
	case !q.DeadlineBefore.IsZero():
		where = append(where, "deadline <= "+arg(q.DeadlineBefore))
	default:
		where = append(where, "next_attempt <= "+now, `NOT EXISTS (SELECT 1 FROM intio_pauses p
			WHERE p.environment = r.environment AND p.company_id = r.company_id ||
				CASE WHEN r.type IN ('`+string(cpe.SenderWaybill)+`', '`+string(cpe.CarrierWaybill)+`') THEN '`+intio.WaybillPause+`' ELSE '' END AND p.until > `+now+`)`)
	}
	if q.NotWarned {
		where = append(where, "NOT at_risk")
	}
	order := "deadline NULLS LAST, next_attempt, id"
	if q.OldestFirst {
		order = "next_attempt, id"
	}
	records, err := s.records(ctx, `WITH picked AS MATERIALIZED (
			SELECT id AS picked_id FROM intio_records r WHERE `+strings.Join(where, " AND ")+`
			ORDER BY `+order+` LIMIT `+limit+` FOR UPDATE SKIP LOCKED
		)
		UPDATE intio_records SET lease = `+lease+`, leased_until = `+until+` FROM picked WHERE id = picked_id RETURNING `+columns, args...)
	// UPDATE no conserva el orden.
	slices.SortFunc(records, func(a, b intio.Record) int {
		if !q.OldestFirst && !a.Deadline.Equal(b.Deadline) {
			switch {
			case a.Deadline.IsZero():
				return 1
			case b.Deadline.IsZero():
				return -1
			}
			return a.Deadline.Compare(b.Deadline)
		}
		return cmp.Or(a.NextAttempt.Compare(b.NextAttempt), cmp.Compare(a.ID, b.ID))
	})
	return records, err
}

func (s *Store) Save(ctx context.Context, r intio.Record, release bool, events ...intio.Event) error {
	observations, err := encode(r.Observations)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE intio_records SET state = $3, code = $4, message = $5, observations = $6, cdr = $7,
				deadline = $8, at_risk = $9, ambiguous = $10, attempts = $11, duplicates = $12, next_attempt = $13, updated_at = $14, ticket = $16, qr = $17,
				lease = CASE WHEN $15 THEN NULL ELSE lease END, leased_until = CASE WHEN $15 THEN NULL ELSE leased_until END
			WHERE id = $1 AND lease = $2`,
			r.ID, r.Lease, string(r.State), r.Code, r.Message, observations, r.CDR,
			nullTime(r.Deadline), r.AtRisk, r.Ambiguous, r.Attempts, r.Duplicates, r.NextAttempt, r.UpdatedAt, release, r.Ticket, r.QR)
		if err != nil {
			return fmt.Errorf("intio/postgres: %w", err)
		}
		saved, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("intio/postgres: %w", err)
		}
		if saved == 0 {
			return intio.ErrLeaseLost
		}
		if r.Voids != "" && r.State == intio.Accepted {
			if _, err := tx.ExecContext(ctx, `UPDATE intio_records SET voided = true WHERE id = $1`, r.Voids); err != nil {
				return fmt.Errorf("intio/postgres: %w", err)
			}
		}
		for _, e := range events {
			_, err := tx.ExecContext(ctx, `INSERT INTO intio_events
				(id, type, environment, company_id, record_id, number_type, series, number, code, message, at, voids)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
				e.ID, string(e.Type), string(e.Environment), e.CompanyID, e.RecordID,
				string(e.Number.Type), e.Number.Series, e.Number.Number, e.Code, e.Message, e.At, e.Voids)
			if err != nil {
				return fmt.Errorf("intio/postgres: %w", err)
			}
		}
		return nil
	})
}

func (s *Store) Pause(ctx context.Context, environment sunat.Environment, key string, until time.Time) error {
	query, args := `DELETE FROM intio_pauses WHERE environment = $1 AND company_id = $2`, []any{string(environment), key}
	if !until.IsZero() {
		query = `INSERT INTO intio_pauses (environment, company_id, until) VALUES ($1, $2, $3)
			ON CONFLICT (environment, company_id) DO UPDATE SET until = excluded.until`
		args = append(args, until)
	}
	if _, err := s.querier(ctx).ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("intio/postgres: %w", err)
	}
	return nil
}

func (s *Store) ClaimEvents(ctx context.Context, environment sunat.Environment, now time.Time, lease time.Duration, limit int) ([]intio.Event, error) {
	rows, err := s.querier(ctx).QueryContext(ctx, `WITH picked AS MATERIALIZED (
			SELECT id AS picked_id FROM intio_events WHERE environment = $1 AND (leased_until IS NULL OR leased_until <= $2)
			ORDER BY sequence LIMIT $4 FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE intio_events SET leased_until = $3 FROM picked WHERE id = picked_id RETURNING intio_events.*
		)
		SELECT id, type, environment, company_id, record_id, number_type, series, number, code, message, at, voids FROM claimed ORDER BY sequence`,
		string(environment), now, now.Add(lease), limit)
	if err != nil {
		return nil, fmt.Errorf("intio/postgres: %w", err)
	}
	defer rows.Close()
	var events []intio.Event
	for rows.Next() {
		var e intio.Event
		if err := rows.Scan(&e.ID, &e.Type, &e.Environment, &e.CompanyID, &e.RecordID,
			&e.Number.Type, &e.Number.Series, &e.Number.Number, &e.Code, &e.Message, &e.At, &e.Voids); err != nil {
			return nil, fmt.Errorf("intio/postgres: %w", err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("intio/postgres: %w", err)
	}
	return events, nil
}

func (s *Store) Acknowledge(ctx context.Context, eventID string) error {
	if _, err := s.querier(ctx).ExecContext(ctx, `DELETE FROM intio_events WHERE id = $1`, eventID); err != nil {
		return fmt.Errorf("intio/postgres: %w", err)
	}
	return nil
}

package intio_test

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	_ "github.com/lib/pq"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/intiotest"
	"github.com/keltam-labs/intio/postgres"
)

// openPostgres da una base vacía: un esquema propio que se borra al terminar.
// Necesita INTIO_POSTGRES_URL, de una base solo para pruebas.
func openPostgres(t *testing.T) (*sql.DB, *postgres.Store) {
	t.Helper()
	address, err := url.Parse(os.Getenv("INTIO_POSTGRES_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if address.Host == "" {
		t.Skip("sin INTIO_POSTGRES_URL")
	}
	admin, err := sql.Open("postgres", address.String())
	if err != nil {
		t.Fatal(err)
	}
	schema := "intio_test_" + strings.ToLower(rand.Text())
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	query := address.Query()
	query.Set("search_path", schema)
	address.RawQuery = query.Encode()
	db, err := sql.Open("postgres", address.String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(10)
	t.Cleanup(func() {
		db.Close()
		if _, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	store := postgres.New(db)
	var wait sync.WaitGroup
	for range 3 {
		wait.Go(func() {
			if err := store.Migrate(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	return db, store
}

func TestPostgresStore(t *testing.T) {
	intiotest.TestStore(t, func(t *testing.T) intio.Store {
		_, store := openPostgres(t)
		return store
	})
}

func TestPostgresReplicas(t *testing.T) {
	_, store := openPostgres(t)
	w := newWorld(t)
	w.store = store
	runReplicas(t, w)
}

func TestPostgresTransaction(t *testing.T) {
	db, store := openPostgres(t)
	w := newWorld(t)
	w.store = store
	e := w.engine(nil)
	for _, commit := range []bool{false, true} {
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		ctx := postgres.WithTx(t.Context(), tx)
		record, err := e.Submit(ctx, "a", "venta", invoice(1))
		if err != nil {
			t.Fatal(err)
		}
		// Un choque de número no arruina la transacción del integrador.
		if _, err := e.Submit(ctx, "a", "otra", invoice(1)); !errors.Is(err, intio.ErrNumberTaken) {
			t.Errorf("mismo número: %v", err)
		}
		if _, err := e.Get(t.Context(), "a", record.ID); !errors.Is(err, intio.ErrNotFound) {
			t.Errorf("se ve antes de confirmar: %v", err)
		}
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		step(t, e)
		got, err := e.Get(t.Context(), "a", record.ID)
		if commit && got.State != intio.Accepted || !commit && !errors.Is(err, intio.ErrNotFound) {
			t.Errorf("confirmar = %v: %s, %v", commit, got.State, err)
		}
	}
}

package intiotest

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/sunat"
)

// TestStore comprueba que un almacén cumpla lo que el motor necesita. open
// devuelve uno vacío en cada llamada.
func TestStore(t *testing.T, open func(*testing.T) intio.Store) {
	now := time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)
	record := func(n int) intio.Record {
		return intio.Record{
			ID: fmt.Sprintf("id-%d", n), Environment: sunat.Simulated, CompanyID: "a", Key: fmt.Sprintf("key-%d", n), Fingerprint: "f",
			RUC: "20000000001", Number: cpe.ID{Type: cpe.Factura, Series: "F001", Number: n}, Digest: "d", QR: "q",
			XML: []byte{0, 1}, ZIP: []byte{2, 0xff}, State: intio.Queued, NextAttempt: now, CreatedAt: now, UpdatedAt: now,
		}
	}
	query := intio.Query{Environment: sunat.Simulated, States: []intio.State{intio.Queued}, Now: now, Lease: time.Minute, Limit: 10}
	insert := func(t *testing.T, s intio.Store, records ...intio.Record) {
		t.Helper()
		for _, r := range records {
			if err := s.Insert(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		}
	}
	claim := func(t *testing.T, s intio.Store, q intio.Query) []intio.Record {
		t.Helper()
		claimed, err := s.Claim(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return claimed
	}
	expect := func(t *testing.T, got []intio.Record, want ...string) {
		t.Helper()
		var ids []string
		for _, r := range got {
			ids = append(ids, r.ID)
			if r.Lease == "" {
				t.Errorf("%s no lleva su reserva", r.ID)
			}
		}
		if !slices.Equal(ids, want) {
			t.Errorf("reservados = %v, se esperaba %v", ids, want)
		}
	}

	t.Run("guarda todo", func(t *testing.T) {
		s := open(t)
		insert(t, s, record(1))
		r := claim(t, s, query)[0]
		r.State, r.Code, r.Message, r.Observations, r.CDR = intio.Accepted, 7, "ñ", []string{"4000 - x", "y"}, []byte{9, 0}
		r.Deadline, r.AtRisk, r.Ambiguous, r.Attempts, r.Duplicates = now.Add(time.Hour), true, true, 3, 2
		r.Ticket, r.QR = "t", "otro"
		r.NextAttempt, r.UpdatedAt = now.Add(2*time.Hour), now.Add(time.Second)
		if err := s.Save(t.Context(), r, true); err != nil {
			t.Fatal(err)
		}
		r.Lease = ""
		byID, err := s.ByID(t.Context(), sunat.Simulated, "a", r.ID)
		if err != nil {
			t.Fatal(err)
		}
		byKey, err := s.ByKey(t.Context(), sunat.Simulated, "a", r.Key)
		if err != nil {
			t.Fatal(err)
		}
		utc := func(r intio.Record) intio.Record {
			for _, at := range []*time.Time{&r.Deadline, &r.NextAttempt, &r.CreatedAt, &r.UpdatedAt} {
				*at = at.UTC()
			}
			return r
		}
		for _, got := range []intio.Record{byID, byKey} {
			if !reflect.DeepEqual(utc(got), utc(r)) {
				t.Errorf("leído = %+v\nguardado = %+v", got, r)
			}
		}
	})

	t.Run("no mezcla empresas ni ambientes", func(t *testing.T) {
		s := open(t)
		insert(t, s, record(1))
		if _, err := s.ByID(t.Context(), sunat.Simulated, "b", "id-1"); !errors.Is(err, intio.ErrNotFound) {
			t.Errorf("otra empresa: %v", err)
		}
		if _, err := s.ByKey(t.Context(), sunat.Production, "a", "key-1"); !errors.Is(err, intio.ErrNotFound) {
			t.Errorf("otro ambiente: %v", err)
		}
		other := query
		other.Environment = sunat.Production
		expect(t, claim(t, s, other))
		same := record(1)
		same.ID, same.Environment = "id-p", sunat.Production
		insert(t, s, same)
	})

	t.Run("busca por número y por baja", func(t *testing.T) {
		s := open(t)
		void := func(n int, at time.Duration, state intio.State) intio.Record {
			r := record(n)
			r.Number = cpe.ID{Type: cpe.VoidedDocuments, Series: "20270105", Number: n}
			r.Voids, r.State, r.CreatedAt = "id-1", state, now.Add(at)
			return r
		}
		insert(t, s, record(1), record(2), void(4, time.Hour, intio.Rejected), void(3, 0, intio.Rejected))
		if r, err := s.ByNumber(t.Context(), sunat.Simulated, "a", record(2).Number); err != nil || r.ID != "id-2" {
			t.Errorf("por número = %q, %v", r.ID, err)
		}
		if r, err := s.LastVoid(t.Context(), sunat.Simulated, "a", "id-1"); err != nil || r.ID != "id-4" {
			t.Errorf("última baja = %q, %v", r.ID, err)
		}
		boleta := record(1).Number
		boleta.Type = cpe.Boleta
		for name, find := range map[string]func() (intio.Record, error){
			"otra empresa":          func() (intio.Record, error) { return s.ByNumber(t.Context(), sunat.Simulated, "b", record(1).Number) },
			"otro ambiente":         func() (intio.Record, error) { return s.ByNumber(t.Context(), sunat.Beta, "a", record(1).Number) },
			"otro tipo":             func() (intio.Record, error) { return s.ByNumber(t.Context(), sunat.Simulated, "a", boleta) },
			"sin baja":              func() (intio.Record, error) { return s.LastVoid(t.Context(), sunat.Simulated, "a", "id-2") },
			"baja sin comprobante":  func() (intio.Record, error) { return s.LastVoid(t.Context(), sunat.Simulated, "a", "") },
			"baja de otra empresa":  func() (intio.Record, error) { return s.LastVoid(t.Context(), sunat.Simulated, "b", "id-1") },
			"baja de otro ambiente": func() (intio.Record, error) { return s.LastVoid(t.Context(), sunat.Beta, "a", "id-1") },
		} {
			if r, err := find(); !errors.Is(err, intio.ErrNotFound) {
				t.Errorf("%s = %q, %v", name, r.ID, err)
			}
		}
	})

	t.Run("no repite clave ni número", func(t *testing.T) {
		s := open(t)
		insert(t, s, record(1))
		key := record(1)
		key.ID = "x"
		if err := s.Insert(t.Context(), key); !errors.Is(err, intio.ErrKeyTaken) {
			t.Errorf("misma clave: %v", err)
		}
		number := record(1)
		number.ID, number.Key, number.CompanyID = "x", "x", "b"
		if err := s.Insert(t.Context(), number); !errors.Is(err, intio.ErrNumberTaken) {
			t.Errorf("mismo número: %v", err)
		}
	})

	t.Run("reserva", func(t *testing.T) {
		s := open(t)
		insert(t, s, record(1))
		first := claim(t, s, query)
		expect(t, first, "id-1")
		expect(t, claim(t, s, query))
		// Guardar sin soltar conserva la reserva.
		if err := s.Save(t.Context(), first[0], false); err != nil {
			t.Fatal(err)
		}
		expect(t, claim(t, s, query))
		later := query
		later.Now = now.Add(time.Minute)
		second := claim(t, s, later)
		expect(t, second, "id-1")
		event := intio.Event{ID: "e", Type: intio.DocumentAccepted, Environment: sunat.Simulated, At: now}
		if err := s.Save(t.Context(), first[0], true, event); !errors.Is(err, intio.ErrLeaseLost) {
			t.Errorf("reserva vencida: %v", err)
		}
		if events, err := s.ClaimEvents(t.Context(), sunat.Simulated, now, time.Minute, 10); err != nil || len(events) != 0 {
			t.Errorf("guardó el evento de una reserva perdida: %v, %v", events, err)
		}
		if err := s.Save(t.Context(), second[0], true); err != nil {
			t.Fatal(err)
		}
		if err := s.Save(t.Context(), second[0], true); !errors.Is(err, intio.ErrLeaseLost) {
			t.Errorf("reserva soltada: %v", err)
		}
		expect(t, claim(t, s, later), "id-1")
	})

	t.Run("orden, plazos y pausas", func(t *testing.T) {
		s := open(t)
		r := []intio.Record{record(1), record(2), record(3), record(4)}
		r[0].NextAttempt = now.Add(-3 * time.Minute)
		r[1].Deadline, r[1].NextAttempt = now.Add(2*time.Hour), now.Add(-time.Minute)
		r[2].Deadline, r[2].NextAttempt, r[2].AtRisk = now.Add(time.Hour), now.Add(-2*time.Minute), true
		r[3].Deadline, r[3].NextAttempt, r[3].CompanyID = now.Add(30*time.Minute), now.Add(time.Minute), "b"
		insert(t, s, r...)
		peek := func(q intio.Query, want ...string) {
			t.Helper()
			got := claim(t, s, q)
			expect(t, got, want...)
			for _, r := range got {
				if err := s.Save(t.Context(), r, true); err != nil {
					t.Fatal(err)
				}
			}
		}
		peek(query, "id-3", "id-2", "id-1")
		q := query
		q.OldestFirst, q.Limit = true, 2
		peek(q, "id-1", "id-3")
		q = query
		q.DeadlineBefore = now.Add(time.Hour)
		peek(q, "id-4", "id-3")
		q.NotWarned = true
		peek(q, "id-4")
		if err := s.Pause(t.Context(), sunat.Simulated, "a", now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		peek(query)
		q = query
		q.ID, q.CompanyID = "id-1", "a"
		peek(q, "id-1")
		q.CompanyID = "b"
		peek(q)
		if err := s.Pause(t.Context(), sunat.Simulated, "a", time.Time{}); err != nil {
			t.Fatal(err)
		}
		peek(query, "id-3", "id-2", "id-1")
	})

	t.Run("guías", func(t *testing.T) {
		s := open(t)
		waybill := record(2)
		waybill.Number.Type, waybill.Number.Series = cpe.CarrierWaybill, "V001"
		insert(t, s, record(1), waybill)
		peek := func(want ...string) {
			t.Helper()
			got := claim(t, s, query)
			expect(t, got, want...)
			for _, r := range got {
				if err := s.Save(t.Context(), r, true); err != nil {
					t.Fatal(err)
				}
			}
		}
		pause := func(kind cpe.Type, until time.Time) {
			t.Helper()
			if err := s.Pause(t.Context(), sunat.Simulated, intio.PauseKey("a", kind), until); err != nil {
				t.Fatal(err)
			}
		}
		pause(cpe.CarrierWaybill, now.Add(time.Minute))
		peek("id-1")
		pause(cpe.CarrierWaybill, time.Time{})
		pause(cpe.Factura, now.Add(time.Minute))
		peek("id-2")
		pause(cpe.Factura, time.Time{})
		q := query
		q.Types = []cpe.Type{cpe.SenderWaybill, cpe.CarrierWaybill}
		expect(t, claim(t, s, q), "id-2")
		q.Types = []cpe.Type{cpe.Factura}
		expect(t, claim(t, s, q), "id-1")
	})

	t.Run("bajas", func(t *testing.T) {
		s := open(t)
		insert(t, s, record(1))
		void := func(n int) intio.Record {
			r := record(n)
			r.Number, r.Voids, r.Reason = cpe.ID{Type: cpe.VoidedDocuments, Series: "20270105", Number: n}, "id-1", "motivo"
			return r
		}
		last := func(series string) int {
			t.Helper()
			n, err := s.LastNumber(t.Context(), sunat.Simulated, "20000000001", cpe.VoidedDocuments, series)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		if last("20270105") != 0 {
			t.Error("hay un correlativo sin bajas")
		}
		insert(t, s, void(8))
		if last("20270105") != 8 || last("20270106") != 0 {
			t.Error("correlativo equivocado")
		}
		if err := s.Insert(t.Context(), void(9)); !errors.Is(err, intio.ErrVoidPending) {
			t.Errorf("segunda baja: %v", err)
		}
		close := func(id string, state intio.State) {
			t.Helper()
			q := query
			q.ID, q.CompanyID = id, "a"
			r := claim(t, s, q)[0]
			r.State = state
			if err := s.Save(t.Context(), r, true); err != nil {
				t.Fatal(err)
			}
		}
		voided := func() bool {
			t.Helper()
			r, err := s.ByID(t.Context(), sunat.Simulated, "a", "id-1")
			if err != nil {
				t.Fatal(err)
			}
			return r.Voided
		}
		close("id-8", intio.Rejected)
		if voided() {
			t.Error("una baja rechazada anula")
		}
		insert(t, s, void(9))
		close("id-9", intio.Accepted)
		if !voided() {
			t.Error("una baja aceptada no anula")
		}
		if err := s.Insert(t.Context(), void(10)); !errors.Is(err, intio.ErrVoidPending) {
			t.Errorf("baja sobre baja: %v", err)
		}
		if got, err := s.ByID(t.Context(), sunat.Simulated, "a", "id-9"); err != nil || got.Voids != "id-1" || got.Reason != "motivo" {
			t.Errorf("baja leída = %+v, %v", got, err)
		}
	})

	t.Run("eventos", func(t *testing.T) {
		s := open(t)
		insert(t, s, record(1))
		r := claim(t, s, query)[0]
		event := intio.Event{
			ID: "e", Type: intio.DocumentRejected, Environment: sunat.Simulated, CompanyID: "a", RecordID: r.ID, Voids: "v", Number: r.Number, Code: 5, Message: "m", At: now,
		}
		if err := s.Save(t.Context(), r, true, event); err != nil {
			t.Fatal(err)
		}
		take := func(at time.Time) []intio.Event {
			t.Helper()
			events, err := s.ClaimEvents(t.Context(), sunat.Simulated, at, time.Minute, 10)
			if err != nil {
				t.Fatal(err)
			}
			return events
		}
		got := take(now)
		if len(got) != 1 {
			t.Fatalf("eventos = %v", got)
		}
		got[0].At = got[0].At.UTC()
		if got[0] != event {
			t.Errorf("evento = %+v", got[0])
		}
		if again := take(now); len(again) != 0 {
			t.Errorf("entrega doble: %v", again)
		}
		if again := take(now.Add(time.Minute)); len(again) != 1 {
			t.Errorf("no repite lo que no se confirmó: %v", again)
		}
		if err := s.Acknowledge(t.Context(), "e"); err != nil {
			t.Fatal(err)
		}
		if again := take(now.Add(time.Hour)); len(again) != 0 {
			t.Errorf("repite lo confirmado: %v", again)
		}
	})

	t.Run("concurrencia", func(t *testing.T) {
		s := open(t)
		const total = 60
		var wait sync.WaitGroup
		var mu sync.Mutex
		inserted, seen := 0, map[string]int{}
		// Dos veces cada clave a la vez: solo una entra.
		for i := range 2 * total {
			wait.Go(func() {
				r := record(i/2 + 1)
				r.ID = fmt.Sprintf("id-%d", i)
				err := s.Insert(t.Context(), r)
				if err != nil && !errors.Is(err, intio.ErrKeyTaken) {
					t.Error(err)
				}
				if err == nil {
					mu.Lock()
					inserted++
					mu.Unlock()
				}
			})
		}
		wait.Wait()
		for range 8 {
			wait.Go(func() {
				q := query
				q.Limit = 3
				for {
					claimed, err := s.Claim(t.Context(), q)
					if err != nil {
						t.Error(err)
					}
					if len(claimed) == 0 {
						return
					}
					mu.Lock()
					for _, r := range claimed {
						seen[r.ID]++
					}
					mu.Unlock()
				}
			})
		}
		wait.Wait()
		for id, times := range seen {
			if times != 1 {
				t.Errorf("%s se reservó %d veces", id, times)
			}
		}
		// Lo que quedó saltado por la carrera sigue disponible.
		rest := query
		rest.Limit = total
		if inserted != total || len(seen)+len(claim(t, s, rest)) != total {
			t.Errorf("insertados = %d, reservados = %d", inserted, len(seen))
		}
	})
}

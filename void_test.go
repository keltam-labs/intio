package intio_test

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/intiotest"
	"github.com/keltam-labs/intio/sunat"
)

func receipt(number int) *cpe.Invoice {
	i := invoice(number)
	i.Type, i.Series, i.Customer = cpe.Boleta, "B001", cpe.Customer{Identity: cpe.DNI, Number: "12345678", Name: "PERSONA"}
	return i
}

func withholding(number int) *cpe.Withholding {
	i := invoice(number)
	return &cpe.Withholding{
		Type: cpe.RetentionVoucher, Series: "R001", Number: number, IssueDate: i.IssueDate, Party: i.Customer, Regime: cpe.RetentionThree,
		Documents: []cpe.WithheldDocument{{
			Reference: cpe.Reference{Type: cpe.Factura, Number: "F001-9"}, IssueDate: i.IssueDate, Currency: cpe.PEN,
			Total: decimal.NewFromInt(1180), Payment: decimal.NewFromInt(1180), PaymentDate: i.IssueDate,
		}},
	}
}

// accepted emite un documento y lo deja aceptado.
func (w *world) accepted(e *intio.Engine, document cpe.Document) intio.Record {
	w.t.Helper()
	record, err := e.Submit(w.t.Context(), "a", "venta-"+string(document.ID().Type)+document.ID().String(), document)
	if err != nil {
		w.t.Fatal(err)
	}
	if record = w.settle(e, record.ID); record.State != intio.Accepted {
		w.t.Fatalf("no quedó aceptado: %s (%s)", record.State, record.Message)
	}
	return record
}

func void(t *testing.T, e *intio.Engine, recordID string) intio.Record {
	t.Helper()
	record, err := e.Void(t.Context(), "a", "baja-"+recordID, recordID, "ERROR EN DATOS")
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestVoidEveryFault(t *testing.T) {
	for _, test := range []struct {
		name   string
		faults []intiotest.Kind
		final  intio.State
		voided bool // en SUNAT
	}{
		{"sin fallas", nil, intio.Accepted, true},
		{"en proceso", []intiotest.Kind{intiotest.Processing}, intio.Accepted, true},
		{"caído", []intiotest.Kind{intiotest.Down}, intio.Accepted, true},
		{"corte antes", []intiotest.Kind{intiotest.DropBefore}, intio.Accepted, true},
		// El ticket se perdió: SUNAT rechaza el reenvío y nadie puede asegurar qué pasó.
		{"corte después", []intiotest.Kind{intiotest.DropAfter}, intio.Review, true},
		{"rechazo", []intiotest.Kind{intiotest.Reject}, intio.Rejected, false},
		{"rechazo por fault", []intiotest.Kind{intiotest.RejectFault}, intio.Rejected, false},
		{"credenciales", []intiotest.Kind{intiotest.BadCredentials}, intio.Accepted, true},
		{"duplicada", []intiotest.Kind{intiotest.Duplicate}, intio.Review, false},
		{"consulta caída", []intiotest.Kind{"", intiotest.Down, intiotest.DropAfter, intiotest.UnreadableCDR}, intio.Accepted, true},
		{"consulta sin permiso", []intiotest.Kind{"", intiotest.BadCredentials}, intio.Accepted, true},
	} {
		for _, document := range []cpe.Document{invoice(1), receipt(1), withholding(1)} {
			t.Run(test.name+"/"+string(document.ID().Type), func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				e := w.engine(nil)
				original := w.accepted(e, document)
				record := void(t, e, original.ID)
				if record.Number.Type != cpe.VoidTypeOf(original.Number) || record.Voids != original.ID {
					t.Errorf("baja = %+v", record.Number)
				}
				for _, kind := range test.faults {
					w.sunat.Next(intiotest.Fault{Kind: kind})
				}
				final := w.settle(e, record.ID)
				if final.State != test.final {
					t.Errorf("final = %s (%s), se esperaba %s", final.State, final.Message, test.final)
				}
				if got := get(t, e, original.ID); got.Voided != (test.final == intio.Accepted) || got.State != intio.Accepted {
					t.Errorf("original = %s, de baja = %v", got.State, got.Voided)
				}
				for _, r := range w.sunat.Records() {
					if r.Name == testRUC+"-"+string(original.Number.Type)+"-"+original.Number.String() && r.Voided != test.voided {
						t.Errorf("en SUNAT, de baja = %v", r.Voided)
					}
				}
				if got := w.kinds()[intio.EventType("void."+string(final.State))]; got != 1 {
					t.Errorf("eventos = %v", w.kinds())
				}
			})
		}
	}
}

func TestVoidRules(t *testing.T) {
	w := newWorld(t)
	e := w.engine(func(c *intio.Config) { c.FirstVoid = 500 })
	queued := submit(t, e, 1)
	if _, err := e.Void(t.Context(), "a", "x", queued.ID, "ERROR"); !errors.Is(err, intio.ErrNotVoidable) {
		t.Errorf("sin aceptar: %v", err)
	}
	original := w.settle(e, queued.ID)
	if _, err := e.Void(t.Context(), "b", "x", original.ID, "ERROR"); !errors.Is(err, intio.ErrNotFound) {
		t.Errorf("de otra empresa: %v", err)
	}
	if _, err := e.Void(t.Context(), "a", "x", original.ID, ""); err == nil {
		t.Error("acepta una baja sin motivo")
	}
	first := void(t, e, original.ID)
	if first.Number.Number != 500 {
		t.Errorf("correlativo = %d", first.Number.Number)
	}
	if again := void(t, e, original.ID); again.ID != first.ID {
		t.Error("repetir crea otra baja")
	}
	if _, err := e.Void(t.Context(), "a", "baja-"+original.ID, original.ID, "OTRO MOTIVO"); !errors.Is(err, intio.ErrKeyReused) {
		t.Errorf("misma clave, otro motivo: %v", err)
	}
	if _, err := e.Void(t.Context(), "a", "otra", original.ID, "ERROR"); !errors.Is(err, intio.ErrVoidPending) {
		t.Errorf("segunda baja: %v", err)
	}
	if _, err := e.Submit(t.Context(), "a", "directa", &cpe.Void{}); err == nil {
		t.Error("Submit acepta una baja")
	}
	// Rechazada, se puede volver a pedir con otro correlativo.
	w.sunat.Next(intiotest.Fault{Kind: intiotest.Reject})
	if final := w.settle(e, first.ID); final.State != intio.Rejected {
		t.Fatalf("final = %s", final.State)
	}
	second, err := e.Void(t.Context(), "a", "otra", original.ID, "ERROR")
	if err != nil || second.Number.Number != 501 {
		t.Fatalf("segunda = %v, %v", second.Number, err)
	}
	if final := w.settle(e, second.ID); final.State != intio.Accepted {
		t.Errorf("segunda = %s", final.State)
	}
	if _, err := e.Void(t.Context(), "a", "tercera", original.ID, "ERROR"); !errors.Is(err, intio.ErrNotVoidable) {
		t.Errorf("ya de baja: %v", err)
	}
	if _, err := e.Void(t.Context(), "a", "cuarta", second.ID, "ERROR"); !errors.Is(err, intio.ErrNotVoidable) {
		t.Errorf("baja de una baja: %v", err)
	}

	late := w.accepted(e, invoice(2))
	w.advance(8 * 24 * time.Hour)
	if _, err := e.Void(t.Context(), "a", "tarde", late.ID, "ERROR"); !errors.Is(err, intio.ErrPastDeadline) {
		t.Errorf("fuera de plazo: %v", err)
	}
}

// Lo que una persona confirma a mano también da de baja el original.
func TestResolveVoid(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	original := w.accepted(e, invoice(1))
	record := void(t, e, original.ID)
	w.sunat.Next(intiotest.Fault{Kind: intiotest.DropAfter})
	if final := w.settle(e, record.ID); final.State != intio.Review {
		t.Fatalf("final = %s", final.State)
	}
	if _, err := e.Resolve(t.Context(), "a", record.ID, intio.MarkAccept, "consta en SOL"); err != nil {
		t.Fatal(err)
	}
	if !get(t, e, original.ID).Voided {
		t.Error("el original no quedó de baja")
	}
}

func TestVoidCrash(t *testing.T) {
	died := atomic.Int64{}
	t.Run("grupo", func(t *testing.T) {
		for dieAt := int64(1); dieAt <= 5; dieAt++ {
			for _, writes := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d/%v", dieAt, writes), func(t *testing.T) {
					t.Parallel()
					w := newWorld(t)
					original := w.accepted(w.engine(nil), invoice(1))
					store := &dyingStore{Store: w.store, dieAt: dieAt, writes: writes}
					victim := w.engine(func(c *intio.Config) { c.Store = store })
					record := void(t, victim, original.ID)
					w.sunat.Next(intiotest.Fault{Kind: intiotest.Processing})
					for range 6 {
						_, _ = victim.Step(t.Context())
						if store.dead.Load() {
							died.Add(1)
							break
						}
						w.advance(20 * time.Minute)
					}
					w.advance(20 * time.Minute)
					e := w.engine(nil)
					final := w.settle(e, record.ID)
					voided := get(t, e, original.ID).Voided
					// Si murió antes de guardar el ticket, solo puede pedir revisión.
					lostTicket := dieAt == 2 && !writes
					if want := map[bool]intio.State{true: intio.Review, false: intio.Accepted}[lostTicket]; final.State != want || voided == lostTicket {
						t.Errorf("final = %s (%s), de baja = %v", final.State, final.Message, voided)
					}
				})
			}
		}
	})
	if died.Load() < 8 {
		t.Errorf("solo murió %d veces", died.Load())
	}
}

// voidReplicas pide bajas a la vez desde dos motores: compiten por el
// correlativo del día.
func voidReplicas(t *testing.T, w *world) {
	engines := []*intio.Engine{w.engine(nil), w.engine(nil)}
	const total = 24
	var originals []string
	for n := range total {
		originals = append(originals, submit(t, engines[0], n+1).ID)
	}
	for _, id := range originals {
		w.settle(engines[0], id)
	}
	for start := 0; start < total; start += 4 {
		var wait sync.WaitGroup
		for i := start; i < start+4; i++ {
			wait.Go(func() {
				if _, err := engines[i%2].Void(t.Context(), "a", "baja-"+originals[i], originals[i], "ERROR"); err != nil {
					t.Error(err)
				}
			})
		}
		wait.Wait()
	}
	for range 40 {
		var wait sync.WaitGroup
		for _, e := range engines {
			wait.Go(func() {
				if _, err := e.Step(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		wait.Wait()
		w.advance(time.Minute)
	}
	for _, id := range originals {
		if !get(t, engines[0], id).Voided {
			t.Errorf("%s sigue vigente", id)
		}
	}
	if got := w.kinds()[intio.VoidAccepted]; got != total {
		t.Errorf("bajas aceptadas = %d", got)
	}
}

func TestVoidReplicas(t *testing.T) { voidReplicas(t, newWorld(t)) }

func TestPostgresVoidReplicas(t *testing.T) {
	_, store := openPostgres(t)
	w := newWorld(t)
	w.store = store
	voidReplicas(t, w)
}

func TestVoidDeadline(t *testing.T) {
	got := intio.DeadlineOf(&cpe.Void{ReferenceDate: cpe.NewDate(2027, 1, 5)})
	if want := time.Date(2027, 1, 13, 5, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("plazo = %v", got)
	}
}

func TestVoidAmounts(t *testing.T) {
	company, err := testCompany()
	if err != nil {
		t.Fatal(err)
	}
	document := receipt(7)
	line := func(value int64, affectation cpe.Affectation) cpe.Line {
		return cpe.Line{Description: "x", Quantity: decimal.NewFromInt(1), UnitValue: decimal.NewFromInt(value), Affectation: affectation}
	}
	document.Lines = []cpe.Line{line(100, cpe.Taxed), line(20, cpe.Exempt), line(30, cpe.Unaffected),
		line(5, cpe.FreeBonus), line(6, cpe.FreeExempt), line(7, cpe.FreeUnaffected)}
	signed, err := sunat.Prepare(document, company)
	if err != nil {
		t.Fatal(err)
	}
	got, err := sunat.VoidOf(signed.XML, signed.ID, document.IssueDate, 1, "ERROR")
	if err != nil {
		t.Fatal(err)
	}
	a := got.Items[0].Amounts
	for _, check := range []struct {
		got  decimal.Decimal
		want string
	}{{a.Taxed, "100"}, {a.Exempt, "20"}, {a.Unaffected, "30"},
		{a.IGV, "18"}, {a.IGVRate, "18"}, {a.Total, "168"}} {
		if check.got.String() != check.want {
			t.Errorf("importes = %+v", a)
			break
		}
	}
	if _, err := sunat.VoidOf(signed.XML, cpe.ID{Type: cpe.Boleta, Series: "B001", Number: 8}, document.IssueDate, 1, "ERROR"); err == nil {
		t.Error("acepta el XML de otro comprobante")
	}
}

// TestBetaVoid emite y da de baja una factura y una boleta en la beta de SUNAT.
func TestBetaVoid(t *testing.T) {
	if os.Getenv("INTIO_BETA") == "" {
		t.Skip("sin INTIO_BETA")
	}
	w := newWorld(t)
	e := w.engine(func(c *intio.Config) {
		client, err := sunat.NewClient(sunat.Config{Environment: sunat.Beta})
		if err != nil {
			t.Fatal(err)
		}
		c.Client, c.FirstVoid = client, 1+int(time.Now().Unix()%90000)
	})
	base := int(time.Now().Unix() % 10_000_000)
	mixed := receipt(base)
	mixed.Lines = append(mixed.Lines, cpe.Line{
		Description: "Regalo", Quantity: decimal.NewFromInt(1), UnitValue: decimal.NewFromInt(10), Affectation: cpe.FreeBonus,
	})
	for _, document := range []cpe.Document{invoice(base), mixed} {
		original := w.accepted(e, document)
		if final := w.settle(e, void(t, e, original.ID).ID); final.State != intio.Accepted || !get(t, e, original.ID).Voided {
			t.Errorf("%s: %s (%s)", final.Number, final.State, final.Message)
		}
	}
}

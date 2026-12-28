package intio_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/intiotest"
	"github.com/keltam-labs/intio/sunat"
)

func waybill(number int) *cpe.Waybill {
	party := cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "CLIENTE"}
	return &cpe.Waybill{
		Type: cpe.CarrierWaybill, Series: "V001", Number: number, IssuedAt: time.Now(), StartDate: cpe.DateOf(time.Now()),
		Recipient: party, Sender: &party,
		Origin:      cpe.Stop{Place: cpe.Place{Ubigeo: "150101", Address: "UNO"}},
		Destination: cpe.Stop{Place: cpe.Place{Ubigeo: "150102", Address: "DOS"}},
		Weight:      decimal.NewFromInt(10), Items: []cpe.Item{{Description: "Caja", Quantity: decimal.NewFromInt(1)}},
		Vehicles: []cpe.Vehicle{{Plate: "ABC123"}},
		Drivers:  []cpe.Driver{{Identity: cpe.DNI, Number: "12345678", FirstName: "ANA", LastName: "DEMO", License: "Q12345678"}},
	}
}

func TestWaybillEveryFault(t *testing.T) {
	for _, test := range []struct {
		name       string
		faults     []intiotest.Kind
		final      intio.State
		registered int
	}{
		{"sin fallas", nil, intio.Accepted, 1},
		{"en proceso", []intiotest.Kind{intiotest.Processing}, intio.Accepted, 1},
		{"caído", []intiotest.Kind{intiotest.Down, intiotest.Down}, intio.Accepted, 1},
		{"corte antes", []intiotest.Kind{intiotest.DropBefore}, intio.Accepted, 1},
		// El ticket se perdió y no hay cómo pedir la constancia: nunca se da por rechazada.
		{"corte después", []intiotest.Kind{intiotest.DropAfter}, intio.Review, 1},
		{"rechazo", []intiotest.Kind{intiotest.Reject}, intio.Rejected, 1},
		{"rechazo sin ticket", []intiotest.Kind{intiotest.RejectFault}, intio.Rejected, 0},
		{"observada", []intiotest.Kind{intiotest.Observe}, intio.Accepted, 1},
		{"credenciales", []intiotest.Kind{intiotest.BadCredentials}, intio.Accepted, 1},
		{"duplicada de otro sistema", []intiotest.Kind{intiotest.Duplicate}, intio.Review, 0},
		{"consulta caída", []intiotest.Kind{"", intiotest.Down, intiotest.DropAfter, intiotest.UnreadableCDR}, intio.Accepted, 1},
		{"consulta sin permiso", []intiotest.Kind{"", intiotest.BadCredentials}, intio.Accepted, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			e := w.engine(nil)
			record, err := e.Submit(t.Context(), "a", "guia-1", waybill(1))
			if err != nil {
				t.Fatal(err)
			}
			for _, kind := range test.faults {
				w.sunat.Next(intiotest.Fault{Kind: kind})
			}
			final := w.settle(e, record.ID)
			if final.State != test.final || len(w.sunat.Records()) != test.registered {
				t.Errorf("final = %s (%s), registradas %d", final.State, final.Message, len(w.sunat.Records()))
			}
			if (final.State == intio.Accepted) != (final.QR != "" && len(final.CDR) > 0) {
				t.Errorf("QR = %q con estado %s", final.QR, final.State)
			}
			if got := w.kinds()[intio.EventType("document."+string(final.State))]; got != 1 {
				t.Errorf("eventos = %v", w.kinds())
			}
		})
	}
}

// Un ticket en proceso no es una falla: se vuelve a preguntar pronto, y más
// espaciado solo si SUNAT tarda.
func TestProcessingTicketIsAskedSoon(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	record, err := e.Submit(t.Context(), "a", "guia-1", waybill(1))
	if err != nil {
		t.Fatal(err)
	}
	w.sunat.Next(intiotest.Fault{Kind: intiotest.Processing})
	step(t, e)
	for range 2 {
		w.advance(11 * time.Second)
		step(t, e)
		if got := get(t, e, record.ID); got.State != intio.Waiting || got.Attempts != 0 {
			t.Fatalf("en proceso = %s, intentos %d", got.State, got.Attempts)
		}
	}
	w.advance(11 * time.Second)
	step(t, e)
	if got := get(t, e, record.ID); got.State != intio.Accepted {
		t.Errorf("a los 33 s sigue %s", got.State)
	}
	for age, want := range map[time.Duration]time.Duration{
		0: 10 * time.Second, time.Minute: 10 * time.Second, 6 * time.Minute: time.Minute, 24 * time.Hour: 5 * time.Minute,
	} {
		if got := intio.PollWait(age); got != want {
			t.Errorf("espera a los %s = %s, se esperaba %s", age, got, want)
		}
	}
}

// Las credenciales de guías y las de facturas son distintas: una falla no frena
// lo otro.
func TestWaybillPauseIsApart(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	guide, err := e.Submit(t.Context(), "a", "guia-1", waybill(1))
	if err != nil {
		t.Fatal(err)
	}
	w.sunat.Next(intiotest.Fault{Kind: intiotest.BadCredentials})
	step(t, e)
	if got := w.kinds()[intio.CompanyPaused]; got != 1 {
		t.Fatalf("eventos = %v", w.kinds())
	}
	bill := submit(t, e, 1)
	step(t, e)
	if got := get(t, e, bill.ID); got.State != intio.Accepted {
		t.Errorf("la factura quedó %s", got.State)
	}
	if got := get(t, e, guide.ID); got.State != intio.Queued {
		t.Errorf("la guía pausada quedó %s", got.State)
	}
	if err := e.Resume(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if got := w.settle(e, guide.ID); got.State != intio.Accepted {
		t.Errorf("la guía reanudada quedó %s", got.State)
	}
}

func TestWaybillLimits(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	record := w.accepted(e, waybill(1))
	if _, err := e.Void(t.Context(), "a", "baja", record.ID, "ERROR"); !errors.Is(err, intio.ErrNotVoidable) {
		t.Errorf("baja de una guía: %v", err)
	}
	if _, err := w.engine(beta(w)).Submit(t.Context(), "a", "guia-2", waybill(2)); !errors.Is(err, sunat.ErrNoWaybills) {
		t.Errorf("guía en beta: %v", err)
	}
	without := w.engine(func(c *intio.Config) {
		c.Companies = intio.CompaniesFunc(func(context.Context, string) (sunat.Company, error) {
			company, err := testCompany()
			company.ClientID = ""
			return company, err
		})
	})
	if _, err := without.Submit(t.Context(), "a", "guia-2", waybill(2)); !errors.Is(err, intio.ErrNoWaybillCredentials) {
		t.Errorf("guía sin credenciales: %v", err)
	}
	if err := e.CheckWaybills(t.Context(), "a"); err != nil {
		t.Errorf("comprobar: %v", err)
	}
	if err := without.CheckWaybills(t.Context(), "a"); sunat.ClassOf(err) != sunat.Credentials {
		t.Errorf("comprobar sin credenciales: %v", err)
	}
}

package intio_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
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

const testRUC = "20000000001"

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

var testCompany = sync.OnceValues(func() (sunat.Company, error) {
	key, certificate, err := intiotest.NewCertificate(testRUC, "EMPRESA DE PRUEBA")
	return sunat.Company{
		Issuer:      cpe.Issuer{RUC: testRUC, Name: "EMPRESA DE PRUEBA", Address: "AV. UNO 123"},
		Certificate: certificate, Key: key, SOLUser: "MODDATOS", SOLPassword: "MODDATOS",
		ClientID: "cliente", ClientSecret: "secreto",
	}, err
})

func invoice(number int) *cpe.Invoice {
	return &cpe.Invoice{
		Type: cpe.Factura, Series: "F001", Number: number, IssueDate: cpe.DateOf(time.Now()), Currency: cpe.PEN,
		Customer: cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "CLIENTE"},
		Lines:    []cpe.Line{{Description: "Producto", Quantity: decimal.NewFromInt(2), UnitPrice: decimal.NewFromInt(59), Affectation: cpe.Taxed}},
	}
}

// world es una SUNAT, un almacén y un reloj que comparten varios motores.
type world struct {
	t      *testing.T
	sunat  *intiotest.Server
	store  intio.Store
	offset atomic.Int64

	mu     sync.Mutex
	events []intio.Event
	ruc    string
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, sunat: intiotest.NewServer(), store: intiotest.NewStore(), ruc: testRUC}
	t.Cleanup(w.sunat.Close)
	return w
}

func (w *world) now() time.Time          { return time.Now().Add(time.Duration(w.offset.Load())) }
func (w *world) advance(d time.Duration) { w.offset.Add(int64(d)) }

type toServer struct{ host string }

func (r toServer) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.URL = &url.URL{Scheme: "http", Host: r.host, Path: "/"}
	return http.DefaultTransport.RoundTrip(request)
}

func (w *world) engine(change func(*intio.Config)) *intio.Engine {
	w.t.Helper()
	client, err := sunat.NewClient(sunat.Config{Environment: sunat.Simulated, BillURL: w.sunat.URL, Timeout: 5 * time.Second})
	if err != nil {
		w.t.Fatal(err)
	}
	config := intio.Config{
		Client: client, Store: w.store,
		Companies: intio.CompaniesFunc(func(context.Context, string) (sunat.Company, error) {
			company, err := testCompany()
			company.RUC = w.ruc
			return company, err
		}),
		OnEvent: func(_ context.Context, event intio.Event) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.events = append(w.events, event)
			return nil
		},
	}
	if change != nil {
		change(&config)
	}
	engine, err := intio.New(config)
	if err != nil {
		w.t.Fatal(err)
	}
	engine.SetClock(w.now)
	return engine
}

func beta(w *world) func(*intio.Config) {
	return func(c *intio.Config) {
		host, _ := url.Parse(w.sunat.URL)
		client, err := sunat.NewClient(sunat.Config{Environment: sunat.Beta, Transport: toServer{host.Host}})
		if err != nil {
			w.t.Fatal(err)
		}
		c.Client, c.Pace = client, -1
	}
}

func submit(t *testing.T, e *intio.Engine, number int) intio.Record {
	t.Helper()
	record, err := e.Submit(t.Context(), "a", fmt.Sprint("venta-", number), invoice(number))
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func get(t *testing.T, e *intio.Engine, id string) intio.Record {
	t.Helper()
	record, err := e.Get(t.Context(), "a", id)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// settle da pasadas, adelantando el reloj, hasta que el comprobante cierre.
func (w *world) settle(e *intio.Engine, id string) intio.Record {
	w.t.Helper()
	for range 60 {
		if record := get(w.t, e, id); record.State.Final() {
			step(w.t, e)
			return record
		}
		step(w.t, e)
		w.advance(20 * time.Minute)
	}
	w.t.Fatalf("no cierra: %+v", get(w.t, e, id).State)
	return intio.Record{}
}

func step(t *testing.T, e *intio.Engine) {
	t.Helper()
	if _, err := e.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (w *world) kinds() map[intio.EventType]int {
	w.mu.Lock()
	defer w.mu.Unlock()
	kinds := map[intio.EventType]int{}
	for _, event := range w.events {
		kinds[event.Type]++
	}
	return kinds
}

func TestEveryFault(t *testing.T) {
	for _, test := range []struct {
		name       string
		faults     []intiotest.Kind
		after      intio.State // tras la primera pasada
		final      intio.State
		registered int
	}{
		{"sin fallas", nil, intio.Accepted, intio.Accepted, 1},
		{"caído", []intiotest.Kind{intiotest.Down, intiotest.Down}, intio.Uncertain, intio.Accepted, 1},
		{"corte antes", []intiotest.Kind{intiotest.DropBefore}, intio.Uncertain, intio.Accepted, 1},
		{"corte después", []intiotest.Kind{intiotest.DropAfter}, intio.Uncertain, intio.Accepted, 1},
		{"corte y consulta caída", []intiotest.Kind{intiotest.DropAfter, intiotest.Down, intiotest.DropBefore}, intio.Uncertain, intio.Accepted, 1},
		{"CDR ilegible", []intiotest.Kind{intiotest.UnreadableCDR}, intio.Uncertain, intio.Accepted, 1},
		{"rechazo", []intiotest.Kind{intiotest.Reject}, intio.Rejected, intio.Rejected, 1},
		{"rechazo por fault", []intiotest.Kind{intiotest.RejectFault}, intio.Rejected, intio.Rejected, 1},
		{"observado", []intiotest.Kind{intiotest.Observe}, intio.Accepted, intio.Accepted, 1},
		{"credenciales", []intiotest.Kind{intiotest.BadCredentials}, intio.Queued, intio.Accepted, 1},
		{"duplicado de otro sistema", []intiotest.Kind{intiotest.Duplicate}, intio.Review, intio.Review, 0},
		{"lento", []intiotest.Kind{intiotest.Slow}, intio.Accepted, intio.Accepted, 1},
		{"todo a la vez", []intiotest.Kind{intiotest.Down, intiotest.BadCredentials, intiotest.DropBefore, intiotest.DropAfter, intiotest.UnreadableCDR}, intio.Uncertain, intio.Accepted, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			e := w.engine(nil)
			record := submit(t, e, 1)
			for _, kind := range test.faults {
				w.sunat.Next(intiotest.Fault{Kind: kind})
			}
			step(t, e)
			if got := get(t, e, record.ID); got.State != test.after {
				t.Errorf("primera pasada = %s (%s), se esperaba %s", got.State, got.Message, test.after)
			}
			final := w.settle(e, record.ID)
			if final.State != test.final {
				t.Errorf("final = %s (%s), se esperaba %s", final.State, final.Message, test.final)
			}
			if final.State == intio.Accepted && len(final.CDR) == 0 {
				t.Error("aceptado sin constancia")
			}
			if got := len(w.sunat.Records()); got != test.registered {
				t.Errorf("SUNAT registró %d", got)
			}
			if got := w.kinds()[intio.EventType("document."+string(final.State))]; got != 1 {
				t.Errorf("eventos = %v", w.kinds())
			}
		})
	}
}

func TestSubmitIsIdempotent(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	first := submit(t, e, 1)
	var wait sync.WaitGroup
	for range 10 {
		wait.Go(func() {
			if again, err := e.Submit(t.Context(), "a", "venta-1", invoice(1)); err != nil || again.ID != first.ID {
				t.Errorf("repetir: %v, %v", again.ID, err)
			}
			if _, err := e.Submit(t.Context(), "a", "venta-2", invoice(2)); err != nil {
				t.Errorf("a la vez: %v", err)
			}
		})
	}
	wait.Wait()
	changed := invoice(1)
	changed.Lines[0].Quantity = decimal.NewFromInt(3)
	if _, err := e.Submit(t.Context(), "a", "venta-1", changed); !errors.Is(err, intio.ErrKeyReused) {
		t.Errorf("otro contenido: %v", err)
	}
	if _, err := e.Submit(t.Context(), "a", "otra", invoice(1)); !errors.Is(err, intio.ErrNumberTaken) {
		t.Errorf("mismo número: %v", err)
	}
	if _, err := e.Submit(t.Context(), "a", "vieja", func() *cpe.Invoice {
		i := invoice(9)
		i.IssueDate = i.IssueDate.AddDays(-4)
		return i
	}()); !errors.Is(err, intio.ErrPastDeadline) {
		t.Errorf("fuera de plazo: %v", err)
	}
	for _, document := range []cpe.Document{nil, (*cpe.Invoice)(nil)} {
		if _, err := e.Submit(t.Context(), "a", "venta-1", document); err == nil {
			t.Error("acepta un documento vacío")
		}
		if _, err := e.Submit(t.Context(), "a", "vacía", document); err == nil {
			t.Error("acepta un documento vacío nuevo")
		}
	}
	if _, err := e.Get(t.Context(), "b", first.ID); !errors.Is(err, intio.ErrNotFound) {
		t.Errorf("otra empresa lo ve: %v", err)
	}
}

func TestDeadlines(t *testing.T) {
	day := cpe.NewDate(2027, 1, 5)
	limit := time.Date(2027, 1, 9, 5, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		document cpe.Document
		want     time.Time
	}{
		{&cpe.Invoice{Type: cpe.Factura, IssueDate: day}, limit},
		{&cpe.Note{Affected: cpe.ID{Type: cpe.Factura}, IssueDate: day}, limit},
		{&cpe.Invoice{Type: cpe.Boleta, IssueDate: day}, time.Time{}},
		{&cpe.Note{Affected: cpe.ID{Type: cpe.Boleta}, IssueDate: day}, time.Time{}},
	} {
		if got := intio.DeadlineOf(test.document); !got.Equal(test.want) {
			t.Errorf("%T: %v", test.document, got)
		}
	}
}

// Con SUNAT inalcanzable, lo que nunca salió vence y lo dudoso pide revisión.
func TestExpiry(t *testing.T) {
	t.Run("nunca salió", func(t *testing.T) {
		w := newWorld(t)
		e := w.engine(nil)
		record := submit(t, e, 1)
		w.sunat.Close()
		if final := w.settleBy(e, record.ID, 6*time.Hour); final.State != intio.Expired {
			t.Errorf("final = %s", final.State)
		}
		if kinds := w.kinds(); kinds[intio.DeadlineAtRisk] != 1 || kinds[intio.DocumentExpired] != 1 {
			t.Errorf("eventos = %v", kinds)
		}
	})
	t.Run("dudoso", func(t *testing.T) {
		w := newWorld(t)
		e := w.engine(nil)
		record := submit(t, e, 1)
		w.sunat.Next(intiotest.Fault{Kind: intiotest.DropAfter})
		step(t, e)
		w.sunat.Close()
		if final := w.settleBy(e, record.ID, 6*time.Hour); final.State != intio.Review {
			t.Errorf("final = %s", final.State)
		}
	})
}

func (w *world) settleBy(e *intio.Engine, id string, jump time.Duration) intio.Record {
	w.t.Helper()
	for range 40 {
		step(w.t, e)
		if record := get(w.t, e, id); record.State.Final() {
			step(w.t, e)
			return record
		}
		w.advance(jump)
	}
	w.t.Fatal("no cierra")
	return intio.Record{}
}

func TestPausedCompany(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	first, second := submit(t, e, 1), submit(t, e, 2)
	w.sunat.Next(intiotest.Fault{Kind: intiotest.BadCredentials}, intiotest.Fault{Kind: intiotest.BadCredentials})
	step(t, e)
	w.advance(30 * time.Minute)
	step(t, e)
	if get(t, e, first.ID).State != intio.Queued || get(t, e, second.ID).State != intio.Queued {
		t.Error("envía con la empresa en pausa")
	}
	if err := e.Resume(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	step(t, e)
	if get(t, e, first.ID).State != intio.Accepted || get(t, e, second.ID).State != intio.Accepted {
		t.Error("no reanuda")
	}
}

func TestBreaker(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	calls := atomic.Int64{}
	down := atomic.Bool{}
	down.Store(true)
	w.sunat.Config.Handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if down.Load() {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.sunat.Simulator.ServeHTTP(rw, r)
	})
	var ids []string
	for n := range 30 {
		ids = append(ids, submit(t, e, n+1).ID)
	}
	for range 10 {
		step(t, e)
	}
	if got := calls.Load(); got > 16 {
		t.Errorf("insiste %d veces con el servicio caído", got)
	}
	if health := e.Health(); health[0].Available || health[0].RetryAt.IsZero() {
		t.Errorf("salud = %+v", health)
	}
	down.Store(false)
	for _, id := range ids {
		if final := w.settle(e, id); final.State != intio.Accepted {
			t.Errorf("tras volver: %s (%s)", final.State, final.Message)
		}
	}
	if !e.Health()[0].Available {
		t.Error("no se recupera")
	}
}

func TestResolve(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	review := func(n int) string {
		id := submit(t, e, n).ID
		w.sunat.Next(intiotest.Fault{Kind: intiotest.Duplicate})
		step(t, e)
		return id
	}
	id := review(1)
	if _, err := e.Resolve(t.Context(), "a", id, "otra", ""); err == nil {
		t.Error("acepta una decisión desconocida")
	}
	if _, err := e.Resolve(t.Context(), "a", id, intio.Retry, "revisado"); err != nil {
		t.Fatal(err)
	}
	step(t, e)
	if got := get(t, e, id); got.State != intio.Accepted {
		t.Errorf("reintento = %s", got.State)
	}
	if _, err := e.Resolve(t.Context(), "a", id, intio.MarkReject, ""); !errors.Is(err, intio.ErrNotInReview) {
		t.Errorf("resuelve uno cerrado: %v", err)
	}
	if got, err := e.Resolve(t.Context(), "a", review(2), intio.MarkReject, "no vale"); err != nil || got.State != intio.Rejected || got.Message != "no vale" {
		t.Errorf("rechazo a mano = %s, %v", got.State, err)
	}
}

// Beta no consulta constancias: lo dudoso se reenvía.
func TestWithoutConsult(t *testing.T) {
	for _, test := range []struct {
		kind  intiotest.Kind
		final intio.State
	}{{intiotest.DropBefore, intio.Accepted}, {intiotest.DropAfter, intio.Review}} {
		w := newWorld(t)
		e := w.engine(beta(w))
		record := submit(t, e, 1)
		w.sunat.Next(intiotest.Fault{Kind: test.kind})
		if final := w.settle(e, record.ID); final.State != test.final {
			t.Errorf("%s: %s (%s)", test.kind, final.State, final.Message)
		}
	}
}

func TestChangedRUC(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	record := submit(t, e, 1)
	w.ruc = "20131312955"
	step(t, e)
	if got := get(t, e, record.ID); got.State != intio.Review || len(w.sunat.Records()) != 0 {
		t.Errorf("RUC cambiado: %s", got.State)
	}
}

func TestEventsAreRepeated(t *testing.T) {
	w := newWorld(t)
	failures := 2
	var ids []string
	e := w.engine(func(c *intio.Config) {
		c.OnEvent = func(_ context.Context, event intio.Event) error {
			ids = append(ids, event.ID)
			if failures--; failures >= 0 {
				return errors.New("receptor caído")
			}
			return nil
		}
	})
	submit(t, e, 1)
	for range 5 {
		step(t, e)
		w.advance(2 * time.Minute)
	}
	if len(ids) != 3 || ids[0] != ids[2] {
		t.Errorf("entregas = %v", ids)
	}
}

// dyingStore simula la muerte del proceso en el guardado número dieAt: antes o
// después de escribir. Desde ahí todo falla.
type dyingStore struct {
	intio.Store
	dieAt  int64
	writes bool
	saves  atomic.Int64
	dead   atomic.Bool
}

var errDead = errors.New("proceso muerto")

func (s *dyingStore) Save(ctx context.Context, r intio.Record, release bool, events ...intio.Event) error {
	if s.dead.Load() {
		return errDead
	}
	if s.saves.Add(1) == s.dieAt {
		s.dead.Store(true)
		if s.writes {
			_ = s.Store.Save(ctx, r, release, events...)
		}
		return errDead
	}
	return s.Store.Save(ctx, r, release, events...)
}

func (s *dyingStore) Claim(ctx context.Context, q intio.Query) ([]intio.Record, error) {
	if s.dead.Load() {
		return nil, errDead
	}
	return s.Store.Claim(ctx, q)
}

// Muera donde muera el proceso, otro termina el trabajo sin duplicar ni perder.
func TestCrashAtEveryStep(t *testing.T) {
	scenarios := map[string][]intiotest.Kind{
		"normal": nil, "corte después": {intiotest.DropAfter}, "corte antes": {intiotest.DropBefore}, "caído": {intiotest.Down},
	}
	died := atomic.Int64{}
	t.Run("grupo", func(t *testing.T) {
		for name, faults := range scenarios {
			for dieAt := int64(1); dieAt <= 5; dieAt++ {
				for _, writes := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%d/%v", name, dieAt, writes), func(t *testing.T) {
						t.Parallel()
						w := newWorld(t)
						store := &dyingStore{Store: w.store, dieAt: dieAt, writes: writes}
						victim := w.engine(func(c *intio.Config) { c.Store = store })
						record := submit(t, victim, 1)
						for _, kind := range faults {
							w.sunat.Next(intiotest.Fault{Kind: kind})
						}
						for range 6 {
							_, _ = victim.Step(t.Context())
							if store.dead.Load() {
								died.Add(1)
								break
							}
							w.advance(20 * time.Minute)
						}
						w.advance(20 * time.Minute)
						final := w.settle(w.engine(nil), record.ID)
						if final.State != intio.Accepted || len(final.CDR) == 0 || len(w.sunat.Records()) != 1 {
							t.Errorf("final = %s (%s), registrados = %d", final.State, final.Message, len(w.sunat.Records()))
						}
						if got := w.kinds()[intio.DocumentAccepted]; got != 1 {
							t.Errorf("eventos = %v", w.kinds())
						}
					})
				}
			}
		}
	})
	if died.Load() < 20 {
		t.Errorf("solo murió %d veces: la prueba no cubre los pasos", died.Load())
	}
}

// runReplicas reparte el trabajo entre dos motores con fallas al azar.
func runReplicas(t *testing.T, w *world) {
	engines := []*intio.Engine{w.engine(nil), w.engine(nil)}
	const total = 60
	random := rand.New(rand.NewPCG(1, 2))
	noise := []intiotest.Kind{"", intiotest.Down, intiotest.DropBefore, intiotest.DropAfter, intiotest.UnreadableCDR, intiotest.Slow}
	for range 2 * total {
		w.sunat.Next(intiotest.Fault{Kind: noise[random.IntN(len(noise))]})
	}
	var ids []string
	for n := range total {
		ids = append(ids, submit(t, engines[n%2], n+1).ID)
	}
	open := total
	for round := 0; open > 0 && round < 200; round++ {
		var wait sync.WaitGroup
		for _, e := range engines {
			wait.Go(func() {
				for range 3 {
					if _, err := e.Step(t.Context()); err != nil {
						t.Error(err)
					}
				}
			})
		}
		wait.Wait()
		w.advance(16 * time.Minute)
		open = 0
		for _, id := range ids {
			if !get(t, engines[0], id).State.Final() {
				open++
			}
		}
	}
	step(t, engines[0])
	step(t, engines[0])
	accepted := 0
	for _, id := range ids {
		if r := get(t, engines[0], id); r.State == intio.Accepted {
			accepted++
		} else {
			t.Errorf("%s: %s (%s)", r.Number, r.State, r.Message)
		}
	}
	if len(w.sunat.Records()) != total || w.kinds()[intio.DocumentAccepted] != accepted {
		t.Errorf("registrados = %d, aceptados = %d, eventos = %v", len(w.sunat.Records()), accepted, w.kinds())
	}
}

func TestReplicas(t *testing.T) { runReplicas(t, newWorld(t)) }

func TestRun(t *testing.T) {
	w := newWorld(t)
	e := w.engine(func(c *intio.Config) { c.PollInterval = 10 * time.Millisecond })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	accepted := submit(t, e, 1)
	for deadline := time.Now().Add(5 * time.Second); w.kinds()[intio.DocumentAccepted] == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no lo envía")
		}
	}
	// Apagar en plena llamada espera la respuesta y la guarda.
	w.sunat.Next(intiotest.Fault{Kind: intiotest.Slow, Delay: intiotest.Duration(300 * time.Millisecond)})
	slow := submit(t, e, 2)
	for deadline := time.Now().Add(5 * time.Second); get(t, e, slow.ID).State != intio.Sending; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no empieza")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{accepted.ID, slow.ID} {
		if got := get(t, e, id); got.State != intio.Accepted {
			t.Errorf("al apagar: %s", got.State)
		}
	}
}

func TestCheck(t *testing.T) {
	w := newWorld(t)
	e := w.engine(nil)
	if expires, err := e.Check(t.Context(), "a"); err != nil || !expires.After(time.Now()) {
		t.Errorf("empresa correcta: %v, %v", expires, err)
	}
	w.sunat.Next(intiotest.Fault{Kind: intiotest.BadCredentials})
	if _, err := e.Check(t.Context(), "a"); sunat.ClassOf(err) != sunat.Credentials {
		t.Errorf("clave mala: %v", err)
	}
	w.advance(100 * 365 * 24 * time.Hour)
	if _, err := e.Check(t.Context(), "a"); err == nil {
		t.Error("acepta un certificado vencido")
	}
}

func TestPace(t *testing.T) {
	w := newWorld(t)
	e := w.engine(func(c *intio.Config) { c.Pace = 50 * time.Millisecond })
	for n := range 4 {
		submit(t, e, n+1)
	}
	start := time.Now()
	step(t, e)
	if took := time.Since(start); took < 150*time.Millisecond {
		t.Errorf("4 envíos en %v", took)
	}
}

func TestFingerprintIgnoresDecimalForm(t *testing.T) {
	a, b := invoice(1), invoice(1)
	b.Lines[0].UnitPrice = decimal.RequireFromString("59.000")
	b.Notes = []string{}
	if intio.Fingerprint(a) != intio.Fingerprint(b) {
		t.Error("59 y 59.000 dan huellas distintas")
	}
	b.Notes = []string{"x"}
	if intio.Fingerprint(a) == intio.Fingerprint(b) {
		t.Error("no ve el cambio")
	}
}

// TestBetaEngine pasa por el motor tres facturas hacia la beta de SUNAT. Solo
// corre con INTIO_BETA=1.
func TestBetaEngine(t *testing.T) {
	if os.Getenv("INTIO_BETA") == "" {
		t.Skip("sin INTIO_BETA")
	}
	w := newWorld(t)
	e := w.engine(func(c *intio.Config) {
		client, err := sunat.NewClient(sunat.Config{Environment: sunat.Beta})
		if err != nil {
			t.Fatal(err)
		}
		c.Client = client
	})
	base := int(time.Now().Unix() % 10_000_000)
	for n := range 3 {
		record := submit(t, e, base+n)
		if final := w.settle(e, record.ID); final.State != intio.Accepted {
			t.Errorf("%s: %s (%s)", final.Number, final.State, final.Message)
		}
	}
}

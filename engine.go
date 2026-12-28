package intio

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	mathrand "math/rand/v2"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/sunat"
)

const (
	defaultWorkers      = 4
	defaultPollInterval = 5 * time.Second
	defaultPace         = 3 * time.Second
	defaultRisk         = 24 * time.Hour

	sweepInterval = time.Minute
	eventLease    = time.Minute
	eventBatch    = 50
	sweepBatch    = 100
	// leaseMargin es lo que dura una reserva por encima del tiempo máximo de una
	// llamada: cubre la espera por el ritmo y el guardado.
	leaseMargin = 2 * time.Minute
	saveTimeout = 15 * time.Second
	saveTries   = 4

	firstBackoff = 30 * time.Second
	maxBackoff   = 15 * time.Minute
	pauseTime    = time.Hour

	// maxCodedFailures y maxDuplicates son las veces que se tolera la misma
	// respuesta sin salida antes de pedir la decisión de una persona.
	maxCodedFailures = 20
	maxDuplicates    = 10
	// graceAfterDeadline es cuánto se sigue consultando un envío incierto cuyo
	// plazo ya venció.
	graceAfterDeadline = 24 * time.Hour

	maxKeyLength = 200

	// firstPoll y maxPoll limitan la espera entre dos consultas de un ticket que
	// SUNAT sigue procesando.
	firstPoll       = 10 * time.Second
	maxPoll         = 5 * time.Minute
	voidNumberTries = 10
)

// Config configura un motor.
type Config struct {
	// Client decide el ambiente: un motor tiene uno solo.
	Client    *sunat.Client
	Companies Companies
	Store     Store
	// OnEvent recibe cada evento al menos una vez. Si falla, se repite. Es
	// opcional: sin él no se guardan eventos.
	OnEvent func(context.Context, Event) error
	// Logger recibe lo que el motor no puede devolver; nil es slog.Default().
	Logger *slog.Logger

	// Workers es cuántos comprobantes se procesan a la vez; cero es 4.
	Workers int
	// Pace es el tiempo mínimo entre dos llamadas a SUNAT de este proceso. Cero
	// es 3 segundos, o ninguno en el ambiente simulado; negativo es ninguno.
	// SUNAT rechaza ráfagas.
	Pace time.Duration
	// PollInterval es cada cuánto se busca trabajo; cero es 5 segundos.
	PollInterval time.Duration
	// Risk es con cuánta anticipación se avisa que vence un plazo; cero es 24
	// horas.
	Risk time.Duration
	// FirstVoid es el primer correlativo de las bajas de cada día; cero es 1.
	// Sirve si otro sistema también envía bajas de las mismas empresas.
	FirstVoid int
}

// Engine es el motor. Se puede usar desde varias goroutines, y varios procesos
// pueden compartir un Store.
type Engine struct {
	Config
	environment            sunat.Environment
	bill, consult, waybill breaker
	wake                   chan struct{}
	clock                  func() time.Time

	paceMu    sync.Mutex
	nextCall  time.Time
	sweepMu   sync.Mutex
	lastSweep time.Time
}

// New arma un motor.
func New(config Config) (*Engine, error) {
	if config.Client == nil || config.Companies == nil || config.Store == nil {
		return nil, errors.New("intio: Client, Companies y Store son obligatorios")
	}
	e := &Engine{Config: config, environment: config.Client.Environment(), wake: make(chan struct{}, 1), clock: time.Now}
	if e.Logger == nil {
		e.Logger = slog.Default()
	}
	if e.Workers <= 0 {
		e.Workers = defaultWorkers
	}
	if e.PollInterval <= 0 {
		e.PollInterval = defaultPollInterval
	}
	if e.Risk <= 0 {
		e.Risk = defaultRisk
	}
	if e.Pace == 0 && e.environment != sunat.Simulated {
		e.Pace = defaultPace
	}
	return e, nil
}

// Submit valida y firma el documento, y lo deja listo para enviar. No llama a
// SUNAT. Repetir la llamada con la misma clave devuelve el mismo comprobante, en
// el estado en que esté.
func (e *Engine) Submit(ctx context.Context, companyID, key string, document cpe.Document) (Record, error) {
	if companyID == "" || key == "" || utf8.RuneCountInString(key) > maxKeyLength {
		return Record{}, fmt.Errorf("intio: companyID y key son obligatorios, y key admite hasta %d caracteres", maxKeyLength)
	}
	if _, ok := document.(*cpe.Void); ok {
		return Record{}, errors.New("intio: las bajas se piden con Void")
	}
	company, err := e.Companies.Company(ctx, companyID)
	if err != nil {
		return Record{}, fmt.Errorf("intio: leer la empresa: %w", err)
	}
	if previous, err := e.Store.ByKey(ctx, e.environment, companyID, key); err == nil {
		return e.sameContent(previous, document)
	} else if !errors.Is(err, ErrNotFound) {
		return Record{}, err
	}
	signed, err := sunat.Prepare(document, company)
	if err != nil {
		return Record{}, err
	}
	if signed.ID.Type.IsWaybill() {
		switch {
		case !e.Client.CanSendWaybills():
			return Record{}, fmt.Errorf("intio: %w", sunat.ErrNoWaybills)
		case company.ClientID == "" || company.ClientSecret == "":
			return Record{}, ErrNoWaybillCredentials
		}
	}
	record := e.newRecord(companyID, key, signed, deadlineOf(document))
	record.Fingerprint = fingerprint(document)
	if e.pastDeadline(record) {
		return Record{}, ErrPastDeadline
	}
	err = e.Store.Insert(ctx, record)
	if errors.Is(err, ErrKeyTaken) {
		// Otra llamada con la misma clave ganó entre la lectura y el guardado.
		previous, err := e.Store.ByKey(ctx, e.environment, companyID, key)
		if err != nil {
			return Record{}, err
		}
		return e.sameContent(previous, document)
	}
	if err != nil {
		return Record{}, err
	}
	e.notify()
	return record, nil
}

func (e *Engine) newRecord(companyID, key string, signed sunat.Signed, deadline time.Time) Record {
	now := e.clock()
	return Record{
		ID: rand.Text(), Environment: e.environment, CompanyID: companyID, Key: key,
		RUC: signed.RUC, Number: signed.ID, Digest: signed.Digest, QR: signed.QR, XML: signed.XML, ZIP: signed.ZIP,
		State: Queued, Deadline: deadline, NextAttempt: now, CreatedAt: now, UpdatedAt: now,
	}
}

// Void pide la baja de un comprobante aceptado: una comunicación de baja para
// facturas y sus notas, un resumen diario para boletas y las suyas, o una
// reversión para retenciones y percepciones. Devuelve
// la baja, que tiene su propio estado; el comprobante queda Voided cuando SUNAT
// la acepta. No llama a SUNAT, y repetirla con la misma clave devuelve la misma
// baja. Una guía no se da de baja por aquí: SUNAT solo lo permite en su portal.
func (e *Engine) Void(ctx context.Context, companyID, key, recordID, reason string) (Record, error) {
	if companyID == "" || key == "" || utf8.RuneCountInString(key) > maxKeyLength {
		return Record{}, fmt.Errorf("intio: companyID y key son obligatorios, y key admite hasta %d caracteres", maxKeyLength)
	}
	same := func() (Record, error) {
		previous, err := e.Store.ByKey(ctx, e.environment, companyID, key)
		if err == nil && (previous.Voids != recordID || previous.Reason != reason) {
			return Record{}, ErrKeyReused
		}
		return previous, err
	}
	if previous, err := same(); !errors.Is(err, ErrNotFound) {
		return previous, err
	}
	original, err := e.Get(ctx, companyID, recordID)
	if err != nil {
		return Record{}, err
	}
	if original.State != Accepted || original.Voided || original.Voids != "" || original.Number.Type.IsWaybill() {
		return Record{}, ErrNotVoidable
	}
	company, err := e.Companies.Company(ctx, companyID)
	if err != nil {
		return Record{}, fmt.Errorf("intio: leer la empresa: %w", err)
	}
	if company.RUC != original.RUC {
		return Record{}, errors.New("intio: el RUC de la empresa cambió desde que emitió el comprobante")
	}
	for range voidNumberTries {
		void, err := sunat.VoidOf(original.XML, original.Number, cpe.DateOf(e.clock()), 1, reason)
		if err != nil {
			return Record{}, fmt.Errorf("intio: %w", err)
		}
		last, err := e.Store.LastNumber(ctx, e.environment, original.RUC, void.Type, void.ID().Series)
		if err != nil {
			return Record{}, err
		}
		void.Number = max(last+1, e.FirstVoid)
		signed, err := sunat.Prepare(void, company)
		if err != nil {
			return Record{}, err
		}
		record := e.newRecord(companyID, key, signed, deadlineOf(void))
		record.Voids, record.Reason = recordID, reason
		if e.pastDeadline(record) {
			return Record{}, ErrPastDeadline
		}
		switch err := e.Store.Insert(ctx, record); {
		case err == nil:
			e.notify()
			return record, nil
		case errors.Is(err, ErrKeyTaken):
			return same()
		case !errors.Is(err, ErrNumberTaken):
			return Record{}, err
		}
		// Otra baja tomó el correlativo: se prueba con el siguiente.
	}
	return Record{}, fmt.Errorf("intio: demasiadas bajas a la vez: %w", ErrNumberTaken)
}

func (e *Engine) sameContent(previous Record, document cpe.Document) (Record, error) {
	if document == nil || previous.Fingerprint != fingerprint(document) {
		return Record{}, ErrKeyReused
	}
	return previous, nil
}

// Get devuelve un comprobante de la empresa.
func (e *Engine) Get(ctx context.Context, companyID, recordID string) (Record, error) {
	return e.Store.ByID(ctx, e.environment, companyID, recordID)
}

// Find devuelve un comprobante de la empresa por su tipo, serie y número.
func (e *Engine) Find(ctx context.Context, companyID string, number cpe.ID) (Record, error) {
	return e.Store.ByNumber(ctx, e.environment, companyID, number)
}

// LastVoid devuelve la última baja que se pidió de un comprobante, en
// cualquier estado. Falla con ErrNotFound si nunca se pidió una.
func (e *Engine) LastVoid(ctx context.Context, companyID, recordID string) (Record, error) {
	return e.Store.LastVoid(ctx, e.environment, companyID, recordID)
}

// Decision es lo que resuelve una persona sobre un comprobante en Review.
type Decision string

const (
	Retry      Decision = "retry"       // volver a enviar el mismo comprobante
	MarkAccept Decision = "mark_accept" // consta que SUNAT lo aceptó
	MarkReject Decision = "mark_reject" // consta que no vale
)

// Resolve aplica la decisión de una persona a un comprobante en Review. note
// queda como su Message.
func (e *Engine) Resolve(ctx context.Context, companyID, recordID string, decision Decision, note string) (Record, error) {
	if _, err := e.Get(ctx, companyID, recordID); err != nil {
		return Record{}, err
	}
	now := e.clock()
	claimed, err := e.Store.Claim(ctx, Query{
		Environment: e.environment, States: []State{Review}, ID: recordID, CompanyID: companyID, Now: now, Lease: leaseMargin, Limit: 1,
	})
	if err != nil {
		return Record{}, err
	}
	if len(claimed) == 0 {
		return Record{}, ErrNotInReview
	}
	record := claimed[0]
	record.Message = note
	var events []Event
	switch decision {
	case Retry:
		if !record.Deadline.IsZero() && !now.Before(record.Deadline) {
			return Record{}, errors.Join(ErrPastDeadline, e.Store.Save(ctx, claimed[0], true))
		}
		record.State, record.NextAttempt, record.Attempts, record.Duplicates = Queued, now, 0, 0
	case MarkAccept:
		record.State = Accepted
		events = e.event(record, DocumentAccepted)
	case MarkReject:
		record.State = Rejected
		events = e.event(record, DocumentRejected)
	default:
		return Record{}, errors.Join(fmt.Errorf("intio: decisión %q desconocida", decision), e.Store.Save(ctx, claimed[0], true))
	}
	record.UpdatedAt = now
	if err := e.Store.Save(ctx, record, true, events...); err != nil {
		return Record{}, err
	}
	record.Lease = ""
	e.notify()
	return record, nil
}

// Resume reanuda una empresa pausada, después de corregir sus credenciales.
func (e *Engine) Resume(ctx context.Context, companyID string) error {
	for _, kind := range []cpe.Type{cpe.Factura, cpe.SenderWaybill} {
		if err := e.Store.Pause(ctx, e.environment, PauseKey(companyID, kind), time.Time{}); err != nil {
			return err
		}
	}
	e.notify()
	return nil
}

// Check comprueba el certificado de una empresa y, si el ambiente ofrece la
// consulta de CDR, sus credenciales SOL. No emite nada. Devuelve cuándo vence el
// certificado.
func (e *Engine) Check(ctx context.Context, companyID string) (expires time.Time, err error) {
	company, err := e.Companies.Company(ctx, companyID)
	if err != nil {
		return time.Time{}, fmt.Errorf("intio: leer la empresa: %w", err)
	}
	if err := errors.Join(company.Issuer.Validate(), company.CheckCertificate(e.clock())); err != nil {
		return time.Time{}, err
	}
	expires = company.Certificate.NotAfter
	if !e.Client.CanConsult() {
		return expires, nil
	}
	if err := e.pace(ctx); err != nil {
		return expires, err
	}
	_, err = e.Client.GetStatusCDR(ctx, company, cpe.ID{Type: cpe.Factura, Series: "F001", Number: 1})
	return expires, err
}

// CheckWaybills comprueba que la empresa pueda enviar guías: pide un permiso a
// SUNAT con su usuario SOL y las credenciales de la API. No emite nada.
func (e *Engine) CheckWaybills(ctx context.Context, companyID string) error {
	company, err := e.Companies.Company(ctx, companyID)
	if err != nil {
		return fmt.Errorf("intio: leer la empresa: %w", err)
	}
	if err := e.pace(ctx); err != nil {
		return err
	}
	return e.Client.CheckWaybills(ctx, company)
}

// Health es la salud de los servicios de SUNAT, vista desde este proceso.
func (e *Engine) Health() []Health {
	health := []Health{e.bill.health("bill")}
	if e.Client.CanConsult() {
		health = append(health, e.consult.health("consult"))
	}
	if e.Client.CanSendWaybills() {
		health = append(health, e.waybill.health("waybill"))
	}
	return health
}

// Run envía, averigua y recupera hasta que ctx termine. Al terminar espera las
// llamadas en curso, para no perder su respuesta.
func (e *Engine) Run(ctx context.Context) error {
	var wait sync.WaitGroup
	defer wait.Wait()
	wait.Go(func() {
		e.loop(ctx, func() (int, error) { return e.deliver(ctx) }, nil)
	})
	e.loop(ctx, func() (int, error) { return e.work(ctx) }, e.wake)
	return nil
}

func (e *Engine) loop(ctx context.Context, step func() (int, error), wake <-chan struct{}) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-timer.C:
		}
		for ctx.Err() == nil {
			n, err := step()
			if err != nil && ctx.Err() == nil {
				e.Logger.ErrorContext(ctx, "intio: no se pudo avanzar", "error", err)
			}
			if err != nil || n == 0 {
				break
			}
		}
		timer.Reset(e.PollInterval)
	}
}

// Step hace una pasada: procesa hasta Workers comprobantes que estén listos y
// entrega sus eventos. Devuelve cuántas cosas hizo. Sirve para quien prefiera un
// cron en vez de Run.
func (e *Engine) Step(ctx context.Context) (int, error) {
	worked, err := e.work(ctx)
	delivered, deliverErr := e.deliver(ctx)
	return worked + delivered, errors.Join(err, deliverErr)
}

func (e *Engine) notify() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) work(ctx context.Context) (int, error) {
	swept, err := e.sweep(ctx)
	if err != nil {
		return swept, err
	}
	records, err := e.claim(ctx)
	var wait sync.WaitGroup
	for _, record := range records {
		wait.Go(func() { e.process(ctx, record) })
	}
	wait.Wait()
	return swept + len(records), err
}

var (
	billTypes = []cpe.Type{cpe.Factura, cpe.Boleta, cpe.CreditNote, cpe.DebitNote, cpe.VoidedDocuments, cpe.DailySummary,
		cpe.RetentionVoucher, cpe.PerceptionVoucher, cpe.Reversal}
	waybillTypes = []cpe.Type{cpe.SenderWaybill, cpe.CarrierWaybill}
)

// claim toma primero lo incierto: ya salió y su respuesta es lo más urgente.
func (e *Engine) claim(ctx context.Context) ([]Record, error) {
	type group struct {
		breaker *breaker
		types   []cpe.Type
		states  []State
	}
	all := []State{Sending, Uncertain, Queued, Waiting}
	groups := []group{{&e.consult, billTypes, []State{Sending, Uncertain}}, {&e.bill, billTypes, []State{Queued, Waiting}}}
	if !e.Client.CanConsult() {
		groups = []group{{&e.bill, billTypes, all}}
	}
	if e.Client.CanSendWaybills() {
		groups = append(groups, group{&e.waybill, waybillTypes, all})
	}
	var records []Record
	now := e.clock()
	for _, group := range groups {
		free := e.Workers - len(records)
		if group.breaker == &e.waybill {
			// Una cola larga de facturas no deja a las guías sin turno.
			free = max(free, 1)
		}
		limit, probe := group.breaker.allow(now, free)
		if limit == 0 {
			continue
		}
		claimed, err := e.Store.Claim(ctx, Query{
			Environment: e.environment, States: group.states, Types: group.types, Now: now, Lease: e.lease(), Limit: limit, OldestFirst: probe,
		})
		records = append(records, claimed...)
		if err != nil {
			return records, err
		}
	}
	return records, nil
}

func (e *Engine) lease() time.Duration {
	return e.Client.Timeout() + time.Duration(e.Workers)*max(e.Pace, 0) + leaseMargin
}

// sweep vence lo que ya no se puede enviar y avisa lo que está por vencer,
// aunque SUNAT no responda o la empresa esté pausada.
func (e *Engine) sweep(ctx context.Context) (int, error) {
	now := e.clock()
	e.sweepMu.Lock()
	due := now.Sub(e.lastSweep) >= sweepInterval
	if due {
		e.lastSweep = now
	}
	e.sweepMu.Unlock()
	if !due {
		return 0, nil
	}
	query := Query{Environment: e.environment, States: []State{Queued}, Now: now, Lease: leaseMargin, Limit: sweepBatch, DeadlineBefore: now}
	expired, err := e.Store.Claim(ctx, query)
	if err != nil {
		return 0, err
	}
	for _, record := range expired {
		e.expire(ctx, record)
	}
	query.States, query.DeadlineBefore, query.NotWarned = []State{Queued, Sending, Uncertain}, now.Add(e.Risk), true
	risky, err := e.Store.Claim(ctx, query)
	if err != nil {
		return len(expired), err
	}
	for _, record := range risky {
		record.AtRisk = true
		e.save(ctx, record, true, e.event(record, DeadlineAtRisk)...)
	}
	if len(expired) == sweepBatch || len(risky) == sweepBatch {
		e.sweepMu.Lock()
		e.lastSweep = time.Time{}
		e.sweepMu.Unlock()
	}
	return len(expired) + len(risky), nil
}

// expire cierra un comprobante en cola cuyo plazo venció. Si algún envío quedó
// sin respuesta, no se puede afirmar que no se envió.
func (e *Engine) expire(ctx context.Context, record Record) {
	if record.Ambiguous {
		e.review(ctx, record, "venció el plazo y no se sabe si SUNAT lo registró")
		return
	}
	record.State = Expired
	record.Message = "venció el plazo sin que SUNAT lo recibiera"
	e.save(ctx, record, true, e.event(record, DocumentExpired)...)
}

func (e *Engine) review(ctx context.Context, record Record, reason string) {
	record.State = Review
	record.Message = reason
	e.save(ctx, record, true, e.event(record, DocumentReview)...)
}

func (e *Engine) process(ctx context.Context, record Record) {
	if record.State == Sending {
		// Quien lo enviaba murió antes de guardar la respuesta.
		record.State, record.Ambiguous = Uncertain, true
	}
	company, err := e.Companies.Company(ctx, record.CompanyID)
	if err != nil {
		e.Logger.ErrorContext(ctx, "intio: no se pudo leer la empresa", "company_id", record.CompanyID, "error", err)
		e.retryLater(ctx, record)
		return
	}
	if company.RUC != record.RUC {
		e.review(ctx, record, "el RUC de la empresa cambió desde que se firmó")
		return
	}
	if record.State == Waiting {
		e.poll(ctx, record, company)
		return
	}
	// SUNAT solo entrega constancias de comprobantes: una baja o una guía dudosa
	// se reenvía.
	if record.State == Uncertain && !record.ticketed() && e.Client.CanConsult() {
		e.ask(ctx, record, company)
		return
	}
	e.send(ctx, record, company)
}

func (e *Engine) pastDeadline(record Record) bool {
	return !record.Deadline.IsZero() && !e.clock().Before(record.Deadline)
}

func (e *Engine) send(ctx context.Context, record Record, company sunat.Company) {
	previous := record
	if err := e.pace(ctx); err != nil {
		e.save(ctx, previous, true)
		return
	}
	if e.pastDeadline(record) {
		e.expire(ctx, record)
		return
	}
	// Antes de llamar queda escrito que pudo salir: si el proceso muere, otro
	// sabrá que debe averiguar.
	record.State = Sending
	record.Attempts++
	if !e.save(ctx, record, false) {
		return
	}
	// La llamada no se corta al apagar: perder la respuesta es peor que esperar.
	var cdr sunat.CDR
	var err error
	signed := sunat.Signed{ID: record.Number, RUC: record.RUC, XML: record.XML, ZIP: record.ZIP}
	switch {
	case record.Number.Type.IsWaybill():
		record.Ticket, err = e.Client.SendWaybill(context.WithoutCancel(ctx), company, signed)
	case record.Voids != "":
		record.Ticket, err = e.Client.SendSummary(context.WithoutCancel(ctx), company, signed)
	default:
		cdr, err = e.Client.SendBill(context.WithoutCancel(ctx), company, signed)
	}
	e.measureSend(ctx, record, err)
	if err == nil && record.ticketed() {
		record.State, record.Code, record.Message = Waiting, 0, processing
		record.NextAttempt = e.clock().Add(firstPoll)
		e.save(ctx, record, true)
		return
	}
	if err == nil {
		e.close(ctx, record, cdr)
		return
	}
	record.Code, record.Message = describe(err)
	if len(cdr.Raw) > 0 {
		record.CDR = cdr.Raw
	}
	switch sunat.ClassOf(err) {
	case sunat.Refused:
		e.reject(ctx, record)
	case sunat.NotSent:
		record.State = Queued
		e.retryLater(ctx, record)
	case sunat.Credentials:
		record.State = Queued
		e.pause(ctx, record)
	case sunat.Duplicate:
		record.Duplicates++
		switch {
		case !record.Ambiguous:
			e.review(ctx, record, takenElsewhere)
		case record.ticketed() || !e.Client.CanConsult():
			e.review(ctx, record, takenUnknown)
		default:
			record.State = Uncertain
			e.retryLater(ctx, record)
		}
	default:
		var events []Event
		if !record.Ambiguous {
			events = e.event(record, DocumentUncertain)
		}
		record.State, record.Ambiguous = Uncertain, true
		if record.Code > 0 && record.Attempts >= maxCodedFailures && !unavailable(err) {
			e.review(ctx, record, fmt.Sprintf("SUNAT responde siempre lo mismo: %s", record.Message))
			return
		}
		e.retryLater(ctx, record, events...)
	}
}

const (
	processing     = "SUNAT la está procesando"
	takenElsewhere = "SUNAT ya tenía ese número antes del primer envío: lo emitió otro sistema"
	takenUnknown   = "SUNAT ya tiene ese número y no se puede pedir su constancia"
)

// ticketed dice si SUNAT responde el envío con un ticket: las bajas y las guías.
func (r Record) ticketed() bool { return r.Voids != "" || r.Number.Type.IsWaybill() }

func (e *Engine) measureSend(ctx context.Context, record Record, err error) {
	if record.Number.Type.IsWaybill() {
		e.measure(ctx, &e.waybill, "waybill", err)
		return
	}
	e.measure(ctx, &e.bill, "bill", err)
}

// poll pide el resultado de una baja o de una guía con su ticket.
func (e *Engine) poll(ctx context.Context, record Record, company sunat.Company) {
	if err := e.pace(ctx); err != nil {
		e.save(ctx, record, true)
		return
	}
	record.Attempts++
	status := e.Client.GetStatus
	if record.Number.Type.IsWaybill() {
		status = e.Client.WaybillStatus
	}
	cdr, err := status(context.WithoutCancel(ctx), company, record.Ticket, record.Number)
	e.measureSend(ctx, record, err)
	if cdr != nil {
		e.close(ctx, record, *cdr)
		return
	}
	if err != nil {
		record.Code, record.Message = describe(err)
		switch class := sunat.ClassOf(err); {
		case class == sunat.Credentials:
			e.pause(ctx, record)
			return
		case class == sunat.Refused && record.Number.Type.IsWaybill():
			e.reject(ctx, record)
			return
		case class == sunat.Duplicate && record.Ambiguous:
			e.review(ctx, record, takenUnknown)
			return
		case class == sunat.Duplicate:
			e.review(ctx, record, takenElsewhere)
			return
		case record.Code > 0 && record.Attempts >= maxCodedFailures && !unavailable(err):
			e.review(ctx, record, fmt.Sprintf("SUNAT responde siempre lo mismo: %s", record.Message))
			return
		}
	}
	if e.graceOver(record) {
		e.review(ctx, record, "venció el plazo y SUNAT no da el resultado de la baja")
		return
	}
	if err == nil {
		// SUNAT respondió: no es una falla, así que se vuelve a preguntar pronto y
		// se olvidan las fallas anteriores.
		record.Code, record.Message, record.Attempts = 0, processing, 0
		record.NextAttempt = e.clock().Add(pollWait(e.clock().Sub(record.CreatedAt)))
		e.save(ctx, record, true)
		return
	}
	e.retryLater(ctx, record)
}

// pollWait crece con el tiempo que lleva el comprobante: seguido al principio y
// más espaciado si SUNAT tarda.
func pollWait(age time.Duration) time.Duration {
	return min(max(age/6, firstPoll), maxPoll)
}

// reject cierra un rechazo. El de una baja o guía que se envió más de una vez puede ser
// porque la primera sí valió: eso lo decide una persona.
func (e *Engine) reject(ctx context.Context, record Record) {
	if record.ticketed() && record.Ambiguous {
		e.review(ctx, record, "SUNAT rechazó el reenvío, pero el primer envío pudo valer: "+record.Message)
		return
	}
	record.State = Rejected
	e.save(ctx, record, true, e.event(record, DocumentRejected)...)
}

// ask pide a SUNAT la constancia de un envío incierto.
func (e *Engine) ask(ctx context.Context, record Record, company sunat.Company) {
	if err := e.pace(ctx); err != nil {
		e.save(ctx, record, true)
		return
	}
	record.Attempts++
	status, err := e.Client.GetStatusCDR(context.WithoutCancel(ctx), company, record.Number)
	e.measure(ctx, &e.consult, "consult", err)
	switch {
	case err != nil:
		record.Code, record.Message = describe(err)
		if sunat.ClassOf(err) == sunat.Credentials {
			e.pause(ctx, record)
			return
		}
		if e.graceOver(record) {
			e.review(ctx, record, "venció el plazo y SUNAT no entrega la constancia")
			return
		}
		e.retryLater(ctx, record)
	case status.CDR != nil:
		e.close(ctx, record, *status.CDR)
	case record.Duplicates >= maxDuplicates:
		e.review(ctx, record, "SUNAT dice que el número existe, pero no entrega su constancia")
	case record.Duplicates > 0:
		// SUNAT ya confirmó que lo tiene: reenviar no aporta nada.
		record.Message = status.Message
		record.Duplicates++
		e.retryLater(ctx, record)
	case e.pastDeadline(record):
		record.Message = status.Message
		if e.graceOver(record) {
			e.review(ctx, record, "venció el plazo y SUNAT no tiene su constancia")
			return
		}
		e.retryLater(ctx, record)
	default:
		// No hay constancia: se reenvían los mismos bytes. Si el primer envío sí
		// llegó, SUNAT responde que el número ya existe y no lo registra dos
		// veces.
		record.State, record.Message, record.NextAttempt = Queued, status.Message, e.clock()
		e.save(ctx, record, true)
	}
}

func (e *Engine) graceOver(record Record) bool {
	return !record.Deadline.IsZero() && !e.clock().Before(record.Deadline.Add(graceAfterDeadline))
}

func (e *Engine) close(ctx context.Context, record Record, cdr sunat.CDR) {
	record.Code, record.Message, record.Observations, record.CDR = cdr.Code, cdr.Description, cdr.Observations, cdr.Raw
	if !cdr.Accepted() {
		e.reject(ctx, record)
		return
	}
	if cdr.QR != "" {
		record.QR = cdr.QR
	}
	record.State = Accepted
	e.save(ctx, record, true, e.event(record, DocumentAccepted)...)
}

func (e *Engine) pause(ctx context.Context, record Record) {
	until := e.clock().Add(pauseTime)
	if err := e.Store.Pause(context.WithoutCancel(ctx), e.environment, PauseKey(record.CompanyID, record.Number.Type), until); err != nil {
		e.Logger.ErrorContext(ctx, "intio: no se pudo pausar la empresa", "company_id", record.CompanyID, "error", err)
	}
	record.NextAttempt = e.clock()
	e.save(ctx, record, true, e.event(record, CompanyPaused)...)
}

func (e *Engine) retryLater(ctx context.Context, record Record, events ...Event) {
	record.NextAttempt = e.clock().Add(backoff(record.Attempts))
	e.save(ctx, record, true, events...)
}

// backoff duplica la espera hasta maxBackoff y la mueve un 20 % al azar, para
// que los reintentos no caigan juntos.
func backoff(attempts int) time.Duration {
	wait := maxBackoff
	if attempts < 6 {
		wait = min(firstBackoff<<max(attempts-1, 0), maxBackoff)
	}
	return time.Duration(float64(wait) * (0.8 + 0.4*mathrand.Float64()))
}

// save guarda con reintentos y sin atender la cancelación. Si no lo logra, la
// reserva vence y otro proceso averigua qué pasó.
func (e *Engine) save(ctx context.Context, record Record, release bool, events ...Event) bool {
	ctx = context.WithoutCancel(ctx)
	record.UpdatedAt = e.clock()
	var err error
	for try := range saveTries {
		if try > 0 {
			time.Sleep(time.Duration(try) * 100 * time.Millisecond)
		}
		attempt, cancel := context.WithTimeout(ctx, saveTimeout)
		err = e.Store.Save(attempt, record, release, events...)
		cancel()
		if err == nil || errors.Is(err, ErrLeaseLost) {
			break
		}
	}
	if err != nil {
		e.Logger.ErrorContext(ctx, "intio: no se pudo guardar el comprobante",
			"record_id", record.ID, "number", record.Number.String(), "state", record.State, "error", err)
	}
	return err == nil
}

// measure anota en el cortacircuitos si el servicio respondió.
func (e *Engine) measure(ctx context.Context, b *breaker, name string, err error) {
	if !unavailable(err) {
		b.success()
		return
	}
	if b.failure(e.clock()) {
		e.Logger.WarnContext(ctx, "intio: SUNAT no está disponible; se pausan las llamadas", "service", name, "error", err)
	}
}

func unavailable(err error) bool {
	var failure *sunat.Error
	return errors.As(err, &failure) && failure.Unavailable()
}

func describe(err error) (code int, message string) {
	var failure *sunat.Error
	if errors.As(err, &failure) {
		return failure.Code, failure.Error()
	}
	return 0, err.Error()
}

// pace espera el turno para llamar a SUNAT.
func (e *Engine) pace(ctx context.Context) error {
	if e.Pace <= 0 {
		return ctx.Err()
	}
	e.paceMu.Lock()
	now := time.Now()
	turn := e.nextCall
	if turn.Before(now) {
		turn = now
	}
	e.nextCall = turn.Add(e.Pace)
	e.paceMu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(turn)):
		return ctx.Err()
	}
}

// voidEvents son los eventos de una baja que equivalen a los de un comprobante.
var voidEvents = map[EventType]EventType{
	DocumentAccepted: VoidAccepted, DocumentRejected: VoidRejected, DocumentUncertain: VoidUncertain,
	DocumentExpired: VoidExpired, DocumentReview: VoidReview,
}

func (e *Engine) event(record Record, kind EventType) []Event {
	if equivalent, ok := voidEvents[kind]; ok && record.Voids != "" {
		kind = equivalent
	}
	if e.OnEvent == nil {
		return nil
	}
	return []Event{{
		ID: rand.Text(), Type: kind, Environment: e.environment, CompanyID: record.CompanyID, RecordID: record.ID, Voids: record.Voids,
		Number: record.Number, Code: record.Code, Message: record.Message, At: e.clock(),
	}}
}

// deliver entrega los eventos pendientes. El que falla se repite cuando vence su
// reserva.
func (e *Engine) deliver(ctx context.Context) (int, error) {
	if e.OnEvent == nil {
		return 0, nil
	}
	events, err := e.Store.ClaimEvents(ctx, e.environment, e.clock(), eventLease, eventBatch)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for _, event := range events {
		if err := e.OnEvent(ctx, event); err != nil {
			e.Logger.WarnContext(ctx, "intio: no se pudo entregar un evento", "event_id", event.ID, "type", event.Type, "error", err)
			continue
		}
		if err := e.Store.Acknowledge(context.WithoutCancel(ctx), event.ID); err != nil {
			return delivered, err
		}
		delivered++
	}
	return delivered, nil
}

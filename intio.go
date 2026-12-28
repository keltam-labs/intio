// Package intio emite comprobantes electrónicos ante SUNAT y se ocupa de lo que
// pasa después: envía en segundo plano, reintenta cuando SUNAT no está
// disponible, averigua qué pasó con un envío cortado y vigila los plazos.
//
// [Engine.Submit] firma y guarda el comprobante sin llamar a SUNAT.
// [Engine.Run] lo envía. Los datos se guardan en un [Store]; el paquete postgres
// trae uno.
package intio

import (
	"context"
	"errors"
	"time"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/sunat"
)

// State es el estado de un comprobante.
type State string

const (
	Queued    State = "queued"    // firmado, por enviar
	Sending   State = "sending"   // un proceso lo está enviando
	Waiting   State = "waiting"   // SUNAT recibió la baja o la guía y dio un ticket
	Uncertain State = "uncertain" // no se sabe si SUNAT lo registró
	Accepted  State = "accepted"  // SUNAT lo aceptó, con observaciones o sin ellas
	Rejected  State = "rejected"  // SUNAT lo rechazó; el número no se reutiliza
	Expired   State = "expired"   // venció el plazo sin que se enviara
	Review    State = "review"    // necesita la decisión de una persona
)

// Final dice si el motor ya no hará nada más con el comprobante.
func (s State) Final() bool {
	return s == Accepted || s == Rejected || s == Expired || s == Review
}

// Record es un comprobante guardado, o la baja de uno.
type Record struct {
	ID          string
	Environment sunat.Environment
	CompanyID   string
	Key         string
	// Fingerprint resume el contenido que pidió emitir el integrador.
	Fingerprint string

	RUC    string
	Number cpe.ID
	Digest string
	// QR es el contenido del código QR. El de una guía llega con su aceptación.
	QR  string
	XML []byte
	ZIP []byte

	State State
	// Code y Message son los últimos que dio SUNAT, o el motivo del estado.
	Code         int
	Message      string
	Observations []string
	CDR          []byte

	// Voided indica que SUNAT aceptó la baja de este comprobante.
	Voided bool
	// Voids es el ID del comprobante que esta baja anula; vacío si no es una
	// baja. Reason es su motivo. Ticket es el que dio SUNAT a la baja o guía.
	Voids, Reason, Ticket string

	// Deadline es el primer instante en que ya no se puede enviar; cero si no
	// tiene plazo conocido.
	Deadline time.Time
	// AtRisk indica que ya se avisó que el plazo está por vencer.
	AtRisk bool
	// Ambiguous indica que algún envío quedó sin respuesta.
	Ambiguous bool
	// Attempts cuenta las llamadas a SUNAT, y vuelve a cero cuando responde que
	// sigue procesando el ticket; Duplicates, las veces que respondió que el
	// número ya existe.
	Attempts, Duplicates int
	NextAttempt          time.Time
	CreatedAt, UpdatedAt time.Time

	// Lease identifica la reserva de quien procesa el comprobante.
	Lease string
}

// EventType es el tipo de un evento.
type EventType string

const (
	DocumentAccepted  EventType = "document.accepted"
	DocumentRejected  EventType = "document.rejected"
	DocumentUncertain EventType = "document.uncertain"
	DocumentExpired   EventType = "document.expired"
	DocumentReview    EventType = "document.review"

	// Los de una baja. Event.Voids es el comprobante que anula.
	VoidAccepted  EventType = "void.accepted"
	VoidRejected  EventType = "void.rejected"
	VoidUncertain EventType = "void.uncertain"
	VoidExpired   EventType = "void.expired"
	VoidReview    EventType = "void.review"

	DeadlineAtRisk EventType = "deadline.at_risk"
	// CompanyPaused: SUNAT rechazó las credenciales de la empresa. El motor
	// vuelve a probar cada hora, o al llamar a Engine.Resume. Las de guías son
	// aparte: Event.Number.Type dice cuáles fallaron.
	CompanyPaused EventType = "company.paused"
)

// Event avisa un cambio. Puede llegar más de una vez, siempre con el mismo ID, y
// sin un orden asegurado.
type Event struct {
	ID          string
	Type        EventType
	Environment sunat.Environment
	CompanyID   string
	RecordID    string
	Voids       string // como en Record
	Number      cpe.ID
	Code        int
	Message     string
	At          time.Time
}

// Companies entrega los datos de una empresa cada vez que hacen falta. Intio no
// los guarda.
type Companies interface {
	Company(ctx context.Context, companyID string) (sunat.Company, error)
}

// CompaniesFunc adapta una función a Companies.
type CompaniesFunc func(ctx context.Context, companyID string) (sunat.Company, error)

func (f CompaniesFunc) Company(ctx context.Context, companyID string) (sunat.Company, error) {
	return f(ctx, companyID)
}

var (
	// ErrNotFound: no hay un comprobante con esos datos.
	ErrNotFound = errors.New("intio: no existe el comprobante")
	// ErrKeyReused: la clave ya se usó para emitir otro contenido.
	ErrKeyReused = errors.New("intio: la clave ya se usó con otro contenido")
	// ErrNumberTaken: ya hay un comprobante con ese tipo, serie y número.
	ErrNumberTaken = errors.New("intio: ese número ya se emitió con otra clave")
	// ErrPastDeadline: la fecha de emisión ya no admite el envío.
	ErrPastDeadline = errors.New("intio: venció el plazo para enviar un comprobante con esa fecha de emisión")
	// ErrNoWaybillCredentials: la empresa no tiene ClientID y ClientSecret.
	ErrNoWaybillCredentials = errors.New("intio: faltan las credenciales de la API de guías")
	// ErrNotVoidable: solo se da de baja un comprobante aceptado y vigente.
	ErrNotVoidable = errors.New("intio: solo se da de baja un comprobante aceptado y vigente")
	// ErrVoidPending: el comprobante ya tiene una baja en curso o aceptada.
	ErrVoidPending = errors.New("intio: el comprobante ya tiene una baja en curso o aceptada")
	// ErrNotInReview: solo se resuelve un comprobante en Review.
	ErrNotInReview = errors.New("intio: el comprobante no está en revisión")
	// ErrLeaseLost: otro proceso tomó el comprobante.
	ErrLeaseLost = errors.New("intio: la reserva del comprobante venció")
	// ErrKeyTaken lo devuelve Store.Insert si la clave ya existe.
	ErrKeyTaken = errors.New("intio: la clave ya existe")
)

// Store guarda los comprobantes, sus eventos y las pausas. intiotest.TestStore
// comprueba que una implementación cumpla lo que pide el motor.
type Store interface {
	// Insert guarda un comprobante nuevo. Falla con ErrKeyTaken si su ambiente,
	// empresa y clave ya existen, y con ErrNumberTaken si ya existen su
	// ambiente, RUC y número. Una baja falla con ErrVoidPending si su
	// comprobante ya tiene otra que no esté Rejected ni Expired.
	Insert(ctx context.Context, record Record) error
	// ByKey y ByID fallan con ErrNotFound si no hay nada.
	ByKey(ctx context.Context, environment sunat.Environment, companyID, key string) (Record, error)
	ByID(ctx context.Context, environment sunat.Environment, companyID, id string) (Record, error)
	// ByNumber y LastVoid también fallan con ErrNotFound. LastVoid es la última
	// baja que se pidió de un comprobante, en cualquier estado.
	ByNumber(ctx context.Context, environment sunat.Environment, companyID string, number cpe.ID) (Record, error)
	LastVoid(ctx context.Context, environment sunat.Environment, companyID, recordID string) (Record, error)
	// LastNumber es el mayor número guardado de un tipo y una serie, o cero.
	LastNumber(ctx context.Context, environment sunat.Environment, ruc string, kind cpe.Type, series string) (int, error)
	// Claim reserva comprobantes: ningún otro Claim los devuelve hasta que se
	// guarden con release o venza la reserva. Cada uno lleva su Lease.
	Claim(ctx context.Context, query Query) ([]Record, error)
	// Save guarda el comprobante y sus eventos, todo o nada. Falla con
	// ErrLeaseLost si record.Lease ya no es la reserva vigente. Una baja que se
	// guarda como Accepted marca a la vez Voided en su comprobante; en ningún
	// otro caso Save cambia Voided.
	Save(ctx context.Context, record Record, release bool, events ...Event) error
	// Pause deja fuera de Claim, hasta until, los comprobantes cuya PauseKey sea
	// key; cero los reanuda.
	Pause(ctx context.Context, environment sunat.Environment, key string, until time.Time) error
	// ClaimEvents entrega eventos sin confirmar y los aparta hasta now+lease.
	ClaimEvents(ctx context.Context, environment sunat.Environment, now time.Time, lease time.Duration, limit int) ([]Event, error)
	// Acknowledge confirma la entrega de un evento.
	Acknowledge(ctx context.Context, eventID string) error
}

// WaybillPause es lo que PauseKey agrega a la empresa para sus guías.
const WaybillPause = "/guias"

// PauseKey es con qué se pausa un comprobante. Las guías van aparte: usan otras
// credenciales, y su falla no debe frenar las facturas.
func PauseKey(companyID string, kind cpe.Type) string {
	if kind.IsWaybill() {
		return companyID + WaybillPause
	}
	return companyID
}

// Query elige qué reservar. Siempre excluye lo que otro tiene reservado.
type Query struct {
	Environment sunat.Environment
	States      []State
	// Types deja solo los de esos tipos; vacío son todos.
	Types []cpe.Type
	Now   time.Time
	Lease time.Duration
	Limit int
	// ID, si no está vacío, pide solo ese comprobante de CompanyID, sin mirar
	// NextAttempt ni las pausas.
	ID, CompanyID string
	// DeadlineBefore, si no es cero, pide los que vencen hasta ese instante, sin
	// mirar NextAttempt ni las pausas.
	DeadlineBefore time.Time
	// NotWarned deja solo los que no tienen AtRisk.
	NotWarned bool
	// OldestFirst ordena por NextAttempt. Si no, va primero lo que vence antes,
	// y al final lo que no tiene plazo.
	OldestFirst bool
}

package intio

import (
	"sync"
	"time"
)

const (
	breakerThreshold = 5
	breakerFirstWait = 30 * time.Second
	breakerMaxWait   = 10 * time.Minute
)

// breaker deja de llamar a un servicio que falla seguido y lo prueba con un solo
// comprobante cada cierto tiempo.
type breaker struct {
	mu       sync.Mutex
	failures int
	since    time.Time // desde cuándo está abierto; cero si no lo está
	retryAt  time.Time
	wait     time.Duration
}

// allow dice cuántas llamadas se pueden hacer ahora, hasta want, y si son de
// prueba.
func (b *breaker) allow(now time.Time, want int) (n int, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.since.IsZero():
		return want, false
	case now.Before(b.retryAt):
		return 0, false
	default:
		return min(want, 1), true
	}
}

func (b *breaker) success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures, b.since, b.retryAt, b.wait = 0, time.Time{}, time.Time{}, 0
}

// failure anota una falla del servicio y dice si acaba de abrirse.
func (b *breaker) failure(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	if b.failures < breakerThreshold || now.Before(b.retryAt) {
		return false
	}
	opened := b.since.IsZero()
	if opened {
		b.since, b.wait = now, breakerFirstWait
	} else {
		b.wait = min(2*b.wait, breakerMaxWait)
	}
	b.retryAt = now.Add(b.wait)
	return opened
}

func (b *breaker) health(name string) Health {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Health{Service: name, Available: b.since.IsZero(), Since: b.since, RetryAt: b.retryAt}
}

// Health es la salud de un servicio de SUNAT, vista desde este proceso.
type Health struct {
	Service   string // «bill» para el envío, «consult» para la consulta de CDR y «waybill» para las guías
	Available bool
	Since     time.Time // desde cuándo no está disponible
	RetryAt   time.Time // cuándo se vuelve a probar
}

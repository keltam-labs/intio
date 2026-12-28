package intio

import "time"

// SetClock cambia el reloj del motor en las pruebas.
func (e *Engine) SetClock(clock func() time.Time) { e.clock = clock }

var (
	DeadlineOf  = deadlineOf
	Fingerprint = fingerprint
	PollWait    = pollWait
)

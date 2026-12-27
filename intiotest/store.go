package intiotest

import (
	"cmp"
	"context"
	"crypto/rand"
	"slices"
	"sync"
	"time"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/sunat"
)

// Store es un intio.Store en memoria, para pruebas: se pierde al terminar.
type Store struct {
	mu      sync.Mutex
	records map[string]*storedRecord
	events  []*storedEvent
	pauses  map[pauseKey]time.Time
}

type storedRecord struct {
	intio.Record
	until time.Time
}

type storedEvent struct {
	intio.Event
	until time.Time
}

type pauseKey struct {
	environment sunat.Environment
	companyID   string
}

// NewStore arma un almacén vacío.
func NewStore() *Store {
	return &Store{records: map[string]*storedRecord{}, pauses: map[pauseKey]time.Time{}}
}

func (s *Store) find(match func(*storedRecord) bool) (intio.Record, bool) {
	for _, stored := range s.records {
		if match(stored) {
			record := stored.Record
			record.Lease = ""
			return record, true
		}
	}
	return intio.Record{}, false
}

func (s *Store) Insert(_ context.Context, record intio.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.find(func(r *storedRecord) bool {
		return r.Environment == record.Environment && r.CompanyID == record.CompanyID && r.Key == record.Key
	}); taken {
		return intio.ErrKeyTaken
	}
	if _, taken := s.find(func(r *storedRecord) bool {
		return r.Environment == record.Environment && r.RUC == record.RUC && r.Number == record.Number
	}); taken {
		return intio.ErrNumberTaken
	}
	if _, pending := s.find(func(r *storedRecord) bool {
		return record.Voids != "" && r.Voids == record.Voids && r.State != intio.Rejected && r.State != intio.Expired
	}); pending {
		return intio.ErrVoidPending
	}
	record.Lease = ""
	s.records[record.ID] = &storedRecord{Record: record}
	return nil
}

func (s *Store) ByKey(_ context.Context, environment sunat.Environment, companyID, key string) (intio.Record, error) {
	return s.get(func(r *storedRecord) bool {
		return r.Environment == environment && r.CompanyID == companyID && r.Key == key
	})
}

func (s *Store) ByID(_ context.Context, environment sunat.Environment, companyID, id string) (intio.Record, error) {
	return s.get(func(r *storedRecord) bool {
		return r.Environment == environment && r.CompanyID == companyID && r.ID == id
	})
}

func (s *Store) ByNumber(_ context.Context, environment sunat.Environment, companyID string, number cpe.ID) (intio.Record, error) {
	return s.get(func(r *storedRecord) bool {
		return r.Environment == environment && r.CompanyID == companyID && r.Number == number
	})
}

func (s *Store) LastVoid(_ context.Context, environment sunat.Environment, companyID, recordID string) (intio.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var last *storedRecord
	for _, r := range s.records {
		if recordID == "" || r.Environment != environment || r.CompanyID != companyID || r.Voids != recordID {
			continue
		}
		if last == nil || cmp.Or(r.CreatedAt.Compare(last.CreatedAt), cmp.Compare(r.ID, last.ID)) > 0 {
			last = r
		}
	}
	if last == nil {
		return intio.Record{}, intio.ErrNotFound
	}
	record := last.Record
	record.Lease = ""
	return record, nil
}

func (s *Store) LastNumber(_ context.Context, environment sunat.Environment, ruc string, kind cpe.Type, series string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := 0
	for _, r := range s.records {
		if r.Environment == environment && r.RUC == ruc && r.Number.Type == kind && r.Number.Series == series {
			last = max(last, r.Number.Number)
		}
	}
	return last, nil
}

func (s *Store) get(match func(*storedRecord) bool) (intio.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, found := s.find(match)
	if !found {
		return record, intio.ErrNotFound
	}
	return record, nil
}

func (s *Store) Claim(_ context.Context, q intio.Query) ([]intio.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ready []*storedRecord
	for _, r := range s.records {
		if r.Environment != q.Environment || !slices.Contains(q.States, r.State) || r.until.After(q.Now) || q.NotWarned && r.AtRisk ||
			len(q.Types) > 0 && !slices.Contains(q.Types, r.Number.Type) {
			continue
		}
		var ok bool
		switch {
		case q.ID != "":
			ok = r.ID == q.ID && r.CompanyID == q.CompanyID
		case !q.DeadlineBefore.IsZero():
			ok = !r.Deadline.IsZero() && !r.Deadline.After(q.DeadlineBefore)
		default:
			ok = !r.NextAttempt.After(q.Now) && !s.pauses[pauseKey{r.Environment, intio.PauseKey(r.CompanyID, r.Number.Type)}].After(q.Now)
		}
		if ok {
			ready = append(ready, r)
		}
	}
	slices.SortFunc(ready, func(a, b *storedRecord) int {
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
	var claimed []intio.Record
	for _, r := range ready[:min(len(ready), q.Limit)] {
		r.Lease, r.until = rand.Text(), q.Now.Add(q.Lease)
		claimed = append(claimed, r.Record)
	}
	return claimed, nil
}

func (s *Store) Save(_ context.Context, record intio.Record, release bool, events ...intio.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := s.records[record.ID]
	if stored == nil || record.Lease == "" || stored.Lease != record.Lease {
		return intio.ErrLeaseLost
	}
	record.Voided = stored.Voided
	stored.Record = record
	if original := s.records[record.Voids]; original != nil && record.State == intio.Accepted {
		original.Voided = true
	}
	if release {
		stored.Lease, stored.until = "", time.Time{}
	}
	for _, event := range events {
		s.events = append(s.events, &storedEvent{Event: event})
	}
	return nil
}

func (s *Store) Pause(_ context.Context, environment sunat.Environment, key string, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pauses[pauseKey{environment, key}] = until
	return nil
}

func (s *Store) ClaimEvents(_ context.Context, environment sunat.Environment, now time.Time, lease time.Duration, limit int) ([]intio.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var claimed []intio.Event
	for _, event := range s.events {
		if len(claimed) < limit && event.Environment == environment && !event.until.After(now) {
			event.until = now.Add(lease)
			claimed = append(claimed, event.Event)
		}
	}
	return claimed, nil
}

func (s *Store) Acknowledge(_ context.Context, eventID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = slices.DeleteFunc(s.events, func(e *storedEvent) bool { return e.ID == eventID })
	return nil
}

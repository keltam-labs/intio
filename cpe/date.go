package cpe

import (
	"fmt"
	"time"
)

// Lima es la zona horaria de los comprobantes: UTC-5, sin horario de verano.
var Lima = time.FixedZone("America/Lima", -5*60*60)

// Date es una fecha de calendario, sin hora ni zona.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// NewDate arma una fecha.
func NewDate(year int, month time.Month, day int) Date { return Date{year, month, day} }

// DateOf es la fecha de t en Lima.
func DateOf(t time.Time) Date {
	y, m, d := t.In(Lima).Date()
	return Date{y, m, d}
}

// ParseDate lee una fecha como «2027-01-05».
func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return Date{}, fmt.Errorf("fecha %q: se espera AAAA-MM-DD", s)
	}
	return Date{t.Year(), t.Month(), t.Day()}, nil
}

// Start es el primer instante del día, en Lima.
func (d Date) Start() time.Time {
	return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, Lima)
}

// IsZero dice si la fecha está vacía.
func (d Date) IsZero() bool { return d == Date{} }

// Valid dice si la fecha existe en el calendario.
func (d Date) Valid() bool { return !d.IsZero() && DateOf(d.Start()) == d }

// After dice si d es posterior a other.
func (d Date) After(other Date) bool { return d.Start().After(other.Start()) }

// AddDays suma días de calendario.
func (d Date) AddDays(n int) Date { return DateOf(d.Start().AddDate(0, 0, n)) }

// String es la fecha como «2027-01-05».
func (d Date) String() string { return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day) }

package cpe

import (
	"fmt"
	"slices"
	"strings"

	"github.com/shopspring/decimal"
)

// Withholding es un comprobante de retención (RetentionVoucher) o de percepción
// (PerceptionVoucher) del IGV. Sus importes van siempre en soles.
type Withholding struct {
	Type      Type
	Series    string // empieza con R el de retención y con P el de percepción
	Number    int
	IssueDate Date
	// Party es el proveedor al que se retiene o el cliente al que se percibe.
	Party Customer
	// Regime es el de percepción, o el de retención: RetentionThree o
	// RetentionSix.
	Regime    string
	Documents []WithheldDocument
	Note      string // opcional
}

// Regímenes de retención, del catálogo 23.
const (
	RetentionThree = "01" // 3 %
	RetentionSix   = "02" // 6 %
)

// WithheldDocument es un pago de un comprobante sujeto a retención o percepción.
type WithheldDocument struct {
	Reference
	IssueDate Date
	Currency  Currency
	Total     decimal.Decimal // importe del comprobante, en su moneda
	// Payment es lo que se paga o cobra, en la moneda del comprobante, antes de
	// retener o percibir. PaymentNumber es su correlativo; cero es 1. Una nota de
	// crédito no lleva pago.
	Payment       decimal.Decimal
	PaymentDate   Date
	PaymentNumber int
	// ExchangeRate lleva el pago a soles, si el comprobante no es en soles.
	ExchangeRate decimal.Decimal
}

// WithheldTotals son los importes de un pago, en soles.
type WithheldTotals struct {
	Amount decimal.Decimal // retenido o percibido
	Net    decimal.Decimal // pagado menos lo retenido, o cobrado más lo percibido
}

// IsWithholding dice si es un comprobante de retención o de percepción.
func (t Type) IsWithholding() bool { return t == RetentionVoucher || t == PerceptionVoucher }

// ID identifica el comprobante.
func (w *Withholding) ID() ID { return ID{w.Type, w.Series, w.Number} }

// Rate es la tasa del régimen en porcentaje, o cero si no existe.
func (w *Withholding) Rate() decimal.Decimal {
	if w.Type == PerceptionVoucher {
		return PerceptionRegime(w.Regime).Rate()
	}
	return map[string]decimal.Decimal{RetentionThree: decimal.NewFromInt(3), RetentionSix: decimal.NewFromInt(6)}[w.Regime]
}

// Calculate valida el comprobante y calcula sus importes: Retention o Perception
// es lo retenido o percibido, y Total, lo que se pagó o cobró con eso aplicado.
func (w *Withholding) Calculate() (Totals, error) {
	var c checker
	if c.check(w.Type.IsWithholding(), "Type", "debe ser RetentionVoucher o PerceptionVoucher") {
		prefix := map[Type]string{RetentionVoucher: "R", PerceptionVoucher: "P"}[w.Type]
		c.check(seriesPattern.MatchString(w.Series) && strings.HasPrefix(w.Series, prefix), "Series", "son 4 letras o números y empieza con %s", prefix)
	}
	c.check(w.Number > 0 && w.Number <= maxNumber, "Number", "va de 1 a %d", maxNumber)
	c.check(w.IssueDate.Valid(), "IssueDate", "no es una fecha")
	c.party(w.Party, "Party")
	c.check(w.Type != RetentionVoucher || w.Party.Identity == RUC, "Party.Identity", "se retiene a un RUC")
	c.text(w.Party.Address, "Party.Address", false, 200)
	c.check(w.Rate().IsPositive(), "Regime", "régimen %q desconocido", w.Regime)
	c.text(w.Note, "Note", false, 250)
	c.check(len(w.Documents) > 0 && len(w.Documents) <= maxWithheld, "Documents", "va de 1 a %d", maxWithheld)
	paid := 0
	for n, d := range w.Documents {
		field := fmt.Sprintf("Documents[%d]", n)
		c.check(slices.Contains([]Type{Factura, Boleta, CreditNote, DebitNote, "12"}, d.Type), field+".Type", "tipo %q no admitido", d.Type)
		c.check(relatedPattern.MatchString(d.Number), field+".Number", "se escribe como F001-25")
		c.check(d.IssueDate.Valid() && !d.IssueDate.After(w.IssueDate), field+".IssueDate", "no es una fecha o es posterior al comprobante")
		c.check(d.Currency.valid(), field+".Currency", "debe ser PEN, USD, EUR o GBP")
		c.check(d.Total.IsPositive() && d.Total.Equal(d.Total.Round(2)), field+".Total", "debe ser mayor que cero, con hasta 2 decimales")
		if d.Type == CreditNote {
			c.check(d.Payment.IsZero(), field+".Payment", "una nota de crédito no lleva pago")
			continue
		}
		paid++
		c.check(d.Payment.IsPositive() && d.Payment.Equal(d.Payment.Round(2)), field+".Payment", "debe ser mayor que cero, con hasta 2 decimales")
		c.check(d.PaymentDate.Valid() && !d.PaymentDate.After(w.IssueDate), field+".PaymentDate", "no es una fecha o es posterior al comprobante")
		c.check(d.PaymentNumber >= 0, field+".PaymentNumber", "no puede ser negativo")
		c.check(d.Currency == PEN || d.ExchangeRate.IsPositive(), field+".ExchangeRate", "es obligatorio si el comprobante no es en soles")
	}
	c.check(len(w.Documents) == 0 || paid > 0, "Documents", "hace falta al menos un pago")
	if len(c.errs) > 0 {
		return Totals{}, c.result()
	}

	t := Totals{Withheld: make([]WithheldTotals, len(w.Documents))}
	withheld := decimal.Zero
	for n, d := range w.Documents {
		if d.Type == CreditNote {
			continue
		}
		soles := toSoles(d.Payment, d.Currency, d.ExchangeRate).Round(2)
		amount := soles.Mul(w.Rate()).Div(hundred).Round(2)
		net := soles.Sub(amount)
		if w.Type == PerceptionVoucher {
			net = soles.Add(amount)
		}
		t.Withheld[n] = WithheldTotals{amount, net}
		withheld, t.Total = withheld.Add(amount), t.Total.Add(net)
		c.check(amount.IsPositive(), fmt.Sprintf("Documents[%d].Payment", n), "el importe calculado es cero")
	}
	if w.Type == PerceptionVoucher {
		t.Perception = withheld
	} else {
		t.Retention = withheld
	}
	t.Words = inWords(t.Total, PEN)
	return t, c.result()
}

const maxWithheld = 500

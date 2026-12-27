package cpe

import "github.com/shopspring/decimal"

var (
	hundred        = decimal.NewFromInt(100)
	defaultIGVRate = decimal.NewFromInt(18)
)

// Totals son los importes de un comprobante, redondeados a 2 decimales.
type Totals struct {
	Lines      []LineTotals
	IGVRate    decimal.Decimal
	Taxed      decimal.Decimal // valor de venta gravado
	Exempt     decimal.Decimal
	Unaffected decimal.Decimal
	Free       decimal.Decimal // valor referencial de lo gratuito; no se cobra
	FreeIGV    decimal.Decimal // IGV de lo gratuito; no se cobra
	IGV        decimal.Decimal
	Discount   decimal.Decimal // descuentos de línea, sin IGV
	Total      decimal.Decimal
	// Detraction es el importe de la detracción, en soles enteros.
	Detraction decimal.Decimal
	// Words es el total en letras.
	Words string
}

// Value es el valor de venta: lo que se cobra, sin IGV.
func (t Totals) Value() decimal.Decimal { return t.Taxed.Add(t.Exempt).Add(t.Unaffected) }

// LineTotals son los importes de una línea.
type LineTotals struct {
	UnitValue decimal.Decimal // sin IGV, hasta 10 decimales
	// UnitPrice incluye el IGV y el descuento. En una línea gratuita es el valor
	// referencial.
	UnitPrice decimal.Decimal
	Gross     decimal.Decimal // antes del descuento, sin IGV
	Discount  decimal.Decimal // sin IGV
	Value     decimal.Decimal // valor de venta, o valor referencial si es gratuita
	IGV       decimal.Decimal
}

func calculate(lines []Line, rate decimal.Decimal, currency Currency) Totals {
	if rate.IsZero() {
		rate = defaultIGVRate
	}
	t := Totals{IGVRate: rate, Lines: make([]LineTotals, len(lines))}
	for i, line := range lines {
		l := calculateLine(line, rate)
		t.Lines[i] = l
		switch {
		case line.Affectation.Free():
			t.Free = t.Free.Add(l.Value)
			t.FreeIGV = t.FreeIGV.Add(l.IGV)
			continue
		case line.Affectation == Taxed:
			t.Taxed = t.Taxed.Add(l.Value)
		case line.Affectation == Exempt:
			t.Exempt = t.Exempt.Add(l.Value)
		default:
			t.Unaffected = t.Unaffected.Add(l.Value)
		}
		t.IGV = t.IGV.Add(l.IGV)
		t.Discount = t.Discount.Add(l.Discount)
	}
	t.Total = t.Value().Add(t.IGV)
	t.Words = inWords(t.Total, currency)
	return t
}

func calculateLine(line Line, rate decimal.Decimal) LineTotals {
	factor := decimal.NewFromInt(1)
	if line.Affectation.bearsIGV() {
		factor = factor.Add(rate.Div(hundred))
	}
	var l LineTotals
	if line.UnitPrice.IsPositive() {
		// Se parte de lo que paga el cliente: el IGV es la diferencia, para que
		// el total no se mueva por el redondeo.
		l.UnitValue = line.UnitPrice.DivRound(factor, 10)
		l.Gross = line.Quantity.Mul(l.UnitValue).Round(2)
		total := line.Quantity.Mul(line.UnitPrice).Sub(line.Discount).Round(2)
		l.Value = total.DivRound(factor, 2)
		l.IGV = total.Sub(l.Value)
		if line.Discount.IsZero() {
			l.Gross = l.Value
		}
		l.UnitPrice = line.UnitPrice.Round(10)
	} else {
		l.UnitValue = line.UnitValue.Round(10)
		l.Gross = line.Quantity.Mul(line.UnitValue).Round(2)
		l.Value = l.Gross.Sub(line.Discount.Round(2))
		l.IGV = l.Value.Mul(factor.Sub(decimal.NewFromInt(1))).Round(2)
		l.UnitPrice = line.UnitValue.Mul(factor).Round(10)
	}
	l.Discount = l.Gross.Sub(l.Value)
	switch {
	case line.Affectation.Free():
		l.UnitPrice = l.UnitValue
	case l.Discount.IsPositive() && line.Quantity.IsPositive():
		l.UnitPrice = l.Value.Add(l.IGV).DivRound(line.Quantity, 10)
	}
	return l
}

func detractionAmount(d *Detraction, total decimal.Decimal, currency Currency) decimal.Decimal {
	if currency != PEN {
		total = total.Mul(d.ExchangeRate)
	}
	return total.Mul(d.Percent).Div(hundred).Round(0)
}

package cpe

import "github.com/shopspring/decimal"

var (
	one            = decimal.NewFromInt(1)
	hundred        = decimal.NewFromInt(100)
	defaultIGVRate = decimal.NewFromInt(18)
	// IVAPRate es la tasa del impuesto a la venta de arroz pilado, en porcentaje.
	IVAPRate = decimal.NewFromInt(4)
)

// Totals son los importes de un comprobante, redondeados a 2 decimales. Los de
// una venta con anticipos ya los descuentan.
type Totals struct {
	Lines      []LineTotals
	IGVRate    decimal.Decimal
	Taxed      decimal.Decimal // valor de venta gravado
	Exempt     decimal.Decimal
	Unaffected decimal.Decimal
	Exported   decimal.Decimal
	IVAPBase   decimal.Decimal
	Free       decimal.Decimal // valor referencial de lo gratuito; no se cobra
	FreeIGV    decimal.Decimal // IGV o IVAP de lo gratuito; no se cobra
	IGV        decimal.Decimal
	IVAP       decimal.Decimal
	ISCBase    decimal.Decimal
	ISC        decimal.Decimal
	ICBPER     decimal.Decimal
	Discount   decimal.Decimal // descuentos de línea y global, sin IGV
	// PrepaidValue es Prepaid sin IGV. Prepaid es lo que se descuenta por
	// anticipos.
	PrepaidValue, Prepaid decimal.Decimal
	// Total es lo que se cobra.
	Total decimal.Decimal
	// Detraction es el importe de la detracción, en soles enteros.
	Detraction decimal.Decimal
	// Perception es lo que se cobra además de Total. PerceptionBase es Total. Los
	// dos en soles.
	PerceptionBase, Perception decimal.Decimal
	// Retention es lo que el cliente retiene de Total.
	Retention decimal.Decimal
	// Withheld es el neto de cada documento de una retención o percepción.
	Withheld []WithheldTotals
	// Words es el total en letras.
	Words string
}

// Value es el valor de venta: lo que se cobra, sin impuestos.
func (t Totals) Value() decimal.Decimal {
	return decimal.Sum(t.Taxed, t.Exempt, t.Unaffected, t.Exported, t.IVAPBase)
}

// Taxes son los impuestos que se cobran.
func (t Totals) Taxes() decimal.Decimal { return decimal.Sum(t.IGV, t.IVAP, t.ISC, t.ICBPER) }

// LineTotals son los importes de una línea.
type LineTotals struct {
	UnitValue decimal.Decimal // sin impuestos, hasta 10 decimales
	// UnitPrice incluye los impuestos y el descuento. En una línea gratuita es el
	// valor referencial.
	UnitPrice decimal.Decimal
	Gross     decimal.Decimal // antes del descuento, sin impuestos
	Discount  decimal.Decimal // sin impuestos
	Value     decimal.Decimal // valor de venta, o valor referencial si es gratuita
	ISCBase   decimal.Decimal
	ISC       decimal.Decimal
	IGV       decimal.Decimal // o IVAP
	ICBPER    decimal.Decimal
}

// adjustments es lo que se aplica al comprobante completo.
type adjustments struct {
	discount, finalDiscount, charge decimal.Decimal
	prepayments                     []Prepayment
}

func calculate(lines []Line, rate decimal.Decimal, currency Currency, adjust adjustments) Totals {
	if rate.IsZero() {
		rate = defaultIGVRate
	}
	t := Totals{IGVRate: rate, Lines: make([]LineTotals, len(lines))}
	for i, line := range lines {
		l := calculateLine(line, rate)
		t.Lines[i] = l
		t.ICBPER = t.ICBPER.Add(l.ICBPER)
		if line.IsFree() {
			t.Free = t.Free.Add(l.Value)
			t.FreeIGV = t.FreeIGV.Add(l.IGV)
			continue
		}
		t.Discount = t.Discount.Add(l.Discount)
		t.ISC, t.ISCBase = t.ISC.Add(l.ISC), t.ISCBase.Add(l.ISCBase)
		switch line.Affectation {
		case Taxed:
			t.Taxed, t.IGV = t.Taxed.Add(l.Value), t.IGV.Add(l.IGV)
		case IVAP:
			t.IVAPBase, t.IVAP = t.IVAPBase.Add(l.Value), t.IVAP.Add(l.IGV)
		case Export:
			t.Exported = t.Exported.Add(l.Value)
		case Exempt:
			t.Exempt = t.Exempt.Add(l.Value)
		default:
			t.Unaffected = t.Unaffected.Add(l.Value)
		}
	}
	igv := rate.Div(hundred)
	t.Taxed = t.Taxed.Sub(adjust.discount)
	t.IGV = t.IGV.Sub(adjust.discount.Mul(igv).Round(2))
	t.Discount = t.Discount.Add(adjust.discount)
	for _, prepayment := range adjust.prepayments {
		value := prepayment.Value(rate)
		t.Prepaid, t.PrepaidValue = t.Prepaid.Add(prepayment.Amount), t.PrepaidValue.Add(value)
		switch prepayment.Affectation {
		case Taxed:
			t.Taxed, t.IGV = t.Taxed.Sub(value), t.IGV.Sub(prepayment.Amount.Sub(value))
		case Exempt:
			t.Exempt = t.Exempt.Sub(value)
		default:
			t.Unaffected = t.Unaffected.Sub(value)
		}
	}
	t.Total = t.Value().Add(t.Taxes()).Sub(adjust.finalDiscount).Add(adjust.charge)
	t.Words = inWords(t.Total, currency)
	return t
}

// Value es el anticipo sin IGV. rate es la tasa del IGV.
func (p Prepayment) Value(rate decimal.Decimal) decimal.Decimal {
	if p.Affectation != Taxed {
		return p.Amount
	}
	return p.Amount.DivRound(one.Add(rate.Div(hundred)), 2)
}

// IsFree dice si la línea se entrega gratis: informa un valor, pero no se cobra.
func (l Line) IsFree() bool { return l.Free || l.Affectation.Free() }

// TaxRate es la tasa del IGV o del IVAP de la línea, en porcentaje. rate es la
// del IGV del comprobante.
func (l Line) TaxRate(rate decimal.Decimal) decimal.Decimal {
	switch {
	case l.Affectation == IVAP:
		return IVAPRate
	case l.Affectation.bearsIGV():
		return rate
	}
	return decimal.Zero
}

func calculateLine(line Line, rate decimal.Decimal) LineTotals {
	factor := one.Add(line.TaxRate(rate).Div(hundred))
	var l LineTotals
	if line.UnitPrice.IsPositive() {
		// Se parte de lo que paga el cliente: el IGV es la diferencia, para que
		// el total no se mueva por el redondeo.
		l.UnitValue = line.ISC.exclude(line.UnitPrice.Div(factor), one).Round(10)
		l.Gross = line.Quantity.Mul(l.UnitValue).Round(2)
		total := line.Quantity.Mul(line.UnitPrice).Sub(line.Discount).Round(2)
		withISC := total.DivRound(factor, 2)
		l.Value = line.ISC.exclude(total.Div(factor), line.Quantity).Round(2)
		l.ISC = withISC.Sub(l.Value)
		l.IGV = total.Sub(withISC)
		if line.Discount.IsZero() {
			l.Gross = l.Value
		}
		l.UnitPrice = line.UnitPrice.Round(10)
	} else {
		l.UnitValue = line.UnitValue.Round(10)
		l.Gross = line.Quantity.Mul(line.UnitValue).Round(2)
		l.Value = l.Gross.Sub(line.Discount.Round(2))
		l.ISC = line.ISC.amount(l.Value, line.Quantity).Round(2)
		l.IGV = l.Value.Add(l.ISC).Mul(factor.Sub(one)).Round(2)
		l.UnitPrice = line.UnitValue.Add(line.ISC.amount(line.UnitValue, one)).Mul(factor).Round(10)
	}
	if line.ISC != nil {
		l.ISCBase = l.Value
		if line.ISC.System == ISCByRetailPrice {
			l.ISCBase = line.ISC.RetailBase.Mul(line.Quantity).Round(2)
		}
	}
	l.ICBPER = line.BagTax.Mul(line.Quantity).Round(2)
	l.Discount = l.Gross.Sub(l.Value)
	switch {
	case line.IsFree():
		l.UnitPrice = l.UnitValue
	case (l.Discount.IsPositive() || l.ICBPER.IsPositive()) && line.Quantity.IsPositive():
		l.UnitPrice = decimal.Sum(l.Value, l.ISC, l.IGV, l.ICBPER).DivRound(line.Quantity, 10)
	}
	return l
}

// amount es el ISC de una cantidad cuyo valor de venta es value.
func (i *ISC) amount(value, quantity decimal.Decimal) decimal.Decimal {
	switch {
	case i == nil:
		return decimal.Zero
	case i.System == ISCFixed:
		return i.Amount.Mul(quantity)
	case i.System == ISCByRetailPrice:
		return i.RetailBase.Mul(quantity).Mul(i.Rate).Div(hundred)
	}
	return value.Mul(i.Rate).Div(hundred)
}

// exclude quita el ISC de un importe que lo incluye.
func (i *ISC) exclude(total, quantity decimal.Decimal) decimal.Decimal {
	if i != nil && i.System == ISCByValue {
		return total.Div(one.Add(i.Rate.Div(hundred)))
	}
	return total.Sub(i.amount(decimal.Zero, quantity))
}

func toSoles(total decimal.Decimal, currency Currency, rate decimal.Decimal) decimal.Decimal {
	if currency == PEN {
		return total
	}
	return total.Mul(rate)
}

func (t *Totals) withhold(i *Invoice) {
	if d := i.Detraction; d != nil {
		t.Detraction = toSoles(t.Total, i.Currency, d.ExchangeRate).Mul(d.Percent).Div(hundred).Round(0)
	}
	if p := i.Perception; p != nil {
		t.PerceptionBase = toSoles(t.Total, i.Currency, p.ExchangeRate).Round(2)
		t.Perception = t.PerceptionBase.Mul(p.Regime.Rate()).Div(hundred).Round(2)
	}
	t.Retention = t.Total.Mul(i.RetentionRate).Div(hundred).Round(2)
}

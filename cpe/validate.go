package cpe

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// Errors son todos los problemas de un documento.
type Errors []FieldError

// FieldError es un problema de un campo.
type FieldError struct {
	Field   string // por ejemplo, «Lines[0].Quantity»
	Message string
}

func (e FieldError) Error() string { return e.Field + ": " + e.Message }

func (e Errors) Error() string {
	messages := make([]string, len(e))
	for i, problem := range e {
		messages[i] = problem.Error()
	}
	return "comprobante inválido: " + strings.Join(messages, "; ")
}

var (
	seriesPattern   = regexp.MustCompile(`^[A-Z0-9]{4}$`)
	ubigeoPattern   = regexp.MustCompile(`^\d{6}$`)
	unitPattern     = regexp.MustCompile(`^[A-Z0-9]{1,3}$`)
	dniPattern      = regexp.MustCompile(`^\d{8}$`)
	identityPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,15}$`)
	waybillPattern  = regexp.MustCompile(`^[A-Z0-9]{4}-\d{1,8}$`)
	threeDigits     = regexp.MustCompile(`^\d{3}$`)
	fourDigits      = regexp.MustCompile(`^\d{4}$`)
	sunatCode       = regexp.MustCompile(`^\d{8}$`)
	countryPattern  = regexp.MustCompile(`^[A-Z]{2}$`)
	contingency     = regexp.MustCompile(`^0\d{3}$`)
)

// anonymousLimit es el importe en soles desde el que una boleta debe
// identificar al cliente.
var anonymousLimit = decimal.NewFromInt(700)

// igvTolerance es cuánto puede apartarse el IGV, sumado línea por línea, del que
// sale del total gravado. SUNAT rechaza una diferencia mayor (código 3291).
var igvTolerance = decimal.NewFromInt(1)

const maxNumber = 99_999_999

type checker struct{ errs Errors }

func (c *checker) check(ok bool, field, format string, args ...any) bool {
	if !ok {
		c.errs = append(c.errs, FieldError{field, fmt.Sprintf(format, args...)})
	}
	return ok
}

// text revisa que un texto quepa y se pueda escribir en un XML.
func (c *checker) text(value, field string, required bool, limit int) {
	if strings.TrimSpace(value) == "" {
		c.check(!required, field, "es obligatorio")
		return
	}
	c.check(utf8.RuneCountInString(value) <= limit, field, "admite hasta %d caracteres", limit)
	c.check(validText(value), field, "tiene caracteres que no se pueden enviar")
}

func validText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r < 0x20 && r != '\t' && r != '\n' || r == 0xFFFE || r == 0xFFFF {
			return false
		}
	}
	return true
}

// name revisa una razón social: SUNAT rechaza las de menos de 3 caracteres
// (código 2022).
func (c *checker) name(value, field string) {
	c.text(value, field, true, 1500)
	if length := utf8.RuneCountInString(strings.TrimSpace(value)); length > 0 {
		c.check(length >= 3, field, "tiene al menos 3 caracteres")
	}
}

func (c *checker) result() error {
	if len(c.errs) == 0 {
		return nil
	}
	return c.errs
}

// Validate revisa los datos de la empresa emisora.
func (i Issuer) Validate() error {
	var c checker
	c.check(ValidRUC(i.RUC), "Issuer.RUC", "no es un RUC válido")
	c.name(i.Name, "Issuer.Name")
	c.text(i.TradeName, "Issuer.TradeName", false, 1500)
	c.text(i.Address, "Issuer.Address", true, 200)
	c.check(i.Ubigeo == "" || ubigeoPattern.MatchString(i.Ubigeo), "Issuer.Ubigeo", "son 6 dígitos")
	c.check(i.Establishment == "" || fourDigits.MatchString(i.Establishment), "Issuer.Establishment", "son 4 dígitos")
	return c.result()
}

// ValidRUC revisa los 11 dígitos de un RUC y su dígito verificador.
func ValidRUC(ruc string) bool {
	if len(ruc) != 11 {
		return false
	}
	weights := [...]int{5, 4, 3, 2, 7, 6, 5, 4, 3, 2}
	sum := 0
	for i := range len(ruc) {
		if ruc[i] < '0' || ruc[i] > '9' {
			return false
		}
		if i < len(weights) {
			sum += int(ruc[i]-'0') * weights[i]
		}
	}
	return (11-sum%11)%10 == int(ruc[10]-'0')
}

// Calculate valida la factura o boleta y calcula sus importes.
func (i *Invoice) Calculate() (Totals, error) {
	var c checker
	if c.check(i.Type == Factura || i.Type == Boleta, "Type", "debe ser Factura o Boleta") {
		c.series(i.Series, i.Type)
	}
	c.common(i.ID(), i.IssueDate, i.Currency, i.Customer, i.Lines, i.IGVRate, i.Notes)
	c.check(len(i.Lines) > 0, "Lines", "hace falta al menos una línea")
	c.adjust(i.Discount, i.FinalDiscount, i.Charge)
	c.operation(i)
	if !i.DueDate.IsZero() && c.check(i.DueDate.Valid(), "DueDate", "no es una fecha") {
		c.check(!i.IssueDate.After(i.DueDate), "DueDate", "es anterior a la emisión")
	}
	c.text(i.PurchaseOrder, "PurchaseOrder", false, 20)
	for n, waybill := range i.Waybills {
		field := fmt.Sprintf("Waybills[%d]", n)
		c.check(waybill.Type == SenderWaybill || waybill.Type == CarrierWaybill, field+".Type", "debe ser una guía de remisión")
		c.check(waybillPattern.MatchString(waybill.Number), field+".Number", "se escribe como T001-25")
	}
	c.detraction(i)
	c.prepayments(i)
	c.withholdings(i)
	if len(c.errs) > 0 {
		return Totals{}, c.result()
	}

	totals := calculate(i.Lines, i.IGVRate, i.Currency, adjustments{i.Discount, i.FinalDiscount, i.Charge, i.Prepayments})
	totals.withhold(i)
	c.check(i.Detraction == nil || totals.Detraction.IsPositive(), "Detraction", "el importe calculado es cero")
	c.check(i.Perception == nil || totals.Perception.IsPositive(), "Perception", "el importe calculado es cero")
	c.amounts(totals, i.ExpectedTotal)
	if i.Type == Boleta && i.Currency == PEN && totals.Total.GreaterThan(anonymousLimit) {
		identified := i.Customer.Identity != WithoutDocument && strings.Trim(i.Customer.Number, "-0") != ""
		c.check(identified, "Customer", "una boleta de más de S/ %s identifica al cliente", anonymousLimit)
	}
	if len(i.Installments) > 0 {
		c.check(i.Type == Factura, "Installments", "solo se admiten en facturas")
		sum := c.installments(i.Installments, i.IssueDate)
		c.check(!sum.GreaterThan(totals.Total), "Installments", "suman %s y el total es %s", sum.StringFixed(2), totals.Total.StringFixed(2))
	}
	return totals, c.result()
}

// Calculate valida la nota y calcula sus importes.
func (n *Note) Calculate() (Totals, error) {
	var c checker
	reasons := creditReasons
	if n.Type == DebitNote {
		reasons = debitReasons
	}
	c.check(n.Type == CreditNote || n.Type == DebitNote, "Type", "debe ser CreditNote o DebitNote")
	c.common(n.ID(), n.IssueDate, n.Currency, n.Customer, n.Lines, n.IGVRate, n.Notes)
	if c.check(n.Affected.Type == Factura || n.Affected.Type == Boleta, "Affected.Type", "debe ser Factura o Boleta") {
		c.series(n.Series, n.Affected.Type)
	}
	c.adjust(decimal.Zero, decimal.Zero, n.Charge)
	c.noteLines(n)
	c.check(seriesPattern.MatchString(n.Affected.Series), "Affected.Series", "son 4 letras mayúsculas o dígitos")
	c.check(n.Affected.Number > 0 && n.Affected.Number <= maxNumber, "Affected.Number", "va de 1 a %d", maxNumber)
	c.check(slices.Contains(reasons, n.ReasonCode), "ReasonCode", "motivo %q no admitido", n.ReasonCode)
	c.text(n.Reason, "Reason", true, 500)
	if len(c.errs) > 0 {
		return Totals{}, c.result()
	}
	totals := calculate(n.Lines, n.IGVRate, n.Currency, adjustments{charge: n.Charge})
	c.amounts(totals, n.ExpectedTotal)
	return totals, c.result()
}

func (c *checker) common(id ID, issued Date, currency Currency, customer Customer, lines []Line, rate decimal.Decimal, notes []string) {
	c.check(seriesPattern.MatchString(id.Series), "Series", "son 4 letras mayúsculas o dígitos")
	c.check(id.Number > 0 && id.Number <= maxNumber, "Number", "va de 1 a %d", maxNumber)
	c.check(issued.Valid(), "IssueDate", "no es una fecha")
	c.check(currency.valid(), "Currency", "debe ser PEN, USD, EUR o GBP")
	c.check(!rate.IsNegative() && rate.LessThan(hundred), "IGVRate", "va de 0 a 100")

	if c.check(slices.Contains(identities, customer.Identity), "Customer.Identity", "tipo %q desconocido", customer.Identity) {
		switch customer.Identity {
		case RUC:
			c.check(ValidRUC(customer.Number), "Customer.Number", "no es un RUC válido")
		case DNI:
			c.check(dniPattern.MatchString(customer.Number), "Customer.Number", "un DNI tiene 8 dígitos")
		default:
			c.check(identityPattern.MatchString(customer.Number), "Customer.Number", "de 1 a 15 letras, dígitos o guiones")
		}
	}
	c.name(customer.Name, "Customer.Name")
	c.text(customer.Address, "Customer.Address", false, 200)
	c.country(customer.Country, "Customer.Country")
	for i, note := range notes {
		c.text(note, fmt.Sprintf("Notes[%d]", i), true, 200)
	}
	rice := 0
	for i, line := range lines {
		c.line(line, fmt.Sprintf("Lines[%d]", i))
		if line.Affectation == IVAP {
			rice++
		}
	}
	c.check(rice == 0 || rice == len(lines), "Lines", "las líneas con IVAP van en un comprobante aparte")
}

// series revisa la serie de un comprobante de ese tipo, o de una nota que lo
// modifica.
func (c *checker) series(series string, kind Type) {
	prefix := map[Type]string{Factura: "F", Boleta: "B"}[kind]
	c.check(strings.HasPrefix(series, prefix) || contingency.MatchString(series), "Series", "empieza con %s, o es de contingencia, como 0001", prefix)
}

func (c *checker) country(country, field string) {
	c.check(country == "" || countryPattern.MatchString(country), field, "son dos letras mayúsculas, como US")
}

func (c *checker) adjust(discount, finalDiscount, charge decimal.Decimal) {
	for _, amount := range []struct {
		field string
		value decimal.Decimal
	}{{"Discount", discount}, {"FinalDiscount", finalDiscount}, {"Charge", charge}} {
		c.check(!amount.value.IsNegative() && amount.value.Equal(amount.value.Round(2)), amount.field, "no es negativo y admite hasta 2 decimales")
	}
}

func (c *checker) operation(i *Invoice) {
	c.check(i.Operation.valid(), "Operation", "operación %q no admitida", i.Operation)
	c.check(i.Operation == "" || i.Detraction == nil && i.Perception == nil, "Operation", "no va con detracción ni percepción")
	for n, line := range i.Lines {
		c.check((line.Affectation == Export) == i.Operation.export(), fmt.Sprintf("Lines[%d].Affectation", n), "Export va en todas las líneas de una exportación, y solo ahí")
	}
	if i.Type == Factura && i.Operation == "" {
		c.check(i.Customer.Identity == RUC, "Customer.Identity", "una factura se emite a un RUC, salvo a un no domiciliado")
	}
	c.country(i.UseCountry, "UseCountry")
	if i.Operation == ExportServices || i.Operation == ExportServicesPartial {
		c.check(i.UseCountry != "", "UseCountry", "es obligatorio en la exportación de servicios")
	} else {
		c.check(i.UseCountry == "", "UseCountry", "solo va en la exportación de servicios")
	}
}

func (c *checker) prepayments(i *Invoice) {
	c.check(len(i.Prepayments) <= 99, "Prepayments", "admite hasta 99")
	for n, prepayment := range i.Prepayments {
		field := fmt.Sprintf("Prepayments[%d]", n)
		id := prepayment.Document
		c.check(id.Type == Factura || id.Type == Boleta, field+".Document.Type", "debe ser Factura o Boleta")
		c.check(seriesPattern.MatchString(id.Series), field+".Document.Series", "son 4 letras mayúsculas o dígitos")
		c.check(id.Number > 0 && id.Number <= maxNumber, field+".Document.Number", "va de 1 a %d", maxNumber)
		c.check(!slices.ContainsFunc(i.Prepayments[:n], func(p Prepayment) bool { return p.Document == id }), field+".Document", "está repetido")
		c.check(prepayment.Amount.IsPositive() && prepayment.Amount.Equal(prepayment.Amount.Round(2)), field+".Amount", "debe ser mayor que cero, con hasta 2 decimales")
		c.check(slices.Contains([]Affectation{Taxed, Exempt, Unaffected}, prepayment.Affectation), field+".Affectation", "debe ser Taxed, Exempt o Unaffected")
	}
}

func (c *checker) withholdings(i *Invoice) {
	if p := i.Perception; p != nil {
		c.check(p.Regime.Rate().IsPositive(), "Perception.Regime", "régimen %q desconocido", p.Regime)
		c.check(i.Detraction == nil, "Perception", "no va con detracción")
		c.check(len(i.Installments) == 0, "Perception", "solo va en una venta al contado: en una al crédito se emite un comprobante de percepción")
		c.check(i.Currency == PEN || p.ExchangeRate.IsPositive(), "Perception.ExchangeRate", "es obligatorio si la venta no es en soles")
	}
	if !i.RetentionRate.IsZero() {
		c.check(i.Type == Factura, "RetentionRate", "solo se admite en facturas")
		c.check(retentionRates[i.RetentionRate.String()], "RetentionRate", "es 3 o 6")
		c.check(i.Detraction == nil && i.Perception == nil, "RetentionRate", "no va con detracción ni percepción")
	}
}

var retentionRates = map[string]bool{"3": true, "6": true}

func (c *checker) noteLines(n *Note) {
	if n.ReasonCode == NewTerms {
		c.check(len(n.Lines) == 0 && n.Charge.IsZero(), "Lines", "el motivo %s no lleva importes", NewTerms)
		c.check(n.Affected.Type == Factura, "Affected.Type", "el motivo %s es solo de facturas", NewTerms)
		if c.check(len(n.Installments) > 0, "Installments", "el motivo %s lleva las cuotas corregidas", NewTerms) {
			c.installments(n.Installments, Date{})
		}
		return
	}
	c.check(len(n.Lines) > 0, "Lines", "hace falta al menos una línea")
	c.check(len(n.Installments) == 0, "Installments", "solo van con el motivo %s", NewTerms)
	for i, line := range n.Lines {
		c.check(line.Affectation != IVAP || n.ReasonCode == ivapReason, fmt.Sprintf("Lines[%d].Affectation", i), "una nota con IVAP usa el motivo %s", ivapReason)
	}
}

func (c *checker) line(line Line, field string) {
	c.text(line.Description, field+".Description", true, 500)
	c.text(line.Code, field+".Code", false, 30)
	c.check(line.SUNATCode == "" || sunatCode.MatchString(line.SUNATCode), field+".SUNATCode", "son 8 dígitos")
	c.check(line.Unit == "" || unitPattern.MatchString(line.Unit), field+".Unit", "es un código de unidad, como NIU o ZZ")
	c.check(line.Quantity.IsPositive(), field+".Quantity", "debe ser mayor que cero")
	c.check(line.Quantity.Equal(line.Quantity.Round(10)), field+".Quantity", "admite hasta 10 decimales")
	c.check(line.Affectation.valid(), field+".Affectation", "afectación %q no admitida", line.Affectation)
	priced, valued := line.UnitPrice.IsPositive(), line.UnitValue.IsPositive()
	c.check(!line.UnitPrice.IsNegative() && !line.UnitValue.IsNegative() && priced != valued,
		field, "se indica UnitPrice o UnitValue, uno de los dos y mayor que cero")
	c.check(!line.Discount.IsNegative(), field+".Discount", "no puede ser negativo")
	c.check(!line.Free || line.Affectation == Export || line.Affectation == IVAP, field+".Free", "solo va con Export o IVAP")
	c.check(!line.BagTax.IsNegative(), field+".BagTax", "no puede ser negativo")
	c.text(line.Plate, field+".Plate", false, 8)
	if line.ISC != nil {
		c.check(line.Affectation == Taxed, field+".ISC", "solo va en una línea Taxed")
		c.isc(*line.ISC, field+".ISC")
	}
	if line.IsFree() {
		c.check(!priced, field+".UnitPrice", "una línea gratuita usa UnitValue")
		c.check(line.Discount.IsZero(), field+".Discount", "una línea gratuita no lleva descuento")
	} else if gross := line.Quantity.Mul(line.UnitPrice.Add(line.UnitValue)); gross.IsPositive() {
		c.check(line.Discount.LessThan(gross), field+".Discount", "debe ser menor que el importe de la línea")
	}
	if line.Fishing != nil {
		c.fishing(*line.Fishing, field+".Fishing")
	}
	if line.Cargo != nil {
		c.cargo(*line.Cargo, field+".Cargo")
	}
}

func (c *checker) isc(isc ISC, field string) {
	switch isc.System {
	case ISCByValue:
		c.check(isc.Rate.IsPositive(), field+".Rate", "es obligatorio")
	case ISCFixed:
		c.check(isc.Amount.IsPositive(), field+".Amount", "es obligatorio")
	case ISCByRetailPrice:
		c.check(isc.Rate.IsPositive(), field+".Rate", "es obligatorio")
		c.check(isc.RetailBase.IsPositive(), field+".RetailBase", "es obligatorio")
	default:
		c.check(false, field+".System", "sistema %q desconocido", isc.System)
	}
}

func (c *checker) fishing(f Fishing, field string) {
	c.text(f.VesselPlate, field+".VesselPlate", true, 15)
	c.text(f.VesselName, field+".VesselName", true, 50)
	c.text(f.Species, field+".Species", true, 100)
	c.text(f.LandingPlace, field+".LandingPlace", true, 200)
	c.check(f.LandingDate.Valid(), field+".LandingDate", "no es una fecha")
	c.check(f.Tons.IsPositive(), field+".Tons", "es obligatorio")
}

func (c *checker) cargo(cargo Cargo, field string) {
	for _, place := range []struct {
		name string
		Place
	}{{"Origin", cargo.Origin}, {"Destination", cargo.Destination}} {
		c.check(ubigeoPattern.MatchString(place.Ubigeo), field+"."+place.name+".Ubigeo", "son 6 dígitos")
		c.text(place.Address, field+"."+place.name+".Address", true, 200)
	}
	c.text(cargo.Trip, field+".Trip", true, 500)
	c.check(cargo.ServiceValue.IsPositive(), field+".ServiceValue", "es obligatorio")
	c.check(cargo.EffectiveLoadValue.IsPositive(), field+".EffectiveLoadValue", "es obligatorio")
	c.check(cargo.NominalLoadValue.IsPositive(), field+".NominalLoadValue", "es obligatorio")
	if leg := cargo.Leg; leg != nil {
		field += ".Leg"
		c.check(ubigeoPattern.MatchString(leg.Origin), field+".Origin", "son 6 dígitos")
		c.check(ubigeoPattern.MatchString(leg.Destination), field+".Destination", "son 6 dígitos")
		c.text(leg.Description, field+".Description", true, 100)
		c.text(leg.Configuration, field+".Configuration", true, 15)
		for _, amount := range []struct {
			name  string
			value decimal.Decimal
		}{
			{"EffectiveLoadValue", leg.EffectiveLoadValue}, {"NominalLoadValue", leg.NominalLoadValue}, {"NominalLoad", leg.NominalLoad},
			{"EffectiveLoad", leg.EffectiveLoad}, {"ValuePerTon", leg.ValuePerTon},
		} {
			c.check(amount.value.IsPositive(), field+"."+amount.name, "es obligatorio")
		}
	}
}

func (c *checker) detraction(i *Invoice) {
	code := ""
	if i.Detraction != nil {
		code = i.Detraction.Code
	}
	for n, line := range i.Lines {
		field := fmt.Sprintf("Lines[%d]", n)
		c.check((line.Cargo != nil) == (code == CargoDetraction), field+".Cargo", "va en todas las líneas con la detracción %s, y solo ahí", CargoDetraction)
		c.check((line.Fishing != nil) == (code == FishingDetraction), field+".Fishing", "va en todas las líneas con la detracción %s, y solo ahí", FishingDetraction)
	}
	d := i.Detraction
	if d == nil {
		return
	}
	c.check(i.Type == Factura, "Detraction", "solo se admite en facturas")
	c.check(threeDigits.MatchString(d.Code), "Detraction.Code", "son 3 dígitos")
	c.check(d.Percent.IsPositive() && d.Percent.LessThan(hundred), "Detraction.Percent", "va entre 0 y 100")
	c.text(d.Account, "Detraction.Account", true, 100)
	c.check(d.Means == "" || threeDigits.MatchString(d.Means), "Detraction.Means", "son 3 dígitos")
	if i.Currency != PEN {
		c.check(d.ExchangeRate.IsPositive(), "Detraction.ExchangeRate", "es obligatorio si la factura no es en soles")
	}
}

// installments revisa las cuotas y devuelve su suma. issued es la emisión.
func (c *checker) installments(installments []Installment, issued Date) decimal.Decimal {
	sum := decimal.Zero
	previous := issued
	for n, installment := range installments {
		field := fmt.Sprintf("Installments[%d]", n)
		c.check(installment.Amount.IsPositive() && installment.Amount.Equal(installment.Amount.Round(2)),
			field+".Amount", "debe ser mayor que cero, con hasta 2 decimales")
		if c.check(installment.Due.Valid(), field+".Due", "no es una fecha") {
			c.check(installment.Due.After(previous), field+".Due", "debe ser posterior a la emisión y a la cuota anterior")
			previous = installment.Due
		}
		sum = sum.Add(installment.Amount)
	}
	return sum
}

func (c *checker) amounts(totals Totals, expected decimal.Decimal) {
	if !expected.IsZero() {
		c.check(expected.Equal(totals.Total), "ExpectedTotal", "se esperaba %s y el total calculado es %s",
			expected.StringFixed(2), totals.Total.StringFixed(2))
	}
	for i, line := range totals.Lines {
		c.check(line.Value.IsPositive(), fmt.Sprintf("Lines[%d]", i), "el importe redondeado es cero")
	}
	for _, group := range []struct {
		name  string
		value decimal.Decimal
	}{{"gravado", totals.Taxed}, {"exonerado", totals.Exempt}, {"inafecto", totals.Unaffected}, {"a pagar", totals.Total}} {
		c.check(!group.value.IsNegative(), "Lines", "el descuento global o los anticipos superan el importe %s", group.name)
	}
	drift := totals.IGV.Sub(totals.Taxed.Add(totals.ISC).Mul(totals.IGVRate).Div(hundred)).Abs()
	c.check(!drift.GreaterThan(igvTolerance), "Lines",
		"el redondeo de cada línea aparta el IGV en %s y SUNAT admite hasta %s: agrupa líneas o divide el comprobante",
		drift.StringFixed(2), igvTolerance)
	c.check(totals.Total.LessThan(decimal.New(1, 12)), "Lines", "el total no cabe en 12 dígitos")
}

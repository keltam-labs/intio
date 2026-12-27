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
		prefix := map[Type]string{Factura: "F", Boleta: "B"}[i.Type]
		c.check(strings.HasPrefix(i.Series, prefix), "Series", "empieza con %s", prefix)
	}
	c.common(i.ID(), i.IssueDate, i.Currency, i.Customer, i.Lines, i.IGVRate, i.Notes)
	if !i.DueDate.IsZero() && c.check(i.DueDate.Valid(), "DueDate", "no es una fecha") {
		c.check(!i.IssueDate.After(i.DueDate), "DueDate", "es anterior a la emisión")
	}
	if i.Type == Factura {
		c.check(i.Customer.Identity == RUC, "Customer.Identity", "una factura se emite a un RUC")
	}
	c.text(i.PurchaseOrder, "PurchaseOrder", false, 20)
	for n, waybill := range i.Waybills {
		field := fmt.Sprintf("Waybills[%d]", n)
		c.check(waybill.Type == SenderWaybill || waybill.Type == CarrierWaybill, field+".Type", "debe ser una guía de remisión")
		c.check(waybillPattern.MatchString(waybill.Number), field+".Number", "se escribe como T001-25")
	}
	c.detraction(i)
	if len(c.errs) > 0 {
		return Totals{}, c.result()
	}

	totals := calculate(i.Lines, i.IGVRate, i.Currency)
	if i.Detraction != nil {
		totals.Detraction = detractionAmount(i.Detraction, totals.Total, i.Currency)
		c.check(totals.Detraction.IsPositive(), "Detraction", "el importe calculado es cero")
	}
	c.amounts(totals, i.ExpectedTotal)
	if i.Type == Boleta && i.Currency == PEN && totals.Total.GreaterThan(anonymousLimit) {
		identified := i.Customer.Identity != WithoutDocument && strings.Trim(i.Customer.Number, "-0") != ""
		c.check(identified, "Customer", "una boleta de más de S/ %s identifica al cliente", anonymousLimit)
	}
	c.installments(i, totals)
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
		prefix := map[Type]string{Factura: "F", Boleta: "B"}[n.Affected.Type]
		c.check(strings.HasPrefix(n.Series, prefix), "Series", "empieza con %s, como el comprobante que modifica", prefix)
	}
	c.check(seriesPattern.MatchString(n.Affected.Series), "Affected.Series", "son 4 letras mayúsculas o dígitos")
	c.check(n.Affected.Number > 0 && n.Affected.Number <= maxNumber, "Affected.Number", "va de 1 a %d", maxNumber)
	c.check(slices.Contains(reasons, n.ReasonCode), "ReasonCode", "motivo %q no admitido", n.ReasonCode)
	c.text(n.Reason, "Reason", true, 500)
	if len(c.errs) > 0 {
		return Totals{}, c.result()
	}
	totals := calculate(n.Lines, n.IGVRate, n.Currency)
	c.amounts(totals, n.ExpectedTotal)
	return totals, c.result()
}

func (c *checker) common(id ID, issued Date, currency Currency, customer Customer, lines []Line, rate decimal.Decimal, notes []string) {
	c.check(seriesPattern.MatchString(id.Series), "Series", "son 4 letras mayúsculas o dígitos")
	c.check(id.Number > 0 && id.Number <= maxNumber, "Number", "va de 1 a %d", maxNumber)
	c.check(issued.Valid(), "IssueDate", "no es una fecha")
	c.check(currency == PEN || currency == USD, "Currency", "debe ser PEN o USD")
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
	for i, note := range notes {
		c.text(note, fmt.Sprintf("Notes[%d]", i), true, 200)
	}
	c.check(len(lines) > 0, "Lines", "hace falta al menos una línea")
	for i, line := range lines {
		c.line(line, fmt.Sprintf("Lines[%d]", i))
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
	if line.Affectation.Free() {
		c.check(!priced, field+".UnitPrice", "una línea gratuita usa UnitValue")
		c.check(line.Discount.IsZero(), field+".Discount", "una línea gratuita no lleva descuento")
	} else if gross := line.Quantity.Mul(line.UnitPrice.Add(line.UnitValue)); gross.IsPositive() {
		c.check(line.Discount.LessThan(gross), field+".Discount", "debe ser menor que el importe de la línea")
	}
	if line.Cargo != nil {
		c.cargo(*line.Cargo, field+".Cargo")
	}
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
}

func (c *checker) detraction(i *Invoice) {
	cargoLines := 0
	for _, line := range i.Lines {
		if line.Cargo != nil {
			cargoLines++
		}
	}
	d := i.Detraction
	if d == nil {
		c.check(cargoLines == 0, "Lines", "Cargo solo va con la detracción %s", CargoDetraction)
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
	if d.Code == CargoDetraction {
		c.check(cargoLines == len(i.Lines), "Lines", "la detracción %s necesita Cargo en cada línea", CargoDetraction)
	} else {
		c.check(cargoLines == 0, "Lines", "Cargo solo va con la detracción %s", CargoDetraction)
	}
}

func (c *checker) installments(i *Invoice, totals Totals) {
	if len(i.Installments) == 0 {
		return
	}
	c.check(i.Type == Factura, "Installments", "solo se admiten en facturas")
	sum := decimal.Zero
	previous := i.IssueDate
	for n, installment := range i.Installments {
		field := fmt.Sprintf("Installments[%d]", n)
		c.check(installment.Amount.IsPositive() && installment.Amount.Equal(installment.Amount.Round(2)),
			field+".Amount", "debe ser mayor que cero, con hasta 2 decimales")
		if c.check(installment.Due.Valid(), field+".Due", "no es una fecha") {
			c.check(installment.Due.After(previous), field+".Due", "debe ser posterior a la emisión y a la cuota anterior")
			previous = installment.Due
		}
		sum = sum.Add(installment.Amount)
	}
	c.check(!sum.GreaterThan(totals.Total), "Installments", "suman %s y el total es %s", sum.StringFixed(2), totals.Total.StringFixed(2))
}

func (c *checker) amounts(totals Totals, expected decimal.Decimal) {
	if !expected.IsZero() {
		c.check(expected.Equal(totals.Total), "ExpectedTotal", "se esperaba %s y el total calculado es %s",
			expected.StringFixed(2), totals.Total.StringFixed(2))
	}
	for i, line := range totals.Lines {
		c.check(line.Value.IsPositive(), fmt.Sprintf("Lines[%d]", i), "el importe redondeado es cero")
	}
	drift := totals.IGV.Sub(totals.Taxed.Mul(totals.IGVRate).Div(hundred)).Abs()
	c.check(!drift.GreaterThan(igvTolerance), "Lines",
		"el redondeo de cada línea aparta el IGV en %s y SUNAT admite hasta %s: agrupa líneas o divide el comprobante",
		drift.StringFixed(2), igvTolerance)
	c.check(totals.Total.LessThan(decimal.New(1, 12)), "Lines", "el total no cabe en 12 dígitos")
}

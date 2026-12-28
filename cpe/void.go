package cpe

import (
	"fmt"
	"slices"
	"strings"

	"github.com/shopspring/decimal"
)

const (
	// VoidedDocuments es la comunicación de baja: facturas y sus notas.
	VoidedDocuments Type = "RA"
	// DailySummary es el resumen diario, que aquí solo da de baja boletas y sus
	// notas.
	DailySummary Type = "RC"
	// Reversal es la reversión de comprobantes de retención o de percepción.
	Reversal Type = "RR"
)

// maxVoidItems es cuántos comprobantes admite Intio en una sola baja.
const maxVoidItems = 500

// Void da de baja comprobantes emitidos un mismo día. SUNAT la acepta o la
// rechaza completa.
type Void struct {
	// Type es VoidedDocuments, DailySummary o Reversal, según VoidTypeOf.
	Type Type
	// IssueDate es la fecha de la baja, y Number, su correlativo en ese día.
	IssueDate Date
	Number    int
	// ReferenceDate es la fecha de emisión de los comprobantes.
	ReferenceDate Date
	Items         []VoidItem
}

// VoidItem es un comprobante que se da de baja.
type VoidItem struct {
	Document ID
	Reason   string
	// Lo que sigue solo lo lleva el resumen diario.
	Customer Customer
	Currency Currency
	Affected ID // el comprobante que modifica, si Document es una nota
	Amounts  VoidAmounts
}

// VoidAmounts son los importes del comprobante que se da de baja, sin lo
// gratuito: el resumen diario no lo admite.
type VoidAmounts struct {
	Taxed, Exempt, Unaffected, Exported, IVAPBase decimal.Decimal
	IGVRate, IGV, IVAP, ISC, ICBPER               decimal.Decimal
	Charge, Total                                 decimal.Decimal
}

// VoidTypeOf dice con qué se da de baja un comprobante: las series de boleta
// empiezan con B. De una nota de contingencia no se sabe por su serie: supone que
// es de una factura.
func VoidTypeOf(id ID) Type {
	if id.Type.IsWithholding() {
		return Reversal
	}
	if strings.HasPrefix(id.Series, "B") || id.Type == Boleta {
		return DailySummary
	}
	return VoidedDocuments
}

// IsVoid dice si es de una baja y no de un comprobante.
func (id ID) IsVoid() bool { return slices.Contains(voidTypes, id.Type) }

var voidTypes = []Type{VoidedDocuments, DailySummary, Reversal}

// ID identifica la baja: su serie es la fecha, como «20270105».
func (v *Void) ID() ID {
	return ID{v.Type, strings.ReplaceAll(v.IssueDate.String(), "-", ""), v.Number}
}

// Calculate valida la baja. No tiene importes propios.
func (v *Void) Calculate() (Totals, error) {
	var c checker
	c.check(slices.Contains(voidTypes, v.Type), "Type", "debe ser VoidedDocuments, DailySummary o Reversal")
	c.check(v.Number > 0 && v.Number <= 99999, "Number", "va de 1 a 99999")
	if c.check(v.IssueDate.Valid(), "IssueDate", "no es una fecha") && c.check(v.ReferenceDate.Valid(), "ReferenceDate", "no es una fecha") {
		c.check(!v.ReferenceDate.After(v.IssueDate), "ReferenceDate", "es posterior a la baja")
	}
	c.check(len(v.Items) > 0 && len(v.Items) <= maxVoidItems, "Items", "va de 1 a %d comprobantes", maxVoidItems)
	seen := map[ID]bool{}
	for n, item := range v.Items {
		field := fmt.Sprintf("Items[%d]", n)
		id := item.Document
		c.check(slices.Contains([]Type{Factura, Boleta, CreditNote, DebitNote, RetentionVoucher, PerceptionVoucher}, id.Type), field+".Document.Type", "no se puede dar de baja")
		c.check(seriesPattern.MatchString(id.Series) && (VoidTypeOf(id) == v.Type || (id.Type == CreditNote || id.Type == DebitNote) && v.Type != Reversal && contingency.MatchString(id.Series)), field+".Document.Series", "no corresponde a este tipo de baja")
		c.check(id.Number > 0 && id.Number <= maxNumber, field+".Document.Number", "va de 1 a %d", maxNumber)
		c.check(!seen[id], field+".Document", "está repetido")
		seen[id] = true
		c.text(item.Reason, field+".Reason", true, 100)
		if v.Type == DailySummary {
			c.check(slices.Contains(identities, item.Customer.Identity), field+".Customer.Identity", "tipo %q desconocido", item.Customer.Identity)
			c.check(item.Customer.Number != "", field+".Customer.Number", "es obligatorio")
			c.check(item.Currency.valid(), field+".Currency", "debe ser PEN, USD, EUR o GBP")
			if id.Type != Boleta {
				c.check(item.Affected.Type == Boleta, field+".Affected", "una nota indica la boleta que modifica")
			}
		}
	}
	return Totals{}, c.result()
}

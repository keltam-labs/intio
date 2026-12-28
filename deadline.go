package intio

import (
	"time"

	"github.com/keltam-labs/intio/cpe"
)

// billDays son los días de calendario para enviar una factura y sus notas,
// contados desde el siguiente a la emisión (R.S. 097-2012/SUNAT, artículo 12.1).
const billDays = 3

// voidDays son los días de calendario para dar de baja un comprobante, contados
// desde el siguiente a su emisión (R.S. 097-2012/SUNAT, artículo 14).
const voidDays = 7

// deadlineOf es el primer instante en que ya no se puede enviar el documento, en
// hora de Lima, o cero si no se conoce su plazo.
func deadlineOf(document cpe.Document) time.Time {
	var issued cpe.Date
	switch d := document.(type) {
	case *cpe.Invoice:
		if d.Type != cpe.Factura || d.Contingency() {
			return time.Time{}
		}
		issued = d.IssueDate
	case *cpe.Note:
		if d.Affected.Type != cpe.Factura || d.Contingency() {
			return time.Time{}
		}
		issued = d.IssueDate
	case *cpe.Void:
		if d.Type == cpe.Reversal {
			return time.Time{}
		}
		return d.ReferenceDate.AddDays(voidDays + 1).Start()
	default:
		return time.Time{}
	}
	return issued.AddDays(billDays + 1).Start()
}

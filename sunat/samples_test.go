package sunat_test

import (
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/intiotest"
	"github.com/keltam-labs/intio/sunat"
)

const testRUC = "20000000001"

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

var testCompany = sync.OnceValues(func() (sunat.Company, error) {
	key, certificate, err := intiotest.NewCertificate(testRUC, "EMPRESA DE PRUEBA S.A.C.")
	return sunat.Company{
		Issuer: cpe.Issuer{
			RUC: testRUC, Name: "EMPRESA DE PRUEBA S.A.C.", TradeName: "Prueba & Cía. <demo>", Address: "AV. LOS ENSAYOS 123", Ubigeo: "150101",
		},
		Certificate: certificate, Key: key, SOLUser: "MODDATOS", SOLPassword: "MODDATOS",
		ClientID: "cliente-1", ClientSecret: "secreto-1",
	}, err
})

func company(t *testing.T) sunat.Company {
	t.Helper()
	c, err := testCompany()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type sample struct {
	name     string
	document cpe.Document
}

// samples cubre cada tipo de comprobante y cada variante del XML. base evita
// repetir números entre corridas.
func samples(base int) []sample {
	today := cpe.DateOf(time.Now())
	buyer := cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "CLIENTE \"Ñandú\" & HIJOS", Address: "JR. PRUEBA 456"}
	person := cpe.Customer{Identity: cpe.DNI, Number: "12345678", Name: "PERSONA DE PRUEBA"}
	product := cpe.Line{Code: "P-1", Description: "Aceite 1 L <caja>", Quantity: dec("10"), UnitPrice: dec("15"), Affectation: cpe.Taxed}
	bulk := cpe.Line{Description: "Azúcar a granel", Unit: "KGM", Quantity: dec("2.5"), UnitValue: dec("8.4745762712"), Affectation: cpe.Taxed}
	discounted := product
	discounted.Discount = dec("30")
	exempt := cpe.Line{Description: "Libro", Quantity: dec("1"), UnitPrice: dec("50"), Affectation: cpe.Exempt}
	unaffected := cpe.Line{Description: "Interés", Unit: "ZZ", Quantity: dec("1"), UnitPrice: dec("30"), Affectation: cpe.Unaffected}
	bonus := cpe.Line{Description: "Bonificación", Quantity: dec("2"), UnitValue: dec("10"), Affectation: cpe.FreeBonus}
	service := cpe.Line{Description: "Servicio de mantenimiento", Unit: "ZZ", Quantity: dec("1"), UnitPrice: dec("1180"), Affectation: cpe.Taxed}
	freight := service
	freight.Description = "Servicio de transporte de carga"
	freight.Cargo = &cpe.Cargo{
		Origin: cpe.Place{Ubigeo: "150101", Address: "AV. ORIGEN 1"}, Destination: cpe.Place{Ubigeo: "130101", Address: "AV. DESTINO 2"},
		Trip: "LIMA - TRUJILLO", ServiceValue: dec("900"), EffectiveLoadValue: dec("900"), NominalLoadValue: dec("900"),
	}
	number := base
	invoice := func(change func(*cpe.Invoice), lines ...cpe.Line) *cpe.Invoice {
		number++
		i := &cpe.Invoice{Type: cpe.Factura, Series: "F001", Number: number, IssueDate: today, Currency: cpe.PEN, Customer: buyer, Lines: lines}
		if change != nil {
			change(i)
		}
		return i
	}
	receipt := func(i *cpe.Invoice) { i.Type, i.Series, i.Customer = cpe.Boleta, "B001", person }
	note := func(kind cpe.Type, series, reason string, affected *cpe.Invoice, lines ...cpe.Line) *cpe.Note {
		number++
		return &cpe.Note{
			Type: kind, Series: series, Number: number, IssueDate: today, Currency: affected.Currency, Customer: affected.Customer,
			Lines: lines, Affected: affected.ID(), ReasonCode: reason, Reason: "Motivo de prueba",
		}
	}
	credit := func(amounts ...string) func(*cpe.Invoice) {
		return func(i *cpe.Invoice) {
			for n, amount := range amounts {
				i.Installments = append(i.Installments, cpe.Installment{Due: today.AddDays(30 * (n + 1)), Amount: dec(amount)})
			}
		}
	}
	simple, simpleReceipt := invoice(nil, product, bulk), invoice(receipt, product)
	return []sample{
		{"factura", simple},
		{"factura con descuento", invoice(nil, discounted)},
		{"factura mixta", invoice(nil, product, exempt, unaffected, bonus)},
		{"factura gratuita", invoice(nil, bonus)},
		{"factura con referencias", invoice(func(i *cpe.Invoice) {
			i.PurchaseOrder, i.Notes, i.DueDate = "OC-450012", []string{"Entregar en almacén"}, today
			i.Waybills = []cpe.Reference{{Type: cpe.SenderWaybill, Number: "T001-25"}, {Type: cpe.CarrierWaybill, Number: "V001-7"}}
		}, product)},
		{"factura al crédito", invoice(credit("100", "50"), product)},
		{"factura en dólares", invoice(func(i *cpe.Invoice) { i.Currency = cpe.USD }, product)},
		{"factura con detracción", invoice(func(i *cpe.Invoice) {
			credit("1038")(i)
			i.Detraction = &cpe.Detraction{Code: "020", Percent: dec("12"), Account: "00-000-123456"}
		}, service)},
		{"factura de transporte de carga", invoice(func(i *cpe.Invoice) {
			i.Detraction = &cpe.Detraction{Code: cpe.CargoDetraction, Percent: dec("4"), Account: "00-000-123456"}
		}, freight)},
		{"boleta", simpleReceipt},
		{"boleta mixta", invoice(receipt, product, exempt, bonus)},
		{"nota de crédito", note(cpe.CreditNote, "FC01", "01", simple, product, bulk)},
		{"nota de crédito de boleta", note(cpe.CreditNote, "BC01", "07", simpleReceipt, product)},
		{"nota de débito", note(cpe.DebitNote, "FD01", "02", simple, product)},
		{"nota de débito de boleta", note(cpe.DebitNote, "BD01", "02", simpleReceipt, product)},
	}
}

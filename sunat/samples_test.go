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

// withholdings cubre las retenciones y percepciones.
func withholdings(base int) []sample {
	today := cpe.DateOf(time.Now())
	party := cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "PROVEEDOR \"Ñandú\" & HIJOS", Address: "JR. PRUEBA 456"}
	build := func(kind cpe.Type, series, regime string, documents ...cpe.WithheldDocument) *cpe.Withholding {
		base++
		return &cpe.Withholding{Type: kind, Series: series, Number: base, IssueDate: today, Party: party, Regime: regime, Documents: documents}
	}
	paid := func(kind cpe.Type, number string, currency cpe.Currency, rate string) cpe.WithheldDocument {
		return cpe.WithheldDocument{
			Reference: cpe.Reference{Type: kind, Number: number}, IssueDate: today, Currency: currency, Total: dec("1180"),
			Payment: dec("1000"), PaymentDate: today, ExchangeRate: dec(rate),
		}
	}
	soles, dollars := paid(cpe.Factura, "F001-1", cpe.PEN, "0"), paid(cpe.Factura, "F001-2", cpe.USD, "3.751")
	credit := cpe.WithheldDocument{Reference: cpe.Reference{Type: cpe.CreditNote, Number: "FC01-3"}, IssueDate: today, Currency: cpe.PEN, Total: dec("100")}
	noted := build(cpe.RetentionVoucher, "R001", cpe.RetentionSix, soles)
	noted.Note = "Pago de <marzo>"
	return []sample{
		{"retención", build(cpe.RetentionVoucher, "R001", cpe.RetentionThree, soles)},
		{"retención con dólares y nota de crédito", build(cpe.RetentionVoucher, "R001", cpe.RetentionThree, soles, dollars, credit)},
		{"retención 6 % con observación", noted},
		{"comprobante de percepción", build(cpe.PerceptionVoucher, "P001", string(cpe.InternalSalePerception), soles)},
		{"comprobante de percepción de combustible", build(cpe.PerceptionVoucher, "P001", string(cpe.FuelPerception), soles, dollars)},
		{"comprobante de percepción especial", build(cpe.PerceptionVoucher, "P001", string(cpe.SpecialRatePerception), soles)},
	}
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
	foreigner := cpe.Customer{Identity: cpe.NoIdentity, Number: "99999999", Name: "FOREIGN BUYER INC.", Address: "1 MAIN ST", Country: "US"}
	export := func(operation cpe.Operation, country string) func(*cpe.Invoice) {
		return func(i *cpe.Invoice) {
			i.Operation, i.Customer, i.Currency, i.UseCountry = operation, foreigner, cpe.USD, country
		}
	}
	exported := cpe.Line{Description: "Café verde", Unit: "KGM", Quantity: dec("100"), UnitValue: dec("5.5"), Affectation: cpe.Export}
	exportedService := cpe.Line{Description: "Consultoría", Unit: "ZZ", Quantity: dec("1"), UnitValue: dec("500"), Affectation: cpe.Export}
	exportedFree := cpe.Line{Description: "Muestra", Quantity: dec("1"), UnitValue: dec("20"), Affectation: cpe.Export, Free: true}
	rice := cpe.Line{Description: "Arroz pilado", Unit: "KGM", Quantity: dec("100"), UnitPrice: dec("3.12"), Affectation: cpe.IVAP}
	riceFree := cpe.Line{Description: "Arroz pilado", Unit: "KGM", Quantity: dec("5"), UnitValue: dec("3"), Affectation: cpe.IVAP, Free: true}
	excise := func(isc cpe.ISC) cpe.Line {
		return cpe.Line{Description: "Licor", Quantity: dec("10"), UnitPrice: dec("50"), Affectation: cpe.Taxed, ISC: &isc}
	}
	bags := cpe.Line{Description: "Bolsa de plástico", Quantity: dec("3"), UnitPrice: dec("0.10"), BagTax: dec("0.50"), Affectation: cpe.Taxed}
	fish := cpe.Line{Description: "Anchoveta", Unit: "TNE", Quantity: dec("5"), UnitPrice: dec("1180"), Affectation: cpe.Taxed, Fishing: &cpe.Fishing{
		VesselPlate: "CO-12345-PM", VesselName: "DON PEPE", Species: "ANCHOVETA", LandingPlace: "CHIMBOTE", LandingDate: today, Tons: dec("5"),
	}}
	detailed := freight
	detailedCargo := *freight.Cargo
	detailedCargo.Leg = &cpe.CargoLeg{
		Origin: "150101", Destination: "130101", Description: "LIMA - TRUJILLO", EffectiveLoadValue: dec("900"), NominalLoadValue: dec("900"),
		Configuration: "T3S3", NominalLoad: dec("30"), EffectiveLoad: dec("28"), ValuePerTon: dec("32.14"), EmptyReturn: true,
	}
	detailed.Cargo = &detailedCargo
	detraction := func(code, percent string) func(*cpe.Invoice) {
		return func(i *cpe.Invoice) {
			i.Detraction = &cpe.Detraction{Code: code, Percent: dec(percent), Account: "00-000-123456"}
		}
	}
	perception := func(regime cpe.PerceptionRegime) func(*cpe.Invoice) {
		return func(i *cpe.Invoice) { i.Perception = &cpe.Perception{Regime: regime} }
	}
	prepaid := func(amount string, affectation cpe.Affectation) func(*cpe.Invoice) {
		return func(i *cpe.Invoice) {
			i.Prepayments = append(i.Prepayments, cpe.Prepayment{Document: cpe.ID{Type: i.Type, Series: i.Series, Number: len(i.Prepayments) + 1}, Amount: dec(amount), Affectation: affectation})
		}
	}
	plated := product
	plated.Plate = "ABC123"
	simple, simpleReceipt := invoice(nil, product, bulk), invoice(receipt, product)
	exportInvoice, riceInvoice := invoice(export(cpe.ExportGoods, ""), exported, exportedFree), invoice(nil, rice)
	newTerms := note(cpe.CreditNote, "FC01", cpe.NewTerms, simple)
	newTerms.Installments = []cpe.Installment{{Due: today.AddDays(45), Amount: dec("60")}}
	discountedNote := note(cpe.CreditNote, "FC01", "01", simple, discounted)
	adjusted := note(cpe.CreditNote, "FC01", "01", simple, service)
	adjusted.Charge = dec("10")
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
		{"exportación de bienes", exportInvoice},
		{"exportación de servicios", invoice(export(cpe.ExportServices, "US"), exportedService)},
		{"venta a no domiciliado", invoice(func(i *cpe.Invoice) { i.Operation, i.Customer = cpe.NonDomiciledSale, foreigner }, product)},
		{"venta a turista", invoice(func(i *cpe.Invoice) {
			i.Operation, i.Customer = cpe.TaxFreeSale, cpe.Customer{Identity: cpe.Passport, Number: "P1234567", Name: "TURISTA DE PRUEBA", Country: "US"}
		}, product)},
		{"descuento global", invoice(func(i *cpe.Invoice) { i.Discount = dec("100") }, service, exempt)},
		{"descuento final y cargo", invoice(func(i *cpe.Invoice) { i.FinalDiscount, i.Charge = dec("10"), dec("5.50") }, service)},
		{"anticipo parcial", invoice(func(i *cpe.Invoice) { prepaid("236", cpe.Taxed)(i); prepaid("118", cpe.Taxed)(i) }, service)},
		{"anticipo total", invoice(prepaid("1180", cpe.Taxed), service)},
		{"anticipo exonerado", invoice(prepaid("20", cpe.Exempt), exempt)},
		{"boleta con anticipo", invoice(func(i *cpe.Invoice) { receipt(i); prepaid("50", cpe.Taxed)(i) }, product)},
		{"percepción", invoice(perception(cpe.InternalSalePerception), service)},
		{"percepción de combustible", invoice(perception(cpe.FuelPerception), service)},
		{"percepción con tasa especial", invoice(perception(cpe.SpecialRatePerception), service)},
		{"retención", invoice(func(i *cpe.Invoice) { i.RetentionRate = dec("3") }, service)},
		{"retención 6 %", invoice(func(i *cpe.Invoice) { i.RetentionRate = dec("6"); credit("1109.20")(i) }, service)},
		{"ISC al valor", invoice(nil, excise(cpe.ISC{System: cpe.ISCByValue, Rate: dec("20")}), product)},
		{"ISC fijo", invoice(nil, excise(cpe.ISC{System: cpe.ISCFixed, Amount: dec("2.5")}))},
		{"ISC al precio de venta al público", invoice(nil, excise(cpe.ISC{System: cpe.ISCByRetailPrice, Rate: dec("27.8"), RetailBase: dec("40")}))},
		{"bolsas", invoice(receipt, product, bags)},
		{"IVAP", riceInvoice},
		{"IVAP gratuito", invoice(nil, riceFree)},
		{"detracción de pasajeros", invoice(detraction(cpe.PassengerDetraction, "10"), service)},
		{"detracción de recursos hidrobiológicos", invoice(detraction(cpe.FishingDetraction, "4"), fish)},
		{"transporte de carga con tramo", invoice(detraction(cpe.CargoDetraction, "4"), detailed)},
		{"factura en euros", invoice(func(i *cpe.Invoice) { i.Currency = cpe.EUR }, product)},
		{"factura en libras", invoice(func(i *cpe.Invoice) { i.Currency = cpe.GBP }, product)},
		{"boleta con salvoconducto", invoice(func(i *cpe.Invoice) { receipt(i); i.Customer.Identity, i.Customer.Number = cpe.SafeConduct, "SC-123" }, product)},
		{"boleta con documento extranjero", invoice(func(i *cpe.Invoice) { receipt(i); i.Customer.Identity, i.Customer.Number = cpe.ForeignID, "AB-123" }, product)},
		{"contingencia", invoice(func(i *cpe.Invoice) { i.Series = "0001" }, product)},
		{"boleta de contingencia", invoice(func(i *cpe.Invoice) { receipt(i); i.Series = "0001" }, product)},
		{"boleta con ISC y cargo", invoice(func(i *cpe.Invoice) { receipt(i); i.Charge = dec("10") }, excise(cpe.ISC{System: cpe.ISCByValue, Rate: dec("20")}), bags)},
		{"boleta de IVAP", invoice(receipt, rice)},
		{"boleta de exportación", invoice(func(i *cpe.Invoice) {
			export(cpe.ExportGoods, "")(i)
			i.Type, i.Series = cpe.Boleta, "B001"
		}, exported)},
		{"boleta exonerada", invoice(receipt, exempt)},
		{"boleta inafecta", invoice(receipt, unaffected)},
		{"boleta gratuita", invoice(receipt, bonus)},
		{"región selva y placa", invoice(func(i *cpe.Invoice) { i.JungleGoods, i.JungleServices = true, true }, plated, exempt)},
		{"nota de crédito con descuento", discountedNote},
		{"nota de crédito con cargo", adjusted},
		{"nota de crédito de fechas de pago", newTerms},
		{"nota de crédito de exportación", note(cpe.CreditNote, "FC01", "11", exportInvoice, exported)},
		{"nota de crédito de IVAP", note(cpe.CreditNote, "FC01", "12", riceInvoice, rice)},
		{"nota de débito de exportación", note(cpe.DebitNote, "FD01", "11", exportInvoice, exported)},
		{"nota de débito de IVAP", note(cpe.DebitNote, "FD01", "12", riceInvoice, rice)},
		{"nota de crédito con ISC y bolsas", note(cpe.CreditNote, "FC01", "01", simple, excise(cpe.ISC{System: cpe.ISCByValue, Rate: dec("20")}), bags)},
	}
}

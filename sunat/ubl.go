package sunat

import (
	"fmt"
	"strconv"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/internal/xmlw"
)

const ublNamespace = "urn:oasis:names:specification:ubl:schema:xsd:"

// Tipos de operación del catálogo 51.
const (
	saleOperation            = "0101"
	detractionOperation      = "1001"
	fishingOperation         = "1002"
	passengerOperation       = "1003"
	cargoDetractionOperation = "1004"
	perceptionOperation      = "2001"
)

func ublNamespaces(root string) []xmlw.Namespace {
	return []xmlw.Namespace{
		{Prefix: "", URI: ublNamespace + root + "-2"},
		{Prefix: "cac", URI: ublNamespace + "CommonAggregateComponents-2"},
		{Prefix: "cbc", URI: ublNamespace + "CommonBasicComponents-2"},
		{Prefix: "ds", URI: dsNamespace},
		{Prefix: "ext", URI: ublNamespace + "CommonExtensionComponents-2"},
	}
}

// form es lo que cambia entre una factura, una nota de crédito y una de débito.
type form struct{ root, line, quantity, total string }

var (
	invoiceForm = form{"Invoice", "InvoiceLine", "InvoicedQuantity", "LegalMonetaryTotal"}
	creditForm  = form{"CreditNote", "CreditNoteLine", "CreditedQuantity", "LegalMonetaryTotal"}
	debitForm   = form{"DebitNote", "DebitNoteLine", "DebitedQuantity", "RequestedMonetaryTotal"}
)

// invoiceXML sigue el orden de elementos del XSD Invoice-2.
func invoiceXML(i *cpe.Invoice, t cpe.Totals, issuer cpe.Issuer) (*xmlw.Node, form) {
	currency := string(i.Currency)
	root := head(invoiceForm, i.ID(), i.IssueDate)
	if !i.DueDate.IsZero() {
		root.Append(cbc("DueDate", i.DueDate.String()))
	}
	root.Append(cbc("InvoiceTypeCode", string(i.Type), "listID", operationOf(i)))
	root.Append(legends(t, i)...)
	root.Append(cbc("DocumentCurrencyCode", currency))
	if i.PurchaseOrder != "" {
		root.Append(cac("OrderReference", cbc("ID", i.PurchaseOrder)))
	}
	for _, waybill := range i.Waybills {
		root.Append(cac("DespatchDocumentReference", cbc("ID", waybill.Number), cbc("DocumentTypeCode", string(waybill.Type))))
	}
	for n, prepayment := range i.Prepayments {
		kind := "02"
		if prepayment.Document.Type == cpe.Boleta {
			kind = "03"
		}
		root.Append(cac("AdditionalDocumentReference",
			cbc("ID", prepayment.Document.String()), cbc("DocumentTypeCode", kind), cbc("DocumentStatusCode", strconv.Itoa(n+1)),
			cac("IssuerParty", cac("PartyIdentification", cbc("ID", issuer.RUC, "schemeID", string(cpe.RUC))))))
	}
	root.Append(parties(i.ID(), issuer, i.Customer)...)
	if i.UseCountry != "" {
		root.Append(cac("Delivery", cac("DeliveryLocation", cac("Address", country(i.UseCountry)))))
	}
	root.Append(payment(i, t)...)
	for n, prepayment := range i.Prepayments {
		root.Append(cac("PrepaidPayment", cbc("ID", strconv.Itoa(n+1)), amount("PaidAmount", prepayment.Amount, currency)))
	}
	root.Append(adjustments(t, i.Discount, i.FinalDiscount, i.Charge, currency)...)
	for _, group := range []struct {
		affectation cpe.Affectation
		code        string
	}{{cpe.Taxed, "04"}, {cpe.Exempt, "05"}, {cpe.Unaffected, "06"}} {
		value := decimal.Zero
		for _, prepayment := range i.Prepayments {
			if prepayment.Affectation == group.affectation {
				value = value.Add(prepayment.Value(t.IGVRate))
			}
		}
		if value.IsPositive() {
			root.Append(allowance(false, group.code, value, value, currency))
		}
	}
	if i.Perception != nil {
		// 51, 52 y 53 son los regímenes 01, 02 y 03 en el catálogo 53.
		root.Append(allowance(true, "5"+string(i.Perception.Regime[1]), t.Perception, t.PerceptionBase, string(cpe.PEN)))
	}
	if t.Retention.IsPositive() {
		root.Append(allowance(false, "62", t.Retention, t.Total, currency))
	}
	root.Append(taxTotal(i.Lines, t, currency), monetaryTotal(invoiceForm, t, i.FinalDiscount, i.Charge, currency))
	root.Append(lines(invoiceForm, i.Lines, t, currency)...)
	return root, invoiceForm
}

func operationOf(i *cpe.Invoice) string {
	switch {
	case i.Operation != "":
		return string(i.Operation)
	case i.Perception != nil:
		return perceptionOperation
	case i.Detraction == nil:
		return saleOperation
	}
	switch i.Detraction.Code {
	case cpe.FishingDetraction:
		return fishingOperation
	case cpe.PassengerDetraction:
		return passengerOperation
	case cpe.CargoDetraction:
		return cargoDetractionOperation
	}
	return detractionOperation
}

// adjustments son el descuento global, el descuento final y los otros cargos.
func adjustments(t cpe.Totals, discount, finalDiscount, charge decimal.Decimal, currency string) []*xmlw.Node {
	var nodes []*xmlw.Node
	if discount.IsPositive() {
		nodes = append(nodes, allowance(false, "02", discount, t.Value().Add(t.PrepaidValue).Add(discount), currency))
	}
	base := decimal.Sum(t.Total, finalDiscount, t.Prepaid).Sub(charge)
	if finalDiscount.IsPositive() {
		nodes = append(nodes, allowance(false, "03", finalDiscount, base, currency))
	}
	if charge.IsPositive() {
		nodes = append(nodes, allowance(true, "50", charge, base, currency))
	}
	return nodes
}

// allowance es un cargo o descuento del catálogo 53.
func allowance(charge bool, code string, value, base decimal.Decimal, currency string) *xmlw.Node {
	return cac("AllowanceCharge",
		cbc("ChargeIndicator", strconv.FormatBool(charge)),
		cbc("AllowanceChargeReasonCode", code),
		cbc("MultiplierFactorNumeric", value.DivRound(base, 5).String()),
		amount("Amount", value, currency),
		amount("BaseAmount", base, currency))
}

func country(code string) *xmlw.Node { return cac("Country", cbc("IdentificationCode", code)) }

// noteXML sigue el orden de los XSD CreditNote-2 y DebitNote-2.
func noteXML(n *cpe.Note, t cpe.Totals, issuer cpe.Issuer) (*xmlw.Node, form) {
	currency := string(n.Currency)
	f := creditForm
	if n.Type == cpe.DebitNote {
		f = debitForm
	}
	root := head(f, n.ID(), n.IssueDate)
	root.Append(legends(t, n)...)
	root.Append(
		cbc("DocumentCurrencyCode", currency),
		cac("DiscrepancyResponse", cbc("ReferenceID", n.Affected.String()), cbc("ResponseCode", n.ReasonCode), cbc("Description", n.Reason)),
		cac("BillingReference", cac("InvoiceDocumentReference",
			cbc("ID", n.Affected.String()), cbc("DocumentTypeCode", string(n.Affected.Type)))),
	)
	root.Append(parties(n.ID(), issuer, n.Customer)...)
	root.Append(terms(n.Installments, currency)...)
	root.Append(adjustments(t, decimal.Zero, decimal.Zero, n.Charge, currency)...)
	root.Append(taxTotal(n.Lines, t, currency), monetaryTotal(f, t, decimal.Zero, n.Charge, currency))
	items := n.Lines
	if n.ReasonCode == cpe.NewTerms {
		// No tiene importes, pero SUNAT exige una línea.
		items = []cpe.Line{{Description: n.Reason, Quantity: decimal.NewFromInt(1), Affectation: cpe.Taxed}}
		t.Lines = make([]cpe.LineTotals, 1)
	}
	root.Append(lines(f, items, t, currency)...)
	return root, f
}

func head(f form, id cpe.ID, issued cpe.Date) *xmlw.Node {
	return xmlw.El(f.root,
		xmlw.El("ext:UBLExtensions", xmlw.El("ext:UBLExtension", xmlw.El("ext:ExtensionContent"))),
		cbc("UBLVersionID", "2.1"),
		cbc("CustomizationID", "2.0"),
		cbc("ID", id.String()),
		cbc("IssueDate", issued.String()),
	)
}

// legends son las leyendas del catálogo 52 y las observaciones.
func legends(t cpe.Totals, document cpe.Document) []*xmlw.Node {
	nodes := []*xmlw.Node{cbc("Note", t.Words, "languageLocaleID", "1000")}
	legend := func(on bool, code, text string) {
		if on {
			nodes = append(nodes, cbc("Note", text, "languageLocaleID", code))
		}
	}
	legend(t.Free.IsPositive() && t.Value().Add(t.Prepaid).IsZero(), "1002", "TRANSFERENCIA GRATUITA DE UN BIEN Y/O SERVICIO PRESTADO GRATUITAMENTE")
	var notes []string
	var items []cpe.Line
	switch d := document.(type) {
	case *cpe.Invoice:
		notes, items = d.Notes, d.Lines
		legend(d.Perception != nil, "2000", "COMPROBANTE DE PERCEPCIÓN")
		legend(d.JungleGoods, "2001", "BIENES TRANSFERIDOS EN LA AMAZONÍA REGIÓN SELVA PARA SER CONSUMIDOS EN LA MISMA")
		legend(d.JungleServices, "2002", "SERVICIOS PRESTADOS EN LA AMAZONÍA REGIÓN SELVA PARA SER CONSUMIDOS EN LA MISMA")
		legend(d.Detraction != nil, "2006", "Operación sujeta a detracción")
	case *cpe.Note:
		notes, items = d.Notes, d.Lines
	}
	legend(len(items) > 0 && items[0].Affectation == cpe.IVAP, "2007", "Operación sujeta al IVAP")
	for _, note := range notes {
		nodes = append(nodes, cbc("Note", note))
	}
	return nodes
}

func parties(id cpe.ID, issuer cpe.Issuer, customer cpe.Customer) []*xmlw.Node {
	establishment := issuer.Establishment
	if establishment == "" {
		establishment = "0000"
	}
	supplier := cac("Party", cac("PartyIdentification", cbc("ID", issuer.RUC, "schemeID", string(cpe.RUC))))
	if issuer.TradeName != "" {
		supplier.Append(cac("PartyName", cbc("Name", issuer.TradeName)))
	}
	address := cac("RegistrationAddress")
	if issuer.Ubigeo != "" {
		address.Append(cbc("ID", issuer.Ubigeo, "schemeAgencyName", "PE:INEI", "schemeName", "Ubigeos"))
	}
	address.Append(cbc("AddressTypeCode", establishment), addressLine(issuer.Address), country("PE"))
	supplier.Append(cac("PartyLegalEntity", cbc("RegistrationName", issuer.Name), address))

	buyer := cac("PartyLegalEntity", cbc("RegistrationName", customer.Name))
	if customer.Address != "" || customer.Country != "" {
		address := cac("RegistrationAddress")
		if customer.Address != "" {
			address.Append(addressLine(customer.Address))
		}
		if customer.Country != "" {
			address.Append(country(customer.Country))
		}
		buyer.Append(address)
	}
	return []*xmlw.Node{
		signatureReference(id.String(), issuer),
		cac("AccountingSupplierParty", supplier),
		cac("AccountingCustomerParty", cac("Party",
			cac("PartyIdentification", cbc("ID", customer.Number, "schemeID", string(customer.Identity))),
			buyer)),
	}
}

func signatureReference(id string, issuer cpe.Issuer) *xmlw.Node {
	return cac("Signature",
		cbc("ID", id),
		cac("SignatoryParty",
			cac("PartyIdentification", cbc("ID", issuer.RUC)),
			cac("PartyName", cbc("Name", issuer.Name))),
		cac("DigitalSignatureAttachment", cac("ExternalReference", cbc("URI", "#"+signatureID))))
}

func payment(i *cpe.Invoice, t cpe.Totals) []*xmlw.Node {
	var nodes []*xmlw.Node
	if d := i.Detraction; d != nil {
		means := d.Means
		if means == "" {
			means = "001"
		}
		nodes = append(nodes,
			cac("PaymentMeans", cbc("ID", "Detraccion"), cbc("PaymentMeansCode", means), cac("PayeeFinancialAccount", cbc("ID", d.Account))),
			cac("PaymentTerms", cbc("ID", "Detraccion"), cbc("PaymentMeansID", d.Code), cbc("PaymentPercent", d.Percent.String()),
				amount("Amount", t.Detraction, string(cpe.PEN))))
	}
	if i.Perception != nil {
		nodes = append(nodes, cac("PaymentTerms", cbc("ID", "Percepcion"), amount("Amount", t.PerceptionBase.Add(t.Perception), string(cpe.PEN))))
	}
	switch {
	case i.Type != cpe.Factura:
		return nodes
	case len(i.Installments) == 0:
		return append(nodes, term("Contado"))
	}
	return append(nodes, terms(i.Installments, string(i.Currency))...)
}

func term(means string) *xmlw.Node {
	return cac("PaymentTerms", cbc("ID", "FormaPago"), cbc("PaymentMeansID", means))
}

// terms son el monto pendiente de una venta al crédito y sus cuotas.
func terms(installments []cpe.Installment, currency string) []*xmlw.Node {
	if len(installments) == 0 {
		return nil
	}
	pending := decimal.Zero
	for _, installment := range installments {
		pending = pending.Add(installment.Amount)
	}
	credit := term("Credito")
	credit.Append(amount("Amount", pending, currency))
	nodes := []*xmlw.Node{credit}
	for n, installment := range installments {
		quota := term(fmt.Sprintf("Cuota%03d", n+1))
		quota.Append(amount("Amount", installment.Amount, currency), cbc("PaymentDueDate", installment.Due.String()))
		nodes = append(nodes, quota)
	}
	return nodes
}

// scheme es un tributo del catálogo 05.
type scheme struct{ id, name, code string }

var (
	igvScheme        = scheme{"1000", "IGV", "VAT"}
	exemptScheme     = scheme{"9997", "EXO", "VAT"}
	unaffectedScheme = scheme{"9998", "INA", "FRE"}
	freeScheme       = scheme{"9996", "GRA", "FRE"}
	exportScheme     = scheme{"9995", "EXP", "FRE"}
	ivapScheme       = scheme{"1016", "IVAP", "VAT"}
	iscScheme        = scheme{"2000", "ISC", "EXC"}
	bagScheme        = scheme{"7152", "ICBPER", "OTH"}
)

func schemeOf(line cpe.Line) scheme {
	if line.IsFree() {
		return freeScheme
	}
	switch line.Affectation {
	case cpe.Taxed:
		return igvScheme
	case cpe.IVAP:
		return ivapScheme
	case cpe.Export:
		return exportScheme
	case cpe.Exempt:
		return exemptScheme
	}
	return unaffectedScheme
}

func (s scheme) node() *xmlw.Node {
	return cac("TaxScheme", cbc("ID", s.id), cbc("Name", s.name), cbc("TaxTypeCode", s.code))
}

func taxTotal(items []cpe.Line, t cpe.Totals, currency string) *xmlw.Node {
	// Un anticipo puede dejar en cero un tributo que las líneas sí llevan.
	present := map[scheme]bool{iscScheme: t.ISC.IsPositive()}
	for _, item := range items {
		present[schemeOf(item)] = true
	}
	total := cac("TaxTotal", amount("TaxAmount", t.Taxes(), currency))
	for _, group := range []struct {
		scheme
		base, tax decimal.Decimal
	}{
		{iscScheme, t.ISCBase, t.ISC},
		{igvScheme, t.Taxed, t.IGV},
		{ivapScheme, t.IVAPBase, t.IVAP},
		{exportScheme, t.Exported, decimal.Zero},
		{exemptScheme, t.Exempt, decimal.Zero},
		{unaffectedScheme, t.Unaffected, decimal.Zero},
		{freeScheme, t.Free, t.FreeIGV},
	} {
		if present[group.scheme] {
			total.Append(cac("TaxSubtotal",
				amount("TaxableAmount", group.base, currency),
				amount("TaxAmount", group.tax, currency),
				cac("TaxCategory", group.node())))
		}
	}
	if t.ICBPER.IsPositive() {
		total.Append(cac("TaxSubtotal", amount("TaxAmount", t.ICBPER, currency), cac("TaxCategory", bagScheme.node())))
	}
	return total
}

func monetaryTotal(f form, t cpe.Totals, finalDiscount, charge decimal.Decimal, currency string) *xmlw.Node {
	node := cac(f.total,
		amount("LineExtensionAmount", t.Value().Add(t.PrepaidValue), currency),
		amount("TaxInclusiveAmount", decimal.Sum(t.Value(), t.Taxes(), t.Prepaid), currency))
	for _, part := range []struct {
		name  string
		value decimal.Decimal
	}{{"AllowanceTotalAmount", finalDiscount}, {"ChargeTotalAmount", charge}, {"PrepaidAmount", t.Prepaid}} {
		if part.value.IsPositive() {
			node.Append(amount(part.name, part.value, currency))
		}
	}
	node.Append(amount("PayableAmount", t.Total, currency))
	return node
}

func lines(f form, items []cpe.Line, t cpe.Totals, currency string) []*xmlw.Node {
	nodes := make([]*xmlw.Node, len(items))
	for i, item := range items {
		nodes[i] = line(f, i+1, item, t.Lines[i], t.IGVRate, currency)
	}
	return nodes
}

func line(f form, number int, item cpe.Line, t cpe.LineTotals, rate decimal.Decimal, currency string) *xmlw.Node {
	unit := item.Unit
	if unit == "" {
		unit = "NIU"
	}
	priceType, price := "01", t.UnitValue
	if item.IsFree() {
		priceType, price = "02", decimal.Zero
	}
	node := cac(f.line,
		cbc("ID", strconv.Itoa(number)),
		cbc(f.quantity, item.Quantity.String(), "unitCode", unit),
		amount("LineExtensionAmount", t.Value, currency),
		cac("PricingReference", cac("AlternativeConditionPrice",
			unitAmount("PriceAmount", t.UnitPrice, currency), cbc("PriceTypeCode", priceType))),
	)
	if item.Cargo != nil {
		node.Append(cargo(*item.Cargo))
	}
	if t.Discount.IsPositive() {
		if f == invoiceForm {
			node.Append(allowance(false, "00", t.Discount, t.Gross, currency))
		} else {
			// Una nota no admite descuentos: su valor unitario ya va descontado.
			price = t.Value.DivRound(item.Quantity, 10)
		}
	}
	taxes := cac("TaxTotal", amount("TaxAmount", decimal.Sum(t.ISC, t.IGV, t.ICBPER), currency))
	if item.ISC != nil {
		percent := item.ISC.Rate
		if item.ISC.System == cpe.ISCFixed && t.ISCBase.IsPositive() {
			percent = t.ISC.Shift(2).DivRound(t.ISCBase, 5)
		}
		taxes.Append(cac("TaxSubtotal",
			amount("TaxableAmount", t.ISCBase, currency), amount("TaxAmount", t.ISC, currency),
			cac("TaxCategory", cbc("Percent", percent.String()), cbc("TierRange", string(item.ISC.System)), iscScheme.node())))
	}
	taxes.Append(cac("TaxSubtotal",
		amount("TaxableAmount", t.Value.Add(t.ISC), currency),
		amount("TaxAmount", t.IGV, currency),
		cac("TaxCategory",
			cbc("Percent", item.TaxRate(rate).String()),
			cbc("TaxExemptionReasonCode", string(item.Affectation)),
			schemeOf(item).node())))
	if t.ICBPER.IsPositive() {
		taxes.Append(cac("TaxSubtotal", amount("TaxAmount", t.ICBPER, currency),
			cbc("BaseUnitMeasure", item.Quantity.String(), "unitCode", "NIU"),
			cac("TaxCategory", amount("PerUnitAmount", item.BagTax, currency), bagScheme.node())))
	}
	node.Append(taxes)
	product := cac("Item", cbc("Description", item.Description))
	if item.Code != "" {
		product.Append(cac("SellersItemIdentification", cbc("ID", item.Code)))
	}
	if item.SUNATCode != "" {
		product.Append(cac("CommodityClassification", cbc("ItemClassificationCode", item.SUNATCode)))
	}
	if item.Plate != "" {
		product.Append(property("5010", "Número de placa", cbc("Value", item.Plate)))
	}
	if c := item.Fishing; c != nil {
		product.Append(
			property("3001", "Matrícula de la embarcación pesquera", cbc("Value", c.VesselPlate)),
			property("3002", "Nombre de la embarcación pesquera", cbc("Value", c.VesselName)),
			property("3003", "Tipo de la especie vendida", cbc("Value", c.Species)),
			property("3004", "Lugar de descarga", cbc("Value", c.LandingPlace)),
			property("3005", "Fecha de descarga", cac("UsabilityPeriod", cbc("StartDate", c.LandingDate.String()))),
			property("3006", "Cantidad de la especie vendida", cbc("ValueQuantity", c.Tons.StringFixed(2), "unitCode", "TNE")))
	}
	node.Append(product, cac("Price", unitAmount("PriceAmount", price, currency)))
	return node
}

// property es un dato adicional de la línea, del catálogo 55.
func property(code, name string, value *xmlw.Node) *xmlw.Node {
	return cac("AdditionalItemProperty", cbc("Name", name), cbc("NameCode", code), value)
}

func cargo(c cpe.Cargo) *xmlw.Node {
	ubigeo := func(p cpe.Place) *xmlw.Node {
		return cbc("ID", p.Ubigeo, "schemeAgencyName", "PE:INEI", "schemeName", "Ubigeos")
	}
	value := func(id string, v decimal.Decimal) *xmlw.Node {
		return cac("DeliveryTerms", cbc("ID", id), amount("Amount", v, string(cpe.PEN)))
	}
	node := cac("Delivery",
		cac("DeliveryLocation", cac("Address", ubigeo(c.Destination), addressLine(c.Destination.Address))),
		cac("Despatch", cbc("Instructions", c.Trip),
			cac("DespatchAddress", ubigeo(c.Origin), addressLine(c.Origin.Address))),
		value("01", c.ServiceValue),
		value("02", c.EffectiveLoadValue),
		value("03", c.NominalLoadValue))
	if leg := c.Leg; leg != nil {
		soles := func(name string, v decimal.Decimal) *xmlw.Node { return amount(name, v, string(cpe.PEN)) }
		event := func(name, ubigeo string) *xmlw.Node {
			return cac(name, cac("Location", cbc("ID", ubigeo, "schemeAgencyName", "PE:INEI", "schemeName", "Ubigeos")))
		}
		load := func(id string, tons decimal.Decimal) *xmlw.Node {
			return cac("MeasurementDimension", cbc("AttributeID", id), cbc("Measure", tons.StringFixed(2), "unitCode", "TNE"))
		}
		node.Append(cac("Shipment", cbc("ID", "01"), cac("Consignment",
			cbc("ID", "01"),
			cbc("CarrierServiceInstructions", leg.Description),
			soles("DeclaredForCarriageValueAmount", leg.NominalLoadValue),
			event("PlannedPickupTransportEvent", leg.Origin),
			event("PlannedDeliveryTransportEvent", leg.Destination),
			cac("DeliveryTerms", soles("Amount", leg.EffectiveLoadValue)),
			cac("TransportHandlingUnit",
				cac("TransportEquipment",
					cbc("SizeTypeCode", leg.Configuration, "listAgencyName", "PE:MTC", "listName", "Configuracion Vehícular"),
					cbc("ReturnabilityIndicator", strconv.FormatBool(leg.EmptyReturn)),
					cac("Delivery", cac("DeliveryTerms", soles("Amount", leg.ValuePerTon)))),
				load("01", leg.NominalLoad), load("02", leg.EffectiveLoad)))))
	}
	return node
}

func cbc(name, text string, attrs ...string) *xmlw.Node {
	return xmlw.Text("cbc:"+name, text, attrs...)
}

func cac(name string, children ...*xmlw.Node) *xmlw.Node { return xmlw.El("cac:"+name, children...) }

func addressLine(address string) *xmlw.Node { return cac("AddressLine", cbc("Line", address)) }

func amount(name string, value decimal.Decimal, currency string) *xmlw.Node {
	return cbc(name, value.StringFixed(2), "currencyID", currency)
}

// unitAmount conserva los decimales de un importe unitario, con 2 como mínimo.
func unitAmount(name string, value decimal.Decimal, currency string) *xmlw.Node {
	text := value.String()
	if value.Equal(value.Round(2)) {
		text = value.StringFixed(2)
	}
	return cbc(name, text, "currencyID", currency)
}

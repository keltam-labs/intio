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
	cargoDetractionOperation = "1004"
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
	operation := saleOperation
	if i.Detraction != nil {
		operation = detractionOperation
		if i.Detraction.Code == cpe.CargoDetraction {
			operation = cargoDetractionOperation
		}
	}
	root := head(invoiceForm, i.ID(), i.IssueDate)
	if !i.DueDate.IsZero() {
		root.Append(cbc("DueDate", i.DueDate.String()))
	}
	root.Append(cbc("InvoiceTypeCode", string(i.Type), "listID", operation))
	root.Append(legends(t, i.Detraction != nil, i.Notes)...)
	root.Append(cbc("DocumentCurrencyCode", currency))
	if i.PurchaseOrder != "" {
		root.Append(cac("OrderReference", cbc("ID", i.PurchaseOrder)))
	}
	for _, waybill := range i.Waybills {
		root.Append(cac("DespatchDocumentReference", cbc("ID", waybill.Number), cbc("DocumentTypeCode", string(waybill.Type))))
	}
	root.Append(parties(i.ID(), issuer, i.Customer)...)
	root.Append(payment(i, t)...)
	root.Append(taxTotal(t, currency), monetaryTotal(invoiceForm, t, currency))
	root.Append(lines(invoiceForm, i.Lines, t, currency)...)
	return root, invoiceForm
}

// noteXML sigue el orden de los XSD CreditNote-2 y DebitNote-2.
func noteXML(n *cpe.Note, t cpe.Totals, issuer cpe.Issuer) (*xmlw.Node, form) {
	currency := string(n.Currency)
	f := creditForm
	if n.Type == cpe.DebitNote {
		f = debitForm
	}
	root := head(f, n.ID(), n.IssueDate)
	root.Append(legends(t, false, n.Notes)...)
	root.Append(
		cbc("DocumentCurrencyCode", currency),
		cac("DiscrepancyResponse", cbc("ReferenceID", n.Affected.String()), cbc("ResponseCode", n.ReasonCode), cbc("Description", n.Reason)),
		cac("BillingReference", cac("InvoiceDocumentReference",
			cbc("ID", n.Affected.String()), cbc("DocumentTypeCode", string(n.Affected.Type)))),
	)
	root.Append(parties(n.ID(), issuer, n.Customer)...)
	root.Append(taxTotal(t, currency), monetaryTotal(f, t, currency))
	root.Append(lines(f, n.Lines, t, currency)...)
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
func legends(t cpe.Totals, detraction bool, notes []string) []*xmlw.Node {
	nodes := []*xmlw.Node{cbc("Note", t.Words, "languageLocaleID", "1000")}
	if t.Total.IsZero() {
		nodes = append(nodes, cbc("Note", "TRANSFERENCIA GRATUITA DE UN BIEN Y/O SERVICIO PRESTADO GRATUITAMENTE", "languageLocaleID", "1002"))
	}
	if detraction {
		nodes = append(nodes, cbc("Note", "Operación sujeta a detracción", "languageLocaleID", "2006"))
	}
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
	address.Append(cbc("AddressTypeCode", establishment), addressLine(issuer.Address), cac("Country", cbc("IdentificationCode", "PE")))
	supplier.Append(cac("PartyLegalEntity", cbc("RegistrationName", issuer.Name), address))

	buyer := cac("PartyLegalEntity", cbc("RegistrationName", customer.Name))
	if customer.Address != "" {
		buyer.Append(cac("RegistrationAddress", addressLine(customer.Address)))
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
	if i.Type != cpe.Factura {
		return nodes
	}
	term := func(means string) *xmlw.Node {
		return cac("PaymentTerms", cbc("ID", "FormaPago"), cbc("PaymentMeansID", means))
	}
	if len(i.Installments) == 0 {
		return append(nodes, term("Contado"))
	}
	pending := decimal.Zero
	for _, installment := range i.Installments {
		pending = pending.Add(installment.Amount)
	}
	credit := term("Credito")
	credit.Append(amount("Amount", pending, string(i.Currency)))
	nodes = append(nodes, credit)
	for n, installment := range i.Installments {
		quota := term(fmt.Sprintf("Cuota%03d", n+1))
		quota.Append(amount("Amount", installment.Amount, string(i.Currency)), cbc("PaymentDueDate", installment.Due.String()))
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
)

func schemeOf(a cpe.Affectation) scheme {
	switch {
	case a.Free():
		return freeScheme
	case a == cpe.Taxed:
		return igvScheme
	case a == cpe.Exempt:
		return exemptScheme
	default:
		return unaffectedScheme
	}
}

func (s scheme) node() *xmlw.Node {
	return cac("TaxScheme", cbc("ID", s.id), cbc("Name", s.name), cbc("TaxTypeCode", s.code))
}

func taxTotal(t cpe.Totals, currency string) *xmlw.Node {
	total := cac("TaxTotal", amount("TaxAmount", t.IGV, currency))
	for _, group := range []struct {
		scheme
		base, tax decimal.Decimal
	}{
		{igvScheme, t.Taxed, t.IGV},
		{exemptScheme, t.Exempt, decimal.Zero},
		{unaffectedScheme, t.Unaffected, decimal.Zero},
		{freeScheme, t.Free, t.FreeIGV},
	} {
		if group.base.IsPositive() {
			total.Append(cac("TaxSubtotal",
				amount("TaxableAmount", group.base, currency),
				amount("TaxAmount", group.tax, currency),
				cac("TaxCategory", group.node())))
		}
	}
	return total
}

func monetaryTotal(f form, t cpe.Totals, currency string) *xmlw.Node {
	return cac(f.total,
		amount("LineExtensionAmount", t.Value(), currency),
		amount("TaxInclusiveAmount", t.Total, currency),
		amount("PayableAmount", t.Total, currency))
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
	if item.Affectation.Free() {
		priceType, price = "02", decimal.Zero
	}
	percent := decimal.Zero
	if item.Affectation[0] == '1' {
		percent = rate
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
		node.Append(cac("AllowanceCharge",
			cbc("ChargeIndicator", "false"),
			cbc("AllowanceChargeReasonCode", "00"),
			cbc("MultiplierFactorNumeric", t.Discount.DivRound(t.Gross, 5).String()),
			amount("Amount", t.Discount, currency),
			amount("BaseAmount", t.Gross, currency)))
	}
	tax := t.IGV
	node.Append(cac("TaxTotal",
		amount("TaxAmount", tax, currency),
		cac("TaxSubtotal",
			amount("TaxableAmount", t.Value, currency),
			amount("TaxAmount", tax, currency),
			cac("TaxCategory",
				cbc("Percent", percent.String()),
				cbc("TaxExemptionReasonCode", string(item.Affectation)),
				schemeOf(item.Affectation).node()))))
	product := cac("Item", cbc("Description", item.Description))
	if item.Code != "" {
		product.Append(cac("SellersItemIdentification", cbc("ID", item.Code)))
	}
	if item.SUNATCode != "" {
		product.Append(cac("CommodityClassification", cbc("ItemClassificationCode", item.SUNATCode)))
	}
	node.Append(product, cac("Price", unitAmount("PriceAmount", price, currency)))
	return node
}

func cargo(c cpe.Cargo) *xmlw.Node {
	ubigeo := func(p cpe.Place) *xmlw.Node {
		return cbc("ID", p.Ubigeo, "schemeAgencyName", "PE:INEI", "schemeName", "Ubigeos")
	}
	value := func(id string, v decimal.Decimal) *xmlw.Node {
		return cac("DeliveryTerms", cbc("ID", id), amount("Amount", v, string(cpe.PEN)))
	}
	return cac("Delivery",
		cac("DeliveryLocation", cac("Address", ubigeo(c.Destination), addressLine(c.Destination.Address))),
		cac("Despatch", cbc("Instructions", c.Trip),
			cac("DespatchAddress", ubigeo(c.Origin), addressLine(c.Origin.Address))),
		value("01", c.ServiceValue),
		value("02", c.EffectiveLoadValue),
		value("03", c.NominalLoadValue))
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

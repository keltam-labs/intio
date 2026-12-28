package sunat

import (
	"encoding/xml"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/internal/xmlw"
)

const sunatNamespace = "urn:sunat:names:specification:ubl:peru:schema:xsd:"

func voidNamespaces(root string) []xmlw.Namespace {
	namespaces := ublNamespaces("")
	namespaces[0].URI = sunatNamespace + root + "-1"
	return append(namespaces, xmlw.Namespace{Prefix: "sac", URI: sunatNamespace + "SunatAggregateComponents-1"})
}

func voidXML(v *cpe.Void, issuer cpe.Issuer) (*xmlw.Node, string) {
	name, customization := "VoidedDocuments", "1.0"
	if v.Type == cpe.DailySummary {
		name, customization = "SummaryDocuments", "1.1"
	}
	id := string(v.Type) + "-" + v.ID().String()
	root := xmlw.El(name,
		xmlw.El("ext:UBLExtensions", xmlw.El("ext:UBLExtension", xmlw.El("ext:ExtensionContent"))),
		cbc("UBLVersionID", "2.0"),
		cbc("CustomizationID", customization),
		cbc("ID", id),
		cbc("ReferenceDate", v.ReferenceDate.String()),
		cbc("IssueDate", v.IssueDate.String()),
		signatureReference(id, issuer),
		cac("AccountingSupplierParty",
			cbc("CustomerAssignedAccountID", issuer.RUC),
			cbc("AdditionalAccountID", string(cpe.RUC)),
			cac("Party", cac("PartyLegalEntity", cbc("RegistrationName", issuer.Name)))),
	)
	for n, item := range v.Items {
		if v.Type == cpe.DailySummary {
			root.Append(summaryLine(n+1, item))
			continue
		}
		root.Append(sac("VoidedDocumentsLine",
			cbc("LineID", strconv.Itoa(n+1)),
			cbc("DocumentTypeCode", string(item.Document.Type)),
			xmlw.Text("sac:DocumentSerialID", item.Document.Series),
			xmlw.Text("sac:DocumentNumberID", strconv.Itoa(item.Document.Number)),
			xmlw.Text("sac:VoidReasonDescription", item.Reason)))
	}
	return root, name
}

// voidCondition es el estado «anulado» del catálogo 19.
const voidCondition = "3"

func summaryLine(number int, item cpe.VoidItem) *xmlw.Node {
	currency, t := string(item.Currency), item.Amounts
	line := sac("SummaryDocumentsLine",
		cbc("LineID", strconv.Itoa(number)),
		cbc("DocumentTypeCode", string(item.Document.Type)),
		cbc("ID", item.Document.String()),
		cac("AccountingCustomerParty",
			cbc("CustomerAssignedAccountID", item.Customer.Number),
			cbc("AdditionalAccountID", string(item.Customer.Identity))),
	)
	if item.Document.Type != cpe.Boleta {
		line.Append(cac("BillingReference", cac("InvoiceDocumentReference",
			cbc("ID", item.Affected.String()), cbc("DocumentTypeCode", string(item.Affected.Type)))))
	}
	line.Append(
		cac("Status", cbc("ConditionCode", voidCondition)),
		xmlw.Text("sac:TotalAmount", t.Total.StringFixed(2), "currencyID", currency))
	for _, payment := range []struct {
		code  string
		value decimal.Decimal
	}{{"01", t.Taxed.Add(t.IVAPBase)}, {"02", t.Exempt}, {"03", t.Unaffected}, {"04", t.Exported}} {
		if payment.value.IsPositive() {
			line.Append(sac("BillingPayment", amount("PaidAmount", payment.value, currency), cbc("InstructionID", payment.code)))
		}
	}
	if t.Charge.IsPositive() {
		line.Append(cac("AllowanceCharge", cbc("ChargeIndicator", "true"), amount("Amount", t.Charge, currency)))
	}
	total := func(value, rate decimal.Decimal, s scheme) {
		tax := cac("TaxCategory")
		if rate.IsPositive() {
			tax.Append(cbc("Percent", rate.String()))
		}
		tax.Append(s.node())
		line.Append(cac("TaxTotal", amount("TaxAmount", value, currency), cac("TaxSubtotal", amount("TaxAmount", value, currency), tax)))
	}
	if t.IVAP.IsPositive() {
		total(t.IVAP, cpe.IVAPRate, ivapScheme)
	} else {
		total(t.IGV, t.IGVRate, igvScheme)
	}
	if t.ISC.IsPositive() {
		total(t.ISC, decimal.Zero, iscScheme)
	}
	if t.ICBPER.IsPositive() {
		total(t.ICBPER, decimal.Zero, bagScheme)
	}
	return line
}

func sac(name string, children ...*xmlw.Node) *xmlw.Node { return xmlw.El("sac:"+name, children...) }

// VoidOf arma la baja de un comprobante a partir de su XML firmado por Intio.
func VoidOf(signedXML []byte, id cpe.ID, issued cpe.Date, number int, reason string) (*cpe.Void, error) {
	var d struct {
		ID       string `xml:"ID"`
		Issued   string `xml:"IssueDate"`
		Currency string `xml:"DocumentCurrencyCode"`
		Affected struct {
			ID   string `xml:"ID"`
			Type string `xml:"DocumentTypeCode"`
		} `xml:"BillingReference>InvoiceDocumentReference"`
		Customer struct {
			Number struct {
				Identity string `xml:"schemeID,attr"`
				Value    string `xml:",chardata"`
			} `xml:"PartyIdentification>ID"`
			Name string `xml:"PartyLegalEntity>RegistrationName"`
		} `xml:"AccountingCustomerParty>Party"`
		Tax []struct {
			Base   decimal.Decimal `xml:"TaxableAmount"`
			Amount decimal.Decimal `xml:"TaxAmount"`
			Scheme string          `xml:"TaxCategory>TaxScheme>ID"`
		} `xml:"TaxTotal>TaxSubtotal"`
		Total      decimal.Decimal `xml:"LegalMonetaryTotal>PayableAmount"`
		DebitTotal decimal.Decimal `xml:"RequestedMonetaryTotal>PayableAmount"`
		Charge     decimal.Decimal `xml:"LegalMonetaryTotal>ChargeTotalAmount"`
		DebitExtra decimal.Decimal `xml:"RequestedMonetaryTotal>ChargeTotalAmount"`
		Lines      []taxedLine     `xml:"InvoiceLine"`
		Credits    []taxedLine     `xml:"CreditNoteLine"`
		Debits     []taxedLine     `xml:"DebitNoteLine"`
	}
	if err := xml.Unmarshal(signedXML, &d); err != nil {
		return nil, fmt.Errorf("leer el comprobante: %w", err)
	}
	if d.ID != id.String() {
		return nil, fmt.Errorf("el XML es de %q, no de %s", d.ID, id)
	}
	date, err := cpe.ParseDate(d.Issued)
	if err != nil {
		return nil, err
	}
	item := cpe.VoidItem{
		Document: id, Reason: reason, Currency: cpe.Currency(d.Currency),
		Customer: cpe.Customer{Identity: cpe.Identity(d.Customer.Number.Identity), Number: d.Customer.Number.Value, Name: d.Customer.Name},
	}
	amounts := &item.Amounts
	amounts.Total, amounts.Charge = d.Total.Add(d.DebitTotal), d.Charge.Add(d.DebitExtra)
	for _, tax := range d.Tax {
		switch tax.Scheme {
		case igvScheme.id:
			amounts.Taxed, amounts.IGV = tax.Base, tax.Amount
		case exemptScheme.id:
			amounts.Exempt = tax.Base
		case unaffectedScheme.id:
			amounts.Unaffected = tax.Base
		case exportScheme.id:
			amounts.Exported = tax.Base
		case ivapScheme.id:
			amounts.IVAPBase, amounts.IVAP = tax.Base, tax.Amount
		case iscScheme.id:
			amounts.ISC = tax.Amount
		case bagScheme.id:
			amounts.ICBPER = tax.Amount
		}
	}
	// SUNAT pide la tasa del IGV aunque el comprobante no tenga nada gravado.
	amounts.IGVRate = decimal.NewFromInt(18)
	for _, line := range append(append(d.Lines, d.Credits...), d.Debits...) {
		for _, tax := range line.Taxes {
			if tax.Scheme == igvScheme.id {
				amounts.IGVRate = tax.Percent
			}
		}
	}
	if d.Affected.ID != "" {
		series, text, _ := strings.Cut(d.Affected.ID, "-")
		affected, err := strconv.Atoi(text)
		if err != nil {
			return nil, errors.New("el XML no dice qué comprobante modifica la nota")
		}
		item.Affected = cpe.ID{Type: cpe.Type(d.Affected.Type), Series: series, Number: affected}
	}
	kind := cpe.VoidTypeOf(id)
	if item.Affected.Type == cpe.Boleta {
		kind = cpe.DailySummary
	}
	return &cpe.Void{Type: kind, IssueDate: issued, Number: number, ReferenceDate: date, Items: []cpe.VoidItem{item}}, nil
}

type taxedLine struct {
	Taxes []struct {
		Percent decimal.Decimal `xml:"TaxCategory>Percent"`
		Scheme  string          `xml:"TaxCategory>TaxScheme>ID"`
	} `xml:"TaxTotal>TaxSubtotal"`
}

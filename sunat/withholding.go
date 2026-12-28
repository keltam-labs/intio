package sunat

import (
	"strconv"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/internal/xmlw"
)

// withholdingXML sigue el orden de los XSD Retention-1 y Perception-1 de SUNAT.
func withholdingXML(w *cpe.Withholding, t cpe.Totals, issuer cpe.Issuer) (*xmlw.Node, string) {
	// En los nombres solo cambian estas dos palabras.
	name, paid, withheld := "Retention", "Paid", t.Retention
	if w.Type == cpe.PerceptionVoucher {
		name, paid, withheld = "Perception", "Cashed", t.Perception
	}
	soles := string(cpe.PEN)
	sacAmount := func(tag string, value decimal.Decimal) *xmlw.Node {
		return xmlw.Text("sac:"+tag, value.StringFixed(2), "currencyID", soles)
	}
	agent := cac("AgentParty", cac("PartyIdentification", cbc("ID", issuer.RUC, "schemeID", string(cpe.RUC))))
	if issuer.TradeName != "" {
		agent.Append(cac("PartyName", cbc("Name", issuer.TradeName)))
	}
	agent.Append(postalAddress(issuer.Ubigeo, issuer.Address), cac("PartyLegalEntity", cbc("RegistrationName", issuer.Name)))
	receiver := cac("ReceiverParty", cac("PartyIdentification", cbc("ID", w.Party.Number, "schemeID", string(w.Party.Identity))))
	if w.Party.Address != "" {
		receiver.Append(postalAddress("", w.Party.Address))
	}
	receiver.Append(cac("PartyLegalEntity", cbc("RegistrationName", w.Party.Name)))

	root := xmlw.El(name,
		xmlw.El("ext:UBLExtensions", xmlw.El("ext:UBLExtension", xmlw.El("ext:ExtensionContent"))),
		cbc("UBLVersionID", "2.0"),
		cbc("CustomizationID", "1.0"),
		signatureReference(w.ID().String(), issuer),
		cbc("ID", w.ID().String()),
		cbc("IssueDate", w.IssueDate.String()),
		agent, receiver,
		xmlw.Text("sac:SUNAT"+name+"SystemCode", w.Regime),
		xmlw.Text("sac:SUNAT"+name+"Percent", w.Rate().StringFixed(2)))
	if w.Note != "" {
		root.Append(cbc("Note", w.Note))
	}
	root.Append(amount("TotalInvoiceAmount", withheld, soles), sacAmount("SUNATTotal"+paid, t.Total))
	for n, d := range w.Documents {
		line := sac("SUNAT"+name+"DocumentReference",
			cbc("ID", d.Number, "schemeID", string(d.Type)),
			cbc("IssueDate", d.IssueDate.String()),
			amount("TotalInvoiceAmount", d.Total, string(d.Currency)))
		if d.Type != cpe.CreditNote {
			information := sac("SUNAT"+name+"Information",
				sacAmount("SUNAT"+name+"Amount", t.Withheld[n].Amount),
				xmlw.Text("sac:SUNAT"+name+"Date", w.IssueDate.String()),
				sacAmount("SUNATNetTotal"+paid, t.Withheld[n].Net))
			if d.Currency != cpe.PEN {
				information.Append(cac("ExchangeRate",
					cbc("SourceCurrencyCode", string(d.Currency)), cbc("TargetCurrencyCode", soles),
					cbc("CalculationRate", d.ExchangeRate.String()), cbc("Date", d.PaymentDate.String())))
			}
			line.Append(cac("Payment", cbc("ID", strconv.Itoa(max(d.PaymentNumber, 1))),
				amount("PaidAmount", d.Payment, string(d.Currency)), cbc("PaidDate", d.PaymentDate.String())), information)
		}
		root.Append(line)
	}
	return root, name
}

func postalAddress(ubigeo, address string) *xmlw.Node {
	node := cac("PostalAddress")
	if ubigeo != "" {
		node.Append(cbc("ID", ubigeo))
	}
	node.Append(cbc("StreetName", address), country("PE"))
	return node
}

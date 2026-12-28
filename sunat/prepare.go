package sunat

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/internal/xmlw"
)

// Signed es un comprobante firmado, listo para enviar. Guárdalo antes de
// enviarlo: un reintento debe mandar este mismo ZIP.
type Signed struct {
	ID     cpe.ID
	RUC    string
	Totals cpe.Totals
	XML    []byte
	ZIP    []byte
	Digest string // resumen de la firma, para la representación impresa
	// QR es el contenido del código QR. El de una guía lo da SUNAT al aceptarla,
	// en CDR.QR.
	QR string
}

// Name es el nombre del archivo, sin extensión: «20000000001-01-F001-1».
func (s Signed) Name() string { return fileName(s.RUC, s.ID) }

func fileName(ruc string, id cpe.ID) string { return fmt.Sprintf("%s-%s-%s", ruc, id.Type, id) }

// now se reemplaza en las pruebas.
var now = time.Now

// Prepare valida el documento, calcula sus importes, arma el XML, lo firma y lo
// comprime.
func Prepare(document cpe.Document, company Company) (Signed, error) {
	if err := company.Issuer.Validate(); err != nil {
		return Signed{}, err
	}
	if err := company.CheckCertificate(now()); err != nil {
		return Signed{}, err
	}
	var (
		root     *xmlw.Node
		names    []xmlw.Namespace
		totals   cpe.Totals
		issued   cpe.Date
		customer cpe.Customer
		err      error
	)
	switch d := document.(type) {
	case *cpe.Invoice:
		if d == nil {
			return Signed{}, errors.New("el documento es nil")
		}
		if totals, err = d.Calculate(); err == nil {
			var shape form
			root, shape = invoiceXML(d, totals, company.Issuer)
			names = ublNamespaces(shape.root)
		}
		issued, customer = d.IssueDate, d.Customer
	case *cpe.Note:
		if d == nil {
			return Signed{}, errors.New("el documento es nil")
		}
		if totals, err = d.Calculate(); err == nil {
			var shape form
			root, shape = noteXML(d, totals, company.Issuer)
			names = ublNamespaces(shape.root)
		}
		issued, customer = d.IssueDate, d.Customer
	case *cpe.Withholding:
		if d == nil {
			return Signed{}, errors.New("el documento es nil")
		}
		if totals, err = d.Calculate(); err == nil {
			var name string
			root, name = withholdingXML(d, totals, company.Issuer)
			names = voidNamespaces(name)
		}
	case *cpe.Waybill:
		if d == nil {
			return Signed{}, errors.New("el documento es nil")
		}
		if _, err = d.Calculate(); err == nil {
			root, names = waybillXML(d, company.Issuer), ublNamespaces(waybillForm.root)
		}
	case *cpe.Void:
		if d == nil {
			return Signed{}, errors.New("el documento es nil")
		}
		if _, err = d.Calculate(); err == nil {
			var name string
			root, name = voidXML(d, company.Issuer)
			names = voidNamespaces(name)
		}
	default:
		return Signed{}, fmt.Errorf("documento %T no admitido", document)
	}
	if err != nil {
		return Signed{}, err
	}

	signed := Signed{ID: document.ID(), RUC: company.RUC, Totals: totals}
	if signed.XML, signed.Digest, err = sign(root, names, company); err != nil {
		return Signed{}, err
	}
	if signed.ZIP, err = compress(signed.Name()+".xml", signed.XML); err != nil {
		return Signed{}, err
	}
	if signed.ID.IsVoid() || signed.ID.Type.IsWaybill() || signed.ID.Type.IsWithholding() {
		return signed, nil
	}
	signed.QR = strings.Join([]string{
		company.RUC, string(signed.ID.Type), signed.ID.Series, strconv.Itoa(signed.ID.Number),
		totals.IGV.StringFixed(2), totals.Total.StringFixed(2), issued.String(),
		string(customer.Identity), customer.Number, signed.Digest,
	}, "|") + "|"
	return signed, nil
}

func compress(name string, content []byte) ([]byte, error) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	entry, err := w.Create(name)
	if err == nil {
		_, err = entry.Write(content)
	}
	if err = errors.Join(err, w.Close()); err != nil {
		return nil, fmt.Errorf("comprimir: %w", err)
	}
	return b.Bytes(), nil
}

package sunat

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/keltam-labs/intio/internal/xmlw"
)

const (
	dsNamespace = "http://www.w3.org/2000/09/xmldsig#"
	signatureID = "SignIntio"
	xmlHeader   = `<?xml version="1.0" encoding="UTF-8"?>` + "\n"

	c14nAlgorithm      = "http://www.w3.org/TR/2001/REC-xml-c14n-20010315"
	rsaSHA256Algorithm = "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256"
	sha256Algorithm    = "http://www.w3.org/2001/04/xmlenc#sha256"
	envelopedTransform = dsNamespace + "enveloped-signature"
)

// sign firma el documento (XMLDSig enveloped, RSA-SHA256) y devuelve el XML
// completo y el resumen que va en la representación impresa.
//
// root ya se escribe en forma canónica, así que el resumen del documento sin
// firma es el de sus propios bytes.
func sign(root *xmlw.Node, namespaces []xmlw.Namespace, company Company) (signed []byte, digest string, err error) {
	public, err := company.signingKey()
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(xmlw.Canonical(root, namespaces))
	digest = base64.StdEncoding.EncodeToString(sum[:])

	info := signedInfo(digest)
	infoSum := sha256.Sum256(xmlw.Canonical(info, namespaces))
	value, err := company.Key.Sign(rand.Reader, infoSum[:], crypto.SHA256)
	if err != nil {
		return nil, "", fmt.Errorf("firmar: %w", err)
	}
	if err := rsa.VerifyPKCS1v15(public, crypto.SHA256, infoSum[:], value); err != nil {
		return nil, "", errors.New("firmar: la firma obtenida no corresponde al certificado")
	}

	signature := xmlw.El("ds:Signature",
		info,
		xmlw.Text("ds:SignatureValue", base64.StdEncoding.EncodeToString(value)),
		xmlw.El("ds:KeyInfo", xmlw.El("ds:X509Data",
			xmlw.Text("ds:X509Certificate", base64.StdEncoding.EncodeToString(company.Certificate.Raw)))))
	signature.Attrs = []xmlw.Attr{{Name: "Id", Value: signatureID}}

	// ext:UBLExtensions / ext:UBLExtension / ext:ExtensionContent
	root.Children[0].Children[0].Children[0].Append(signature)
	return append([]byte(xmlHeader), xmlw.Canonical(root, namespaces)...), digest, nil
}

func signedInfo(digest string) *xmlw.Node {
	return xmlw.El("ds:SignedInfo",
		xmlw.Text("ds:CanonicalizationMethod", "", "Algorithm", c14nAlgorithm),
		xmlw.Text("ds:SignatureMethod", "", "Algorithm", rsaSHA256Algorithm),
		&xmlw.Node{Name: "ds:Reference", Attrs: []xmlw.Attr{{Name: "URI", Value: ""}}, Children: []*xmlw.Node{
			xmlw.El("ds:Transforms", xmlw.Text("ds:Transform", "", "Algorithm", envelopedTransform)),
			xmlw.Text("ds:DigestMethod", "", "Algorithm", sha256Algorithm),
			xmlw.Text("ds:DigestValue", digest),
		}})
}

// VerifySignature comprueba la firma de un XML escrito por Intio y devuelve el
// certificado que lo firmó. No revisa la cadena del certificado, y rechaza un
// XML válido escrito por otro programa si no está en forma canónica.
func VerifySignature(signed []byte) (*x509.Certificate, error) {
	document, found := bytes.CutPrefix(signed, []byte(xmlHeader))
	if !found {
		return nil, errors.New("verificar la firma: el XML no lo escribió Intio")
	}
	before, rest, ok := bytes.Cut(document, []byte(`<ds:Signature Id="`+signatureID+`">`))
	signature, after, closed := bytes.Cut(rest, []byte("</ds:Signature>"))
	if !ok || !closed || bytes.Contains(after, []byte("<ds:Signature")) {
		return nil, errors.New("verificar la firma: falta la firma o hay más de una")
	}
	sum := sha256.Sum256(append(bytes.Clone(before), after...))
	digest := base64.StdEncoding.EncodeToString(sum[:])

	infoXML := xmlw.Canonical(signedInfo(digest), nil)
	if !bytes.HasPrefix(signature, infoXML) {
		return nil, errors.New("verificar la firma: el contenido no coincide con su resumen")
	}
	// SignedInfo hereda las declaraciones de la raíz.
	start, _, _ := bytes.Cut(before, []byte(">"))
	_, declared, _ := bytes.Cut(start, []byte(" "))
	canonical := bytes.Replace(infoXML, []byte("<ds:SignedInfo"), append([]byte("<ds:SignedInfo "), declared...), 1)

	value, err := base64Between(signature, "ds:SignatureValue")
	if err != nil {
		return nil, err
	}
	raw, err := base64Between(signature, "ds:X509Certificate")
	if err != nil {
		return nil, err
	}
	certificate, err := x509.ParseCertificate(raw)
	if err != nil {
		return nil, fmt.Errorf("verificar la firma: %w", err)
	}
	public, ok := certificate.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("verificar la firma: el certificado no es RSA")
	}
	infoSum := sha256.Sum256(canonical)
	if err := rsa.VerifyPKCS1v15(public, crypto.SHA256, infoSum[:], value); err != nil {
		return nil, errors.New("verificar la firma: no corresponde al certificado")
	}
	return certificate, nil
}

func base64Between(xml []byte, element string) ([]byte, error) {
	_, rest, _ := bytes.Cut(xml, []byte("<"+element+">"))
	text, _, ok := bytes.Cut(rest, []byte("</"+element+">"))
	if !ok {
		return nil, fmt.Errorf("verificar la firma: falta %s", element)
	}
	value, err := base64.StdEncoding.DecodeString(string(text))
	if err != nil {
		return nil, fmt.Errorf("verificar la firma: %s: %w", element, err)
	}
	return value, nil
}

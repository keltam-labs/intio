package sunat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/internal/xmlw"
)

// Environment es el ambiente de un cliente.
type Environment string

const (
	Simulated  Environment = "simulated"
	Beta       Environment = "beta"
	Production Environment = "production"
)

const (
	productionHost    = "e-factura.sunat.gob.pe"
	betaHost          = "e-beta.sunat.gob.pe"
	productionBill    = "https://" + productionHost + "/ol-ti-itcpfegem/billService"
	productionConsult = "https://" + productionHost + "/ol-it-wsconscpegem/billConsultService"
	// Las retenciones y percepciones tienen su propio servicio.
	productionWithholding = "https://" + productionHost + "/ol-ti-itemision-otroscpe-gem/billService"
	betaWithholding       = "https://" + betaHost + "/ol-ti-itemision-otroscpe-gem-beta/billService"
	betaBill              = "https://" + betaHost + "/ol-ti-itcpfegem-beta/billService"

	defaultTimeout  = 90 * time.Second
	maxResponseSize = 10 << 20
)

// Config configura un cliente. Un cliente tiene un solo ambiente.
type Config struct {
	// Environment es obligatorio: no hay un ambiente por omisión.
	Environment Environment
	// BillURL reemplaza el servicio de envío. Es obligatorio en Simulated, y en
	// Production sirve para usar un OSE.
	BillURL string
	// ConsultURL reemplaza el servicio de consulta de CDR. Beta no lo tiene.
	ConsultURL string
	// WithholdingURL reemplaza el servicio de retenciones y percepciones. Si no
	// se indica y BillURL sí, es BillURL.
	WithholdingURL string
	// WaybillURL y TokenURL reemplazan la API de guías y la que da su token. Van
	// juntas. En Simulated son la de BillURL; Beta no tiene unas conocidas.
	WaybillURL, TokenURL string
	// Transport reemplaza el transporte HTTP.
	Transport http.RoundTripper
	// Timeout es el tiempo de cada llamada; cero es 90 segundos.
	Timeout time.Duration
}

// Client habla con SUNAT. Se puede usar desde varias goroutines y sirve para
// todas las empresas.
type Client struct {
	environment          Environment
	billURL, consultURL  string
	withholdingURL       string
	waybillURL, tokenURL string
	http                 *http.Client

	tokenMu sync.Mutex
	tokens  map[tokenKey]token
}

// NewClient arma un cliente y comprueba que sus direcciones sean del ambiente.
func NewClient(config Config) (*Client, error) {
	c := &Client{environment: config.Environment, billURL: config.BillURL, consultURL: config.ConsultURL, withholdingURL: config.WithholdingURL,
		waybillURL: strings.TrimSuffix(config.WaybillURL, "/"), tokenURL: strings.TrimSuffix(config.TokenURL, "/"), tokens: map[tokenKey]token{}}
	if (c.waybillURL == "") != (c.tokenURL == "") {
		return nil, errors.New("WaybillURL y TokenURL van juntas")
	}
	if c.withholdingURL == "" {
		c.withholdingURL = config.BillURL
	}
	switch config.Environment {
	case Simulated:
		if c.billURL == "" {
			return nil, errors.New("el ambiente simulado necesita BillURL")
		}
		if c.consultURL == "" {
			c.consultURL = c.billURL
		}
		if c.waybillURL == "" {
			c.waybillURL = strings.TrimSuffix(c.billURL, "/")
			c.tokenURL = c.waybillURL
		}
	case Beta:
		if c.billURL == "" {
			c.billURL = betaBill
		}
		if c.withholdingURL == "" {
			c.withholdingURL = betaWithholding
		}
	case Production:
		if c.consultURL == "" && c.billURL == "" {
			c.consultURL = productionConsult
		}
		if c.billURL == "" {
			c.billURL = productionBill
		}
		if c.withholdingURL == "" {
			c.withholdingURL = productionWithholding
		}
		if c.waybillURL == "" {
			c.waybillURL, c.tokenURL = productionWaybill, productionToken
		}
	default:
		return nil, fmt.Errorf("ambiente %q: debe ser simulated, beta o production", config.Environment)
	}
	for _, address := range []string{c.billURL, c.withholdingURL, c.consultURL, c.waybillURL, c.tokenURL} {
		if address == "" {
			continue
		}
		if err := checkURL(config.Environment, address); err != nil {
			return nil, err
		}
	}
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	c.http = &http.Client{
		Transport: config.Transport,
		Timeout:   timeout,
		// Una redirección llevaría las credenciales a otro servidor.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c, nil
}

func checkURL(environment Environment, address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("dirección %q inválida", address)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	sunat := host == "sunat.gob.pe" || strings.HasSuffix(host, ".sunat.gob.pe")
	switch {
	case environment == Simulated && sunat:
		return errors.New("el ambiente simulado no puede usar una dirección de SUNAT")
	case environment == Beta && sunat && host != betaHost:
		return errors.New("el ambiente beta no puede usar una dirección de producción de SUNAT")
	case environment == Production && host == betaHost:
		return errors.New("el ambiente de producción no puede usar la dirección beta de SUNAT")
	case u.Scheme != "https" && (u.Scheme != "http" || environment != Simulated):
		return fmt.Errorf("la dirección %q debe usar https", address)
	}
	return nil
}

// Environment es el ambiente del cliente.
func (c *Client) Environment() Environment { return c.environment }

// CanConsult dice si el ambiente ofrece la consulta de CDR.
func (c *Client) CanConsult() bool { return c.consultURL != "" }

// Timeout es el tiempo máximo de cada llamada.
func (c *Client) Timeout() time.Duration { return c.http.Timeout }

// serviceOf es el servicio que recibe ese tipo de documento.
func (c *Client) serviceOf(kind cpe.Type) string {
	if kind.IsWithholding() || kind == cpe.Reversal {
		return c.withholdingURL
	}
	return c.billURL
}

// SendBill envía una factura, boleta, nota, retención o percepción y devuelve su CDR, que puede ser de
// rechazo. Un error es siempre *Error; su Class dice qué se sabe del envío.
func (c *Client) SendBill(ctx context.Context, company Company, signed Signed) (CDR, error) {
	if signed.RUC != company.RUC {
		return CDR{}, &Error{Class: NotSent, Message: "el comprobante es de otra empresa"}
	}
	var response struct {
		Content string `xml:"Body>sendBillResponse>applicationResponse"`
	}
	body := `<ser:sendBill><fileName>` + xmlw.EscapeText(signed.Name()) + `.zip</fileName><contentFile>` +
		base64.StdEncoding.EncodeToString(signed.ZIP) + `</contentFile></ser:sendBill>`
	if err := c.call(ctx, c.serviceOf(signed.ID.Type), "urn:sendBill", company, body, &response); err != nil {
		return CDR{}, err
	}
	return decodeCDR(response.Content, signed.ID)
}

// SendSummary envía una baja y devuelve su ticket. El resultado se pide después
// con GetStatus.
func (c *Client) SendSummary(ctx context.Context, company Company, signed Signed) (ticket string, err error) {
	if signed.RUC != company.RUC {
		return "", &Error{Class: NotSent, Message: "la baja es de otra empresa"}
	}
	var response struct {
		Ticket string `xml:"Body>sendSummaryResponse>ticket"`
	}
	body := `<ser:sendSummary><fileName>` + xmlw.EscapeText(signed.Name()) + `.zip</fileName><contentFile>` +
		base64.StdEncoding.EncodeToString(signed.ZIP) + `</contentFile></ser:sendSummary>`
	if err := c.call(ctx, c.serviceOf(signed.ID.Type), "urn:sendSummary", company, body, &response); err != nil {
		return "", err
	}
	if ticket = strings.TrimSpace(response.Ticket); ticket == "" {
		return "", &Error{Class: Unknown, Message: "SUNAT respondió sin un ticket"}
	}
	return ticket, nil
}

// ticketProcessing es el código de un ticket que SUNAT todavía procesa.
const ticketProcessing = "98"

// GetStatus pide el resultado de una baja. Se puede repetir. Mientras SUNAT la
// procesa devuelve nil sin error.
func (c *Client) GetStatus(ctx context.Context, company Company, ticket string, id cpe.ID) (*CDR, error) {
	var response struct {
		Code    string `xml:"Body>getStatusResponse>status>statusCode"`
		Content string `xml:"Body>getStatusResponse>status>content"`
	}
	body := `<ser:getStatus><ticket>` + xmlw.EscapeText(ticket) + `</ticket></ser:getStatus>`
	if err := c.call(ctx, c.serviceOf(id.Type), "urn:getStatus", company, body, &response); err != nil {
		return nil, err
	}
	code := strings.TrimSpace(response.Code)
	if strings.TrimLeft(code, "0") == ticketProcessing {
		return nil, nil
	}
	cdr, err := decodeCDR(response.Content, id)
	if err != nil {
		return nil, err
	}
	return &cdr, nil
}

// Status es la respuesta de una consulta de CDR.
type Status struct {
	Code    string
	Message string
	// CDR es nil si SUNAT no entregó la constancia.
	CDR *CDR
}

// ErrNoConsult indica que el ambiente no ofrece la consulta de CDR.
var ErrNoConsult = errors.New("este ambiente no ofrece la consulta de CDR")

// GetStatusCDR pide el CDR de un comprobante ya enviado. No modifica nada, así
// que se puede repetir. Que no haya CDR no demuestra que el comprobante no
// exista: eso lo dice Status.Code.
func (c *Client) GetStatusCDR(ctx context.Context, company Company, id cpe.ID) (Status, error) {
	if c.consultURL == "" {
		return Status{}, ErrNoConsult
	}
	var response struct {
		Code    string `xml:"Body>getStatusCdrResponse>statusCdr>statusCode"`
		Message string `xml:"Body>getStatusCdrResponse>statusCdr>statusMessage"`
		Content string `xml:"Body>getStatusCdrResponse>statusCdr>content"`
	}
	body := fmt.Sprintf(`<ser:getStatusCdr><rucComprobante>%s</rucComprobante><tipoComprobante>%s</tipoComprobante>`+
		`<serieComprobante>%s</serieComprobante><numeroComprobante>%d</numeroComprobante></ser:getStatusCdr>`,
		xmlw.EscapeText(company.RUC), xmlw.EscapeText(string(id.Type)), xmlw.EscapeText(id.Series), id.Number)
	if err := c.call(ctx, c.consultURL, "urn:getStatusCdr", company, body, &response); err != nil {
		return Status{}, err
	}
	status := Status{Code: strings.TrimSpace(response.Code), Message: strings.TrimSpace(response.Message)}
	if strings.TrimSpace(response.Content) == "" {
		if status.Code == "" {
			return Status{}, &Error{Class: Unknown, Message: "SUNAT respondió la consulta vacía"}
		}
		return status, nil
	}
	cdr, err := decodeCDR(response.Content, id)
	if err != nil {
		return status, err
	}
	status.CDR = &cdr
	return status, nil
}

func decodeCDR(content string, id cpe.ID) (CDR, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(content), ""))
	if err != nil || len(raw) == 0 {
		return CDR{}, &Error{Class: Unknown, Message: "SUNAT respondió sin una constancia legible", Cause: err}
	}
	cdr, err := ReadCDR(raw)
	if err != nil {
		return cdr, &Error{Class: Unknown, Message: "SUNAT respondió sin una constancia legible", Cause: err}
	}
	if !sameNumber(cdr.Reference, id) {
		return cdr, &Error{Class: Unknown, Message: fmt.Sprintf("la constancia es de %q, no de %s", cdr.Reference, id)}
	}
	if !cdr.Accepted() && !cdr.Rejected() {
		return cdr, &Error{Class: classOfCode(cdr.Code), Code: cdr.Code, Message: cdr.Description}
	}
	return cdr, nil
}

// sameNumber compara sin contar los ceros a la izquierda del número.
func sameNumber(reference string, id cpe.ID) bool {
	if id.IsVoid() {
		reference = strings.TrimPrefix(reference, string(id.Type)+"-")
	}
	if parts := strings.Split(reference, "-"); id.Type.IsWaybill() && len(parts) > 2 {
		reference = strings.Join(parts[len(parts)-2:], "-")
	}
	series, number, found := strings.Cut(reference, "-")
	n, err := strconv.Atoi(number)
	return found && err == nil && series == id.Series && n == id.Number
}

func (c *Client) call(ctx context.Context, address, action string, company Company, body string, into any) error {
	envelope := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" xmlns:ser="http://service.sunat.gob.pe" ` +
		`xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd">` +
		`<soapenv:Header><wsse:Security><wsse:UsernameToken>` +
		`<wsse:Username>` + xmlw.EscapeText(company.RUC+company.SOLUser) + `</wsse:Username>` +
		`<wsse:Password>` + xmlw.EscapeText(string(company.SOLPassword)) + `</wsse:Password>` +
		`</wsse:UsernameToken></wsse:Security></soapenv:Header>` +
		`<soapenv:Body>` + body + `</soapenv:Body></soapenv:Envelope>`

	// Sin conexión no pudo salir nada; con ella ya no se puede asegurar.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(envelope))
	if err != nil {
		return &Error{Class: NotSent, Message: "armar la petición", Cause: err}
	}
	request.Header.Set("Content-Type", "text/xml; charset=utf-8")
	request.Header.Set("SOAPAction", `"`+action+`"`)

	response, err := c.http.Do(request)
	if err != nil {
		if !connected.Load() {
			return &Error{Class: NotSent, Message: "no se pudo conectar con SUNAT", Cause: err}
		}
		return &Error{Class: Unknown, Message: "SUNAT no respondió", Cause: err}
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, maxResponseSize+1))
	if err != nil {
		return &Error{Class: Unknown, Message: "la respuesta de SUNAT llegó incompleta", Cause: err}
	}
	if len(content) > maxResponseSize {
		return &Error{Class: Unknown, Message: "la respuesta de SUNAT es demasiado grande"}
	}
	if fault := readFault(content); fault != nil {
		return fault
	}
	if response.StatusCode != http.StatusOK {
		return &Error{Class: Unknown, Message: fmt.Sprintf("SUNAT respondió HTTP %d", response.StatusCode)}
	}
	if err := decodeXML(content, into); err != nil {
		return &Error{Class: Unknown, Message: "la respuesta de SUNAT no se entiende", Cause: err}
	}
	return nil
}

func decodeXML(content []byte, into any) error {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	decoder.CharsetReader = charsetReader
	return decoder.Decode(into)
}

var faultCode = regexp.MustCompile(`\d{4}`)

// readFault lee un SOAP Fault, o devuelve nil si no lo hay. El código de SUNAT
// viene en faultcode («soap-env:Client.0102») o, a veces, en faultstring.
func readFault(content []byte) *Error {
	var parsed struct {
		Fault *struct {
			Code    string `xml:"faultcode"`
			Message string `xml:"faultstring"`
		} `xml:"Body>Fault"`
	}
	if decodeXML(content, &parsed) != nil || parsed.Fault == nil {
		return nil
	}
	fault := parsed.Fault
	text := faultCode.FindString(fault.Code)
	message := strings.TrimSpace(fault.Message)
	if text == "" && len(message) == 4 {
		text = faultCode.FindString(message)
	}
	code, _ := strconv.Atoi(text)
	if message == "" || message == text {
		message = "SUNAT no dio el motivo"
	}
	return &Error{Class: classOfCode(code), Code: code, Message: message}
}

package sunat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/keltam-labs/intio/cpe"
)

const (
	productionToken   = "https://api-seguridad.sunat.gob.pe/v1"
	productionWaybill = "https://api-cpe.sunat.gob.pe/v1"
	waybillScope      = "https://api-cpe.sunat.gob.pe"

	defaultTokenLife = time.Hour
	tokenMargin      = time.Minute
)

// ErrNoWaybills indica que el ambiente no ofrece el envío de guías.
var ErrNoWaybills = errors.New("este ambiente no ofrece el envío de guías")

type token struct {
	value   string
	expires time.Time
}

// tokenKey no guarda los secretos: con otros, el token es otro.
type tokenKey [sha256.Size]byte

func tokenKeyOf(c Company) tokenKey {
	return sha256.Sum256(fmt.Appendf(nil, "%q%q%q%q%q", c.RUC, c.SOLUser, string(c.SOLPassword), c.ClientID, string(c.ClientSecret)))
}

// CanSendWaybills dice si el ambiente ofrece el envío de guías.
func (c *Client) CanSendWaybills() bool { return c.waybillURL != "" }

// CheckWaybills comprueba las credenciales de la API de guías, sin enviar nada.
func (c *Client) CheckWaybills(ctx context.Context, company Company) error {
	if !c.CanSendWaybills() {
		return ErrNoWaybills
	}
	c.forget(company)
	_, err := c.token(ctx, company)
	return err
}

// SendWaybill envía una guía y devuelve su ticket. El resultado se pide después
// con WaybillStatus.
func (c *Client) SendWaybill(ctx context.Context, company Company, signed Signed) (ticket string, err error) {
	switch {
	case !c.CanSendWaybills():
		return "", ErrNoWaybills
	case signed.RUC != company.RUC:
		return "", &Error{Class: NotSent, Message: "la guía es de otra empresa"}
	}
	hash := sha256.Sum256(signed.ZIP)
	body, err := json.Marshal(map[string]any{"archivo": map[string]string{
		"nomArchivo": signed.Name() + ".zip",
		"arcGreZip":  base64.StdEncoding.EncodeToString(signed.ZIP),
		"hashZip":    hex.EncodeToString(hash[:]),
	}})
	if err != nil {
		return "", &Error{Class: NotSent, Message: "armar la petición", Cause: err}
	}
	var response struct {
		Ticket string `json:"numTicket"`
	}
	if err := c.rest(ctx, company, http.MethodPost, "/contribuyente/gem/comprobantes/"+signed.Name(), body, &response); err != nil {
		return "", err
	}
	if response.Ticket = strings.TrimSpace(response.Ticket); response.Ticket == "" {
		return "", &Error{Class: Unknown, Message: "SUNAT respondió sin un ticket"}
	}
	return response.Ticket, nil
}

// WaybillStatus pide el resultado de una guía. Se puede repetir. Mientras SUNAT
// la procesa devuelve nil sin error.
func (c *Client) WaybillStatus(ctx context.Context, company Company, ticket string, id cpe.ID) (*CDR, error) {
	if !c.CanSendWaybills() {
		return nil, ErrNoWaybills
	}
	var response struct {
		Code  text   `json:"codRespuesta"`
		CDR   string `json:"arcCdr"`
		Error *struct {
			Number  text   `json:"numError"`
			Message string `json:"desError"`
		} `json:"error"`
	}
	if err := c.rest(ctx, company, http.MethodGet, "/contribuyente/gem/comprobantes/envios/"+url.PathEscape(ticket), nil, &response); err != nil {
		return nil, err
	}
	code := string(response.Code)
	switch {
	case code == ticketProcessing:
		return nil, nil
	case strings.TrimSpace(response.CDR) != "":
		cdr, err := decodeCDR(response.CDR, id)
		if err != nil {
			return nil, err
		}
		return &cdr, nil
	case code == "99" && response.Error != nil:
		number, _ := strconv.Atoi(string(response.Error.Number))
		failure := &Error{Class: classOfCode(number), Code: number, Message: strings.TrimSpace(response.Error.Message)}
		// El ticket terminó sin constancia: la guía no quedó registrada, salvo
		// que la falla sea del propio servicio.
		if failure.Class == Unknown && !failure.Unavailable() {
			failure.Class = Refused
		}
		return nil, failure
	}
	return nil, &Error{Class: Unknown, Message: fmt.Sprintf("SUNAT respondió el ticket con código %q y sin constancia", code)}
}

// text lee un dato que SUNAT manda como texto o como número.
type text string

func (t *text) UnmarshalJSON(raw []byte) error {
	value := strings.TrimSpace(strings.Trim(string(raw), `"`))
	if value == "null" {
		value = ""
	}
	*t = text(value)
	return nil
}

// rest llama a la API de guías. Si SUNAT no admite el token, pide otro y repite
// una sola vez: con un 401 la guía no se procesó.
func (c *Client) rest(ctx context.Context, company Company, method, path string, body []byte, into any) error {
	for try := range 2 {
		value, err := c.token(ctx, company)
		if err != nil {
			return err
		}
		status, content, err := c.fetch(ctx, method, c.waybillURL+path, "application/json", "Bearer "+value, body)
		switch {
		case err != nil:
			return err
		case status == http.StatusUnauthorized && try == 0:
			c.forget(company)
			continue
		case status == http.StatusOK:
			if err := json.Unmarshal(content, into); err != nil {
				return &Error{Class: Unknown, Message: "la respuesta de SUNAT no se entiende", Cause: err}
			}
			return nil
		}
		return restError(status, content)
	}
	panic("inalcanzable")
}

func restError(status int, content []byte) *Error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &Error{Class: Credentials, Message: "SUNAT no autoriza a la empresa a enviar guías"}
	case status == http.StatusTooManyRequests:
		return &Error{Class: NotSent, Message: "SUNAT pide enviar más despacio"}
	}
	failure := &Error{Class: Unknown, Message: fmt.Sprintf("SUNAT respondió HTTP %d", status)}
	if status >= http.StatusInternalServerError {
		return failure
	}
	var parsed struct {
		Code    text   `json:"cod"`
		Message string `json:"msg"`
		Errors  []struct {
			Code    text   `json:"cod"`
			Message string `json:"msg"`
		} `json:"errors"`
	}
	if json.Unmarshal(content, &parsed) != nil {
		return failure
	}
	if len(parsed.Errors) > 0 {
		parsed.Code, parsed.Message = parsed.Errors[0].Code, parsed.Errors[0].Message
	}
	if code, err := strconv.Atoi(string(parsed.Code)); err == nil && code > 0 {
		failure.Code, failure.Class = code, classOfCode(code)
	}
	if message := strings.TrimSpace(parsed.Message); message != "" {
		failure.Message = message
	}
	return failure
}

func (c *Client) forget(company Company) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	delete(c.tokens, tokenKeyOf(company))
}

// token entrega el token de la empresa, nuevo o guardado. Mientras se consigue
// no sale ninguna guía, así que su falla nunca es Unknown.
func (c *Client) token(ctx context.Context, company Company) (string, error) {
	if company.ClientID == "" || company.ClientSecret == "" {
		return "", &Error{Class: Credentials, Message: "faltan las credenciales de la API de guías"}
	}
	key := tokenKeyOf(company)
	c.tokenMu.Lock()
	saved := c.tokens[key]
	c.tokenMu.Unlock()
	if now().Before(saved.expires) {
		return saved.value, nil
	}
	form := url.Values{
		"grant_type": {"password"}, "scope": {waybillScope},
		"client_id": {company.ClientID}, "client_secret": {string(company.ClientSecret)},
		"username": {company.RUC + company.SOLUser}, "password": {string(company.SOLPassword)},
	}
	status, content, err := c.fetch(ctx, http.MethodPost, c.tokenURL+"/clientessol/"+url.PathEscape(company.ClientID)+"/oauth2/token/",
		"application/x-www-form-urlencoded", "", []byte(form.Encode()))
	if err != nil {
		return "", &Error{Class: NotSent, Message: "SUNAT no dio el permiso para enviar guías", Cause: err}
	}
	if status == http.StatusBadRequest || status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", &Error{Class: Credentials, Message: "SUNAT no reconoce el usuario SOL o las credenciales de la API de guías"}
	}
	var response struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
	}
	if status != http.StatusOK || json.Unmarshal(content, &response) != nil || response.Token == "" {
		return "", &Error{Class: NotSent, Message: fmt.Sprintf("SUNAT no dio el permiso para enviar guías: HTTP %d", status)}
	}
	life := time.Duration(response.Expires) * time.Second
	if life <= 0 {
		life = defaultTokenLife
	}
	c.tokenMu.Lock()
	c.tokens[key] = token{response.Token, now().Add(life - tokenMargin)}
	c.tokenMu.Unlock()
	return response.Token, nil
}

// fetch hace una petición. Su error es siempre *Error y no lleva lo enviado.
func (c *Client) fetch(ctx context.Context, method, address, contentType, authorization string, body []byte) (int, []byte, error) {
	// Sin conexión no pudo salir nada; con ella ya no se puede asegurar.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return 0, nil, &Error{Class: NotSent, Message: "armar la petición", Cause: err}
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Accept", "application/json")
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if !connected.Load() {
			return 0, nil, &Error{Class: NotSent, Message: "no se pudo conectar con SUNAT", Cause: err}
		}
		return 0, nil, &Error{Class: Unknown, Message: "SUNAT no respondió", Cause: err}
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, maxResponseSize+1))
	if err != nil {
		return 0, nil, &Error{Class: Unknown, Message: "la respuesta de SUNAT llegó incompleta", Cause: err}
	}
	if len(content) > maxResponseSize {
		return 0, nil, &Error{Class: Unknown, Message: "la respuesta de SUNAT es demasiado grande"}
	}
	return response.StatusCode, content, nil
}

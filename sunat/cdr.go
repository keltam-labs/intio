package sunat

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// CDR es la constancia de recepción de SUNAT.
type CDR struct {
	Reference    string // el comprobante al que responde, como «F001-1532»
	Code         int
	Description  string
	Observations []string
	// QR es la dirección que SUNAT da en la constancia de una guía para su
	// código QR.
	QR string
	// Raw es el archivo tal como llegó. Es la prueba ante SUNAT: guárdalo.
	Raw []byte
}

// Accepted dice si SUNAT aceptó el comprobante, con observaciones o sin ellas.
func (c CDR) Accepted() bool { return c.Code == 0 || c.Code >= 4000 }

// Rejected dice si SUNAT lo rechazó. Un código que no es de aceptación ni de
// rechazo no cierra el comprobante.
func (c CDR) Rejected() bool { return c.Code >= 2000 && c.Code < 4000 }

const (
	maxCDRSize    = 5 << 20
	maxCDREntries = 10
)

// ReadCDR lee un CDR, comprimido o no. Si no se puede leer, el error viene con
// un CDR que conserva Raw.
func ReadCDR(raw []byte) (CDR, error) {
	cdr := CDR{Raw: raw}
	content, err := cdrXML(raw)
	if err != nil {
		return cdr, fmt.Errorf("leer el CDR: %w", err)
	}
	var parsed struct {
		XMLName  xml.Name
		Notes    []string `xml:"Note"`
		Response []struct {
			Reference   string `xml:"Response>ReferenceID"`
			Code        string `xml:"Response>ResponseCode"`
			Description string `xml:"Response>Description"`
			QR          string `xml:"DocumentReference>DocumentDescription"`
		} `xml:"DocumentResponse"`
	}
	decoder := xml.NewDecoder(bytes.NewReader(content))
	decoder.CharsetReader = charsetReader
	if err := decoder.Decode(&parsed); err != nil {
		return cdr, fmt.Errorf("leer el CDR: %w", err)
	}
	if parsed.XMLName.Local != "ApplicationResponse" || len(parsed.Response) == 0 {
		return cdr, errors.New("leer el CDR: no es una constancia de SUNAT")
	}
	response := parsed.Response[0]
	code, err := strconv.Atoi(strings.TrimSpace(response.Code))
	if err != nil || code < 0 {
		return cdr, fmt.Errorf("leer el CDR: código %q", response.Code)
	}
	cdr.Code = code
	cdr.Reference = strings.TrimSpace(response.Reference)
	cdr.Description = strings.TrimSpace(response.Description)
	if qr := strings.TrimSpace(response.QR); strings.HasPrefix(qr, "https://") {
		cdr.QR = qr
	}
	for _, note := range parsed.Notes {
		if note = strings.TrimSpace(note); note != "" {
			cdr.Observations = append(cdr.Observations, note)
		}
	}
	return cdr, nil
}

func cdrXML(raw []byte) ([]byte, error) {
	if !bytes.HasPrefix(raw, []byte("PK")) {
		if len(raw) > maxCDRSize {
			return nil, errors.New("es demasiado grande")
		}
		return raw, nil
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	if len(archive.File) > maxCDREntries {
		return nil, errors.New("el ZIP tiene demasiados archivos")
	}
	for _, file := range archive.File {
		if file.FileInfo().IsDir() || !strings.EqualFold(path.Ext(file.Name), ".xml") {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(reader, maxCDRSize+1))
		reader.Close()
		if err != nil {
			return nil, err
		}
		if len(content) > maxCDRSize {
			return nil, errors.New("es demasiado grande")
		}
		return content, nil
	}
	return nil, errors.New("el ZIP no tiene un XML")
}

// charsetReader agrega ISO-8859-1, que SUNAT todavía usa.
func charsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "utf-8", "us-ascii":
		return input, nil
	case "iso-8859-1", "latin1", "windows-1252":
		content, err := io.ReadAll(input)
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		for _, c := range content {
			b.WriteRune(rune(c))
		}
		return strings.NewReader(b.String()), nil
	}
	return nil, fmt.Errorf("codificación %q no admitida", charset)
}

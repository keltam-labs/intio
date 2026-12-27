package intio

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"reflect"
	"time"

	"github.com/keltam-labs/intio/cpe"
)

// fingerprint resume el contenido de un documento. Omite los campos vacíos: un
// campo nuevo de una versión futura no cambia la huella de lo ya emitido.
func fingerprint(document cpe.Document) string {
	hash := sha256.New()
	writeValue(hash, reflect.ValueOf(document))
	return hex.EncodeToString(hash.Sum(nil))
}

func writeValue(w io.Writer, v reflect.Value) {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	if at, ok := v.Interface().(time.Time); ok {
		fmt.Fprintf(w, "%q", at.UTC().Format(time.RFC3339))
		return
	}
	if text, ok := v.Interface().(fmt.Stringer); ok {
		fmt.Fprintf(w, "%q", text.String())
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		io.WriteString(w, "{")
		for i := range v.NumField() {
			if !empty(v.Field(i)) {
				fmt.Fprintf(w, "%s:", v.Type().Field(i).Name)
				writeValue(w, v.Field(i))
			}
		}
		io.WriteString(w, "}")
	case reflect.Slice:
		io.WriteString(w, "[")
		for i := range v.Len() {
			writeValue(w, v.Index(i))
			io.WriteString(w, ",")
		}
		io.WriteString(w, "]")
	default:
		fmt.Fprintf(w, "%q", fmt.Sprint(v.Interface()))
	}
}

func empty(v reflect.Value) bool {
	if zero, ok := v.Interface().(interface{ IsZero() bool }); ok && v.Kind() != reflect.Pointer {
		return zero.IsZero()
	}
	return v.IsZero() || v.Kind() == reflect.Slice && v.Len() == 0
}

// Package xmlw escribe XML ya en su forma canónica (C14N 1.0 inclusiva, sin
// comentarios). Como el documento nace canónico, firmarlo no necesita volver a
// interpretarlo: los bytes que se resumen son los que se envían.
//
// Solo cubre lo que Intio escribe: los espacios de nombres se declaran en la
// raíz y los atributos no llevan prefijo.
package xmlw

import (
	"bytes"
	"slices"
	"strings"
)

// Node es un elemento con texto o con hijos.
type Node struct {
	Name     string
	Attrs    []Attr
	Text     string
	Children []*Node
}

// Attr es un atributo sin prefijo.
type Attr struct{ Name, Value string }

// Namespace es una declaración; Prefix vacío es el espacio por omisión.
type Namespace struct{ Prefix, URI string }

// El arma un elemento con hijos. Los nil se omiten.
func El(name string, children ...*Node) *Node {
	return &Node{Name: name, Children: slices.DeleteFunc(children, func(n *Node) bool { return n == nil })}
}

// Text arma un elemento con texto. attrs alterna nombre y valor.
func Text(name, text string, attrs ...string) *Node {
	n := &Node{Name: name, Text: text}
	for i := 0; i+1 < len(attrs); i += 2 {
		n.Attrs = append(n.Attrs, Attr{attrs[i], attrs[i+1]})
	}
	return n
}

// Append agrega hijos y omite los nil.
func (n *Node) Append(children ...*Node) {
	for _, child := range children {
		if child != nil {
			n.Children = append(n.Children, child)
		}
	}
}

// Canonical escribe el elemento con las declaraciones dadas en su etiqueta.
func Canonical(n *Node, namespaces []Namespace) []byte {
	var b bytes.Buffer
	write(&b, n, declarations(namespaces))
	return b.Bytes()
}

func declarations(namespaces []Namespace) string {
	sorted := slices.SortedFunc(slices.Values(namespaces), func(a, b Namespace) int { return strings.Compare(a.Prefix, b.Prefix) })
	var b strings.Builder
	for _, ns := range sorted {
		b.WriteString(" xmlns")
		if ns.Prefix != "" {
			b.WriteString(":" + ns.Prefix)
		}
		b.WriteString(`="` + attrEscaper.Replace(ns.URI) + `"`)
	}
	return b.String()
}

func write(b *bytes.Buffer, n *Node, declared string) {
	b.WriteString("<" + n.Name + declared)
	attrs := slices.SortedFunc(slices.Values(n.Attrs), func(a, b Attr) int { return strings.Compare(a.Name, b.Name) })
	for _, attr := range attrs {
		b.WriteString(" " + attr.Name + `="` + attrEscaper.Replace(attr.Value) + `"`)
	}
	b.WriteString(">")
	b.WriteString(textEscaper.Replace(n.Text))
	for _, child := range n.Children {
		write(b, child, "")
	}
	b.WriteString("</" + n.Name + ">")
}

var (
	textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#xD;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;", "\t", "&#x9;", "\n", "&#xA;", "\r", "&#xD;")
)

// EscapeText escapa un texto para ponerlo entre etiquetas.
func EscapeText(s string) string { return textEscaper.Replace(s) }

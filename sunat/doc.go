// Package sunat arma, firma y envía comprobantes a SUNAT, y lee su respuesta.
// No guarda nada: cada llamada recibe lo que necesita.
//
// El camino es [Prepare], que devuelve el XML firmado y el ZIP, y después
// [Client.SendBill]. Un documento se prepara una sola vez: un reintento envía
// el mismo [Signed].
package sunat

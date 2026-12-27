package mcc

import "fmt"

// ecosystems names whose shops and services share a code.
var ecosystems = map[int16]string{3990: "Яндекса", 3991: "Сбера", 3992: "Газпрома"}

// CodeNote explains a code that does not tell what was bought; empty for the
// rest. Payment systems give 3990–3999 to groups of companies: the code says
// whose shop it is, and banks list it in many categories at once.
func CodeNote(code int16) string {
	if code < 3990 || code > 3999 {
		return ""
	}
	whose := "одной из экосистем"
	if name := ecosystems[code]; name != "" {
		whose = "экосистемы " + name
	}
	return fmt.Sprintf("Общий код %s: по нему видно, чей это магазин или сервис, но не что в нём продают. "+
		"Поэтому у кода нет своей категории, и кешбэк зависит от магазина.", whose)
}

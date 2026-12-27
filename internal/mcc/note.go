package mcc

import (
	"fmt"
	"regexp"
	"strconv"
)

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

// inTerminalName matches a code right after an ecosystem's name:
// «GAZPROM*5541*GPN», «RU SBER 6300 SBERBANKINS». Other digits in a terminal's
// name are its number or a contract's.
var inTerminalName = regexp.MustCompile(`(?i)(?:yandex|sber|gazprom)[a-z.]*[ *]+(\d{4})(?:[ *]|$)`)

// CodeInTerminalName finds the code of what the shop sells in the name the
// bank sees it under; 0 when there is none.
func CodeInTerminalName(name string) int16 {
	m := inTerminalName.FindStringSubmatch(name)
	if m == nil {
		return 0
	}
	code, _ := strconv.Atoi(m[1]) // four digits always fit
	if CodeNote(int16(code)) != "" {
		return 0
	}
	return int16(code)
}

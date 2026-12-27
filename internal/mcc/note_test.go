package mcc

import (
	"strings"
	"testing"
)

func TestCodeNote(t *testing.T) {
	for code, want := range map[int16]string{3990: "экосистемы Яндекса", 3992: "экосистемы Газпрома", 3999: "одной из экосистем"} {
		if got := CodeNote(code); !strings.Contains(got, want) {
			t.Errorf("%d: %q does not say %q", code, got, want)
		}
	}
	for _, code := range []int16{742, 3882, 5541} {
		if got := CodeNote(code); got != "" {
			t.Errorf("%d: unexpected note %q", code, got)
		}
	}
}

func TestCodeInTerminalName(t *testing.T) {
	for name, want := range map[string]int16{
		"GAZPROM*5541*GPN SCHELKOVO":               5541,
		"RZ322031RZ32\\RU\\TOWN\\GAZPROM 5541 GPN": 5541,
		"gazprom*7992*tickets":                     7992,
		"39613713 RU SBER 5947 SHOP":               5947,
		"TOWN*yandex*0742*vet":                     742,
		"YANDEX*5411":                              5411,
		"SBER*3991*SHOP":                           0,
		"SBER*39910*SHOP":                          0,
		"SBERMARKET2 Gorod":                        0,
		"MerchantId: 7446":                         0,
		"SHOP 5411":                                0,
		"":                                         0,
	} {
		if got := CodeInTerminalName(name); got != want {
			t.Errorf("%q = %d, want %d", name, got, want)
		}
	}
}

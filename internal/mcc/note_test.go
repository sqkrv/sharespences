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

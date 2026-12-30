package auth

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestLetterLimit(t *testing.T) {
	now := time.Date(2026, 12, 28, 15, 0, 0, 0, moscow)
	ago := func(ds ...time.Duration) (out []time.Time) {
		for _, d := range ds {
			out = append(out, now.Add(-d))
		}
		return out
	}
	const m, h = time.Minute, time.Hour
	for name, c := range map[string]struct {
		sent []time.Time
		now  time.Time
		want string
	}{
		"nothing yet":          {nil, now, ""},
		"a moment ago":         {ago(10 * time.Second), now, "Новый код можно запросить через 1 минуту."},
		"a minute ago":         {ago(m), now, ""},
		"five in an hour":      {ago(38*m, 30*m, 20*m, 10*m, 5*m), now, "Новый код можно запросить через 22 минуты."},
		"six, two of them old": {ago(5*h, 4*h, 38*m, 30*m, 20*m, 10*m), now, ""},
		"both, the longer one": {ago(59*m, 30*m, 20*m, 10*m, 0), now, "Новый код можно запросить через 1 минуту."},
		"ten today":            {ago(9*h, 8*h, 7*h, 6*h, 5*h, 4*h, 3*h, 2*h, 90*m, 80*m), now, string(ErrDailyLetters)},
		"ten, one yesterday":   {ago(16*h, 8*h, 7*h, 6*h, 5*h, 4*h, 3*h, 2*h, 90*m, 80*m), now, ""},
		"after midnight": {
			ago(9*h, 8*h, 7*h, 6*h, 5*h, 4*h, 3*h, 2*h, 90*m, 80*m), time.Date(2026, 12, 29, 0, 0, 0, 0, moscow), "",
		},
	} {
		got := ""
		if err := letterLimit(c.sent, c.now); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestIPLimit(t *testing.T) {
	var l IPLimit
	now := time.Now()
	ip := netip.MustParseAddr
	for range ipRequests {
		if err := l.Allow(ip("2001:db8::1"), now); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Allow(ip("2001:db8::ffff"), now); !errors.Is(err, ErrIPLimit) {
		t.Errorf("another address of the same /64: %v", err)
	}
	if err := l.Allow(ip("2001:db8:0:1::1"), now); err != nil {
		t.Errorf("another network: %v", err)
	}
	if err := l.Allow(ip("2001:db8::1"), now.Add(ipWindow)); err != nil {
		t.Errorf("an hour later: %v", err)
	}
	for range ipRequests + 1 {
		if err := l.Allow(netip.Addr{}, now); err != nil {
			t.Fatalf("an unknown address must not be limited: %v", err)
		}
	}
}

func TestLetter(t *testing.T) {
	for purpose, subject := range map[Purpose]string{
		PurposeRegistration: "Код для регистрации: 012345",
		PurposePassword:     "Код для нового пароля: 012345",
		PurposeAddress:      "Код для новой почты: 012345",
	} {
		m, err := letter(purpose, "anna@example.com", "012345")
		if err != nil {
			t.Fatal(err)
		}
		if m.Subject != subject || m.To != "anna@example.com" || !strings.HasPrefix(m.Text, "012345\n\nВведи этот код") {
			t.Errorf("%s: %+v", purpose, m)
		}
		// Both parts say the same.
		html := strings.ReplaceAll(m.HTML, "\u00a0", " ")
		for _, line := range strings.Split(strings.TrimSpace(m.Text), "\n\n") {
			if !strings.Contains(html, line) {
				t.Errorf("%s: the HTML part lacks %q", purpose, line)
			}
		}
		if strings.Contains(m.HTML, "{{") || strings.Contains(m.HTML, "ZgotmplZ") {
			t.Errorf("%s: the template is not filled in", purpose)
		}
	}
}

func TestValidateEmail(t *testing.T) {
	for in, ok := range map[string]bool{
		"anna@example.com": true, "anna+bank@mail.example.com": true,
		"anna": false, "anna <anna@example.com>": false, "<anna@example.com>": false,
		"anna@example.com, b@example.com": false, "anna@example.com\r\nBcc: b@example.com": false,
		strings.Repeat("a", 250) + "@example.com": false,
	} {
		if got := ValidateEmail(in) == nil; got != ok {
			t.Errorf("ValidateEmail(%q) = %v", in, got)
		}
	}
}

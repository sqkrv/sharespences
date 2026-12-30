package auth

import (
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Identity rules for the three fields a person is known by. Pure functions,
// no DB: the service normalizes first and validates the normalized form, so
// what reaches the database is already the canonical value and every reader
// can compare it with plain equality.
//
// The username is the one string this app asks people to dictate to each other
// («скажи мне свой логин» — friend search matches it exactly and nothing else),
// which is what the rule is shaped around:
//   - lowercase-only, folded rather than rejected — mobile keyboards
//     autocapitalize the first letter, and «Anna» must not become a second
//     account beside «anna»;
//   - Latin letters and digits only, so two visually identical logins cannot
//     exist (Cyrillic «аlice» beside Latin «alice» was an impersonation vector
//     in a module whose whole point is sharing financial data with a named
//     person);
//   - «.» and «_» as interior separators, never leading, trailing, doubled or
//     adjacent — «ivan.» and «ivan..petrov» would be dictated identically to
//     «ivan» and «ivan.petrov»;
//   - a leading letter, which keeps the all-numeric namespace free of collisions
//     with the numeric and UUID identifiers users already carry.
const (
	UsernameMinLen    = 3
	UsernameMaxLen    = 32
	DisplayNameMaxLen = 64
)

// usernamePattern is also mirrored in the SPA as the field's HTML `pattern`
// (web/src/lib.ts) for instant feedback. This side is authoritative.
const usernamePattern = `^[a-z][a-z0-9]*([._][a-z0-9]+)*$`

var usernameRe = regexp.MustCompile(usernamePattern)

// reservedUsernames cannot be registered. Two reasons, both concrete: a заявка
// arriving from «@support» or «@sharespences» is a phishing lever in a feature
// that asks people to grant access to their cards, and a handful of the words
// are values that read as absent rather than as a name once they reach JSON or
// a URL. Matching is on the whole login only — «admin_ivan» is a fine name.
var reservedUsernames = map[string]bool{
	"admin": true, "administrator": true, "moderator": true, "support": true,
	"help": true, "official": true, "team": true, "staff": true,
	"security": true, "system": true, "service": true, "bot": true,
	"sharespences": true, "api": true, "root": true, "me": true,
	"null": true, "undefined": true, "anonymous": true, "deleted": true,
}

var (
	ErrUsernameFormat = fmt.Errorf(
		"логин: от %d до %d символов — строчные латинские буквы и цифры, «.» и «_» внутри, начинается с буквы",
		UsernameMinLen, UsernameMaxLen)
	ErrUsernameReserved = errors.New("этот логин зарезервирован, выбери другой")
	ErrDisplayNameLen   = fmt.Errorf("имя: от 1 до %d символов", DisplayNameMaxLen)
)

// NormalizeUsername canonicalizes what a person typed or pasted. It strips one
// leading «@» because every screen renders the login as «@anna» — that prefix
// is part of what gets copied off the screen and dictated, not part of the name.
func NormalizeUsername(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")
	return strings.ToLower(s)
}

// ValidateUsername checks the normalized form. Uppercase input therefore fails:
// callers normalize first.
func ValidateUsername(s string) error {
	if n := utf8.RuneCountInString(s); n < UsernameMinLen || n > UsernameMaxLen {
		return ErrUsernameFormat
	}
	if !usernameRe.MatchString(s) {
		return ErrUsernameFormat
	}
	if reservedUsernames[s] {
		return ErrUsernameReserved
	}
	return nil
}

// NormalizeDisplayName flattens whitespace and drops anything non-printing.
// The name is rendered inline next to the login in the friends list and in
// CB-06's cards, where a newline or a control character breaks the layout
// rather than the meaning.
func NormalizeDisplayName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = true
		case unicode.IsPrint(r):
			if space && b.Len() > 0 {
				b.WriteRune(' ')
			}
			space = false
			b.WriteRune(r)
		}
		// Non-printing and non-space runes (control chars, zero-width joiners)
		// are dropped outright — they neither separate words nor show up.
	}
	return b.String()
}

// ValidateDisplayName bounds the normalized name in runes: the field is
// Russian, so a byte cap would silently halve it.
func ValidateDisplayName(s string) error {
	if n := utf8.RuneCountInString(s); n < 1 || n > DisplayNameMaxLen {
		return ErrDisplayNameLen
	}
	return nil
}

// NormalizeEmail lowercases the whole address. The domain is case-insensitive
// by RFC 5321 and every provider treats the local part that way too, so
// registering «Foo@x.com» and then signing in as «foo@x.com» must not fail —
// it did, because login matched exactly.
func NormalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidateEmail admits a bare address only. The request schema also takes the
// «Имя <name@example.com>» form, and letters go to what is stored.
func ValidateEmail(s string) error {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || len(s) > 254 {
		return ErrEmailFormat
	}
	return nil
}

// Limits on letters to one address: anyone can ask for a code to anyone's
// address, so these protect a stranger's mailbox. Together with codeAttempts
// they also bound how many codes can be guessed in a day.
const (
	letterPause    = time.Minute
	lettersPerHour = 5
	lettersPerDay  = 10
)

const (
	ErrDailyLetters Refusal = "Слишком много кодов за день. Попробуй завтра."
	ErrEmailFormat  Refusal = "Проверь адрес почты"
)

// WaitError says how long until the next letter may go out.
type WaitError time.Duration

func (e WaitError) Error() string {
	n := int((time.Duration(e) + time.Minute - 1) / time.Minute)
	word := "минут"
	switch {
	case n%10 == 1 && n%100 != 11:
		word = "минуту"
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14):
		word = "минуты"
	}
	return fmt.Sprintf("Новый код можно запросить через %d %s.", n, word)
}

// letterLimit judges a new letter by the ones sent to the same address in the
// last 24 hours. The day is a calendar one, so that «завтра» is true.
func letterLimit(sent []time.Time, now time.Time) error {
	slices.SortFunc(sent, time.Time.Compare)
	from := func(t time.Time) []time.Time {
		i, _ := slices.BinarySearchFunc(sent, t, time.Time.Compare)
		return sent[i:]
	}
	if len(from(startOfDay(now))) >= lettersPerDay {
		return ErrDailyLetters
	}
	var next time.Time
	if n := len(sent); n > 0 {
		next = sent[n-1].Add(letterPause)
	}
	if n := len(from(now.Add(-time.Hour))); n >= lettersPerHour {
		next = slices.MaxFunc([]time.Time{next, sent[len(sent)-lettersPerHour].Add(time.Hour)}, time.Time.Compare)
	}
	if next.After(now) {
		return WaitError(next.Sub(now))
	}
	return nil
}

// moscow is the day everything in the app is counted by.
var moscow = time.FixedZone("MSK", 3*60*60)

func startOfDay(t time.Time) time.Time {
	y, m, d := t.In(moscow).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, moscow)
}

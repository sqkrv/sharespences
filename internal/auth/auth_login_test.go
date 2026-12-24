package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sqkrv/sharespences/internal/db"
)

// An unknown email must cost the same as a wrong password, or the response
// time answers «does this address have an account here?» on its own.
func TestLoginTimingIsFlatForUnknownEmails(t *testing.T) {
	real, err := HashPassword("correcthorsebatterystaple")
	if err != nil {
		t.Fatal(err)
	}

	measure := func(fn func()) time.Duration {
		start := time.Now()
		fn()
		return time.Since(start)
	}
	wrongPassword := measure(func() { VerifyPassword("nope", real) })
	unknownEmail := measure(func() { VerifyPassword("nope", dummyHash) })

	// Same argon2 parameters on both sides, so the two must be the same order
	// of magnitude — the failure this guards against is one of them being ~0.
	ratio := float64(wrongPassword) / float64(unknownEmail)
	if ratio < 0.25 || ratio > 4 {
		t.Fatalf("wrong password %v vs unknown email %v: ratio %.2f, want within 4x", wrongPassword, unknownEmail, ratio)
	}
}

// noRows is a database that knows nobody.
type noRows struct{ db.DBTX }

func (noRows) QueryRow(context.Context, string, ...any) pgx.Row { return noRow{} }

type noRow struct{}

func (noRow) Scan(...any) error { return pgx.ErrNoRows }

// The timing above holds only while Login really hashes for an unknown email:
// with every slot taken it has to wait.
func TestLoginHashesForUnknownEmails(t *testing.T) {
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	done := make(chan error, 1)
	go func() {
		_, err := (&Service{Q: db.New(noRows{})}).Login(context.Background(), "nobody@example.com", "nope")
		done <- err
	}()
	var early bool
	select {
	case err := <-done:
		early = true
		done <- err
	case <-time.After(300 * time.Millisecond):
	}
	for range cap(hashSlots) {
		<-hashSlots
	}
	if early {
		t.Fatal("an unknown email was refused without hashing the password")
	}
	if err := <-done; !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown email: %v, want ErrInvalidCredentials", err)
	}
}

// Every hash in progress holds 64 MiB, so the number in progress is bounded.
func TestPasswordHashingIsBounded(t *testing.T) {
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	done := make(chan string, 2)
	go func() {
		VerifyPassword("nope", dummyHash)
		done <- "sign-in"
	}()
	go func() {
		if _, err := HashPassword("nope"); err != nil {
			t.Error(err)
		}
		done <- "registration"
	}()
	select {
	case who := <-done:
		t.Fatalf("the hash of a %s ran with every slot taken", who)
	case <-time.After(300 * time.Millisecond):
	}
	for range cap(hashSlots) {
		<-hashSlots
	}
	for range 2 {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("a waiting hash never ran")
		}
	}
}

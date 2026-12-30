package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sqkrv/sharespences/internal/db"
)

// Codes by email. A step starts with a letter and ends with the right code;
// only then does anything about an account change.

// Purpose is what a code confirms.
type Purpose string

const (
	PurposeRegistration Purpose = "registration"
	PurposePassword     Purpose = "password"
	PurposeAddress      Purpose = "address"
)

const (
	codeLifetime = 15 * time.Minute
	codeAttempts = 5
	// codeRetention keeps a row while its letters count towards the day's
	// limit. With the hourly cleanup nothing is older than 24 hours.
	codeRetention = 23 * time.Hour
)

// Refusal is an error whose text goes to the person as it is.
type Refusal string

func (r Refusal) Error() string { return string(r) }

const (
	ErrCodeWrong    Refusal = "Код не подошёл, проверь цифры"
	ErrCodeAttempts Refusal = "Слишком много попыток. Запроси новый код."
	ErrCodeExpired  Refusal = "Код устарел. Запроси новый."
	ErrStepClosed   Refusal = "Этот код уже не действует. Начни заново."

	ErrLetterFailed   Refusal = "Не получилось отправить письмо. Попробуй ещё раз."
	ErrServiceLetters Refusal = "Сейчас не можем отправить письмо. Попробуй завтра."

	ErrNoAccount        Refusal = "Аккаунта с такой почтой нет"
	ErrSameEmail        Refusal = "Это и есть твоя почта"
	ErrPasswordMismatch Refusal = "Пароль не подошёл"
)

// Time is the service's clock.
func (s *Service) Time() time.Time {
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	// The database's precision, so that a stored moment equals this one.
	return now.Truncate(time.Microsecond)
}

func newCode() (code, hash string, err error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", "", err
	}
	code = fmt.Sprintf("%06d", n)
	// The slow password hash: a million fast ones would give the code away.
	hash, err = HashPassword(code)
	return code, hash, err
}

// startStep sends the first letter of a step. The row is written first, so
// that the letter counts towards the limits for a request arriving meanwhile.
func (s *Service) startStep(ctx context.Context, purpose Purpose, p db.CreateEmailCodeParams) (db.EmailCode, error) {
	if err := ValidateEmail(p.Email); err != nil {
		return db.EmailCode{}, err
	}
	code, hash, err := newCode()
	if err != nil {
		return db.EmailCode{}, err
	}
	p.Purpose, p.CodeHash = string(purpose), hash
	p.Now = s.Time()
	p.ExpiresAt = p.Now.Add(codeLifetime)
	// Closing the page must not leave a row whose letter was never sent.
	ctx = context.WithoutCancel(ctx)
	var step db.EmailCode
	err = s.countLetter(ctx, p.Email, p.Now, func(q *db.Queries) error {
		step, err = q.CreateEmailCode(ctx, p)
		return err
	})
	if err != nil {
		return db.EmailCode{}, err
	}
	if err := s.send(ctx, purpose, p.Email, code); err != nil {
		return db.EmailCode{}, errors.Join(err, s.Q.DeleteEmailCode(ctx, step.ID))
	}
	return step, nil
}

// Resend replaces the code of an unfinished step with a new one. The step
// keeps its id, so an answer lost on the way back does not strand the person
// with a letter that belongs to nothing. The old code works until the new
// letter is accepted.
func (s *Service) Resend(ctx context.Context, id uuid.UUID) (db.EmailCode, error) {
	step, err := s.Q.GetOpenEmailCode(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.EmailCode{}, ErrStepClosed
	}
	if err != nil {
		return db.EmailCode{}, err
	}
	code, hash, err := newCode()
	if err != nil {
		return db.EmailCode{}, err
	}
	now := s.Time()
	ctx = context.WithoutCancel(ctx)
	err = s.countLetter(ctx, step.Email, now, func(q *db.Queries) error {
		return q.AddLetter(ctx, db.AddLetterParams{ID: id, At: now})
	})
	if err != nil {
		return db.EmailCode{}, err
	}
	if err := s.send(ctx, Purpose(step.Purpose), step.Email, code); err != nil {
		return db.EmailCode{}, errors.Join(err, s.Q.RemoveLetter(ctx, db.RemoveLetterParams{ID: id, At: now}))
	}
	return step, s.Q.ReplaceEmailCode(ctx, db.ReplaceEmailCodeParams{ID: id, CodeHash: hash, ExpiresAt: now.Add(codeLifetime)})
}

// countLetter checks the limits and records a letter in one transaction.
func (s *Service) countLetter(ctx context.Context, email string, now time.Time, record func(*db.Queries) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if err := q.LockEmailCodes(ctx); err != nil {
			return err
		}
		sent, err := q.ListLettersTo(ctx, db.ListLettersToParams{Email: email, Since: now.Add(-24 * time.Hour)})
		if err != nil {
			return err
		}
		if err := letterLimit(sent, now); err != nil {
			return err
		}
		if s.DailyLetters > 0 {
			n, err := q.CountLetters(ctx, startOfDay(now))
			if err != nil {
				return err
			}
			if n >= int64(s.DailyLetters) {
				log.Printf("ERROR: the daily limit of %d letters is reached, no more codes go out today", s.DailyLetters)
				return ErrServiceLetters
			}
		}
		return record(q)
	})
}

func (s *Service) send(ctx context.Context, purpose Purpose, to, code string) error {
	m, err := letter(purpose, to, code)
	if err != nil {
		return err
	}
	if err := s.Mail.Send(ctx, m); err != nil {
		// Without the address: a mail server's answer may repeat it, and that
		// is already more than the log needs.
		log.Printf("letter (%s) not sent: %v", purpose, err)
		return ErrLetterFailed
	}
	return nil
}

// finishStep checks the code and, when it is right, applies the step's change
// in the transaction that closes it.
func (s *Service) finishStep(ctx context.Context, purpose Purpose, id uuid.UUID, code string,
	apply func(q *db.Queries, step db.EmailCode, now time.Time) (db.User, error),
) (db.User, error) {
	step, err := s.Q.GetOpenEmailCode(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && step.Purpose != string(purpose) {
		return db.User{}, ErrStepClosed
	}
	if err != nil {
		return db.User{}, err
	}
	if step, err = s.checkCode(ctx, step, code); err != nil {
		return db.User{}, err
	}
	var u db.User
	now := s.Time()
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		closed, err := q.CloseEmailCode(ctx, db.CloseEmailCodeParams{ID: id, At: now})
		if err != nil {
			return err
		}
		if closed == 0 {
			return ErrStepClosed
		}
		u, err = apply(q, step, now)
		return err
	})
	return u, err
}

func (s *Service) checkCode(ctx context.Context, step db.EmailCode, code string) (db.EmailCode, error) {
	if !s.Time().Before(step.ExpiresAt) {
		return step, ErrCodeExpired
	}
	step, err := s.Q.CountEmailCodeAttempt(ctx, db.CountEmailCodeAttemptParams{ID: step.ID, MaxAttempts: codeAttempts})
	if errors.Is(err, pgx.ErrNoRows) {
		return step, ErrCodeAttempts
	}
	if err != nil {
		return step, err
	}
	if VerifyPassword(code, step.CodeHash) {
		return step, nil
	}
	if step.Attempts >= codeAttempts {
		return step, ErrCodeAttempts
	}
	return step, ErrCodeWrong
}

// StartRegistration checks the fields and sends a code. There is no account
// until FinishRegistration.
//
// The identity fields are normalized before they are stored (see domain.go):
// what lands in the database is the canonical form, which is what makes friend
// search a plain equality match.
func (s *Service) StartRegistration(ctx context.Context, username, displayName, email, password string) (db.EmailCode, error) {
	username = NormalizeUsername(username)
	if err := ValidateUsername(username); err != nil {
		return db.EmailCode{}, err
	}
	displayName = NormalizeDisplayName(displayName)
	if err := ValidateDisplayName(displayName); err != nil {
		return db.EmailCode{}, err
	}
	email = NormalizeEmail(email)
	taken, err := s.Q.TakenIdentity(ctx, db.TakenIdentityParams{Username: username, Email: email})
	if err != nil {
		return db.EmailCode{}, err
	}
	if taken.UsernameTaken || taken.EmailTaken {
		return db.EmailCode{}, TakenError{Username: taken.UsernameTaken, Email: taken.EmailTaken}
	}
	hash, err := HashPassword(password)
	if err != nil {
		return db.EmailCode{}, err
	}
	return s.startStep(ctx, PurposeRegistration, db.CreateEmailCodeParams{
		Email: email, Username: &username, DisplayName: &displayName, PasswordHash: &hash,
	})
}

func (s *Service) FinishRegistration(ctx context.Context, id uuid.UUID, code string) (db.User, error) {
	return s.finishStep(ctx, PurposeRegistration, id, code, func(q *db.Queries, step db.EmailCode, _ time.Time) (db.User, error) {
		u, err := q.CreateUser(ctx, db.CreateUserParams{
			Username: *step.Username, DisplayName: *step.DisplayName, Email: step.Email, PasswordHash: step.PasswordHash,
		})
		return u, asTaken(err)
	})
}

// StartPasswordReset sends a code to an account's address.
func (s *Service) StartPasswordReset(ctx context.Context, email string) (db.EmailCode, error) {
	u, err := s.Q.GetUserByEmail(ctx, NormalizeEmail(email))
	if errors.Is(err, pgx.ErrNoRows) {
		return db.EmailCode{}, ErrNoAccount
	}
	if err != nil {
		return db.EmailCode{}, err
	}
	return s.startStep(ctx, PurposePassword, db.CreateEmailCodeParams{Email: u.Email, UserID: &u.ID})
}

// FinishPasswordReset sets the password and ends every sign-in of the
// account; the caller signs its own browser in again.
func (s *Service) FinishPasswordReset(ctx context.Context, id uuid.UUID, code, password string) (db.User, error) {
	hash, err := HashPassword(password)
	if err != nil {
		return db.User{}, err
	}
	return s.finishStep(ctx, PurposePassword, id, code, func(q *db.Queries, step db.EmailCode, now time.Time) (db.User, error) {
		if err := q.UpdateUserPassword(ctx, db.UpdateUserPasswordParams{ID: *step.UserID, PasswordHash: &hash}); err != nil {
			return db.User{}, err
		}
		if err := q.DeleteUserSessions(ctx, *step.UserID); err != nil {
			return db.User{}, err
		}
		if err := q.CloseUserEmailCodes(ctx, db.CloseUserEmailCodesParams{UserID: *step.UserID, At: now}); err != nil {
			return db.User{}, err
		}
		return q.GetUserByID(ctx, *step.UserID)
	})
}

// StartEmailChange sends a code to the new address; until it is entered the
// old one keeps working. The password is asked for because the address is what
// a password reset goes to: an unlocked phone must not be enough to take the
// account over.
func (s *Service) StartEmailChange(ctx context.Context, id uuid.UUID, email, password string) (db.EmailCode, error) {
	u, err := s.Q.GetUserByID(ctx, id)
	if err != nil {
		return db.EmailCode{}, err
	}
	if u.PasswordHash == nil || !VerifyPassword(password, *u.PasswordHash) {
		return db.EmailCode{}, ErrPasswordMismatch
	}
	email = NormalizeEmail(email)
	if email == u.Email {
		return db.EmailCode{}, ErrSameEmail
	}
	_, err = s.Q.GetUserByEmail(ctx, email)
	if err == nil {
		return db.EmailCode{}, TakenError{Email: true}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return db.EmailCode{}, err
	}
	return s.startStep(ctx, PurposeAddress, db.CreateEmailCodeParams{Email: email, UserID: &id})
}

func (s *Service) FinishEmailChange(ctx context.Context, userID, id uuid.UUID, code string) (db.User, error) {
	step, err := s.Q.GetOpenEmailCode(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (step.UserID == nil || *step.UserID != userID) {
		return db.User{}, ErrStepClosed
	}
	if err != nil {
		return db.User{}, err
	}
	return s.finishStep(ctx, PurposeAddress, id, code, func(q *db.Queries, step db.EmailCode, now time.Time) (db.User, error) {
		u, err := q.UpdateUserEmail(ctx, db.UpdateUserEmailParams{ID: userID, Email: step.Email})
		if err != nil {
			return db.User{}, asTaken(err)
		}
		// A password code already sent to the old address stops working.
		return u, q.CloseUserEmailCodes(ctx, db.CloseUserEmailCodesParams{UserID: userID, At: now})
	})
}

// CleanUpCodes deletes old steps now and then every hour until ctx ends.
func CleanUpCodes(ctx context.Context, q *db.Queries) {
	for {
		if err := q.DeleteOldEmailCodes(ctx, time.Now().Add(-codeRetention)); err != nil && ctx.Err() == nil {
			log.Printf("old email codes not deleted: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

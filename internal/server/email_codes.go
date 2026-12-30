package server

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/alexedwards/scs/v2"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/sqkrv/sharespences/internal/auth"
	"github.com/sqkrv/sharespences/internal/db"
)

// EmailCodeDTO is a step waiting for its code.
type EmailCodeDTO struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email" doc:"where the letter went"`
}

type clientIPKey struct{}

// clientIP finds the address a request came from. Behind a reverse proxy the
// connection is the proxy's, so the address is taken from the header the proxy
// is configured to set. The last value is the one the proxy itself added; the
// earlier ones are whatever the client sent.
func clientIP(header string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if header == "" {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			values := strings.Split(strings.Join(req.Header.Values(header), ","), ",")
			if ip, err := netip.ParseAddr(strings.TrimSpace(values[len(values)-1])); err == nil {
				req = req.WithContext(context.WithValue(req.Context(), clientIPKey{}, ip))
			}
			next.ServeHTTP(w, req)
		})
	}
}

// codeError turns a refusal into an answer. Those about one field name it, so
// that the form can show the text there.
func codeError(err error) error {
	field := func(status int, name, text string) error {
		return huma.NewError(status, text, &huma.ErrorDetail{Location: "body." + name, Message: text})
	}
	var taken auth.TakenError
	var wait auth.WaitError
	switch {
	case errors.As(err, &taken):
		username := &huma.ErrorDetail{Location: "body.username", Message: "Этот логин уже занят"}
		email := &huma.ErrorDetail{Location: "body.email", Message: "Аккаунт с такой почтой уже есть"}
		switch {
		case taken.Username && taken.Email:
			return huma.Error409Conflict(username.Message, username, email)
		case taken.Username:
			return huma.Error409Conflict(username.Message, username)
		default:
			return huma.Error409Conflict(email.Message, email)
		}
	case errors.As(err, &wait):
		return huma.Error429TooManyRequests(wait.Error())
	case errors.Is(err, auth.ErrUsernameFormat), errors.Is(err, auth.ErrUsernameReserved),
		errors.Is(err, auth.ErrDisplayNameLen):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	var r auth.Refusal
	if !errors.As(err, &r) {
		return err
	}
	switch r {
	case auth.ErrCodeWrong, auth.ErrCodeAttempts, auth.ErrCodeExpired:
		return field(http.StatusUnprocessableEntity, "code", r.Error())
	case auth.ErrPasswordMismatch:
		return field(http.StatusUnprocessableEntity, "current_password", r.Error())
	case auth.ErrSameEmail, auth.ErrEmailFormat:
		return field(http.StatusUnprocessableEntity, "email", r.Error())
	case auth.ErrNoAccount:
		return field(http.StatusNotFound, "email", r.Error())
	case auth.ErrStepClosed:
		return huma.Error404NotFound(r.Error())
	case auth.ErrLetterFailed:
		return huma.Error503ServiceUnavailable(r.Error())
	default: // the limits
		return huma.Error429TooManyRequests(r.Error())
	}
}

func registerEmailCodes(api huma.API, sm *scs.SessionManager, svc *auth.Service) {
	type stepOutput = struct{ Body EmailCodeDTO }
	limit := &auth.IPLimit{}
	// start runs one request that sends a letter.
	start := func(ctx context.Context, send func() (db.EmailCode, error)) (*stepOutput, error) {
		ip, _ := ctx.Value(clientIPKey{}).(netip.Addr)
		if err := limit.Allow(ip, svc.Time()); err != nil {
			return nil, codeError(err)
		}
		step, err := send()
		if err != nil {
			return nil, codeError(err)
		}
		return &stepOutput{EmailCodeDTO{ID: step.ID, Email: step.Email}}, nil
	}
	signIn := func(ctx context.Context, u db.User) (*struct{ Body UserDTO }, error) {
		if err := sm.RenewToken(ctx); err != nil {
			return nil, err
		}
		sm.Put(ctx, sessionUserKey, u.ID.String())
		return &struct{ Body UserDTO }{userDTO(u)}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "auth-register", Method: http.MethodPost,
		Path: "/api/v1/auth/register", Summary: "Start a registration: sends a code, creates no account yet", Tags: []string{"auth"},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		// The identity fields are normalized before validation (case folded,
		// whitespace trimmed), so the schema carries loose bounds as a body
		// guard only — auth's domain owns the real rule and its Russian
		// wording. Tighter bounds here would reject values that normalize to
		// something perfectly valid.
		Body struct {
			Username    string `json:"username" minLength:"1" maxLength:"64" doc:"3–32 символа: строчные латинские буквы и цифры, «.» и «_» внутри, начинается с буквы"`
			DisplayName string `json:"display_name" minLength:"1" maxLength:"256" doc:"отображаемое имя, до 64 символов"`
			Email       string `json:"email" format:"email"`
			Password    string `json:"password" minLength:"8"`
		}
	}) (*stepOutput, error) {
		return start(ctx, func() (db.EmailCode, error) {
			return svc.StartRegistration(ctx, in.Body.Username, in.Body.DisplayName, in.Body.Email, in.Body.Password)
		})
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-register-confirm", Method: http.MethodPost,
		Path: "/api/v1/auth/register/confirm", Summary: "Create the account with the emailed code and sign in", Tags: []string{"auth"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body struct {
			ID   uuid.UUID `json:"id"`
			Code string    `json:"code" maxLength:"16"`
		}
	}) (*struct{ Body UserDTO }, error) {
		u, err := svc.FinishRegistration(ctx, in.Body.ID, in.Body.Code)
		if err != nil {
			return nil, codeError(err)
		}
		return signIn(ctx, u)
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-code-resend", Method: http.MethodPost,
		Path: "/api/v1/auth/code/resend", Summary: "Send a new code for an unfinished step; its id stays the same", Tags: []string{"auth"},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		Body struct {
			ID uuid.UUID `json:"id"`
		}
	}) (*stepOutput, error) {
		return start(ctx, func() (db.EmailCode, error) { return svc.Resend(ctx, in.Body.ID) })
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-password-forgot", Method: http.MethodPost,
		Path: "/api/v1/auth/password/forgot", Summary: "Send a code for a new password", Tags: []string{"auth"},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		Body struct {
			Email string `json:"email" format:"email"`
		}
	}) (*stepOutput, error) {
		return start(ctx, func() (db.EmailCode, error) { return svc.StartPasswordReset(ctx, in.Body.Email) })
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-password-reset", Method: http.MethodPost,
		Path:    "/api/v1/auth/password/reset",
		Summary: "Set a new password with the emailed code, sign out every device and sign in this one", Tags: []string{"auth"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			ID          uuid.UUID `json:"id"`
			Code        string    `json:"code" maxLength:"16"`
			NewPassword string    `json:"new_password" minLength:"8"`
		}
	}) (*struct{ Body UserDTO }, error) {
		u, err := svc.FinishPasswordReset(ctx, in.Body.ID, in.Body.Code, in.Body.NewPassword)
		if err != nil {
			return nil, codeError(err)
		}
		return signIn(ctx, u)
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-me-email", Method: http.MethodPost,
		Path: "/api/v1/auth/me/email", Summary: "Send a code to a new address of your account", Tags: []string{"auth"},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		Body struct {
			Email           string `json:"email" format:"email"`
			CurrentPassword string `json:"current_password" minLength:"1"`
		}
	}) (*stepOutput, error) {
		return start(ctx, func() (db.EmailCode, error) {
			return svc.StartEmailChange(ctx, auth.UserID(ctx), in.Body.Email, in.Body.CurrentPassword)
		})
	})

	huma.Register(api, huma.Operation{
		OperationID: "auth-me-email-confirm", Method: http.MethodPost,
		Path: "/api/v1/auth/me/email/confirm", Summary: "Change your address with the emailed code", Tags: []string{"auth"},
	}, func(ctx context.Context, in *struct {
		Body struct {
			ID   uuid.UUID `json:"id"`
			Code string    `json:"code" maxLength:"16"`
		}
	}) (*struct{ Body UserDTO }, error) {
		u, err := svc.FinishEmailChange(ctx, auth.UserID(ctx), in.Body.ID, in.Body.Code)
		if err != nil {
			return nil, codeError(err)
		}
		return &struct{ Body UserDTO }{userDTO(u)}, nil
	})
}

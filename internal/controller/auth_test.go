package controller_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"net/http/httptest"
	"strings"
	"testing"

	"backend/internal/controller"
	"backend/internal/domain"
	"backend/internal/helpers"
	"backend/internal/middleware"
	"backend/internal/service"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"golang.org/x/crypto/bcrypt"
)

// fakeUserRepo returns err (if set) from every DB call, simulating an outage.
type fakeUserRepo struct {
	err        error
	createErr  error
	userExists bool
	hash       string
	// noCredential: the user exists but has no local password row.
	noCredential bool
}

func (f *fakeUserRepo) CreateUserWithPassword(ctx context.Context, email, name, hash string, s domain.Session) (domain.User, error) {
	if f.createErr != nil {
		return domain.User{}, f.createErr
	}
	return domain.User{ID: uuid.New(), Email: email, DisplayName: name}, f.err
}
func (f *fakeUserRepo) GetUserByEmail(ctx context.Context, email string) (domain.User, error) {
	if f.err != nil {
		return domain.User{}, f.err
	}
	if !f.userExists {
		return domain.User{}, domain.ErrUserNotFound
	}
	return domain.User{ID: uuid.New(), Email: email}, nil
}
func (f *fakeUserRepo) GetPasswordHash(ctx context.Context, id uuid.UUID) (string, error) {
	if f.noCredential {
		return "", domain.ErrUserNotFound
	}
	return f.hash, f.err
}
func (f *fakeUserRepo) CreateSession(ctx context.Context, s domain.Session) error { return f.err }
func (f *fakeUserRepo) GetSessionByToken(ctx context.Context, h string) (domain.Session, error) {
	if f.err != nil {
		return domain.Session{}, f.err
	}
	return domain.Session{}, domain.ErrSessionNotFound
}
func (f *fakeUserRepo) RevokeSession(ctx context.Context, h string) error { return f.err }

// A request the client cancelled still gets 503, but must not be logged as an outage.
func TestCancelledRequestNotLogged(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	rec := doJSON(newAuthServer(&fakeUserRepo{err: fmt.Errorf("get session: %w", context.Canceled)}), http.MethodGet, "/protected", "", "tok")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	rec = doJSON(newAuthServer(&fakeUserRepo{err: context.Canceled}), http.MethodPost, "/auth/login", `{"email":"a@b.co","password":"x"}`, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if logs.Len() != 0 {
		t.Fatalf("cancelled requests were logged: %s", logs.String())
	}

	doJSON(newAuthServer(&fakeUserRepo{err: errDBDown}), http.MethodGet, "/protected", "", "tok")
	if logs.Len() == 0 {
		t.Fatal("a real DB error was not logged")
	}
}

var errDBDown =errors.New("dial tcp 10.0.0.4:5432: connect: connection refused (user=hinsight)")

func newAuthServer(repo domain.UserRepository) *echo.Echo {
	e := echo.New()
	e.Validator = helpers.NewValidator()
	svc := service.NewAuthService(repo)
	controller.NewAuthController(e, svc)
	e.Group("").GET("/protected", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, middleware.AuthMiddleware(svc))
	return e
}

func doJSON(e *echo.Echo, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestAuthErrorMapping(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-password"), bcrypt.MinCost)
	const reg = `{"email":"a@b.co","display_name":"Ab","password":"password123"}`
	login := func(pw string) string { return `{"email":"a@b.co","password":"` + pw + `"}` }
	regPw := func(pw string) string { return `{"email":"a@b.co","display_name":"Ab","password":"` + pw + `"}` }

	tests := []struct {
		name       string
		repo       *fakeUserRepo
		method     string
		path, body string
		token      string
		wantStatus int
		wantErr    string
	}{
		{"register duplicate email", &fakeUserRepo{createErr: domain.ErrEmailTaken}, http.MethodPost, "/auth/register", reg, "", 409, "email already used"},
		{"register db down", &fakeUserRepo{createErr: errDBDown}, http.MethodPost, "/auth/register", reg, "", 503, "service unavailable"},
		{"register password too long", &fakeUserRepo{}, http.MethodPost, "/auth/register", regPw(strings.Repeat("a", 80)), "", 400, ""},
		// 25 characters pass the validator's max=72, but are 75 bytes for bcrypt.
		{"register multibyte password too long", &fakeUserRepo{}, http.MethodPost, "/auth/register", regPw(strings.Repeat("€", 25)), "", 400, "password must be at most 72 bytes"},
		{"register ok", &fakeUserRepo{}, http.MethodPost, "/auth/register", reg, "", 201, ""},
		{"login no credential row", &fakeUserRepo{userExists: true, noCredential: true}, http.MethodPost, "/auth/login", login("x"), "", 401, "invalid credentials"},
		{"login unknown email", &fakeUserRepo{}, http.MethodPost, "/auth/login", login("x"), "", 401, "invalid credentials"},
		{"login wrong password", &fakeUserRepo{userExists: true, hash: string(hash)}, http.MethodPost, "/auth/login", login("wrong"), "", 401, "invalid credentials"},
		{"login ok", &fakeUserRepo{userExists: true, hash: string(hash)}, http.MethodPost, "/auth/login", login("correct-password"), "", 200, ""},
		{"login db down", &fakeUserRepo{err: errDBDown}, http.MethodPost, "/auth/login", login("x"), "", 503, "service unavailable"},
		{"session unknown", &fakeUserRepo{}, http.MethodGet, "/protected", "", "tok", 401, "invalid or expired session"},
		{"session db down", &fakeUserRepo{err: errDBDown}, http.MethodGet, "/protected", "", "tok", 503, "service unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := doJSON(newAuthServer(tt.repo), tt.method, tt.path, tt.body, tt.token)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "5432") {
				t.Fatalf("response leaks DB details: %s", rec.Body)
			}
			if tt.wantErr != "" {
				var body map[string]string
				_ = json.Unmarshal(rec.Body.Bytes(), &body)
				if body["error"] != tt.wantErr {
					t.Fatalf("error = %q, want %q", body["error"], tt.wantErr)
				}
			}
		})
	}
}

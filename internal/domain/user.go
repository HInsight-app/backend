package domain

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrUserNotFound is returned by the repository when no user/credential/session
	// row matches. Any other repository error means the database itself failed.
	ErrUserNotFound       = errors.New("user not found")
	ErrSessionNotFound    = errors.New("session not found or expired")
	ErrEmailTaken         = errors.New("email already used")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidSession     = errors.New("invalid or expired session")
	// ErrPasswordTooLong: bcrypt only accepts 72 bytes. The request validator
	// counts characters, so multibyte passwords can still reach this.
	ErrPasswordTooLong = errors.New("password must be at most 72 bytes")
)

type User struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	CreatedAt   time.Time `json:"created_at"`
}

type LocalCredential struct {
	UserID       uuid.UUID `json:"user_id"`
	PasswordHash string    `json:"-"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Session struct {
	ID        uuid.UUID `json:"id"`
	UserID    uuid.UUID `json:"user_id"`
	Token     string    `json:"-"`
	UserAgent string    `json:"user_agent"`
	IPAddress string    `json:"ip_address"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

type UserRepository interface {
	// CreateUserWithPassword creates the user, its credential and its first
	// session in one transaction; session.UserID is filled in by the repository.
	CreateUserWithPassword(ctx context.Context, email, displayName, passwordHash string, session Session) (User, error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	GetPasswordHash(ctx context.Context, userID uuid.UUID) (string, error)
	CreateSession(ctx context.Context, session Session) error
	GetSessionByToken(ctx context.Context, tokenHash string) (Session, error)
	RevokeSession(ctx context.Context, tokenHash string) error
}

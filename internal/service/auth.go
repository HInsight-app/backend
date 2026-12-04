package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"backend/internal/domain"
	request "backend/internal/dto/request"
	response "backend/internal/dto/response"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// dummyHash is used for constant-time comparison when a user is not found,
// preventing email enumeration via timing attacks.
const dummyHash = "$2a$10$xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"

type AuthService interface {
	Register(ctx context.Context, req request.RegisterRequest, userAgent, ipAddress string, remember bool) (response.AuthResponse, error)
	Login(ctx context.Context, req request.LoginRequest, userAgent, ipAddress string, remember bool) (response.AuthResponse, error)
	ValidateSession(ctx context.Context, rawToken string) (domain.Session, error)
	Logout(ctx context.Context, rawToken string) error
}

type authService struct {
	repo domain.UserRepository
}

func NewAuthService(repo domain.UserRepository) AuthService {
	return &authService{repo: repo}
}

func (s *authService) Register(ctx context.Context, req request.RegisterRequest, userAgent, ipAddress string, remember bool) (response.AuthResponse, error) {
	// 1. Hash the password before opening any DB connection
	hashedBytes, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		if errors.Is(err, bcrypt.ErrPasswordTooLong) {
			return response.AuthResponse{}, domain.ErrPasswordTooLong
		}
		return response.AuthResponse{}, errors.New("failed to process password")
	}

	// 2. Create the user and its first session in one transaction, so a
	// failure never leaves an account the client was told wasn't created.
	rawToken, session, err := newSession(uuid.Nil, userAgent, ipAddress, remember)
	if err != nil {
		return response.AuthResponse{}, err
	}
	user, err := s.repo.CreateUserWithPassword(ctx, req.Email, req.DisplayName, string(hashedBytes), session)
	if err != nil {
		// Wrapped so the controller can match domain.ErrEmailTaken (409).
		return response.AuthResponse{}, fmt.Errorf("failed to create user: %w", err)
	}

	return response.AuthResponse{
		User: response.UserResponse{
			ID:          user.ID.String(),
			Email:       user.Email,
			DisplayName: user.DisplayName,
		},
		Token: rawToken, 
	}, nil
}

func (s *authService) Login(ctx context.Context, req request.LoginRequest, userAgent, ipAddress string, remember bool) (response.AuthResponse, error) {
	// 1. Fetch user — keep error generic to avoid exposing whether the email exists.
	// Only a missing row means bad credentials; any other error is a DB failure
	// and must not be reported as 401 (the client would log the user out).
	user, err := s.repo.GetUserByEmail(ctx, req.Email)
	if err != nil {
		if !errors.Is(err, domain.ErrUserNotFound) {
			return response.AuthResponse{}, fmt.Errorf("get user: %w", err)
		}
		// run a dummy bcrypt comparison so the response time is identical
		// whether the email exists or not, preventing timing-based enumeration.
		bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(req.Password))
		return response.AuthResponse{}, domain.ErrInvalidCredentials
	}

	// 2. Fetch stored password hash
	hash, err := s.repo.GetPasswordHash(ctx, user.ID)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			// No local credential: same dummy comparison as above, so timing
			// doesn't reveal that the account exists.
			bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(req.Password))
			return response.AuthResponse{}, domain.ErrInvalidCredentials
		}
		return response.AuthResponse{}, fmt.Errorf("get password hash: %w", err)
	}

	// 3. Compare — bcrypt handles timing safety internally
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)); err != nil {
		return response.AuthResponse{}, domain.ErrInvalidCredentials
	}

	// 4. Generate session token and persist
	rawToken, session, err := newSession(user.ID, userAgent, ipAddress, remember)
	if err != nil {
		return response.AuthResponse{}, err
	}
	if err := s.repo.CreateSession(ctx, session); err != nil {
		return response.AuthResponse{}, fmt.Errorf("failed to create session: %w", err)
	}

	return response.AuthResponse{
		User: response.UserResponse{
			ID:          user.ID.String(),
			Email:       user.Email,
			DisplayName: user.DisplayName,
		},
		Token: rawToken,
	}, nil
}

// ValidateSession hashes the raw token internally before querying, so callers
// never need to know about the hashing scheme and can't accidentally pass the
// wrong value.
func (s *authService) ValidateSession(ctx context.Context, rawToken string) (domain.Session, error) {
	session, err := s.repo.GetSessionByToken(ctx, hashToken(rawToken))
	if err != nil {
		if errors.Is(err, domain.ErrSessionNotFound) {
			return domain.Session{}, domain.ErrInvalidSession
		}
		return domain.Session{}, fmt.Errorf("get session: %w", err)
	}
	return session, nil
}

func (s *authService) Logout(ctx context.Context, rawToken string) error {
	return s.repo.RevokeSession(ctx, hashToken(rawToken))
}

// newSession generates a secure token and the session to persist (holding only
// its hash). It returns the raw token to send to the client. Shared by
// Register and Login.
func newSession(userID uuid.UUID, userAgent, ipAddress string, remember bool) (string, domain.Session, error) {
	rawToken, err := generateSecureToken()
	if err != nil {
		return "", domain.Session{}, err
	}

	duration := 24 * time.Hour
	if remember {
		duration = 7 * 24 * time.Hour
	}
	session := domain.Session{
		UserID:    userID,
		Token:     hashToken(rawToken),
		UserAgent: userAgent,
		IPAddress: ipAddress,
		ExpiresAt: time.Now().UTC().Add(duration),
	}
	return rawToken, session, nil
}

// --- Private Security Helpers ---

// generateSecureToken creates 32 bytes of cryptographically secure randomness.
func generateSecureToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("failed to generate secure token")
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

// hashToken converts the raw token into a SHA-256 hash for database storage.
// The raw token is sent to the client; only this hash is ever persisted.
func hashToken(rawToken string) string {
	hash := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(hash[:])
}

package repository

import (
	"context"
	"errors"
	"log"

	"backend/internal/domain"
	"backend/internal/repository/database"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type userRepository struct {
	db *pgxpool.Pool
	q  *database.Queries
}

func NewUserRepository(db *pgxpool.Pool) domain.UserRepository {
	return &userRepository{
		db: db,
		q:  database.New(db),
	}
}

func (r *userRepository) CreateUserWithPassword(ctx context.Context, email, displayName, passwordHash string, session domain.Session) (domain.User, error) {
	var domainUser domain.User

	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domainUser, err
	}
	defer tx.Rollback(ctx)

	qtx := r.q.WithTx(tx)

	dbUser, err := qtx.CreateUser(ctx, database.CreateUserParams{
		Email:       email,
		DisplayName: displayName,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domainUser, domain.ErrEmailTaken
		}
		return domainUser, err
	}

	err = qtx.CreateLocalCredential(ctx, database.CreateLocalCredentialParams{
		UserID:       dbUser.ID,
		PasswordHash: passwordHash,
	})
	if err != nil {
		return domainUser, err
	}

	// First session in the same transaction: a retry after any failure here
	// finds no user, instead of a 409 for an account the client never got.
	session.UserID = dbUser.ID
	if err := qtx.CreateSession(ctx, sessionParams(session)); err != nil {
		return domainUser, err
	}

	if err := tx.Commit(ctx); err != nil {
		return domainUser, err
	}

	return domain.User{
		ID:          dbUser.ID,
		Email:       dbUser.Email,
		DisplayName: dbUser.DisplayName,
		CreatedAt:   dbUser.CreatedAt.Time,
	}, nil
}

func (r *userRepository) GetUserByEmail(ctx context.Context, email string) (domain.User, error) {
	dbUser, err := r.q.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.User{}, domain.ErrUserNotFound
		}
		return domain.User{}, err
	}

	return domain.User{
		ID:          dbUser.ID,
		Email:       dbUser.Email,
		DisplayName: dbUser.DisplayName,
		CreatedAt:   dbUser.CreatedAt.Time,
	}, nil
}

func (r *userRepository) GetPasswordHash(ctx context.Context, userID uuid.UUID) (string, error) {
	hash, err := r.q.GetPasswordHash(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", domain.ErrUserNotFound
		}
		return "", err
	}

	return hash, nil
}

func (r *userRepository) CreateSession(ctx context.Context, session domain.Session) error {
	err := r.q.CleanupOldSessions(ctx, database.CleanupOldSessionsParams{
		UserID: session.UserID,
		Offset: 2,
	})
	if err != nil {
		log.Printf("failed to cleanup sessions: %v", err)
	}
	return r.q.CreateSession(ctx, sessionParams(session))
}

func sessionParams(session domain.Session) database.CreateSessionParams {
	return database.CreateSessionParams{
		UserID:    session.UserID,
		Token:     session.Token,
		UserAgent: pgtype.Text{String: session.UserAgent, Valid: session.UserAgent != ""},
		IpAddress: pgtype.Text{String: session.IPAddress, Valid: session.IPAddress != ""},
		ExpiresAt: pgtype.Timestamptz{Time: session.ExpiresAt, Valid: true},
	}
}

func (r *userRepository) GetSessionByToken(ctx context.Context, tokenHash string) (domain.Session, error) {
	row, err := r.q.GetSessionByToken(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Session{}, domain.ErrSessionNotFound
		}
		return domain.Session{}, err
	}

	return domain.Session{
		UserID:    row.UserID,
		ExpiresAt: row.ExpiresAt.Time,
	}, nil
}

func (r *userRepository) RevokeSession(ctx context.Context, tokenHash string) error {
	return r.q.DeleteSessionByToken(ctx, tokenHash)
}

package service

import (
	"context"
	"errors"
	"time"
)

var ErrEmailTaken = errors.New("service: email already registered")

var ErrInvalidCredentials = errors.New("service: invalid email or password")

var ErrInvalidToken = errors.New("service: invalid or expired token")

var ErrAccountDisabled = errors.New("service: account disabled")

var ErrAccountLocked = errors.New("service: account temporarily locked")

var ErrWeakPassword = errors.New("service: password must be 8-72 bytes")

const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

type User struct {
	ID           int64
	Email        string
	PasswordHash string
	Plan         string
	Role         string
	QuotaDaily   int
	DisabledAt   *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type UserRepository interface {
	Create(ctx context.Context, user *User) error
	GetByEmail(ctx context.Context, email string) (*User, error)
	GetByID(ctx context.Context, id int64) (*User, error)
	UpdatePasswordHash(ctx context.Context, userID int64, hash string) error
}

type TokenCache interface {
	StoreRefreshToken(ctx context.Context, tokenID string, userID int64, ttl time.Duration, authorizedAt time.Time) error
	ConsumeRefreshToken(ctx context.Context, tokenID string) (int64, error)
	GetLockout(ctx context.Context, email string) (int64, error)
	IncrLockout(ctx context.Context, email string, ttl time.Duration) (int64, error)
	DeleteLockout(ctx context.Context, email string) error
	RevokeAllRefreshTokens(ctx context.Context, userID int64, revokedAt time.Time, ttl time.Duration) error
	StorePasswordReset(ctx context.Context, tokenHash string, userID int64, ttl time.Duration) error
	ConsumePasswordReset(ctx context.Context, tokenHash string) (int64, error)
	DeletePasswordReset(ctx context.Context, userID int64) error
	AcquireResetSlot(ctx context.Context, email string, cooldown, window time.Duration, max int) (bool, error)
	ReleaseResetSlot(ctx context.Context, email string) error
}

type Mailer interface {
	SendPasswordReset(ctx context.Context, to, link string) error
	SendPasswordChanged(ctx context.Context, to string, changedAt time.Time, forgotURL string) error
}

type TokenPair struct {
	AccessToken  string
	RefreshToken string
}

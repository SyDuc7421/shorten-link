package service

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("not found")

var ErrForbiddenURL = errors.New("service: URL targets a forbidden address")

var ErrInvalidExpiry = errors.New("service: expires_at must be in the future")

var ErrInvalidAlias = errors.New("service: alias must be 3-16 characters of A-Z, a-z, 0-9, _ or - and not reserved")

var ErrCodeTaken = errors.New("service: short code already taken")

var ErrLinkDisabled = errors.New("service: link disabled")

var ErrQuotaExceeded = errors.New("service: daily link quota exceeded")

type Quota struct {
	Used     int
	Limit    int
	Disabled bool
}

type Link struct {
	ID            int64
	UserID        int64
	ShortCode     string
	OriginalURL   string
	Clicks        int64
	ExpiresAt     *time.Time
	DisabledAt    *time.Time
	OwnerDisabled bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type LinkRepository interface {
	Create(ctx context.Context, link *Link) error
	GetByCode(ctx context.Context, code string) (*Link, error)
	Delete(ctx context.Context, code string, userID int64) error
	ListByUser(ctx context.Context, userID int64, afterID int64, limit int) ([]*Link, error)
	BatchUpdateClicks(ctx context.Context, counts map[string]int64) error
	QuotaUsage(ctx context.Context, userID, sinceID int64) (Quota, error)
}

type LinkCache interface {
	Get(ctx context.Context, code string) (string, error)
	Set(ctx context.Context, code string, url string, ttl time.Duration) error
	Delete(ctx context.Context, code string) error
	DeleteMany(ctx context.Context, codes []string) error
}

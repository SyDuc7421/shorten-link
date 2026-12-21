package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var ErrSelfDisable = errors.New("service: cannot disable yourself")

var ErrInvalidQuota = errors.New("service: quota_daily must be 0-100000")

var ErrReasonTooLong = errors.New("service: reason must be at most 500 bytes")

var ErrInvalidDays = errors.New("service: days must be 1-90")

const (
	MaxStatsDays     = 90
	DefaultStatsDays = 30
	TopLinksLimit    = 10
)

const (
	MaxQuotaDaily  = 100000
	MaxReasonBytes = 500
	AdminPageSize  = 20
)

type AdminUser struct {
	ID          int64
	Email       string
	Role        string
	QuotaDaily  int
	DisabledAt  *time.Time
	CreatedAt   time.Time
	LinkCount   int64
	LinksToday  int
	TotalClicks int64
}

type AdminLink struct {
	ID              int64
	ShortCode       string
	OriginalURL     string
	Clicks          int64
	DisabledAt      *time.Time
	ExpiresAt       *time.Time
	CreatedAt       time.Time
	OwnerID         int64
	OwnerEmail      string
	OwnerDisabledAt *time.Time
}

type AuditEntry struct {
	ID           int64
	ActorID      int64
	ActorEmail   string
	Action       string
	ResourceType string
	ResourceID   int64
	Metadata     json.RawMessage
	CreatedAt    time.Time
}

type UserFilter struct {
	Query    string
	Status   string
	BeforeID int64
}

type LinkFilter struct {
	Query    string
	Status   string
	UserID   int64
	BeforeID int64
}

type AuditFilter struct {
	ActorID      int64
	ResourceType string
	BeforeID     int64
}

type StatsTotals struct {
	Users, Links, Clicks, DisabledUsers, DisabledLinks int64
}

type DayStats struct {
	Date                       time.Time
	NewUsers, NewLinks, Clicks int64
}

type TopLink struct {
	Code   string
	Clicks int64
}

type Stats struct {
	Totals   StatsTotals
	Daily    []DayStats
	TopLinks []TopLink
}

type AdminRepository interface {
	ListUsers(ctx context.Context, f UserFilter) ([]*AdminUser, error)
	GetUser(ctx context.Context, id, todaySinceID int64) (*AdminUser, error)
	SetUserQuota(ctx context.Context, actorID, userID int64, quota int, reason string) error
	SetUserDisabled(ctx context.Context, actorID, userID int64, disabled bool, reason string) (changed bool, err error)
	LinkCodesByUser(ctx context.Context, userID int64) ([]string, error)
	ListLinks(ctx context.Context, f LinkFilter) ([]*AdminLink, error)
	GetLink(ctx context.Context, code string) (*AdminLink, error)
	SetLinkDisabled(ctx context.Context, actorID int64, code string, disabled bool, reason string) (changed bool, err error)
	DeleteLink(ctx context.Context, actorID int64, code string, reason string) error
	ListAudit(ctx context.Context, f AuditFilter) ([]*AuditEntry, error)
	SetRole(ctx context.Context, actorID int64, email, role string) (changed bool, err error)
	Stats(ctx context.Context, since time.Time) (*Stats, error)
	CreateAdmin(ctx context.Context, u *User) error
}

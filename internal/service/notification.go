package service

import (
	"context"
	"time"
)

const (
	NotificationLinkDisabled    = "link_disabled"
	NotificationLinkEnabled     = "link_enabled"
	NotificationLinkExpiring    = "link_expiring"
	NotificationPasswordChanged = "password_changed"

	RouteLinkDisabled    = "link.disabled"
	RouteLinkEnabled     = "link.enabled"
	RouteLinkExpiring    = "link.expiring"
	RoutePasswordChanged = "user.password_changed"

	ExpiryWarningWindow  = 24 * time.Hour
	NotificationPageSize = 20
)

type NotificationEvent struct {
	DedupeKey  string     `json:"dedupe_key"`
	UserID     int64      `json:"user_id"`
	LinkID     int64      `json:"link_id,omitempty"`
	ShortCode  string     `json:"short_code,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	OccurredAt time.Time  `json:"occurred_at"`
}

func NotificationTypeForRoute(routingKey string) (typ string, ok bool) {
	switch routingKey {
	case RouteLinkDisabled:
		return NotificationLinkDisabled, true
	case RouteLinkEnabled:
		return NotificationLinkEnabled, true
	case RouteLinkExpiring:
		return NotificationLinkExpiring, true
	case RoutePasswordChanged:
		return NotificationPasswordChanged, true
	}
	return "", false
}

type Notification struct {
	ID        int64
	UserID    int64
	Type      string
	LinkID    *int64
	ShortCode *string
	ExpiresAt *time.Time
	ReadAt    *time.Time
	CreatedAt time.Time
}

type ExpiringLink struct {
	ID        int64
	UserID    int64
	ShortCode string
	ExpiresAt time.Time
}

type NotificationRepository interface {
	Insert(ctx context.Context, n *Notification, dedupeKey string) error
	ListByUser(ctx context.Context, userID, beforeID int64, limit int) ([]*Notification, error)
	CountUnread(ctx context.Context, userID int64) (int64, error)
	MarkRead(ctx context.Context, userID, id int64) error
	MarkAllRead(ctx context.Context, userID int64) error
	ExpiringLinks(ctx context.Context, now time.Time, window time.Duration, limit int) ([]ExpiringLink, error)
}

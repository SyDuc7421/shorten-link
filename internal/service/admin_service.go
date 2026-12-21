package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/april/shorten-link/pkg/idgen"
)

type AdminService struct {
	repo   AdminRepository
	users  UserRepository
	cache  LinkCache
	tokens TokenCache
	pub    Publisher
}

func NewAdminService(repo AdminRepository, users UserRepository, cache LinkCache, tokens TokenCache, pub Publisher) *AdminService {
	return &AdminService{repo: repo, users: users, cache: cache, tokens: tokens, pub: pub}
}

func checkReason(reason string) error {
	if len(reason) > MaxReasonBytes {
		return ErrReasonTooLong
	}
	return nil
}

func (s *AdminService) Me(ctx context.Context, userID int64) (*User, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("service: admin me: %w", err)
	}
	return u, nil
}

func (s *AdminService) IsActiveAdmin(ctx context.Context, userID int64) (bool, error) {
	u, err := s.users.GetByID(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("service: admin check: %w", err)
	}
	return u.Role == RoleAdmin && u.DisabledAt == nil, nil
}

func (s *AdminService) ListUsers(ctx context.Context, f UserFilter) ([]*AdminUser, error) {
	users, err := s.repo.ListUsers(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("service: list users: %w", err)
	}
	return users, nil
}

func (s *AdminService) GetUser(ctx context.Context, id int64) (*AdminUser, error) {
	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	u, err := s.repo.GetUser(ctx, id, idgen.MinIDAt(midnight))
	if err != nil {
		return nil, fmt.Errorf("service: get user: %w", err)
	}
	return u, nil
}

func (s *AdminService) SetQuota(ctx context.Context, actorID, userID int64, quota int, reason string) (*AdminUser, error) {
	if quota < 0 || quota > MaxQuotaDaily {
		return nil, ErrInvalidQuota
	}
	if err := checkReason(reason); err != nil {
		return nil, err
	}
	if err := s.repo.SetUserQuota(ctx, actorID, userID, quota, reason); err != nil {
		return nil, fmt.Errorf("service: set quota: %w", err)
	}
	return s.GetUser(ctx, userID)
}

func (s *AdminService) DisableUser(ctx context.Context, actorID, userID int64, reason string) (*AdminUser, error) {
	if actorID == userID {
		return nil, ErrSelfDisable
	}
	if err := checkReason(reason); err != nil {
		return nil, err
	}
	if _, err := s.repo.SetUserDisabled(ctx, actorID, userID, true, reason); err != nil {
		return nil, fmt.Errorf("service: disable user: %w", err)
	}
	if err := s.tokens.RevokeAllRefreshTokens(ctx, userID, time.Now(), refreshTokenTTL); err != nil {
		return nil, fmt.Errorf("service: disable user: revoke sessions: %w", err)
	}
	if err := s.purgeUserLinks(ctx, userID); err != nil {
		return nil, fmt.Errorf("service: disable user: %w", err)
	}
	return s.GetUser(ctx, userID)
}

func (s *AdminService) EnableUser(ctx context.Context, actorID, userID int64, reason string) (*AdminUser, error) {
	if err := checkReason(reason); err != nil {
		return nil, err
	}
	if _, err := s.repo.SetUserDisabled(ctx, actorID, userID, false, reason); err != nil {
		return nil, fmt.Errorf("service: enable user: %w", err)
	}
	if err := s.purgeUserLinks(ctx, userID); err != nil {
		return nil, fmt.Errorf("service: enable user: %w", err)
	}
	return s.GetUser(ctx, userID)
}

func (s *AdminService) purgeUserLinks(ctx context.Context, userID int64) error {
	codes, err := s.repo.LinkCodesByUser(ctx, userID)
	if err != nil {
		return err
	}
	if err := s.cache.DeleteMany(ctx, codes); err != nil {
		return fmt.Errorf("purge cache: %w", err)
	}
	return nil
}

func (s *AdminService) ListLinks(ctx context.Context, f LinkFilter) ([]*AdminLink, error) {
	links, err := s.repo.ListLinks(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("service: list links: %w", err)
	}
	return links, nil
}

func (s *AdminService) DisableLink(ctx context.Context, actorID int64, code, reason string) (*AdminLink, error) {
	return s.setLinkDisabled(ctx, actorID, code, true, reason)
}

func (s *AdminService) EnableLink(ctx context.Context, actorID int64, code, reason string) (*AdminLink, error) {
	return s.setLinkDisabled(ctx, actorID, code, false, reason)
}

func (s *AdminService) setLinkDisabled(ctx context.Context, actorID int64, code string, disabled bool, reason string) (*AdminLink, error) {
	if err := checkReason(reason); err != nil {
		return nil, err
	}
	changed, err := s.repo.SetLinkDisabled(ctx, actorID, code, disabled, reason)
	if err != nil {
		return nil, fmt.Errorf("service: set link disabled: %w", err)
	}
	if err := s.cache.Delete(ctx, code); err != nil {
		return nil, fmt.Errorf("service: set link disabled: purge cache: %w", err)
	}
	link, err := s.repo.GetLink(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("service: set link disabled: %w", err)
	}
	if changed {
		route, prefix := RouteLinkEnabled, "enabled:"
		if disabled {
			route, prefix = RouteLinkDisabled, "disabled:"
		}
		publishAsync(ctx, s.pub, route, NotificationEvent{
			DedupeKey:  prefix + uuid.NewString(),
			UserID:     link.OwnerID,
			LinkID:     link.ID,
			ShortCode:  link.ShortCode,
			OccurredAt: time.Now().UTC(),
		})
	}
	return link, nil
}

func (s *AdminService) DeleteLink(ctx context.Context, actorID int64, code, reason string) error {
	if err := checkReason(reason); err != nil {
		return err
	}
	if err := s.repo.DeleteLink(ctx, actorID, code, reason); err != nil {
		return fmt.Errorf("service: admin delete link: %w", err)
	}
	if err := s.cache.Delete(ctx, code); err != nil {
		return fmt.Errorf("service: admin delete link: purge cache: %w", err)
	}
	return nil
}

func (s *AdminService) Stats(ctx context.Context, days int) (*Stats, error) {
	if days < 1 || days > MaxStatsDays {
		return nil, ErrInvalidDays
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	since := today.AddDate(0, 0, -(days - 1))
	st, err := s.repo.Stats(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("service: stats: %w", err)
	}

	found := make(map[int64]DayStats, len(st.Daily))
	for _, d := range st.Daily {
		found[d.Date.Unix()] = d
	}
	daily := make([]DayStats, days)
	for i := range daily {
		date := since.AddDate(0, 0, i)
		daily[i] = found[date.Unix()]
		daily[i].Date = date
	}
	st.Daily = daily
	return st, nil
}

func (s *AdminService) ListAudit(ctx context.Context, f AuditFilter) ([]*AuditEntry, error) {
	entries, err := s.repo.ListAudit(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("service: list audit: %w", err)
	}
	return entries, nil
}

func (s *AdminService) CreateAdmin(ctx context.Context, id int64, email, password string) (created bool, err error) {
	email = normalizeEmail(email)
	_, err = s.users.GetByEmail(ctx, email)
	if err == nil {
		if _, err := s.SetAdmin(ctx, email, true); err != nil {
			return false, err
		}
		return false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return false, fmt.Errorf("service: create admin lookup: %w", err)
	}

	u, err := newUser(id, email, password)
	if err != nil {
		return false, err
	}
	u.Role = RoleAdmin
	if err := s.repo.CreateAdmin(ctx, u); err != nil {
		return false, fmt.Errorf("service: create admin: %w", err)
	}
	return true, nil
}

func (s *AdminService) SetAdmin(ctx context.Context, email string, admin bool) (bool, error) {
	role := RoleUser
	if admin {
		role = RoleAdmin
	}
	changed, err := s.repo.SetRole(ctx, 0, normalizeEmail(email), role)
	if err != nil {
		return false, fmt.Errorf("service: set admin: %w", err)
	}
	return changed, nil
}

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/april/shorten-link/internal/logger"
	"github.com/april/shorten-link/internal/metrics"
	"github.com/april/shorten-link/pkg/idgen"
)

var ErrInvalidURL = errors.New("service: URL must use http or https scheme")

type Publisher interface {
	Publish(ctx context.Context, routingKey string, payload any) error
}

type NoopPublisher struct{}

func (NoopPublisher) Publish(_ context.Context, _ string, _ any) error { return nil }

const (
	cacheTTL = 24 * time.Hour

	disabledMarker   = "!disabled"
	disabledCacheTTL = 5 * time.Minute
	publishTimeout   = 2 * time.Second
	dnsTimeout       = 2 * time.Second

	maxCodeAttempts = 3
)

type LinkService struct {
	repo  LinkRepository
	cache LinkCache
	gen   *idgen.Generator
	pub   Publisher
}

func NewLinkService(repo LinkRepository, cache LinkCache, gen *idgen.Generator, pub Publisher) *LinkService {
	return &LinkService{repo: repo, cache: cache, gen: gen, pub: pub}
}

func (s *LinkService) Shorten(ctx context.Context, userID int64, rawURL, alias string, expiresAt *time.Time) (*Link, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, ErrInvalidURL
	}

	if alias != "" && aliasProblem(alias) != "" {
		return nil, ErrInvalidAlias
	}

	if expiresAt != nil && !expiresAt.After(time.Now()) {
		return nil, ErrInvalidExpiry
	}

	if err := checkSSRF(ctx, u); err != nil {
		return nil, err
	}

	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	quota, err := s.repo.QuotaUsage(ctx, userID, idgen.MinIDAt(midnight))
	if err != nil {
		return nil, fmt.Errorf("service: shorten: quota: %w", err)
	}
	if quota.Disabled {
		return nil, ErrAccountDisabled
	}
	if quota.Used >= quota.Limit {
		return nil, ErrQuotaExceeded
	}

	link := &Link{
		UserID:      userID,
		OriginalURL: rawURL,
		ExpiresAt:   expiresAt,
	}
	attempts := maxCodeAttempts
	if alias != "" {
		attempts = 1
	}
	for i := 0; ; i++ {
		link.ID = s.gen.NextID()
		link.ShortCode = alias
		if alias == "" {
			link.ShortCode = idgen.ToBase62(link.ID)
		}
		err = s.repo.Create(ctx, link)
		if !errors.Is(err, ErrCodeTaken) || i+1 >= attempts {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("service: shorten: %w", err)
	}
	code := link.ShortCode

	ttl := cacheTTL
	if expiresAt != nil {
		if until := time.Until(*expiresAt); until < ttl {
			ttl = until
		}
	}
	s.cacheSet(ctx, code, rawURL, ttl)

	publishAsync(ctx, s.pub, "link.created", map[string]any{"code": code, "user_id": userID})

	metrics.LinkCreated()
	return link, nil
}

func (s *LinkService) CheckAlias(ctx context.Context, alias string) (available bool, reason string, err error) {
	if reason := aliasProblem(alias); reason != "" {
		return false, reason, nil
	}
	_, err = s.repo.GetByCode(ctx, alias)
	if err == nil {
		return false, "taken", nil
	}
	if errors.Is(err, ErrNotFound) {
		return true, "", nil
	}
	return false, "", fmt.Errorf("service: check alias: %w", err)
}

var aliasPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,16}$`)

var reservedAliases = []string{"api", "docs", "healthz", "metrics"}

func aliasProblem(alias string) string {
	if !aliasPattern.MatchString(alias) {
		return "invalid"
	}
	for _, r := range reservedAliases {
		if strings.EqualFold(alias, r) {
			return "reserved"
		}
	}
	return ""
}

func (s *LinkService) Resolve(ctx context.Context, code string) (_ string, err error) {
	defer func() { metrics.Redirect(redirectOutcome(err)) }()

	rawURL, cacheErr := s.cache.Get(ctx, code)
	switch {
	case cacheErr == nil:
		metrics.CacheHit()
	case errors.Is(cacheErr, ErrNotFound):
		metrics.CacheMiss()
	default:
		metrics.CacheError()
	}
	if cacheErr == nil {
		if rawURL == disabledMarker {
			return "", ErrLinkDisabled
		}
		publishAsync(ctx, s.pub, "link.clicked", map[string]any{"code": code})
		return rawURL, nil
	}

	link, err := s.repo.GetByCode(ctx, code)
	if err != nil {
		return "", fmt.Errorf("service: resolve: %w", err)
	}
	if link.DisabledAt != nil || link.OwnerDisabled {
		s.cacheSet(ctx, code, disabledMarker, disabledCacheTTL)
		return "", ErrLinkDisabled
	}
	if link.ExpiresAt != nil && time.Now().After(*link.ExpiresAt) {
		return "", ErrNotFound
	}

	ttl := cacheTTL
	if link.ExpiresAt != nil {
		if until := time.Until(*link.ExpiresAt); until < ttl {
			ttl = until
		}
	}
	s.cacheSet(ctx, code, link.OriginalURL, ttl)
	publishAsync(ctx, s.pub, "link.clicked", map[string]any{"code": code})

	return link.OriginalURL, nil
}

func redirectOutcome(err error) string {
	switch {
	case err == nil:
		return "found"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrLinkDisabled):
		return "disabled"
	default:
		return "error"
	}
}

func (s *LinkService) Delete(ctx context.Context, code string, userID int64) error {
	if err := s.repo.Delete(ctx, code, userID); err != nil {
		return fmt.Errorf("service: delete: %w", err)
	}
	if err := s.cache.Delete(ctx, code); err != nil {
		logger.FromContext(ctx).Warn("cache delete", zap.String("code", code), zap.Error(err))
	}
	return nil
}

func (s *LinkService) cacheSet(ctx context.Context, code, value string, ttl time.Duration) {
	if err := s.cache.Set(ctx, code, value, ttl); err != nil {
		logger.FromContext(ctx).Warn("cache set", zap.String("code", code), zap.Error(err))
	}
}

func (s *LinkService) ListByUser(ctx context.Context, userID int64, afterID int64, limit int) ([]*Link, error) {
	links, err := s.repo.ListByUser(ctx, userID, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("service: list by user: %w", err)
	}
	return links, nil
}

var privateRanges = func() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8", // "this network"; 0.0.0.0 reaches localhost on Linux
		"10.0.0.0/8",
		"100.64.0.0/10",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"::/128",
		"::1/128",
		"fe80::/10",
		"fc00::/7",
	}
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, _ := net.ParseCIDR(c)
		nets = append(nets, n)
	}
	return nets
}()

func checkSSRF(ctx context.Context, u *url.URL) error {
	host := u.Hostname()
	if host == "" || host == "localhost" {
		return ErrForbiddenURL
	}
	ip := net.ParseIP(host)
	if ip == nil {
		ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
		defer cancel()
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return ErrInvalidURL
		}
		for _, a := range addrs {
			if isPrivate(a.IP) {
				return ErrForbiddenURL
			}
		}
		return nil
	}
	if isPrivate(ip) {
		return ErrForbiddenURL
	}
	return nil
}

func isPrivate(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, r := range privateRanges {
		if r.Contains(ip) {
			return true
		}
	}
	return false
}

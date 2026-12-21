package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"

	"github.com/april/shorten-link/internal/logger"
	"github.com/april/shorten-link/internal/metrics"
	"github.com/april/shorten-link/pkg/idgen"
)

const (
	accessTokenTTL  = 15 * time.Minute
	refreshTokenTTL = 7 * 24 * time.Hour
	bcryptCost      = 12
	lockoutMax      = 5
	lockoutTTL      = 15 * time.Minute
	minPasswordLen  = 8
	maxPasswordLen  = 72 // bcrypt input limit

	resetTokenTTL       = 30 * time.Minute
	resetCooldown       = time.Minute
	resetMailWindow     = 24 * time.Hour
	resetMailsPerWindow = 5
	resetWorkTimeout    = 10 * time.Second
	revokeAttempts      = 3
)

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password"), bcryptCost)

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

type AuthService struct {
	users      UserRepository
	tokens     TokenCache
	gen        *idgen.Generator
	privateKey *rsa.PrivateKey
	publicKey  *rsa.PublicKey
	mailer     Mailer
	resetURL   *url.URL
	forgotURL  string
	pub        Publisher
}

func NewAuthService(
	users UserRepository,
	tokens TokenCache,
	gen *idgen.Generator,
	privateKey *rsa.PrivateKey,
	publicKey *rsa.PublicKey,
	mailer Mailer,
	resetURL *url.URL,
	pub Publisher,
) *AuthService {
	forgot := *resetURL
	forgot.RawQuery, forgot.Fragment = "", ""
	forgot.Path = path.Join(path.Dir(strings.TrimSuffix(forgot.Path, "/")), "forgot-password")
	forgot.RawPath = ""
	return &AuthService{
		users:      users,
		tokens:     tokens,
		gen:        gen,
		privateKey: privateKey,
		publicKey:  publicKey,
		mailer:     mailer,
		resetURL:   resetURL,
		forgotURL:  forgot.String(),
		pub:        pub,
	}
}

func newUser(id int64, email, password string) (*User, error) {
	if err := validatePassword(password); err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return nil, fmt.Errorf("service: hash password: %w", err)
	}
	return &User{
		ID:           id,
		Email:        email,
		PasswordHash: string(hash),
		Plan:         "free",
		Role:         RoleUser,
		QuotaDaily:   100,
	}, nil
}

func (s *AuthService) Register(ctx context.Context, email, password string) (*TokenPair, error) {
	email = normalizeEmail(email)
	if err := validatePassword(password); err != nil {
		return nil, err
	}

	if _, err := s.users.GetByEmail(ctx, email); err == nil {
		return nil, ErrEmailTaken
	} else if !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("service: register lookup: %w", err)
	}

	user, err := newUser(s.gen.NextID(), email, password)
	if err != nil {
		return nil, err
	}
	if err := s.users.Create(ctx, user); err != nil {
		return nil, fmt.Errorf("service: register create: %w", err)
	}

	return s.issueTokenPair(ctx, user.ID, time.Now())
}

func (s *AuthService) Login(ctx context.Context, email, password string) (*TokenPair, error) {
	pair, err := s.login(ctx, email, password)
	switch {
	case err == nil:
		metrics.Login("ok")
	case errors.Is(err, ErrAccountLocked):
		metrics.Login("locked")
	case errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrAccountDisabled):
		metrics.Login("fail")
	default:
		metrics.Login("error")
	}
	return pair, err
}

func (s *AuthService) login(ctx context.Context, email, password string) (*TokenPair, error) {
	authorizedAt := time.Now()
	email = normalizeEmail(email)

	failures, err := s.tokens.GetLockout(ctx, email)
	if err != nil {
		return nil, fmt.Errorf("service: login lockout lookup: %w", err)
	}
	if failures >= lockoutMax {
		return nil, ErrAccountLocked
	}

	user, err := s.users.GetByEmail(ctx, email)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("service: login lookup: %w", err)
	}

	hash := dummyHash
	if user != nil {
		hash = []byte(user.PasswordHash)
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(password)); err != nil || user == nil {
		count, _ := s.tokens.IncrLockout(ctx, email, lockoutTTL)
		if count >= lockoutMax {
			return nil, ErrAccountLocked
		}
		return nil, ErrInvalidCredentials
	}

	if err := s.tokens.DeleteLockout(ctx, email); err != nil {
		logger.FromContext(ctx).Warn("delete lockout", zap.Error(err))
	}
	if user.DisabledAt != nil {
		return nil, ErrAccountDisabled
	}
	pair, err := s.issueTokenPair(ctx, user.ID, authorizedAt)
	if errors.Is(err, ErrInvalidToken) {
		return nil, ErrInvalidCredentials
	}
	return pair, err
}

func (s *AuthService) Refresh(ctx context.Context, refreshToken string) (*TokenPair, error) {
	tokenID, err := s.parseRefreshToken(refreshToken)
	if err != nil {
		return nil, ErrInvalidToken
	}

	authorizedAt := time.Now()

	userID, err := s.tokens.ConsumeRefreshToken(ctx, tokenID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("service: refresh consume: %w", err)
	}

	user, err := s.users.GetByID(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("service: refresh user lookup: %w", err)
	}
	if user.DisabledAt != nil {
		return nil, ErrInvalidToken
	}

	return s.issueTokenPair(ctx, userID, authorizedAt)
}

func (s *AuthService) RequestPasswordReset(ctx context.Context, email string) {
	email = normalizeEmail(email)
	log := logger.FromContext(ctx)
	s.runAsync(func(ctx context.Context) {
		if err := s.sendResetLink(ctx, email); err != nil {
			log.Error("password reset request", zap.Error(err))
		}
	})
}

func (s *AuthService) sendResetLink(ctx context.Context, email string) error {
	user, err := s.users.GetByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("service: reset lookup: %w", err)
	}

	ok, err := s.tokens.AcquireResetSlot(ctx, email, resetCooldown, resetMailWindow, resetMailsPerWindow)
	if err != nil {
		return fmt.Errorf("service: reset slot: %w", err)
	}
	if !ok {
		return nil
	}

	token, err := newResetToken()
	if err == nil {
		err = s.tokens.StorePasswordReset(ctx, hashResetToken(token), user.ID, resetTokenTTL)
	}
	if err != nil {
		if relErr := s.tokens.ReleaseResetSlot(ctx, email); relErr != nil {
			err = errors.Join(err, relErr)
		}
		return fmt.Errorf("service: store reset token: %w", err)
	}

	return s.mailer.SendPasswordReset(ctx, email, s.resetLink(token))
}

func (s *AuthService) ResetPassword(ctx context.Context, token, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}

	userID, err := s.tokens.ConsumePasswordReset(ctx, hashResetToken(token))
	if errors.Is(err, ErrNotFound) {
		return ErrInvalidToken
	}
	if err != nil {
		return fmt.Errorf("service: consume reset token: %w", err)
	}

	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("service: reset load user: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return fmt.Errorf("service: hash password: %w", err)
	}

	if err := s.tokens.RevokeAllRefreshTokens(ctx, userID, time.Now(), refreshTokenTTL); err != nil {
		return fmt.Errorf("service: revoke sessions: %w", err)
	}
	if err := s.users.UpdatePasswordHash(ctx, userID, string(hash)); err != nil {
		return fmt.Errorf("service: update password: %w", err)
	}
	now := time.Now().UTC()
	publishAsync(ctx, s.pub, RoutePasswordChanged, NotificationEvent{
		DedupeKey:  "password:" + uuid.NewString(),
		UserID:     userID,
		OccurredAt: now,
	})
	s.runAsync(func(ctx context.Context) {
		_ = s.mailer.SendPasswordChanged(ctx, user.Email, now, s.forgotURL)
	})

	var revokeErr error
	for range revokeAttempts {
		if revokeErr = s.tokens.RevokeAllRefreshTokens(ctx, userID, time.Now(), refreshTokenTTL); revokeErr == nil {
			break
		}
	}
	if revokeErr != nil {
		return fmt.Errorf("service: revoke sessions after password change: %w", revokeErr)
	}

	log := logger.FromContext(ctx)
	if err := s.tokens.DeleteLockout(ctx, user.Email); err != nil {
		log.Warn("delete lockout", zap.Error(err))
	}
	if err := s.tokens.DeletePasswordReset(ctx, userID); err != nil {
		log.Warn("delete password reset", zap.Error(err))
	}
	return nil
}

func newResetToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashResetToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *AuthService) resetLink(token string) string {
	u := *s.resetURL
	u.RawQuery = url.Values{"token": {token}}.Encode()
	return u.String()
}

func ParseResetURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("PASSWORD_RESET_URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("PASSWORD_RESET_URL %q must be an absolute http(s) URL", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("PASSWORD_RESET_URL %q must not have a query or fragment; ?token= is appended", raw)
	}
	return u, nil
}

func validatePassword(password string) error {
	if len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return ErrWeakPassword
	}
	return nil
}

func (s *AuthService) runAsync(work func(ctx context.Context)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), resetWorkTimeout)
		defer cancel()
		work(ctx)
	}()
}

func (s *AuthService) issueTokenPair(ctx context.Context, userID int64, authorizedAt time.Time) (*TokenPair, error) {
	accessToken, err := s.signAccessToken(userID)
	if err != nil {
		return nil, fmt.Errorf("service: sign access token: %w", err)
	}

	tokenID := uuid.NewString()
	refreshToken, err := s.signRefreshToken(tokenID)
	if err != nil {
		return nil, fmt.Errorf("service: sign refresh token: %w", err)
	}

	err = s.tokens.StoreRefreshToken(ctx, tokenID, userID, refreshTokenTTL, authorizedAt)
	if errors.Is(err, ErrInvalidToken) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("service: store refresh token: %w", err)
	}

	return &TokenPair{AccessToken: accessToken, RefreshToken: refreshToken}, nil
}

func (s *AuthService) signAccessToken(userID int64) (string, error) {
	claims := jwt.MapClaims{
		"sub": strconv.FormatInt(userID, 10),
		"exp": time.Now().Add(accessTokenTTL).Unix(),
		"iat": time.Now().Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(s.privateKey)
}

func (s *AuthService) signRefreshToken(tokenID string) (string, error) {
	claims := jwt.MapClaims{
		"jti": tokenID,
		"exp": time.Now().Add(refreshTokenTTL).Unix(),
		"iat": time.Now().Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(s.privateKey)
}

func (s *AuthService) parseRefreshToken(tokenStr string) (string, error) {
	token, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return s.publicKey, nil
	})
	if err != nil || !token.Valid {
		return "", ErrInvalidToken
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return "", ErrInvalidToken
	}
	jti, ok := claims["jti"].(string)
	if !ok || jti == "" {
		return "", ErrInvalidToken
	}
	return jti, nil
}

func (s *AuthService) ParseAccessToken(tokenStr string) (int64, error) {
	token, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return s.publicKey, nil
	})
	if err != nil || !token.Valid {
		return 0, ErrInvalidToken
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return 0, ErrInvalidToken
	}
	sub, err := claims.GetSubject()
	if err != nil || sub == "" {
		return 0, ErrInvalidToken
	}
	userID, err := strconv.ParseInt(sub, 10, 64)
	if err != nil {
		return 0, ErrInvalidToken
	}
	return userID, nil
}

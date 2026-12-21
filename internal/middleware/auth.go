package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/april/shorten-link/internal/ctxkey"
)

type TokenParser interface {
	ParseAccessToken(token string) (int64, error)
}

func JWTAuth(parser TokenParser) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := r.Header.Get("Authorization")
			if strings.HasPrefix(header, "Bearer ") {
				token := strings.TrimPrefix(header, "Bearer ")
				if userID, err := parser.ParseAccessToken(token); err == nil {
					r = r.WithContext(ctxkey.SetUserID(r.Context(), userID))
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := ctxkey.UserID(r.Context()); !ok {
			w.Header().Set("Content-Type", "application/json")
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type AdminChecker interface {
	IsActiveAdmin(ctx context.Context, userID int64) (bool, error)
}

func RequireAdmin(checker AdminChecker) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID, ok := ctxkey.UserID(r.Context())
			if !ok {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			isAdmin, err := checker.IsActiveAdmin(r.Context(), userID)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "failed to check permissions")
				return
			}
			if !isAdmin {
				writeJSONError(w, http.StatusForbidden, "forbidden")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

type TokenParserFunc func(token string) (int64, error)

func (f TokenParserFunc) ParseAccessToken(token string) (int64, error) {
	return f(token)
}

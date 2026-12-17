package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type ctxKey string

const userCtxKey ctxKey = "auth_user"

// Claims represents authenticated dashboard/management API user identity.
type Claims struct {
	UserID string `json:"userId"`
	Email  string `json:"email"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	jwt.RegisteredClaims
}

// Manager handles password hashing and JWT token issuing/verification.
type Manager struct {
	secret      []byte
	adminAPIKey string
}

// NewManager creates an auth Manager.
func NewManager(jwtSecret, adminAPIKey string) *Manager {
	if jwtSecret == "" {
		jwtSecret = "dev-secret-change-in-production"
	}
	return &Manager{
		secret:      []byte(jwtSecret),
		adminAPIKey: adminAPIKey,
	}
}

// HashPassword produces a salted SHA-256 HMAC password hash.
func HashPassword(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	saltHex := hex.EncodeToString(salt)
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(password))
	return saltHex + ":" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyPassword compares a plaintext password against a stored salted hash.
func VerifyPassword(password, stored string) bool {
	parts := strings.SplitN(stored, ":", 2)
	if len(parts) != 2 {
		return false
	}
	salt, err := hex.DecodeString(parts[0])
	if err != nil {
		return false
	}
	expected, err := hex.DecodeString(parts[1])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(password))
	actual := mac.Sum(nil)
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// IssueToken creates a signed JWT valid for 24 hours.
func (m *Manager) IssueToken(userID, email, name, role string) (string, error) {
	now := time.Now().UTC()
	claims := Claims{
		UserID: userID,
		Email:  email,
		Name:   name,
		Role:   role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(24 * time.Hour)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(m.secret)
}

// VerifyToken validates a Bearer JWT or configured Admin API Key.
func (m *Manager) VerifyToken(tokenStr string) (*Claims, error) {
	if tokenStr == "" {
		return nil, errors.New("missing token")
	}
	if m.adminAPIKey != "" && subtle.ConstantTimeCompare([]byte(tokenStr), []byte(m.adminAPIKey)) == 1 {
		return &Claims{
			UserID: "api-key-admin",
			Email:  "automation@featureflags.dev",
			Name:   "Automation API Key",
			Role:   "admin",
		}, nil
	}
	parsed, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return m.secret, nil
	})
	if err != nil {
		return nil, err
	}
	claims, ok := parsed.Claims.(*Claims)
	if !ok || !parsed.Valid {
		return nil, errors.New("invalid token")
	}
	return claims, nil
}

// WithClaims stores Claims into context.
func WithClaims(ctx context.Context, c *Claims) context.Context {
	return context.WithValue(ctx, userCtxKey, c)
}

// FromContext extracts Claims from context.
func FromContext(ctx context.Context) (*Claims, bool) {
	c, ok := ctx.Value(userCtxKey).(*Claims)
	return c, ok
}

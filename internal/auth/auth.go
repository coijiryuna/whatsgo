package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"database/sql"

	"golang.org/x/crypto/bcrypt"
)

const (
	// CookieName adalah nama cookie sesi dashboard.
	CookieName = "wa_dashboard_session"
)

var errInvalidToken = errors.New("token sesi tidak valid")

// UserStore menyimpan kredensial dashboard di PostgreSQL.
type UserStore struct {
	db *sql.DB
}

// NewUserStore membuat instance UserStore.
func NewUserStore(db *sql.DB) *UserStore {
	return &UserStore{db: db}
}

// EnsureSchema membuat tabel dashboard_users bila belum tersedia.
func (s *UserStore) EnsureSchema(ctx context.Context) error {
	const query = `
		CREATE TABLE IF NOT EXISTS dashboard_users (
			id            BIGSERIAL PRIMARY KEY,
			username      TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			role          TEXT NOT NULL DEFAULT 'user',
			created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE dashboard_users ADD COLUMN IF NOT EXISTS role TEXT NOT NULL DEFAULT 'user';
	`
	if _, err := s.db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("gagal membuat tabel dashboard_users: %w", err)
	}
	return nil
}

// Count mengembalikan jumlah user dashboard yang tersimpan.
func (s *UserStore) Count(ctx context.Context) (int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dashboard_users;`).Scan(&total); err != nil {
		return 0, fmt.Errorf("gagal menghitung user dashboard: %w", err)
	}
	return total, nil
}

// UpsertAdmin membuat atau memperbarui password user admin.
func (s *UserStore) UpsertAdmin(ctx context.Context, username, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("gagal membuat hash password: %w", err)
	}

	const query = `
		INSERT INTO dashboard_users (username, password_hash, role)
		VALUES ($1, $2, 'admin')
		ON CONFLICT (username) DO UPDATE
		SET password_hash = EXCLUDED.password_hash;
	`
	if _, err := s.db.ExecContext(ctx, query, username, string(hash)); err != nil {
		return fmt.Errorf("gagal menyimpan user admin: %w", err)
	}
	return nil
}

// Register membuat user baru. User pertama otomatis admin.
func (s *UserStore) Register(ctx context.Context, username, password string) (string, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", errors.New("username dan password wajib diisi")
	}

	count, err := s.Count(ctx)
	if err != nil {
		return "", err
	}
	role := "user"
	if count == 0 {
		role = "admin"
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("gagal membuat hash password: %w", err)
	}

	const query = `
		INSERT INTO dashboard_users (username, password_hash, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (username) DO NOTHING;
	`
	res, err := s.db.ExecContext(ctx, query, username, string(hash), role)
	if err != nil {
		return "", fmt.Errorf("gagal mendaftarkan user: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", errors.New("username sudah digunakan")
	}
	return role, nil
}

// Role mengembalikan role user (admin/user).
func (s *UserStore) Role(ctx context.Context, username string) (string, error) {
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM dashboard_users WHERE username = $1;`, username).Scan(&role); err != nil {
		return "user", fmt.Errorf("gagal membaca role user: %w", err)
	}
	if role == "" {
		role = "user"
	}
	return role, nil
}
func (s *UserStore) Verify(ctx context.Context, username, password string) (bool, error) {
	var hash string
	if err := s.db.QueryRowContext(ctx,
		`SELECT password_hash FROM dashboard_users WHERE username = $1;`,
		username,
	).Scan(&hash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Bandingkan tetap dengan hash dummy untuk mengurangi celah timing.
			_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
			return false, nil
		}
		return false, fmt.Errorf("gagal memeriksa user dashboard: %w", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return false, nil
	}
	return true, nil
}

var dummyHash = mustHash("invalid-password-for-timing-safety")

func mustHash(value string) []byte {
	hash, err := bcrypt.GenerateFromPassword([]byte(value), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	return hash
}

// GenerateSecret membuat secret acak untuk menandatangani cookie sesi.
func GenerateSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("gagal menghasilkan secret dashboard: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// GenerateToken membuat token sesi bertanda HMAC-SHA256.
func GenerateToken(secret, username string, ttl time.Duration) (string, error) {
	if secret == "" {
		return "", errors.New("secret dashboard tidak boleh kosong")
	}
	expires := time.Now().Add(ttl).Unix()
	payload := fmt.Sprintf("%s|%d", username, expires)
	signature := sign(secret, payload)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// ValidateToken memvalidasi token sesi dan mengembalikan username.
func ValidateToken(secret, token string) (string, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", errInvalidToken
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", errInvalidToken
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errInvalidToken
	}

	if subtle.ConstantTimeCompare(signature, sign(secret, string(payload))) != 1 {
		return "", errInvalidToken
	}

	parts = strings.SplitN(string(payload), "|", 2)
	if len(parts) != 2 {
		return "", errInvalidToken
	}
	expires, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > expires {
		return "", errInvalidToken
	}
	if parts[0] == "" {
		return "", errInvalidToken
	}
	return parts[0], nil
}

func sign(secret, payload string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

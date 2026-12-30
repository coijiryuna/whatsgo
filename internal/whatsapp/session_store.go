package whatsapp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SessionRecord memetakan session_id milik aplikasi ke JID perangkat milik whatsmeow.
type SessionRecord struct {
	SessionID  string
	DeviceJID  string
	APIKey     string
	Owner      string
	WebhookURL string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// SessionStore menyimpan metadata session_id pada schema PostgreSQL yang aktif (search_path).
type SessionStore struct {
	db *sql.DB
}

// NewSessionStore membuat instance baru SessionStore.
func NewSessionStore(db *sql.DB) *SessionStore {
	return &SessionStore{db: db}
}

// EnsureSchema membuat tabel mapping wa_sessions jika belum tersedia.
func (s *SessionStore) EnsureSchema(ctx context.Context) error {
	const query = `
		CREATE TABLE IF NOT EXISTS wa_sessions (
			session_id  TEXT PRIMARY KEY,
			device_jid  TEXT NOT NULL UNIQUE,
			api_key     TEXT,
			owner       TEXT NOT NULL DEFAULT 'admin',
			created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE wa_sessions ADD COLUMN IF NOT EXISTS api_key TEXT;
		ALTER TABLE wa_sessions ADD COLUMN IF NOT EXISTS owner TEXT NOT NULL DEFAULT 'admin';
		ALTER TABLE wa_sessions ADD COLUMN IF NOT EXISTS webhook_url TEXT;
	`
	if _, err := s.db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("gagal membuat tabel wa_sessions: %w", err)
	}
	return nil
}

// Upsert menyimpan atau memperbarui pasangan session_id, device_jid, dan api_key.
func (s *SessionStore) Upsert(ctx context.Context, sessionID, deviceJID, apiKey, owner, webhookURL string) error {
	const query = `
		INSERT INTO wa_sessions (session_id, device_jid, api_key, owner, webhook_url, updated_at)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4, ''), 'admin'), $5, NOW())
		ON CONFLICT (session_id) DO UPDATE
		SET device_jid = EXCLUDED.device_jid,
		    api_key = COALESCE(EXCLUDED.api_key, wa_sessions.api_key),
		    owner = COALESCE(NULLIF($4, ''), wa_sessions.owner),
		    webhook_url = COALESCE(NULLIF($5, ''), wa_sessions.webhook_url),
		    updated_at = NOW();
	`
	if _, err := s.db.ExecContext(ctx, query, sessionID, deviceJID, nullableString(apiKey), nullableString(owner), nullableString(webhookURL)); err != nil {
		return fmt.Errorf("gagal menyimpan mapping sesi %s: %w", sessionID, err)
	}
	return nil
}

func nullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

// Delete menghapus catatan sesi berdasarkan session_id.
func (s *SessionStore) Delete(ctx context.Context, sessionID string) error {
	const query = `DELETE FROM wa_sessions WHERE session_id = $1;`
	if _, err := s.db.ExecContext(ctx, query, sessionID); err != nil {
		return fmt.Errorf("gagal menghapus mapping sesi %s: %w", sessionID, err)
	}
	return nil
}

// Owner mengembalikan pemilik session_id.
func (s *SessionStore) Owner(ctx context.Context, sessionID string) (string, error) {
	var owner string
	if err := s.db.QueryRowContext(ctx, `SELECT owner FROM wa_sessions WHERE session_id = $1;`, sessionID).Scan(&owner); err != nil {
		return "", fmt.Errorf("gagal membaca owner sesi: %w", err)
	}
	return owner, nil
}

// GetAPIKey mengembalikan API key per session_id dari database.
func (s *SessionStore) GetAPIKey(ctx context.Context, sessionID string) (string, error) {
	var apiKey string
	if err := s.db.QueryRowContext(ctx, `SELECT api_key FROM wa_sessions WHERE session_id = $1;`, sessionID).Scan(&apiKey); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("gagal membaca API key sesi: %w", err)
	}
	return apiKey, nil
}

// ListByOwner mengambil seluruh sesi milik owner (admin/kosong mengambil semua).
func (s *SessionStore) ListByOwner(ctx context.Context, owner string) ([]SessionRecord, error) {
	if owner == "" || owner == "admin" {
		return s.List(ctx)
	}
	const query = `
		SELECT session_id, device_jid, api_key, owner, webhook_url, created_at, updated_at
		FROM wa_sessions
		WHERE owner = $1
		ORDER BY created_at ASC;
	`
	rows, err := s.db.QueryContext(ctx, query, owner)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca daftar sesi owner: %w", err)
	}
	defer rows.Close()

	var records []SessionRecord
	for rows.Next() {
		var rec SessionRecord
		var apiKey sql.NullString
		var webhookURL sql.NullString
		if err := rows.Scan(&rec.SessionID, &rec.DeviceJID, &apiKey, &rec.Owner, &webhookURL, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, fmt.Errorf("gagal scan record sesi owner: %w", err)
		}
		if apiKey.Valid {
			rec.APIKey = apiKey.String
		}
		if webhookURL.Valid {
			rec.WebhookURL = webhookURL.String
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterasi rows sesi owner gagal: %w", err)
	}
	return records, nil
}
func (s *SessionStore) List(ctx context.Context) ([]SessionRecord, error) {
	const query = `
		SELECT session_id, device_jid, api_key, owner, webhook_url, created_at, updated_at
		FROM wa_sessions
		ORDER BY created_at ASC;
	`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca daftar sesi dari database: %w", err)
	}
	defer rows.Close()

	var records []SessionRecord
	for rows.Next() {
		var rec SessionRecord
		var apiKey sql.NullString
		var webhookURL sql.NullString
		if err := rows.Scan(&rec.SessionID, &rec.DeviceJID, &apiKey, &rec.Owner, &webhookURL, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, fmt.Errorf("gagal scan record sesi: %w", err)
		}
		if apiKey.Valid {
			rec.APIKey = apiKey.String
		}
		if webhookURL.Valid {
			rec.WebhookURL = webhookURL.String
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterasi rows sesi gagal: %w", err)
	}

	return records, nil
}

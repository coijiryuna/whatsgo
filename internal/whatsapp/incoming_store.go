package whatsapp

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"wa-api/internal/utils"
)

// IncomingMessage merepresentasikan pesan masuk/keluar yang disimpan ke database.
type IncomingMessage struct {
	ID          int64     `json:"id"`
	SessionID   string    `json:"session_id"`
	JID         string    `json:"jid"`
	PhoneNumber string    `json:"phone_number"`
	SenderName  string    `json:"sender_name"`
	MessageText string    `json:"message_text"`
	IsGroup     bool      `json:"is_group"`
	Direction   string    `json:"direction"` // "in" atau "out"
	Timestamp   int64     `json:"timestamp"`
	CreatedAt   time.Time `json:"created_at"`
}

// IncomingStore menyimpan pesan masuk per sesi ke PostgreSQL.
type IncomingStore struct {
	db *sql.DB
}

// NewIncomingStore membuat instance baru IncomingStore.
func NewIncomingStore(db *sql.DB) *IncomingStore {
	return &IncomingStore{db: db}
}

// EnsureSchema membuat tabel incoming_messages jika belum tersedia.
func (s *IncomingStore) EnsureSchema(ctx context.Context) error {
	const query = `
		CREATE TABLE IF NOT EXISTS incoming_messages (
			id            BIGSERIAL PRIMARY KEY,
			session_id    TEXT NOT NULL,
			jid           TEXT NOT NULL,
			phone_number  TEXT,
			sender_name   TEXT,
			message_text  TEXT,
			is_group      BOOLEAN NOT NULL DEFAULT FALSE,
			direction     TEXT NOT NULL DEFAULT 'in',
			timestamp     BIGINT NOT NULL DEFAULT 0,
			created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_incoming_messages_session ON incoming_messages(session_id);
		CREATE INDEX IF NOT EXISTS idx_incoming_messages_created ON incoming_messages(created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_incoming_messages_jid ON incoming_messages(jid);
		ALTER TABLE incoming_messages ADD COLUMN IF NOT EXISTS phone_number TEXT;
		ALTER TABLE incoming_messages ADD COLUMN IF NOT EXISTS sender_name TEXT;
		ALTER TABLE incoming_messages ADD COLUMN IF NOT EXISTS direction TEXT DEFAULT 'in';
	`
	if _, err := s.db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("gagal membuat tabel incoming_messages: %w", err)
	}
	return nil
}

// Insert menyimpan satu pesan (masuk atau keluar).
func (s *IncomingStore) Insert(ctx context.Context, sessionID, jid, phoneNumber, senderName, messageText string, isGroup bool, direction string, timestamp int64) error {
	const query = `
		INSERT INTO incoming_messages (session_id, jid, phone_number, sender_name, message_text, is_group, direction, timestamp, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW());
	`
	if _, err := s.db.ExecContext(ctx, query, sessionID, jid, nullableString(phoneNumber), nullableString(senderName), messageText, isGroup, direction, timestamp); err != nil {
		return fmt.Errorf("gagal menyimpan pesan: %w", err)
	}
	return nil
}

// ListConversation mengambil percakapan (masuk dan keluar) dengan JID tertentu, urutan terlama dulu.
func (s *IncomingStore) ListConversation(ctx context.Context, sessionID, jid string, limit int) ([]IncomingMessage, error) {
	const query = `
		SELECT id, session_id, jid, phone_number, sender_name, message_text, is_group, direction, timestamp, created_at
		FROM incoming_messages
		WHERE session_id = $1 AND jid = $2
		ORDER BY created_at ASC, id ASC
		LIMIT $3;
	`
	rows, err := s.db.QueryContext(ctx, query, sessionID, jid, limit)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca percakapan: %w", err)
	}
	defer rows.Close()

	var records []IncomingMessage
	for rows.Next() {
		var m IncomingMessage
		var phoneNumber, senderName sql.NullString
		if err := rows.Scan(&m.ID, &m.SessionID, &m.JID, &phoneNumber, &senderName, &m.MessageText, &m.IsGroup, &m.Direction, &m.Timestamp, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("gagal scan percakapan: %w", err)
		}
		if phoneNumber.Valid {
			m.PhoneNumber = phoneNumber.String
		}
		if senderName.Valid {
			m.SenderName = senderName.String
		}
		records = append(records, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterasi percakapan gagal: %w", err)
	}
	return records, nil
}

// ListBySession mengambil daftar pesan masuk milik session_id, urutan terbaru dulu.
func (s *IncomingStore) ListBySession(ctx context.Context, sessionID string, limit int) ([]IncomingMessage, error) {
	const query = `
		SELECT id, session_id, jid, phone_number, sender_name, message_text, is_group, direction, timestamp, created_at
		FROM incoming_messages
		WHERE session_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2;
	`
	rows, err := s.db.QueryContext(ctx, query, sessionID, limit)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca pesan masuk: %w", err)
	}
	defer rows.Close()

	var records []IncomingMessage
	for rows.Next() {
		var m IncomingMessage
		var phoneNumber, senderName sql.NullString
		if err := rows.Scan(&m.ID, &m.SessionID, &m.JID, &phoneNumber, &senderName, &m.MessageText, &m.IsGroup, &m.Direction, &m.Timestamp, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("gagal scan pesan masuk: %w", err)
		}
		if phoneNumber.Valid {
			m.PhoneNumber = phoneNumber.String
		}
		if senderName.Valid {
			m.SenderName = senderName.String
		}
		records = append(records, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterasi pesan masuk gagal: %w", err)
	}
	return records, nil
}

// ExtractPhoneNumberFromJID mengambil nomor telepon dari JID WhatsApp.
func ExtractPhoneNumberFromJID(jid string) string {
	if jid == "" {
		return ""
	}
	// Hapus suffix @s.whatsapp.net, @lid, @g.us, @broadcast, dll.
	for _, suffix := range []string{"@s.whatsapp.net", "@lid", "@g.us", "@broadcast", "@newsletter", "@us"} {
		if strings.HasSuffix(jid, suffix) {
			jid = strings.TrimSuffix(jid, suffix)
			break
		}
	}
	// Hapus suffix device ID multi-device, contoh: 6289667857984:5 -> 6289667857984
	if idx := strings.Index(jid, ":"); idx >= 0 {
		jid = jid[:idx]
	}
	// Jika ada @, ambil bagian sebelum @
	if idx := strings.Index(jid, "@"); idx >= 0 {
		jid = jid[:idx]
	}
	// Normalisasi awalan lokal Indonesia 08... -> 628...
	return utils.NormalizePhoneNumber(jid)
}

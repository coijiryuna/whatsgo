package whatsapp

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// IncomingMessage merepresentasikan pesan masuk yang disimpan ke database.
type IncomingMessage struct {
	ID          int64
	SessionID   string
	JID         string
	MessageText string
	IsGroup     bool
	Timestamp   int64
	CreatedAt   time.Time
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
			message_text  TEXT,
			is_group      BOOLEAN NOT NULL DEFAULT FALSE,
			timestamp     BIGINT NOT NULL DEFAULT 0,
			created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_incoming_messages_session ON incoming_messages(session_id);
		CREATE INDEX IF NOT EXISTS idx_incoming_messages_created ON incoming_messages(created_at DESC);
	`
	if _, err := s.db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("gagal membuat tabel incoming_messages: %w", err)
	}
	return nil
}

// Insert menyimpan satu pesan masuk.
func (s *IncomingStore) Insert(ctx context.Context, sessionID, jid, messageText string, isGroup bool, timestamp int64) error {
	const query = `
		INSERT INTO incoming_messages (session_id, jid, message_text, is_group, timestamp, created_at)
		VALUES ($1, $2, $3, $4, $5, NOW());
	`
	if _, err := s.db.ExecContext(ctx, query, sessionID, jid, messageText, isGroup, timestamp); err != nil {
		return fmt.Errorf("gagal menyimpan pesan masuk: %w", err)
	}
	return nil
}

// ListBySession mengambil daftar pesan masuk milik session_id, urutan terbaru dulu.
func (s *IncomingStore) ListBySession(ctx context.Context, sessionID string, limit int) ([]IncomingMessage, error) {
	const query = `
		SELECT id, session_id, jid, message_text, is_group, timestamp, created_at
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
		if err := rows.Scan(&m.ID, &m.SessionID, &m.JID, &m.MessageText, &m.IsGroup, &m.Timestamp, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("gagal scan pesan masuk: %w", err)
		}
		records = append(records, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterasi pesan masuk gagal: %w", err)
	}
	return records, nil
}

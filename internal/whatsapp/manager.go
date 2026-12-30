package whatsapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// SessionManager mengelola banyak klien whatsmeow secara thread-safe dalam satu binary.
type SessionManager struct {
	mu           sync.RWMutex
	clients      map[string]*whatsmeow.Client
	reconnecting map[string]bool
	apiKeys      map[string]string
	webhookURLs  map[string]string
	incomingRepo *IncomingStore

	baseCtx   context.Context
	container *sqlstore.Container
	repo      *SessionStore
	webhook   *WebhookDispatcher
	logLevel  string
}

// NewSessionManager membuat instance SessionManager baru.
func NewSessionManager(
	baseCtx context.Context,
	container *sqlstore.Container,
	repo *SessionStore,
	incomingRepo *IncomingStore,
	webhook *WebhookDispatcher,
	logLevel string,
) *SessionManager {
	return &SessionManager{
		clients:      make(map[string]*whatsmeow.Client),
		reconnecting: make(map[string]bool),
		apiKeys:      make(map[string]string),
		webhookURLs:  make(map[string]string),
		incomingRepo: incomingRepo,
		baseCtx:      baseCtx,
		container:    container,
		repo:         repo,
		webhook:      webhook,
		logLevel:     logLevel,
	}
}

// Count mengembalikan jumlah sesi aktif yang sedang dimuat di memori.
func (m *SessionManager) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.clients)
}

// GetClient mengambil klien berdasarkan session_id jika sudah ada di memori.
func (m *SessionManager) GetClient(sessionID string) (*whatsmeow.Client, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cli, ok := m.clients[sessionID]
	return cli, ok
}
func (m *SessionManager) GetOrCreateAPIKey(sessionID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if key, ok := m.apiKeys[sessionID]; ok && key != "" {
		return key
	}
	key := generateAPIKey()
	m.apiKeys[sessionID] = key
	return key
}

// GetAPIKey mengambil API key sesi jika tersedia.
func (m *SessionManager) GetAPIKey(sessionID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.apiKeys[sessionID]
}

// GetWebhookURL mengembalikan webhook URL per sesi (fallback global jika kosong).
func (m *SessionManager) GetWebhookURL(sessionID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.webhookURLs[sessionID]
}

// SetWebhookURL menyimpan webhook URL per sesi.
func (m *SessionManager) SetWebhookURL(sessionID, url string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(url) == "" {
		delete(m.webhookURLs, sessionID)
	} else {
		m.webhookURLs[sessionID] = strings.TrimSpace(url)
	}
}

// ValidateAPIKey memeriksa apakah key cocok dengan sesi (memori dulu, lalu database).
func (m *SessionManager) ValidateAPIKey(ctx context.Context, key, sessionID string) bool {
	if key == "" || sessionID == "" {
		log.Printf("[ValidateAPIKey] key atau session_id kosong: key=%q session=%q", key, sessionID)
		return false
	}

	// Cek memori terlebih dahulu.
	m.mu.RLock()
	memKey, memOk := m.apiKeys[sessionID]
	m.mu.RUnlock()

	if memOk && memKey == key {
		log.Printf("[ValidateAPIKey] session=%q match in memory", sessionID)
		return true
	}
	if memOk {
		log.Printf("[ValidateAPIKey] session=%q memory key=%q provided=%q mismatch", sessionID, memKey, key)
	}

	// Fallback ke database agar kunci per-session yang baru disimpan tetap valid.
	dbKey, err := m.repo.GetAPIKey(ctx, sessionID)
	if err != nil {
		log.Printf("[ValidateAPIKey] session=%q DB error: %v", sessionID, err)
		return false
	}
	if dbKey == "" {
		log.Printf("[ValidateAPIKey] session=%q DB returned empty key", sessionID)
		return false
	}
	if dbKey == key {
		log.Printf("[ValidateAPIKey] session=%q DB match OK", sessionID)
		return true
	}
	log.Printf("[ValidateAPIKey] session=%q DB mismatch: db=%q provided=%q", sessionID, dbKey, key)
	return false
}

// GetOrCreateClient mengembalikan klien yang ada atau membuat device store baru jika belum ada.
func (m *SessionManager) GetOrCreateClient(sessionID string) *whatsmeow.Client {
	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.clients[sessionID]; ok {
		return existing
	}

	deviceStore := m.container.NewDevice()
	cli := m.newBoundClient(sessionID, deviceStore)
	m.clients[sessionID] = cli
	return cli
}

// SaveSessionMapping menyimpan pasangan session_id -> device_jid ke PostgreSQL.
func (m *SessionManager) SaveSessionMapping(ctx context.Context, sessionID string, jid *types.JID, apiKey, owner, webhookURL string) error {
	if jid == nil {
		return nil
	}
	if apiKey == "" {
		apiKey = m.GetOrCreateAPIKey(sessionID)
	}
	if webhookURL != "" {
		m.mu.Lock()
		m.webhookURLs[sessionID] = webhookURL
		m.mu.Unlock()
	}
	return m.repo.Upsert(ctx, sessionID, normalizeJID(jid.String()), apiKey, owner, webhookURL)
}

// RestoreAllSessions memuat ulang seluruh sesi dari PostgreSQL dan menyambungkannya kembali.
func (m *SessionManager) RestoreAllSessions(ctx context.Context) (int, error) {
	records, err := m.repo.List(ctx)
	if err != nil {
		return 0, err
	}

	devices, err := m.container.GetAllDevices(ctx)
	if err != nil {
		return 0, fmt.Errorf("gagal mengambil daftar device dari sqlstore: %w", err)
	}

	deviceByJID := make(map[string]*store.Device, len(devices))
	for _, dev := range devices {
		if dev.ID != nil {
			deviceByJID[normalizeJID(dev.ID.String())] = dev
		}
	}

	restoredCount := 0
	for _, rec := range records {
		dev, ok := deviceByJID[normalizeJID(rec.DeviceJID)]
		if !ok {
			_ = m.repo.Delete(ctx, rec.SessionID)
			log.Printf("[session:%s] device %s tidak ditemukan di sqlstore, mapping dibersihkan", rec.SessionID, rec.DeviceJID)
			continue
		}

		if rec.APIKey != "" {
			m.mu.Lock()
			m.apiKeys[rec.SessionID] = rec.APIKey
			if rec.WebhookURL != "" {
				m.webhookURLs[rec.SessionID] = rec.WebhookURL
			}
			m.mu.Unlock()
		} else {
			key := m.GetOrCreateAPIKey(rec.SessionID)
			saveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = m.repo.Upsert(saveCtx, rec.SessionID, normalizeJID(rec.DeviceJID), key, "", rec.WebhookURL)
			cancel()
		}

		cli := m.newBoundClient(rec.SessionID, dev)
		m.mu.Lock()
		m.clients[rec.SessionID] = cli
		m.mu.Unlock()

		// Hubungkan kembali di goroutine agar startup server tidak terblokir.
		go func(id string, c *whatsmeow.Client) {
			if err := c.Connect(); err != nil {
				log.Printf("[session:%s] gagal auto-connect saat startup: %v", id, err)
				m.scheduleReconnect(id, c)
			}
		}(rec.SessionID, cli)

		restoredCount++
	}

	return restoredCount, nil
}

// LogoutAndDelete memanggil Logout(), menghapus device dari sqlstore, dan membersihkan dari memori.
func (m *SessionManager) LogoutAndDelete(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	cli, ok := m.clients[sessionID]
	if ok {
		delete(m.clients, sessionID)
		delete(m.reconnecting, sessionID)
		delete(m.apiKeys, sessionID)
		delete(m.webhookURLs, sessionID)
	}
	m.mu.Unlock()

	if !ok {
		return fmt.Errorf("sesi %s tidak ditemukan", sessionID)
	}

	var firstErr error
	if cli.IsLoggedIn() {
		if err := cli.Logout(ctx); err != nil {
			firstErr = err
			log.Printf("[session:%s] logout ke server WA gagal (lanjut cleanup lokal): %v", sessionID, err)
		}
	}
	cli.Disconnect()

	if cli.Store != nil && cli.Store.ID != nil {
		if err := m.container.DeleteDevice(ctx, cli.Store); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			log.Printf("[session:%s] gagal menghapus device dari sqlstore: %v", sessionID, err)
		}
	}

	if err := m.repo.Delete(ctx, sessionID); err != nil {
		if firstErr == nil {
			firstErr = err
		}
		log.Printf("[session:%s] gagal menghapus mapping wa_sessions: %v", sessionID, err)
	}

	return firstErr
}

// DisconnectAll memutuskan seluruh koneksi WebSocket aktif dengan rapi saat graceful shutdown.
func (m *SessionManager) DisconnectAll() {
	m.mu.RLock()
	snapshot := make([]*whatsmeow.Client, 0, len(m.clients))
	for _, cli := range m.clients {
		snapshot = append(snapshot, cli)
	}
	m.mu.RUnlock()

	for _, cli := range snapshot {
		cli.Disconnect()
	}
}

func (m *SessionManager) newBoundClient(sessionID string, deviceStore *store.Device) *whatsmeow.Client {
	clientLog := waLog.Stdout("Client/"+sessionID, m.logLevel, true)
	cli := whatsmeow.NewClient(deviceStore, clientLog)

	cli.AddEventHandler(func(rawEvt interface{}) {
		switch evt := rawEvt.(type) {
		case *events.Connected:
			log.Printf("[session:%s] terhubung ke server WhatsApp", sessionID)
			if cli.Store != nil && cli.Store.ID != nil {
				saveCtx, cancel := context.WithTimeout(m.baseCtx, 5*time.Second)
				if err := m.repo.Upsert(saveCtx, sessionID, cli.Store.ID.String(), m.GetOrCreateAPIKey(sessionID), "", ""); err != nil {
					log.Printf("[session:%s] gagal menyimpan mapping JID: %v", sessionID, err)
				}
				cancel()
			}

		case *events.Disconnected:
			log.Printf("[session:%s] koneksi terputus, menyiapkan reconnect otomatis", sessionID)
			m.scheduleReconnect(sessionID, cli)

		case *events.LoggedOut:
			log.Printf("[session:%s] perangkat LoggedOut dari HP (reason: %v), membersihkan data sesi", sessionID, evt.Reason)
			go m.cleanupLoggedOutSession(sessionID, cli)

		case *events.Message:
			// Abaikan pesan dari diri sendiri agar webhook tidak memicu loop.
			if evt.Info.IsFromMe {
				return
			}
			// Simpan pesan masuk ke database.
			if m.incomingRepo != nil {
				insertCtx, cancel := context.WithTimeout(m.baseCtx, 10*time.Second)
				jid := resolveMessageJID(evt.Info)
				phoneNumber := ExtractPhoneNumberFromJID(jid)
				_ = m.incomingRepo.Insert(insertCtx, sessionID, jid, phoneNumber, evt.Info.PushName, ExtractMessageText(evt), evt.Info.IsGroup, "in", evt.Info.Timestamp.Unix())
				cancel()
			}
			if !m.webhook.Enabled() && m.GetWebhookURL(sessionID) == "" {
				return
			}
			jid := resolveMessageJID(evt.Info)
			m.webhook.DispatchAsync(m.baseCtx, m.GetWebhookURL(sessionID), WebhookPayload{
				SessionID:   sessionID,
				From:        jid,
				SenderName:  evt.Info.PushName,
				MessageText: ExtractMessageText(evt),
				Timestamp:   evt.Info.Timestamp.Unix(),
				IsGroup:     evt.Info.IsGroup,
			})
		}
	})

	return cli
}

// resolveMessageJID memilih JID percakapan yang bisa di-rout (@s.whatsapp.net atau @g.us),
// melewati @lid (identifier perangkat tersambung yang bukan nomor telepon yang valid).
// Hasil dikembalikan dalam bentuk bersih (tanpa suffix :device_id multi-device)
// agar incoming dan outgoing untuk nomor yang sama share jid yang identik.
func resolveMessageJID(info types.MessageInfo) string {
	candidates := []string{
		info.Chat.String(),
		info.Sender.String(),
		info.SenderAlt.String(),
		info.RecipientAlt.String(),
	}
	for _, c := range candidates {
		if c != "" && !strings.HasSuffix(c, "@lid") {
			return normalizeJID(c)
		}
	}
	// Fallback terakhir: gunakan Chat meskipun @lid (tidak bisa dibalas, tapi tetap tersimpan).
	if info.Chat.String() != "" {
		return normalizeJID(info.Chat.String())
	}
	return ""
}

// normalizeJID menghapus suffix :device_id dari JID multi-device dan menormalisasi
// awalan lokal Indonesia 08... -> 628... agar incoming dan outgoing untuk nomor yang
// sama share jid yang identik.
// Contoh: 6289667857984:5@s.whatsapp.net -> 6289667857984@s.whatsapp.net
// Contoh: 089667857984@s.whatsapp.net -> 6289667857984@s.whatsapp.net
func normalizeJID(jid string) string {
	idx := strings.Index(jid, "@")
	if idx < 0 {
		return jid
	}
	local := jid[:idx]
	server := jid[idx:]
	if colon := strings.LastIndex(local, ":"); colon >= 0 {
		local = local[:colon]
	}
	// Normalisasi awalan lokal Indonesia 08... -> 628... untuk chat personal.
	if server == "@s.whatsapp.net" && strings.HasPrefix(local, "08") {
		local = "62" + local[1:]
	}
	return local + server
}

func (m *SessionManager) scheduleReconnect(sessionID string, cli *whatsmeow.Client) {
	m.mu.Lock()
	// Jangan reconnect jika sesi sudah dihapus atau sedang dalam proses reconnect.
	current, exists := m.clients[sessionID]
	if !exists || current != cli || m.reconnecting[sessionID] {
		m.mu.Unlock()
		return
	}
	m.reconnecting[sessionID] = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.reconnecting, sessionID)
			m.mu.Unlock()
		}()

		backoff := 3 * time.Second
		const maxBackoff = 60 * time.Second

		for {
			select {
			case <-m.baseCtx.Done():
				return
			case <-time.After(backoff):
			}

			// Pastikan sesi belum dihapus atau logout selama jeda backoff.
			m.mu.RLock()
			current, exists := m.clients[sessionID]
			m.mu.RUnlock()
			if !exists || current != cli || !cli.IsLoggedIn() {
				return
			}
			if cli.IsConnected() {
				return
			}

			log.Printf("[session:%s] mencoba reconnect ke WhatsApp...", sessionID)
			if err := cli.Connect(); err != nil {
				log.Printf("[session:%s] reconnect gagal: %v", sessionID, err)
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
			return
		}
	}()
}

func generateAPIKey() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("sk_%d", time.Now().UnixNano())
	}
	return "sk_" + hex.EncodeToString(buf)
}

func (m *SessionManager) cleanupLoggedOutSession(sessionID string, cli *whatsmeow.Client) {
	m.mu.Lock()
	if current, exists := m.clients[sessionID]; exists && current == cli {
		delete(m.clients, sessionID)
		delete(m.reconnecting, sessionID)
		delete(m.apiKeys, sessionID)
		delete(m.webhookURLs, sessionID)
	}
	m.mu.Unlock()

	cli.Disconnect()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if cli.Store != nil && cli.Store.ID != nil {
		if err := m.container.DeleteDevice(ctx, cli.Store); err != nil {
			log.Printf("[session:%s] gagal hapus device setelah LoggedOut: %v", sessionID, err)
		}
	}
	if err := m.repo.Delete(ctx, sessionID); err != nil {
		log.Printf("[session:%s] gagal hapus mapping wa_sessions setelah LoggedOut: %v", sessionID, err)
	}
}

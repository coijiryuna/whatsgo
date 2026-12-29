package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types/events"
)

// WebhookPayload adalah format JSON yang dikirim ke WEBHOOK_URL saat ada pesan masuk.
type WebhookPayload struct {
	SessionID   string `json:"session_id"`
	From        string `json:"from"`
	SenderName  string `json:"sender_name"`
	MessageText string `json:"message_text"`
	Timestamp   int64  `json:"timestamp"`
	IsGroup     bool   `json:"is_group"`
}

// WebhookDispatcher mengirim payload pesan masuk secara non-blocking menggunakan goroutine.
type WebhookDispatcher struct {
	webhookURL string
	httpClient *http.Client
}

// NewWebhookDispatcher membuat instance baru WebhookDispatcher.
func NewWebhookDispatcher(webhookURL string, timeout time.Duration) *WebhookDispatcher {
	return &WebhookDispatcher{
		webhookURL: strings.TrimSpace(webhookURL),
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// Enabled mengembalikan true jika WEBHOOK_URL dikonfigurasi di .env.
func (w *WebhookDispatcher) Enabled() bool {
	return w != nil && w.webhookURL != ""
}

// DispatchAsync mengirim payload JSON ke URL (override atau global) dalam goroutine terpisah.
func (w *WebhookDispatcher) DispatchAsync(baseCtx context.Context, urlOverride string, payload WebhookPayload) {
	target := strings.TrimSpace(urlOverride)
	if target == "" {
		target = w.webhookURL
	}
	if target == "" {
		return
	}

	go func() {
		body, err := json.Marshal(payload)
		if err != nil {
			log.Printf("[webhook:%s] gagal encode payload: %v", payload.SessionID, err)
			return
		}

		reqCtx, cancel := context.WithTimeout(baseCtx, w.httpClient.Timeout)
		defer cancel()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			log.Printf("[webhook:%s] gagal membuat request: %v", payload.SessionID, err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "wa-api-golang/1.0")

		resp, err := w.httpClient.Do(req)
		if err != nil {
			log.Printf("[webhook:%s] gagal mengirim webhook ke %s: %v", payload.SessionID, target, err)
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			log.Printf("[webhook:%s] endpoint mengembalikan status HTTP %d", payload.SessionID, resp.StatusCode)
		}
	}()
}

// ExtractMessageText mengambil teks atau caption dari struktur pesan WhatsApp umum.
func ExtractMessageText(evt *events.Message) string {
	if evt == nil || evt.Message == nil {
		return ""
	}
	msg := evt.Message

	switch {
	case msg.Conversation != nil && *msg.Conversation != "":
		return *msg.Conversation
	case msg.ExtendedTextMessage != nil && msg.ExtendedTextMessage.Text != nil:
		return *msg.ExtendedTextMessage.Text
	case msg.ImageMessage != nil && msg.ImageMessage.Caption != nil:
		return *msg.ImageMessage.Caption
	case msg.VideoMessage != nil && msg.VideoMessage.Caption != nil:
		return *msg.VideoMessage.Caption
	case msg.DocumentMessage != nil && msg.DocumentMessage.Caption != nil:
		return *msg.DocumentMessage.Caption
	case msg.DocumentWithCaptionMessage != nil &&
		msg.DocumentWithCaptionMessage.Message != nil &&
		msg.DocumentWithCaptionMessage.Message.DocumentMessage != nil &&
		msg.DocumentWithCaptionMessage.Message.DocumentMessage.Caption != nil:
		return *msg.DocumentWithCaptionMessage.Message.DocumentMessage.Caption
	default:
		return ""
	}
}

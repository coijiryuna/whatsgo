package handler

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/skip2/go-qrcode"

	"wa-api/internal/utils"
	"wa-api/internal/whatsapp"
)

// SessionHandler menangani siklus hidup multi-session WhatsApp.
type SessionHandler struct {
	manager   *whatsapp.SessionManager
	queue     *whatsapp.QueueManager
	qrTimeout time.Duration
}

// NewSessionHandler membuat instance baru SessionHandler.
func NewSessionHandler(manager *whatsapp.SessionManager, queue *whatsapp.QueueManager, qrTimeout time.Duration) *SessionHandler {
	return &SessionHandler{
		manager:   manager,
		queue:     queue,
		qrTimeout: qrTimeout,
	}
}

type startSessionRequest struct {
	SessionID  string `json:"session_id"`
	WebhookURL string `json:"webhook_url"`
}

// Start menangani POST /api/session/start.
func (h *SessionHandler) Start(c *fiber.Ctx) error {
	var req startSessionRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Body JSON tidak valid",
		})
	}

	req.SessionID = strings.TrimSpace(req.SessionID)
	if !utils.IsValidSessionID(req.SessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id wajib diisi dan hanya boleh berisi huruf, angka, _ atau - (maks 64 karakter)",
		})
	}

	cli := h.manager.GetOrCreateClient(req.SessionID)

	// Jika perangkat sudah tertaut, pastikan terkoneksi lalu kembalikan status CONNECTED.
	if cli.Store != nil && cli.Store.ID != nil {
		if !cli.IsConnected() {
			if err := cli.Connect(); err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
					"status":  false,
					"message": fmt.Sprintf("Gagal menyambungkan kembali sesi: %v", err),
				})
			}
		}

		return c.JSON(fiber.Map{
			"status":     "CONNECTED",
			"session_id": req.SessionID,
			"jid":        cli.Store.ID.String(),
			"push_name":  cli.Store.PushName,
			"api_key":    h.manager.GetOrCreateAPIKey(req.SessionID),
		})
	}

	// Belum tertaut: putuskan koneksi sebelumnya jika ada agar GetQRChannel() selalu bersih.
	if cli.IsConnected() {
		cli.Disconnect()
	}

	// GetQRChannel() wajib dipanggil sebelum cli.Connect().
	qrCtx, qrCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	qrChan, err := cli.GetQRChannel(qrCtx)
	if err != nil {
		qrCancel()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": fmt.Sprintf("Gagal membuka QR channel: %v", err),
		})
	}

	if err := cli.Connect(); err != nil {
		qrCancel()
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": fmt.Sprintf("Gagal menghubungi server WhatsApp: %v", err),
		})
	}

	// Tunggu QR pertama muncul dengan batas waktu QR_TIMEOUT_SECONDS (default 15 detik).
	timer := time.NewTimer(h.qrTimeout)
	defer timer.Stop()

	for {
		select {
		case evt, ok := <-qrChan:
			if !ok {
				qrCancel()
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
					"status":  false,
					"message": "QR channel tertutup sebelum kode QR diterima",
				})
			}

			if evt.Event == "code" {
				pngBytes, err := qrcode.Encode(evt.Code, qrcode.Medium, 256)
				if err != nil {
					qrCancel()
					return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
						"status":  false,
						"message": fmt.Sprintf("Gagal mengonversi QR menjadi PNG: %v", err),
					})
				}

				// Lanjutkan konsumsi event channel di background agar tidak memblokir proses pairing.
				go func() {
					defer qrCancel()
					for nextEvt := range qrChan {
						if nextEvt.Event == "success" {
							log.Printf("[session:%s] berhasil ditautkan via QR", req.SessionID)
							saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
							_ = h.manager.SaveSessionMapping(saveCtx, req.SessionID, cli.Store.ID, h.manager.GetOrCreateAPIKey(req.SessionID), sessionOwner(c), req.WebhookURL)
							if req.WebhookURL != "" {
								h.manager.SetWebhookURL(req.SessionID, req.WebhookURL)
							}
							saveCancel()
							return
						}
						if nextEvt.Event == "timeout" || nextEvt.Event == "error" {
							log.Printf("[session:%s] QR pairing berakhir dengan status: %s", req.SessionID, nextEvt.Event)
							return
						}
					}
				}()

				dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
				return c.JSON(fiber.Map{
					"status":     "QR_READY",
					"session_id": req.SessionID,
					"qr_code":    dataURI,
					"expires_in": int(evt.Timeout.Seconds()),
					"api_key":    h.manager.GetOrCreateAPIKey(req.SessionID),
				})
			}

			if evt.Event == "success" {
				qrCancel()
				return c.JSON(fiber.Map{
					"status":     "CONNECTED",
					"session_id": req.SessionID,
					"jid":        cli.Store.ID.String(),
					"push_name":  cli.Store.PushName,
					"api_key":    h.manager.GetOrCreateAPIKey(req.SessionID),
				})
			}

		case <-timer.C:
			qrCancel()
			cli.Disconnect()
			return c.Status(fiber.StatusGatewayTimeout).JSON(fiber.Map{
				"status":  false,
				"message": fmt.Sprintf("Timeout menunggu kode QR selama %d detik", int(h.qrTimeout.Seconds())),
			})
		}
	}
}

// Status menangani GET /api/session/status/:session_id.
func (h *SessionHandler) Status(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.Params("session_id"))
	if !utils.IsValidSessionID(sessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}

	cli, exists := h.manager.GetClient(sessionID)
	if !exists {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"status":     false,
			"session_id": sessionID,
			"message":    "Sesi tidak ditemukan",
		})
	}

	jidStr := ""
	pushName := ""
	if cli.Store != nil {
		if cli.Store.ID != nil {
			jidStr = cli.Store.ID.String()
		}
		pushName = cli.Store.PushName
	}

	status := "DISCONNECTED"
	if cli.IsConnected() && cli.IsLoggedIn() {
		status = "CONNECTED"
	}

	return c.JSON(fiber.Map{
		"status":        true,
		"session_id":    sessionID,
		"status_text":   status,
		"is_connected":  cli.IsConnected(),
		"is_logged_in":  cli.IsLoggedIn(),
		"jid":           jidStr,
		"push_name":     pushName,
		"pending_queue": h.queue.PendingCount(sessionID),
	})
}

// Logout menangani DELETE /api/session/logout/:session_id.
func sessionOwner(c *fiber.Ctx) string {
	if owner, ok := c.Locals("dashboard_user").(string); ok && owner != "" {
		return owner
	}
	return "admin"
}

// Logout menangani DELETE /api/session/logout/:session_id.
func (h *SessionHandler) Logout(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.Params("session_id"))
	if !utils.IsValidSessionID(sessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()

	if err := h.manager.LogoutAndDelete(ctx, sessionID); err != nil {
		statusCode := fiber.StatusInternalServerError
		if strings.Contains(err.Error(), "tidak ditemukan") {
			statusCode = fiber.StatusNotFound
		}
		return c.Status(statusCode).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	return c.JSON(fiber.Map{
		"status":     true,
		"session_id": sessionID,
		"message":    "Sesi berhasil logout dan dihapus dari database",
	})
}

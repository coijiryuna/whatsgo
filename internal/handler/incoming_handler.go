package handler

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"wa-api/internal/utils"
	"wa-api/internal/whatsapp"
)

// IncomingMessageHandler menyediakan endpoint daftar pesan masuk per sesi.
type IncomingMessageHandler struct {
	manager *whatsapp.SessionManager
	repo    *whatsapp.IncomingStore
}

// NewIncomingMessageHandler membuat instance baru IncomingMessageHandler.
func NewIncomingMessageHandler(manager *whatsapp.SessionManager, repo *whatsapp.IncomingStore) *IncomingMessageHandler {
	return &IncomingMessageHandler{manager: manager, repo: repo}
}

// List menangani GET /api/messages/incoming/:session_id.
func (h *IncomingMessageHandler) List(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.Params("session_id"))
	if !utils.IsValidSessionID(sessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}

	cli, exists := h.manager.GetClient(sessionID)
	if !exists || !cli.IsConnected() || !cli.IsLoggedIn() {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  false,
			"message": "Sesi WhatsApp belum aktif atau belum terhubung",
		})
	}

	limit := 100
	ctx, cancel := context.WithTimeout(c.UserContext(), 20*time.Second)
	defer cancel()

	messages, err := h.repo.ListBySession(ctx, sessionID, limit)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal membaca pesan masuk",
		})
	}

	return c.JSON(fiber.Map{
		"status":     true,
		"session_id": sessionID,
		"total":      len(messages),
		"messages":   messages,
	})
}

// Conversation menangani GET /api/messages/conversation/:session_id/:jid.
func (h *IncomingMessageHandler) Conversation(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.Params("session_id"))
	jid := strings.TrimSpace(c.Params("jid"))
	jidDecoded, err := url.PathUnescape(jid)
	if err == nil {
		jid = jidDecoded
	}
	if !utils.IsValidSessionID(sessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}
	if jid == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "jid wajib diisi",
		})
	}

	cli, exists := h.manager.GetClient(sessionID)
	if !exists || !cli.IsConnected() || !cli.IsLoggedIn() {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  false,
			"message": "Sesi WhatsApp belum aktif atau belum terhubung",
		})
	}

	limit := 100
	ctx, cancel := context.WithTimeout(c.UserContext(), 20*time.Second)
	defer cancel()

	messages, err := h.repo.ListConversation(ctx, sessionID, jid, limit)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal membaca percakapan",
		})
	}

	if messages == nil {
		messages = []whatsapp.IncomingMessage{}
	}

	return c.JSON(fiber.Map{
		"status":     true,
		"session_id": sessionID,
		"jid":        jid,
		"total":      len(messages),
		"messages":   messages,
	})
}

package handler

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"wa-api/internal/utils"
	"wa-api/internal/whatsapp"
)

// ContactHandler menyediakan endpoint daftar kontak dan grup per sesi.
type ContactHandler struct {
	manager *whatsapp.SessionManager
}

// NewContactHandler membuat instance baru ContactHandler.
func NewContactHandler(manager *whatsapp.SessionManager) *ContactHandler {
	return &ContactHandler{manager: manager}
}

// Contacts menangani GET /api/contacts/:session_id.
func (h *ContactHandler) Contacts(c *fiber.Ctx) error {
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

	ctx, cancel := context.WithTimeout(c.UserContext(), 30*time.Second)
	defer cancel()

	contactMap, err := cli.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal mengambil daftar kontak: " + err.Error(),
		})
	}

	type row struct {
		JID       string `json:"jid"`
		Phone     string `json:"phone"`
		FullName  string `json:"full_name"`
		FirstName string `json:"first_name"`
		PushName  string `json:"push_name"`
	}
	out := make([]row, 0, len(contactMap))
	for jid, info := range contactMap {
		out = append(out, row{
			JID:       jid.String(),
			Phone:     jid.User,
			FullName:  info.FullName,
			FirstName: info.FirstName,
			PushName:  info.PushName,
		})
	}

	return c.JSON(fiber.Map{
		"status":     true,
		"session_id": sessionID,
		"total":      len(out),
		"contacts":   out,
	})
}

// Groups menangani GET /api/groups/:session_id.
func (h *ContactHandler) Groups(c *fiber.Ctx) error {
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

	ctx, cancel := context.WithTimeout(c.UserContext(), 30*time.Second)
	defer cancel()

	groups, err := cli.GetJoinedGroups(ctx)
	if err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal mengambil daftar grup: " + err.Error(),
		})
	}

	type row struct {
		JID              string `json:"jid"`
		Name             string `json:"name"`
		Topic            string `json:"topic"`
		ParticipantCount int    `json:"participant_count"`
	}
	out := make([]row, 0, len(groups))
	for _, g := range groups {
		out = append(out, row{
			JID:              g.JID.String(),
			Name:             g.GroupName.Name,
			Topic:            g.GroupTopic.Topic,
			ParticipantCount: len(g.Participants),
		})
	}

	return c.JSON(fiber.Map{
		"status":     true,
		"session_id": sessionID,
		"total":      len(out),
		"groups":     out,
	})
}

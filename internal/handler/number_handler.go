package handler

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"wa-api/internal/utils"
	"wa-api/internal/whatsapp"
)

const maxBulkCheckNumbers = 100

// NumberHandler menyediakan endpoint pengecekan registrasi nomor WhatsApp.
type NumberHandler struct {
	manager *whatsapp.SessionManager
}

// NewNumberHandler membuat instance baru NumberHandler.
func NewNumberHandler(manager *whatsapp.SessionManager) *NumberHandler {
	return &NumberHandler{manager: manager}
}

type checkNumberRequest struct {
	SessionID string   `json:"session_id"`
	Numbers   []string `json:"numbers"`
}

type checkNumberResult struct {
	InputNumber      string `json:"input_number"`
	NormalizedNumber string `json:"normalized_number"`
	IsRegistered     bool   `json:"is_registered"`
	JID              string `json:"jid"`
}

// Check menangani POST /api/number/check untuk validasi standalone maupun bulk.
func (h *NumberHandler) Check(c *fiber.Ctx) error {
	var req checkNumberRequest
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
			"message": "session_id tidak valid",
		})
	}

	if len(req.Numbers) == 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Field numbers wajib berisi minimal satu nomor",
		})
	}

	if len(req.Numbers) > maxBulkCheckNumbers {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Maksimum 100 nomor dalam satu permintaan bulk check",
		})
	}

	cli, exists := h.manager.GetClient(req.SessionID)
	if !exists || !cli.IsConnected() || !cli.IsLoggedIn() {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  false,
			"message": "Sesi WhatsApp belum aktif atau belum terhubung",
		})
	}

	// Normalisasi seluruh array dan susun query unik berawalan "+".
	results := make([]checkNumberResult, len(req.Numbers))
	querySet := make(map[string]struct{}, len(req.Numbers))
	queryList := make([]string, 0, len(req.Numbers))

	for i, raw := range req.Numbers {
		normalized := utils.NormalizePhoneNumber(raw)
		results[i] = checkNumberResult{
			InputNumber:      raw,
			NormalizedNumber: normalized,
			IsRegistered:     false,
			JID:              "",
		}
		if len(normalized) >= 8 && len(normalized) <= 15 {
			q := "+" + normalized
			if _, seen := querySet[q]; !seen {
				querySet[q] = struct{}{}
				queryList = append(queryList, q)
			}
		}
	}

	if len(queryList) > 0 {
		ctx, cancel := context.WithTimeout(c.UserContext(), 20*time.Second)
		defer cancel()

		resp, err := cli.IsOnWhatsApp(ctx, queryList)
		if err != nil {
			return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
				"status":  false,
				"message": "Gagal memeriksa nomor ke server WhatsApp: " + err.Error(),
			})
		}

		// Petakan hasil berdasarkan nomor yang telah dinormalisasi agar urutan & duplikat tetap akurat.
		registeredMap := make(map[string]struct {
			isIn bool
			jid  string
		}, len(resp))

		for _, item := range resp {
			normKey := utils.NormalizePhoneNumber(item.Query)
			jidVal := ""
			if item.IsIn {
				jidVal = item.JID.String()
			}
			registeredMap[normKey] = struct {
				isIn bool
				jid  string
			}{
				isIn: item.IsIn,
				jid:  jidVal,
			}
		}

		for i := range results {
			if match, ok := registeredMap[results[i].NormalizedNumber]; ok {
				results[i].IsRegistered = match.isIn
				results[i].JID = match.jid
			}
		}
	}

	return c.JSON(fiber.Map{
		"status":     true,
		"session_id": req.SessionID,
		"results":    results,
	})
}

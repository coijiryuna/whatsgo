package middleware

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/gofiber/fiber/v2"

	"wa-api/internal/auth"
	"wa-api/internal/whatsapp"
)

// APIKeyAuth memvalidasi header X-Api-Key terhadap API_KEY dari konfigurasi server.
func APIKeyAuth(expectedAPIKey string) fiber.Handler {
	expectedBytes := []byte(expectedAPIKey)

	return func(c *fiber.Ctx) error {
		providedKey := strings.TrimSpace(c.Get("X-Api-Key"))
		if providedKey == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"status":  false,
				"message": "Header X-Api-Key wajib disertakan",
			})
		}

		// Perbandingan constant-time mencegah kebocoran panjang/karakter via timing attack.
		if subtle.ConstantTimeCompare([]byte(providedKey), expectedBytes) != 1 {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"status":  false,
				"message": "API Key tidak valid",
			})
		}

		return c.Next()
	}
}

// DashboardAuth memvalidasi cookie sesi dashboard yang ditandatangani.
func DashboardAuth(secret string, jsonResponses bool, users *auth.UserStore) fiber.Handler {
	return func(c *fiber.Ctx) error {
		user, err := auth.ValidateToken(secret, c.Cookies(auth.CookieName, ""))
		if err != nil {
			if jsonResponses {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
					"status":  false,
					"message": "Login diperlukan untuk mengakses endpoint ini",
				})
			}
			return c.Redirect("/login", fiber.StatusTemporaryRedirect)
		}
		role := "user"
		if users != nil {
			if r, err := users.Role(c.Context(), user); err == nil {
				role = r
			}
		}
		c.Locals("dashboard_user", user)
		c.Locals("dashboard_role", role)
		return c.Next()
	}
}

// SessionAPIKeyAuth memvalidasi X-Api-Key terhadap master key atau API key milik session_id.
func SessionAPIKeyAuth(manager *whatsapp.SessionManager, masterKey string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		providedKey := strings.TrimSpace(c.Get("X-Api-Key"))
		if providedKey == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"status":  false,
				"message": "Header X-Api-Key wajib disertakan",
			})
		}

		if subtle.ConstantTimeCompare([]byte(providedKey), []byte(masterKey)) == 1 {
			return c.Next()
		}

		sessionID := strings.TrimSpace(c.Params("session_id"))
		if sessionID == "" {
			var body struct {
				SessionID string `json:"session_id"`
			}
			if err := json.Unmarshal(c.Body(), &body); err == nil {
				sessionID = strings.TrimSpace(body.SessionID)
			}
		}
		// Fallback: ekstrak session_id dari path (contoh: /api/messages/incoming/:session_id)
		if sessionID == "" {
			path := strings.Trim(c.Path(), "/")
			parts := strings.Split(path, "/")
			if len(parts) > 0 {
				sessionID = parts[len(parts)-1]
			}
		}

		log.Printf("[SessionAPIKeyAuth] path=%s session_id=%q provided_key=%q", c.Path(), sessionID, providedKey)

		if sessionID == "" || !manager.ValidateAPIKey(c.Context(), providedKey, sessionID) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"status":  false,
				"message": "API Key tidak valid untuk session_id tersebut",
			})
		}

		return c.Next()
	}
}

// SessionOwnership membatasi aksi pada sesi milik user login (admin bebas).
func SessionOwnership(repo *whatsapp.SessionStore) fiber.Handler {
	return func(c *fiber.Ctx) error {
		sessionID := strings.TrimSpace(c.Params("session_id"))
		if sessionID == "" {
			var body struct {
				SessionID string `json:"session_id"`
			}
			if err := json.Unmarshal(c.Body(), &body); err == nil {
				sessionID = strings.TrimSpace(body.SessionID)
			}
		}
		if sessionID == "" {
			return c.Next()
		}

		owner, err := repo.Owner(c.Context(), sessionID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return c.Next()
			}
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"status":  false,
				"message": "Gagal memeriksa kepemilikan sesi",
			})
		}

		current, _ := c.Locals("dashboard_user").(string)
		role, _ := c.Locals("dashboard_role").(string)
		if role != "admin" && owner != current {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"status":  false,
				"message": "Anda tidak memiliki akses ke sesi ini",
			})
		}
		return c.Next()
	}
}

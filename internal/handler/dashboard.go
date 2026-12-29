package handler

import (
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"wa-api/internal/auth"
	"wa-api/internal/web"
	"wa-api/internal/whatsapp"
)

// DashboardHandler menangani halaman login/dashboard dan API internal dashboard.
type DashboardHandler struct {
	manager      *whatsapp.SessionManager
	queue        *whatsapp.QueueManager
	repo         *whatsapp.SessionStore
	users        *auth.UserStore
	apiKey       string
	secret       string
	cookieSecure bool
	sessionTTL   time.Duration
}

// NewDashboardHandler membuat instance baru DashboardHandler.
func NewDashboardHandler(manager *whatsapp.SessionManager, queue *whatsapp.QueueManager, repo *whatsapp.SessionStore, users *auth.UserStore, apiKey, secret string, cookieSecure bool, sessionTTL time.Duration) *DashboardHandler {
	return &DashboardHandler{
		manager:      manager,
		queue:        queue,
		repo:         repo,
		users:        users,
		apiKey:       apiKey,
		secret:       secret,
		cookieSecure: cookieSecure,
		sessionTTL:   sessionTTL,
	}
}

// LoginPage menampilkan halaman login.
func (h *DashboardHandler) LoginPage(c *fiber.Ctx) error {
	return c.Type("html").SendString(web.LoginHTML)
}

// RegisterPage menampilkan halaman registrasi.
func (h *DashboardHandler) RegisterPage(c *fiber.Ctx) error {
	return c.Type("html").SendString(web.RegisterHTML)
}

// Register membuat user baru dan mengarahkan ke halaman login.
func (h *DashboardHandler) Register(c *fiber.Ctx) error {
	var req struct {
		Username string `json:"username" form:"username"`
		Password string `json:"password" form:"password"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Body registrasi tidak valid",
		})
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Username dan password wajib diisi",
		})
	}
	if len(req.Password) < 6 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Password minimal 6 karakter",
		})
	}
	if _, err := h.users.Register(c.Context(), req.Username, req.Password); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}
	return c.JSON(fiber.Map{
		"status":   true,
		"message":  "Registrasi berhasil, silakan login",
		"redirect": "/login",
	})
}

// DashboardPage menampilkan dashboard (dilindungi middleware).
func (h *DashboardHandler) DashboardPage(c *fiber.Ctx) error {
	return c.Type("html").SendString(web.DashboardHTML)
}

// Login memvalidasi kredensial dan membuat cookie sesi.
func (h *DashboardHandler) Login(c *fiber.Ctx) error {
	var req struct {
		Username string `json:"username" form:"username"`
		Password string `json:"password" form:"password"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Body login tidak valid",
		})
	}

	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Username dan password wajib diisi",
		})
	}

	ok, err := h.users.Verify(c.Context(), req.Username, req.Password)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal memvalidasi kredensial",
		})
	}
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"status":  false,
			"message": "Username atau password salah",
		})
	}

	token, err := auth.GenerateToken(h.secret, req.Username, h.sessionTTL)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal membuat sesi login",
		})
	}

	c.Cookie(&fiber.Cookie{
		Name:     auth.CookieName,
		Value:    token,
		HTTPOnly: true,
		Secure:   h.cookieSecure,
		SameSite: "Lax",
		Path:     "/",
		MaxAge:   int(h.sessionTTL.Seconds()),
	})

	return c.JSON(fiber.Map{
		"status":   true,
		"message":  "Login berhasil",
		"redirect": "/dashboard",
	})
}

// Logout menghapus cookie sesi.
func (h *DashboardHandler) Logout(c *fiber.Ctx) error {
	c.Cookie(&fiber.Cookie{
		Name:     auth.CookieName,
		Value:    "",
		HTTPOnly: true,
		Secure:   h.cookieSecure,
		SameSite: "Lax",
		Path:     "/",
		Expires:  time.Now().Add(-time.Second),
		MaxAge:   -1,
	})
	return c.JSON(fiber.Map{
		"status":  true,
		"message": "Logout berhasil",
	})
}

// Stats mengembalikan ringkasan statistik dashboard.
func (h *DashboardHandler) Stats(c *fiber.Ctx) error {
	owner, _ := c.Locals("dashboard_user").(string)
	role, _ := c.Locals("dashboard_role").(string)
	if role == "admin" {
		owner = "admin"
	}
	if owner == "" {
		owner = "admin"
	}
	records, err := h.repo.ListByOwner(c.Context(), owner)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal membaca data sesi",
		})
	}

	active, disconnected, pending := 0, 0, 0
	for _, rec := range records {
		cli, ok := h.manager.GetClient(rec.SessionID)
		if ok && cli.IsLoggedIn() && cli.IsConnected() {
			active++
		} else {
			disconnected++
		}
		if ok {
			pending += h.queue.PendingCount(rec.SessionID)
		}
	}

	return c.JSON(fiber.Map{
		"status":                true,
		"total_sessions":        len(records),
		"active_sessions":       active,
		"disconnected_sessions": disconnected,
		"pending_queue":         pending,
	})
}

// Sessions mengembalikan daftar seluruh sesi.
func (h *DashboardHandler) Sessions(c *fiber.Ctx) error {
	owner, _ := c.Locals("dashboard_user").(string)
	role, _ := c.Locals("dashboard_role").(string)
	if role == "admin" {
		owner = "admin"
	}
	if owner == "" {
		owner = "admin"
	}
	records, err := h.repo.ListByOwner(c.Context(), owner)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal membaca data sesi",
		})
	}

	type row struct {
		SessionID    string `json:"session_id"`
		Status       string `json:"status"`
		JID          string `json:"jid"`
		Phone        string `json:"phone"`
		PushName     string `json:"push_name"`
		APIKey       string `json:"api_key"`
		IsConnected  bool   `json:"is_connected"`
		IsLoggedIn   bool   `json:"is_logged_in"`
		PendingQueue int    `json:"pending_queue"`
		CreatedAt    string `json:"created_at"`
	}

	out := make([]row, 0, len(records))
	for _, rec := range records {
		r := row{
			SessionID: rec.SessionID,
			JID:       rec.DeviceJID,
			PushName:  "",
			CreatedAt: rec.CreatedAt.Format(time.RFC3339),
		}

		cli, ok := h.manager.GetClient(rec.SessionID)
		if ok {
			r.IsConnected = cli.IsConnected()
			r.IsLoggedIn = cli.IsLoggedIn()
			if cli.Store != nil {
				if cli.Store.ID != nil && r.JID == "" {
					r.JID = cli.Store.ID.String()
				}
				r.PushName = cli.Store.PushName
			}
			r.PendingQueue = h.queue.PendingCount(rec.SessionID)
		}
		r.APIKey = h.manager.GetAPIKey(rec.SessionID)
		if r.APIKey == "" {
			r.APIKey = h.manager.GetOrCreateAPIKey(rec.SessionID)
		}
		if r.IsConnected && r.IsLoggedIn {
			r.Status = "CONNECTED"
		} else {
			r.Status = "DISCONNECTED"
		}
		r.Phone = displayPhone(r.JID)
		out = append(out, r)
	}

	return c.JSON(fiber.Map{
		"status":   true,
		"sessions": out,
	})
}

// Status mengembalikan status satu sesi.
func (h *DashboardHandler) Status(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.Params("id"))
	if sessionID == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}

	cli, exists := h.manager.GetClient(sessionID)
	if !exists {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{
			"status":  false,
			"message": "Sesi tidak ditemukan",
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
		"phone":         displayPhone(jidStr),
		"push_name":     pushName,
		"pending_queue": h.queue.PendingCount(sessionID),
	})
}

// Info mengembalikan API key dan contoh integrasi untuk dashboard.
func (h *DashboardHandler) Info(c *fiber.Ctx) error {
	user, _ := c.Locals("dashboard_user").(string)
	role, _ := c.Locals("dashboard_role").(string)

	scheme := "http"
	if c.Protocol() == "https" {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(c.Get("X-Forwarded-Proto")); forwarded != "" {
		scheme = forwarded
	}
	host := c.Hostname()
	if forwardedHost := strings.TrimSpace(c.Get("X-Forwarded-Host")); forwardedHost != "" {
		host = forwardedHost
	}
	baseURL := scheme + "://" + host

	apiKey := h.apiKey
	sessionID := strings.TrimSpace(c.Query("session_id"))
	if sessionID != "" {
		owner, err := h.repo.Owner(c.Context(), sessionID)
		if err == nil {
			if role != "admin" && owner != user {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"status":  false,
					"message": "Anda tidak memiliki akses ke sesi ini",
				})
			}
		}
		if key := h.manager.GetAPIKey(sessionID); key != "" {
			apiKey = key
		}
	}
	if sessionID == "" {
		sessionID = "nomor_1"
	}

	return c.JSON(fiber.Map{
		"status":     true,
		"username":   user,
		"session_id": sessionID,
		"api_key":    apiKey,
		"examples": fiber.Map{
			"curl": fmt.Sprintf("curl -X POST %s/api/number/check -H \"Content-Type: application/json\" -H \"X-Api-Key: %s\" -d '{\"session_id\":\"%s\",\"numbers\":[\"08123456789\"]}'", baseURL, apiKey, sessionID),
			"php":  fmt.Sprintf("curl -X POST %s/api/message/send-text -H \"Content-Type: application/json\" -H \"X-Api-Key: %s\" -d '{\"session_id\":\"%s\",\"to\":\"08123456789\",\"message\":\"Halo\",\"async\":true}'", baseURL, apiKey, sessionID),
			"node": fmt.Sprintf("fetch('%s/api/message/send-text',{method:'POST',headers:{'Content-Type':'application/json','X-Api-Key':'%s'},body:JSON.stringify({session_id:'%s',to:'08123456789',message:'Halo',async:true})})", baseURL, apiKey, sessionID),
		},
	})
}

// Me mengembalikan user yang sedang login.
func (h *DashboardHandler) Me(c *fiber.Ctx) error {
	user, _ := c.Locals("dashboard_user").(string)
	return c.JSON(fiber.Map{
		"status":   true,
		"username": user,
	})
}

func displayPhone(jid string) string {
	if jid == "" {
		return ""
	}
	if idx := strings.Index(jid, "@"); idx >= 0 {
		return jid[:idx]
	}
	return jid
}

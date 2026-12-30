package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	_ "github.com/jackc/pgx/v5/stdlib"
	waCompanionReg "go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"

	"wa-api/internal/auth"
	"wa-api/internal/config"
	"wa-api/internal/handler"
	"wa-api/internal/middleware"
	"wa-api/internal/web"
	"wa-api/internal/whatsapp"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("gagal memuat konfigurasi: %v", err)
	}

	if cfg.DashboardSecret == "" {
		secret, err := auth.GenerateSecret()
		if err != nil {
			log.Fatalf("gagal menghasilkan secret dashboard: %v", err)
		}
		cfg.DashboardSecret = secret
		log.Printf("PERINGATAN: DASHBOARD_SECRET tidak diatur, secret sementara dibuat (sesi akan invalid setelah restart).")
	}

	// Sesuaikan identitas perangkat yang tampil saat link device (Chrome/Firefox).
	version := [3]uint32{10, 0, 0}
	parts := strings.Split(cfg.DeviceVersion, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		if n, err := strconv.Atoi(parts[i]); err == nil {
			version[i] = uint32(n)
		}
	}
	store.SetOSInfo(cfg.DeviceOS, version)
	switch strings.ToUpper(cfg.DevicePlatform) {
	case "FIREFOX":
		store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_FIREFOX.Enum()
	case "EDGE":
		store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_EDGE.Enum()
	case "SAFARI":
		store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_SAFARI.Enum()
	case "OPERA":
		store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_OPERA.Enum()
	default:
		store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_CHROME.Enum()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Koneksi PostgreSQL menggunakan driver pure-Go pgx/v5 (aman untuk CGO_ENABLED=0).
	// Parameter search_path di DATABASE_URL mengarahkan seluruh tabel whatsmeow ke schema khusus.
	db, err := sql.Open("pgx", cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("gagal membuka koneksi PostgreSQL: %v", err)
	}
	defer db.Close()

	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)

	pingCtx, pingCancel := context.WithTimeout(ctx, 10*time.Second)
	if err := db.PingContext(pingCtx); err != nil {
		pingCancel()
		log.Fatalf("gagal ping database PostgreSQL: %v", err)
	}
	pingCancel()

	// Inisialisasi schema & tabel mapping session_id -> device_jid.
	sessionRepo := whatsapp.NewSessionStore(db)
	initCtx, initCancel := context.WithTimeout(ctx, 15*time.Second)
	if err := sessionRepo.EnsureSchema(initCtx); err != nil {
		initCancel()
		log.Fatalf("gagal membuat tabel mapping wa_sessions: %v", err)
	}
	initCancel()

	// Inisialisasi tabel pesan masuk.
	incomingStore := whatsapp.NewIncomingStore(db)
	incomingCtx, incomingCancel := context.WithTimeout(ctx, 15*time.Second)
	if err := incomingStore.EnsureSchema(incomingCtx); err != nil {
		incomingCancel()
		log.Fatalf("gagal membuat tabel incoming_messages: %v", err)
	}
	incomingCancel()

	userStore := auth.NewUserStore(db)
	adminCtx, adminCancel := context.WithTimeout(ctx, 15*time.Second)
	if err := userStore.EnsureSchema(adminCtx); err != nil {
		adminCancel()
		log.Fatalf("gagal membuat tabel dashboard_users: %v", err)
	}
	if cfg.AdminUsername != "" || cfg.AdminPassword != "" {
		adminUser := cfg.AdminUsername
		if adminUser == "" {
			adminUser = "admin"
		}
		adminPass := cfg.AdminPassword
		if adminPass == "" {
			adminPass = "admin"
		}
		if err := userStore.UpsertAdmin(adminCtx, adminUser, adminPass); err != nil {
			adminCancel()
			log.Fatalf("gagal membuat user admin dari .env: %v", err)
		}
	} else {
		count, err := userStore.Count(adminCtx)
		if err != nil {
			adminCancel()
			log.Fatalf("gagal menghitung user dashboard: %v", err)
		}
		if count == 0 {
			if err := userStore.UpsertAdmin(adminCtx, "admin", "admin"); err != nil {
				adminCancel()
				log.Fatalf("gagal membuat user admin default: %v", err)
			}
			log.Printf("PERINGATAN: user admin default dibuat (admin/admin). Segera ubah lewat ADMIN_USERNAME/ADMIN_PASSWORD.")
		}
	}
	adminCancel()

	// Inisialisasi whatsmeow sqlstore dengan dialect "postgres".
	dbLog := waLog.Stdout("Database", cfg.WALogLevel, true)
	container := sqlstore.NewWithDB(db, "postgres", dbLog)

	upgradeCtx, upgradeCancel := context.WithTimeout(ctx, 30*time.Second)
	if err := container.Upgrade(upgradeCtx); err != nil {
		upgradeCancel()
		log.Fatalf("gagal menjalankan migrasi internal whatsmeow: %v", err)
	}
	upgradeCancel()

	// Siapkan webhook dispatcher & thread-safe SessionManager.
	webhookDispatcher := whatsapp.NewWebhookDispatcher(cfg.WebhookURL, cfg.WebhookTimeout)
	manager := whatsapp.NewSessionManager(ctx, container, sessionRepo, incomingStore, webhookDispatcher, cfg.WALogLevel)
	queueManager := whatsapp.NewQueueManager(ctx, manager, whatsapp.QueueConfig{
		MinDelayMs:       cfg.MinDelayMs,
		MaxDelayMs:       cfg.MaxDelayMs,
		TypingDurationMs: cfg.TypingDurationMs,
		BufferSize:       cfg.QueueBufferSize,
	})

	// Muat ulang dan sambungkan kembali seluruh sesi perangkat yang tersimpan di PostgreSQL.
	restoreCtx, restoreCancel := context.WithTimeout(ctx, 30*time.Second)
	restored, err := manager.RestoreAllSessions(restoreCtx)
	restoreCancel()
	if err != nil {
		log.Printf("peringatan saat auto-restore sesi: %v", err)
	} else {
		log.Printf("auto-restore selesai: %d sesi aktif dimuat dari PostgreSQL", restored)
	}

	// Inisialisasi server HTTP Fiber v2 yang ringan dan hemat memori.
	app := fiber.New(fiber.Config{
		AppName:               "WhatsApp API Self-Hosted",
		DisableStartupMessage: false,
		BodyLimit:             4 * 1024 * 1024,
		ReadTimeout:           30 * time.Second,
		WriteTimeout:          60 * time.Second,
		IdleTimeout:           60 * time.Second,
		ErrorHandler: func(c *fiber.Ctx, err error) error {
			code := fiber.StatusInternalServerError
			msg := "terjadi kesalahan internal pada server"
			var fiberErr *fiber.Error
			if errors.As(err, &fiberErr) {
				code = fiberErr.Code
				msg = fiberErr.Message
			}
			return c.Status(code).JSON(fiber.Map{
				"status":  false,
				"message": msg,
			})
		},
	})

	// Middleware stabilitas & logging global.
	app.Use(recover.New(recover.Config{
		EnableStackTrace: true,
	}))
	app.Use(logger.New(logger.Config{
		Format: "[${time}] ${status} - ${latency} ${method} ${path}\n",
	}))

	// Endpoint health check ringan tanpa autentikasi untuk monitoring systemd / load balancer.
	app.Get("/", func(c *fiber.Ctx) error {
		return c.Redirect("/login", fiber.StatusTemporaryRedirect)
	})

	app.Get("/health", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"status":          true,
			"active_sessions": manager.Count(),
		})
	})
	app.Get("/logo.png", func(c *fiber.Ctx) error {
		return c.Type("png").Send(web.LogoPNG)
	})

	// Group /api dilindungi middleware autentikasi X-Api-Key global.
	api := app.Group("/api", middleware.SessionAPIKeyAuth(manager, cfg.APIKey))

	sessionHandler := handler.NewSessionHandler(manager, queueManager, cfg.QRTimeout)
	numberHandler := handler.NewNumberHandler(manager)
	messageHandler := handler.NewMessageHandler(manager, queueManager, incomingStore, cfg.MaxMediaSizeBytes)
	dashboardHandler := handler.NewDashboardHandler(manager, queueManager, sessionRepo, userStore, cfg.APIKey, cfg.DashboardSecret, cfg.CookieSecure, cfg.SessionTTL)

	contactHandler := handler.NewContactHandler(manager)
	incomingHandler := handler.NewIncomingMessageHandler(manager, incomingStore)

	// Manajemen sesi multi-device.
	api.Post("/session/start", middleware.APIKeyAuth(cfg.APIKey), sessionHandler.Start)
	api.Get("/session/status/:session_id", sessionHandler.Status)
	api.Delete("/session/logout/:session_id", sessionHandler.Logout)

	// Validasi & pengecekan nomor WhatsApp (standalone & bulk).
	api.Post("/number/check", numberHandler.Check)

	// Daftar kontak dan grup per sesi.
	api.Get("/contacts/:session_id", contactHandler.Contacts)
	api.Get("/groups/:session_id", contactHandler.Groups)

	// Daftar pesan masuk per sesi.
	api.Get("/messages/incoming/:session_id", incomingHandler.List)
	api.Get("/messages/conversation/:session_id/:jid", incomingHandler.Conversation)

	// Pengiriman pesan dengan validasi VerifyWhatsAppNumber wajib.
	api.Post("/message/send-text", messageHandler.SendText)
	api.Post("/message/send-media", messageHandler.SendMedia)
	api.Post("/message/send-file", messageHandler.SendFile)

	// Halaman login dan dashboard.
	app.Get("/login", dashboardHandler.LoginPage)
	app.Post("/login", dashboardHandler.Login)
	app.Get("/register", dashboardHandler.RegisterPage)
	app.Post("/register", dashboardHandler.Register)
	app.Post("/logout", dashboardHandler.Logout)
	app.Get("/dashboard", middleware.DashboardAuth(cfg.DashboardSecret, false, userStore), dashboardHandler.DashboardPage)

	// API internal dashboard (cookie auth).
	admin := app.Group("/admin/api", middleware.DashboardAuth(cfg.DashboardSecret, true, userStore), middleware.SessionOwnership(sessionRepo))
	admin.Get("/stats", dashboardHandler.Stats)
	admin.Get("/sessions", dashboardHandler.Sessions)
	admin.Get("/sessions/:id/status", dashboardHandler.Status)
	admin.Post("/sessions/start", sessionHandler.Start)
	admin.Delete("/sessions/:id/logout", sessionHandler.Logout)
	admin.Post("/numbers/check", numberHandler.Check)
	admin.Get("/contacts/:session_id", contactHandler.Contacts)
	admin.Get("/groups/:session_id", contactHandler.Groups)
	admin.Get("/messages/incoming/:session_id", incomingHandler.List)
	admin.Get("/messages/conversation/:session_id/:jid", incomingHandler.Conversation)
	admin.Post("/messages/text", messageHandler.SendText)
	admin.Post("/messages/media", messageHandler.SendMedia)
	admin.Post("/messages/file", messageHandler.SendFile)
	admin.Get("/info", dashboardHandler.Info)
	admin.Get("/me", dashboardHandler.Me)

	// Graceful shutdown saat menerima sinyal SIGINT / SIGTERM.
	shutdownCh := make(chan os.Signal, 1)
	signal.Notify(shutdownCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		sig := <-shutdownCh
		log.Printf("menerima sinyal %v, menutup server dan koneksi WhatsApp...", sig)
		cancel()
		manager.DisconnectAll()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		if err := app.ShutdownWithContext(shutdownCtx); err != nil {
			log.Printf("gagal shutdown HTTP server dengan rapi: %v", err)
		}
	}()

	listenAddr := fmt.Sprintf(":%s", cfg.Port)
	log.Printf("WhatsApp API berjalan di %s (environment: %s)", listenAddr, cfg.AppEnv)
	if err := app.Listen(listenAddr); err != nil {
		log.Fatalf("server berhenti dengan error: %v", err)
	}
}

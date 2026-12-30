package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"

	"wa-api/internal/utils"
	"wa-api/internal/whatsapp"
)

// MessageHandler menangani pengiriman pesan teks dan media dengan validasi nomor ketat.
type MessageHandler struct {
	manager           *whatsapp.SessionManager
	queue             *whatsapp.QueueManager
	repo              *whatsapp.IncomingStore
	maxMediaSizeBytes int64
	httpClient        *http.Client
}

// NewMessageHandler membuat instance baru MessageHandler.
func NewMessageHandler(manager *whatsapp.SessionManager, queue *whatsapp.QueueManager, repo *whatsapp.IncomingStore, maxMediaSizeBytes int64) *MessageHandler {
	return &MessageHandler{
		manager:           manager,
		queue:             queue,
		repo:              repo,
		maxMediaSizeBytes: maxMediaSizeBytes,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

type sendTextRequest struct {
	SessionID string `json:"session_id"`
	To        string `json:"to"`
	Message   string `json:"message"`
	Async     *bool  `json:"async"`
}

type sendMediaRequest struct {
	SessionID string `json:"session_id"`
	To        string `json:"to"`
	MediaURL  string `json:"media_url"`
	Caption   string `json:"caption"`
	Type      string `json:"type"` // "image" | "document"
	Async     *bool  `json:"async"`
}

// SendText menangani POST /api/message/send-text.
func (h *MessageHandler) SendText(c *fiber.Ctx) error {
	var req sendTextRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Body JSON tidak valid",
		})
	}

	req.SessionID = strings.TrimSpace(req.SessionID)
	req.To = strings.TrimSpace(req.To)
	req.Message = strings.TrimSpace(req.Message)

	async := true
	if req.Async != nil {
		async = *req.Async
	}

	if !utils.IsValidSessionID(req.SessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}
	if req.To == "" || req.Message == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Field to dan message wajib diisi",
		})
	}

	cli, exists := h.manager.GetClient(req.SessionID)
	if !exists || !cli.IsConnected() || !cli.IsLoggedIn() {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  false,
			"message": "Sesi WhatsApp belum aktif atau belum terhubung",
		})
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 25*time.Second)
	defer cancel()

	// WAJIB: Validasi nomor tujuan sebelum pengiriman pesan.
	recipientJID, err := whatsapp.VerifyWhatsAppNumber(ctx, cli, req.To)
	if err != nil {
		if errors.Is(err, whatsapp.ErrNumberNotRegistered) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status":  false,
				"message": "Nomor tujuan tidak terdaftar di WhatsApp",
			})
		}
		if errors.Is(err, whatsapp.ErrInvalidTarget) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status":  false,
				"message": err.Error(),
			})
		}
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	job := whatsapp.MessageJob{
		SessionID: req.SessionID,
		JID:       recipientJID,
		Send: func(ctx context.Context, cli *whatsmeow.Client) (string, int64, error) {
			resp, err := cli.SendMessage(ctx, recipientJID, &waE2E.Message{
				Conversation: proto.String(req.Message),
			})
			if err != nil {
				return "", 0, err
			}
			return resp.ID, resp.Timestamp.Unix(), nil
		},
		Result: make(chan whatsapp.MessageResult, 1),
	}

	pos, err := h.queue.Enqueue(req.SessionID, job)
	if err != nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	// Simpan pesan keluar teks ke riwayat percakapan.
	phoneOut := whatsapp.ExtractPhoneNumberFromJID(req.To)
	jidOut := phoneOut + "@s.whatsapp.net"
	_ = h.repo.Insert(c.UserContext(), req.SessionID, jidOut, phoneOut, "", req.Message, false, "out", time.Now().Unix())

	if async {
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
			"status":         true,
			"message":        "Pesan masuk antrean",
			"queue_position": pos,
		})
	}

	select {
	case res := <-job.Result:
		if res.Err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"status":  false,
				"message": fmt.Sprintf("Gagal mengirim pesan teks: %v", res.Err),
			})
		}
		return c.JSON(fiber.Map{
			"status":     true,
			"session_id": req.SessionID,
			"to":         recipientJID.String(),
			"message_id": res.MessageID,
			"timestamp":  res.Timestamp,
		})
	case <-ctx.Done():
		return c.Status(fiber.StatusGatewayTimeout).JSON(fiber.Map{
			"status":  false,
			"message": "Timeout menunggu antrean pengiriman",
		})
	}
}

// SendFile menangani POST /api/message/send-file (upload langsung dari klien).
func (h *MessageHandler) SendFile(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.FormValue("session_id"))
	to := strings.TrimSpace(c.FormValue("to"))
	fileType := strings.ToLower(strings.TrimSpace(c.FormValue("type")))
	caption := c.FormValue("caption")
	async := true
	if v := strings.TrimSpace(c.FormValue("async")); v != "" {
		async = strings.EqualFold(v, "true")
	}

	if !utils.IsValidSessionID(sessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}
	if to == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Field to wajib diisi",
		})
	}

	fileHeader, err := c.FormFile("file")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Field file wajib diisi",
		})
	}

	f, err := fileHeader.Open()
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal membuka file upload",
		})
	}
	defer f.Close()

	limited := io.LimitReader(f, h.maxMediaSizeBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Gagal membaca file upload",
		})
	}
	if int64(len(data)) > h.maxMediaSizeBytes {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": fmt.Sprintf("Ukuran file melebihi batas maksimum %d MB", h.maxMediaSizeBytes/(1024*1024)),
		})
	}
	if len(data) == 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "File upload kosong",
		})
	}

	detectedMime := strings.TrimSpace(strings.Split(fileHeader.Header.Get("Content-Type"), ";")[0])
	if detectedMime == "" || detectedMime == "application/octet-stream" {
		detectedMime = http.DetectContentType(data)
	}

	fileName := fileHeader.Filename
	if fileName == "" {
		fileName = "file"
	}

	if fileType == "" {
		if strings.HasPrefix(detectedMime, "image/") {
			fileType = "image"
		} else {
			fileType = "document"
		}
	}
	if fileType != "image" && fileType != "document" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Field type harus bernilai 'image' atau 'document'",
		})
	}

	cli, exists := h.manager.GetClient(sessionID)
	if !exists || !cli.IsConnected() || !cli.IsLoggedIn() {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  false,
			"message": "Sesi WhatsApp belum aktif atau belum terhubung",
		})
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 60*time.Second)
	defer cancel()

	recipientJID, err := whatsapp.VerifyWhatsAppNumber(ctx, cli, to)
	if err != nil {
		if errors.Is(err, whatsapp.ErrNumberNotRegistered) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status":  false,
				"message": "Nomor tujuan tidak terdaftar di WhatsApp",
			})
		}
		if errors.Is(err, whatsapp.ErrInvalidTarget) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status":  false,
				"message": err.Error(),
			})
		}
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	fileBytes := data
	msgType := fileType

	job := whatsapp.MessageJob{
		SessionID: sessionID,
		JID:       recipientJID,
		Send: func(ctx context.Context, cli *whatsmeow.Client) (string, int64, error) {
			var uploaded whatsmeow.UploadResponse
			var err error
			var msg *waE2E.Message
			if msgType == "image" {
				uploaded, err = cli.Upload(ctx, fileBytes, whatsmeow.MediaImage)
				if err != nil {
					return "", 0, fmt.Errorf("gagal mengunggah gambar: %w", err)
				}
				msg = &waE2E.Message{
					ImageMessage: &waE2E.ImageMessage{
						Caption:       proto.String(caption),
						Mimetype:      proto.String(detectedMime),
						URL:           proto.String(uploaded.URL),
						DirectPath:    proto.String(uploaded.DirectPath),
						MediaKey:      uploaded.MediaKey,
						FileEncSHA256: uploaded.FileEncSHA256,
						FileSHA256:    uploaded.FileSHA256,
						FileLength:    proto.Uint64(uploaded.FileLength),
					},
				}
			} else {
				uploaded, err = cli.Upload(ctx, fileBytes, whatsmeow.MediaDocument)
				if err != nil {
					return "", 0, fmt.Errorf("gagal mengunggah dokumen: %w", err)
				}
				msg = &waE2E.Message{
					DocumentMessage: &waE2E.DocumentMessage{
						Title:         proto.String(fileName),
						FileName:      proto.String(fileName),
						Caption:       proto.String(caption),
						Mimetype:      proto.String(detectedMime),
						URL:           proto.String(uploaded.URL),
						DirectPath:    proto.String(uploaded.DirectPath),
						MediaKey:      uploaded.MediaKey,
						FileEncSHA256: uploaded.FileEncSHA256,
						FileSHA256:    uploaded.FileSHA256,
						FileLength:    proto.Uint64(uploaded.FileLength),
					},
				}
			}
			resp, err := cli.SendMessage(ctx, recipientJID, msg)
			if err != nil {
				return "", 0, err
			}
			return resp.ID, resp.Timestamp.Unix(), nil
		},
		Result: make(chan whatsapp.MessageResult, 1),
	}

	pos, err := h.queue.Enqueue(sessionID, job)
	if err != nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	if async {
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
			"status":         true,
			"message":        "File masuk antrean",
			"queue_position": pos,
		})
	}

	select {
	case res := <-job.Result:
		if res.Err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"status":  false,
				"message": fmt.Sprintf("Gagal mengirim file: %v", res.Err),
			})
		}
		return c.JSON(fiber.Map{
			"status":     true,
			"session_id": sessionID,
			"to":         recipientJID.String(),
			"type":       msgType,
			"file_name":  fileName,
			"mime_type":  detectedMime,
			"size_bytes": len(fileBytes),
			"message_id": res.MessageID,
			"timestamp":  res.Timestamp,
		})
	case <-ctx.Done():
		return c.Status(fiber.StatusGatewayTimeout).JSON(fiber.Map{
			"status":  false,
			"message": "Timeout menunggu antrean pengiriman",
		})
	}
}
func (h *MessageHandler) SendMedia(c *fiber.Ctx) error {
	var req sendMediaRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Body JSON tidak valid",
		})
	}

	req.SessionID = strings.TrimSpace(req.SessionID)
	req.To = strings.TrimSpace(req.To)
	req.MediaURL = strings.TrimSpace(req.MediaURL)
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))

	async := true
	if req.Async != nil {
		async = *req.Async
	}

	if !utils.IsValidSessionID(req.SessionID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "session_id tidak valid",
		})
	}
	if req.To == "" || req.MediaURL == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Field to dan media_url wajib diisi",
		})
	}
	if req.Type != "image" && req.Type != "document" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "Field type harus bernilai 'image' atau 'document'",
		})
	}

	parsedURL, err := url.ParseRequestURI(req.MediaURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": "media_url harus berupa URL http atau https yang valid",
		})
	}

	cli, exists := h.manager.GetClient(req.SessionID)
	if !exists || !cli.IsConnected() || !cli.IsLoggedIn() {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status":  false,
			"message": "Sesi WhatsApp belum aktif atau belum terhubung",
		})
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 60*time.Second)
	defer cancel()

	// WAJIB: Verifikasi nomor tujuan SEBELUM mengunduh media agar tidak membuang bandwidth server.
	recipientJID, err := whatsapp.VerifyWhatsAppNumber(ctx, cli, req.To)
	if err != nil {
		if errors.Is(err, whatsapp.ErrNumberNotRegistered) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status":  false,
				"message": "Nomor tujuan tidak terdaftar di WhatsApp",
			})
		}
		if errors.Is(err, whatsapp.ErrInvalidTarget) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status":  false,
				"message": err.Error(),
			})
		}
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	// Unduh file ke memori dengan batas ukuran maksimum.
	fileBytes, detectedMime, fileName, err := h.downloadMedia(ctx, parsedURL)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	job := whatsapp.MessageJob{
		SessionID: req.SessionID,
		JID:       recipientJID,
		Send: func(ctx context.Context, cli *whatsmeow.Client) (string, int64, error) {
			var uploaded whatsmeow.UploadResponse
			var err error
			var msg *waE2E.Message
			if req.Type == "image" {
				uploaded, err = cli.Upload(ctx, fileBytes, whatsmeow.MediaImage)
				if err != nil {
					return "", 0, fmt.Errorf("gagal mengunggah gambar: %w", err)
				}
				msg = &waE2E.Message{
					ImageMessage: &waE2E.ImageMessage{
						Caption:       proto.String(req.Caption),
						Mimetype:      proto.String(detectedMime),
						URL:           proto.String(uploaded.URL),
						DirectPath:    proto.String(uploaded.DirectPath),
						MediaKey:      uploaded.MediaKey,
						FileEncSHA256: uploaded.FileEncSHA256,
						FileSHA256:    uploaded.FileSHA256,
						FileLength:    proto.Uint64(uploaded.FileLength),
					},
				}
			} else {
				uploaded, err = cli.Upload(ctx, fileBytes, whatsmeow.MediaDocument)
				if err != nil {
					return "", 0, fmt.Errorf("gagal mengunggah dokumen: %w", err)
				}
				msg = &waE2E.Message{
					DocumentMessage: &waE2E.DocumentMessage{
						Title:         proto.String(fileName),
						FileName:      proto.String(fileName),
						Caption:       proto.String(req.Caption),
						Mimetype:      proto.String(detectedMime),
						URL:           proto.String(uploaded.URL),
						DirectPath:    proto.String(uploaded.DirectPath),
						MediaKey:      uploaded.MediaKey,
						FileEncSHA256: uploaded.FileEncSHA256,
						FileSHA256:    uploaded.FileSHA256,
						FileLength:    proto.Uint64(uploaded.FileLength),
					},
				}
			}
			resp, err := cli.SendMessage(ctx, recipientJID, msg)
			if err != nil {
				return "", 0, err
			}
			return resp.ID, resp.Timestamp.Unix(), nil
		},
		Result: make(chan whatsapp.MessageResult, 1),
	}

	pos, err := h.queue.Enqueue(req.SessionID, job)
	if err != nil {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"status":  false,
			"message": err.Error(),
		})
	}

	// Simpan pesan keluar media ke riwayat percakapan.
	phoneOut := whatsapp.ExtractPhoneNumberFromJID(req.To)
	jidOut := phoneOut + "@s.whatsapp.net"
	_ = h.repo.Insert(c.UserContext(), req.SessionID, jidOut, phoneOut, "", req.Caption, false, "out", time.Now().Unix())

	if async {
		return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
			"status":         true,
			"message":        "Pesan masuk antrean",
			"queue_position": pos,
		})
	}

	select {
	case res := <-job.Result:
		if res.Err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"status":  false,
				"message": fmt.Sprintf("Gagal mengirim media: %v", res.Err),
			})
		}
		return c.JSON(fiber.Map{
			"status":     true,
			"session_id": req.SessionID,
			"to":         recipientJID.String(),
			"type":       req.Type,
			"file_name":  fileName,
			"mime_type":  detectedMime,
			"size_bytes": len(fileBytes),
			"message_id": res.MessageID,
			"timestamp":  res.Timestamp,
		})
	case <-ctx.Done():
		return c.Status(fiber.StatusGatewayTimeout).JSON(fiber.Map{
			"status":  false,
			"message": "Timeout menunggu antrean pengiriman",
		})
	}
}

func (h *MessageHandler) downloadMedia(ctx context.Context, parsedURL *url.URL) ([]byte, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, "", "", fmt.Errorf("gagal menyiapkan unduhan media: %w", err)
	}

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("gagal mengunduh file dari media_url: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("server media mengembalikan HTTP %d", resp.StatusCode)
	}

	// Baca maksimal maxMediaSizeBytes + 1 untuk mendeteksi kelebihan ukuran tanpa OOM.
	limitedReader := io.LimitReader(resp.Body, h.maxMediaSizeBytes+1)
	data, err := io.ReadAll(limitedReader)
	if err != nil {
		return nil, "", "", fmt.Errorf("gagal membaca konten media: %w", err)
	}
	if int64(len(data)) > h.maxMediaSizeBytes {
		return nil, "", "", fmt.Errorf("ukuran file melebihi batas maksimum %d MB", h.maxMediaSizeBytes/(1024*1024))
	}
	if len(data) == 0 {
		return nil, "", "", errors.New("file media kosong")
	}

	mimeType := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = http.DetectContentType(data)
	}

	fileName := path.Base(parsedURL.Path)
	if fileName == "" || fileName == "." || fileName == "/" {
		fileName = "file"
	}

	return data, mimeType, fileName, nil
}

# WhatsApp API Self-Hosted (Go Fiber + whatsmeow + PostgreSQL)

Server REST API multi-device WhatsApp ringan berbasis Go 1.22+, Fiber v2, `go.mau.fi/whatsmeow`, dan PostgreSQL (`pgx/v5/stdlib`). Seluruh sesi disimpan dalam schema PostgreSQL khusus (`whatsapp_api`) dan otomatis dipulihkan saat server restart.

## Instalasi Cepat

```bash
git clone https://github.com/coijiryuna/whatsgo.git
cd whatsgo
```


## 1. Membuat Schema PostgreSQL

```bash
sudo -u postgres psql -c "CREATE DATABASE wa_gateway;"
sudo -u postgres psql -d wa_gateway -c "CREATE SCHEMA IF NOT EXISTS whatsapp_api;"
```

Sesuaikan `DATABASE_URL` di `.env`:

```env
DATABASE_URL=postgres://wa_user:password@127.0.0.1:5432/wa_gateway?sslmode=disable&search_path=whatsapp_api
```

## 2. Unduh Dependensi & Build Binary Ringan

```bash
cp .env.example .env
go get -u go.mau.fi/whatsmeow
go mod tidy
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o wa-api ./cmd/server
```

## 3. Menjalankan dengan systemd (Rekomendasi Debian)

```bash
sudo mkdir -p /opt/wa-api
sudo cp wa-api .env /opt/wa-api/
sudo cp deploy/wa-api.service /etc/systemd/system/wa-api.service
sudo systemctl daemon-reload
sudo systemctl enable --now wa-api
sudo systemctl status wa-api
```

Atau gunakan PM2:

```bash
pm2 start deploy/ecosystem.config.cjs
pm2 save && pm2 startup
```

## 4. Uji Endpoint Utama

```bash
curl -X POST http://127.0.0.1:8080/api/number/check \
  -H "Content-Type: application/json" \
  -H "X-Api-Key: API_KEY_ANDA" \
  -d '{"session_id":"nomor_1","numbers":["08123456789","628987654321"]}'
```

## 5. Autentikasi

- REST API `/api/*`: header `X-Api-Key` (master key dari `.env` atau per-session key).
- Dashboard `/login`, `/dashboard`, `/admin/api/*`: cookie sesi HttpOnly (login username/password dari tabel `dashboard_users`).
- Registrasi user baru: `POST /register` (user pertama otomatis admin).

## 6. Daftar Endpoint REST API (`/api/*`)

### Sesi
- `POST /api/session/start` — Body: `{ "session_id": "nomor_1" }` → `CONNECTED` atau `QR_READY` + `qr_code` base64 + `api_key`.
- `GET /api/session/status/:session_id` → status koneksi, JID, nama profil, antrean.
- `DELETE /api/session/logout/:session_id` → logout perangkat dan hapus sesi.

### Nomor
- `POST /api/number/check` — Body: `{ "session_id", "numbers": ["0812..."] }` (maks 100).

### Pesan
- `POST /api/message/send-text` — Body: `{ "session_id", "to", "message", "async" }`.
- `POST /api/message/send-media` — Body: `{ "session_id", "to", "media_url", "caption", "type": "image|document", "async" }`.
- `POST /api/message/send-file` — Multipart: `session_id`, `to`, `file`, `type` (opsional), `caption`, `async`.
- `GET /api/messages/incoming/:session_id` → daftar pesan masuk (terbaru dulu).
- `GET /api/messages/conversation/:session_id/:jid` → percakapan dengan kontak tertentu.

### Kontak & Grup
- `GET /api/contacts/:session_id` → daftar kontak.
- `GET /api/groups/:session_id` → daftar grup yang diikuti.

### Lainnya
- `GET /health` → health check.
- `GET /login`, `POST /login`, `POST /register`, `POST /logout`, `GET /dashboard`.

## 7. Dashboard Internal API (`/admin/api/*`, cookie auth)

- `GET /admin/api/stats` → ringkasan statistik.
- `GET /admin/api/sessions` → daftar sesi milik user (admin melihat semua).
- `GET /admin/api/sessions/:id/status` → status satu sesi + antrean.
- `POST /admin/api/sessions/start` — Body: `{ "session_id" }`.
- `DELETE /admin/api/sessions/:id/logout`.
- `POST /admin/api/numbers/check`.
- `POST /admin/api/messages/text`.
- `POST /admin/api/messages/media`.
- `POST /admin/api/messages/file` (multipart).
- `GET /admin/api/contacts/:session_id`.
- `GET /admin/api/groups/:session_id`.
- `GET /admin/api/info?session_id=...` → API key & contoh integrasi per sesi.
- `GET /admin/api/me` → user yang login.

## 8. Catatan

- Pengiriman ke grup: isi `to` dengan JID grup `...@g.us`.
- Semua pengiriman pesan wajib lolos `VerifyWhatsAppNumber` (nomor personal lewat `IsOnWhatsApp`).
- Antrean per sesi dengan jeda acak `MIN_DELAY_MS`–`MAX_DELAY_MS` dan status mengetik.

## 9. Webhook Pesan Masuk

- Session Webhook: `http://domain-anda.com/webhook/whatsapp`
- Payload yang dikirim:

```json
{
  "session_id": "nomor_1",
  "from": "62812...@s.whatsapp.net",
  "sender_name": "Nama",
  "message_text": "Halo",
  "timestamp": 1735491600,
  "is_group": false
}
```
## Peringatan: Gunakan dengan bijak, jangan spam, hormati privasi pengguna, untuk menghindari pemblokiran akun WhatsApp.

License: MIT (c) 2026 [CoijiRyuna](https://github.com/coijiryuna)
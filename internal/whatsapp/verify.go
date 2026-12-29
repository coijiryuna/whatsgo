package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"wa-api/internal/utils"
)

var (
	// ErrNumberNotRegistered dikembalikan saat IsOnWhatsApp melaporkan IsIn == false.
	ErrNumberNotRegistered = errors.New("nomor tidak terdaftar di WhatsApp")
	// ErrInvalidTarget dikembalikan saat format nomor atau ID grup tidak valid.
	ErrInvalidTarget = errors.New("format nomor tujuan atau ID grup tidak valid")
)

// VerifyWhatsAppNumber memastikan tujuan valid sebelum pengiriman pesan atau pengunduhan media.
//
// Alur wajib:
//  1. Jika target berakhiran @g.us (ID grup), parse langsung menjadi types.JID tanpa IsOnWhatsApp().
//  2. Jika nomor personal, bersihkan karakter non-digit & konversi 08... -> 628...
//  3. Panggil client.IsOnWhatsApp() dengan format internasional "+<digits>".
//  4. Jika resp[0].IsIn == false, kembalikan ErrNumberNotRegistered ("nomor tidak terdaftar di WhatsApp").
//  5. Jika resp[0].IsIn == true, gunakan resp[0].JID resmi dari WhatsApp untuk SendMessage().
func VerifyWhatsAppNumber(ctx context.Context, client *whatsmeow.Client, target string) (types.JID, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return types.EmptyJID, fmt.Errorf("%w: target kosong", ErrInvalidTarget)
	}

	if client == nil || !client.IsConnected() || !client.IsLoggedIn() {
		return types.EmptyJID, errors.New("sesi WhatsApp belum terhubung atau belum tertaut")
	}

	// Kasus 1: Target adalah ID Grup (@g.us) -> langsung parsing tanpa memanggil IsOnWhatsApp().
	if utils.IsGroupTarget(trimmed) {
		groupJID, err := types.ParseJID(trimmed)
		if err != nil || groupJID.User == "" || groupJID.Server != types.GroupServer {
			return types.EmptyJID, fmt.Errorf("%w: %s", ErrInvalidTarget, trimmed)
		}
		return groupJID, nil
	}

	// Kasus 2: Target adalah nomor personal -> normalisasi ketat terlebih dahulu.
	normalizedPhone := utils.NormalizePhoneNumber(trimmed)
	if len(normalizedPhone) < 8 || len(normalizedPhone) > 15 {
		return types.EmptyJID, fmt.Errorf("%w: panjang digit tidak wajar (%s)", ErrInvalidTarget, normalizedPhone)
	}

	// whatsmeow IsOnWhatsApp membutuhkan prefix "+" agar query usync akurat di server WhatsApp.
	queryPhone := "+" + normalizedPhone
	resp, err := client.IsOnWhatsApp(ctx, []string{queryPhone})
	if err != nil {
		return types.EmptyJID, fmt.Errorf("gagal memeriksa nomor di WhatsApp: %w", err)
	}

	if len(resp) == 0 || !resp[0].IsIn {
		return types.EmptyJID, ErrNumberNotRegistered
	}

	return resp[0].JID, nil
}

package utils

import (
	"regexp"
	"strings"
)

var (
	nonDigitRegex  = regexp.MustCompile("[^0-9]")
	sessionIDRegex = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")
)

// NormalizePhoneNumber membersihkan seluruh karakter non-digit (spasi, +, -, titik, tanda kurung)
// dan mengonversi awalan lokal Indonesia (08...) menjadi kode negara 628...
func NormalizePhoneNumber(phone string) string {
	digits := nonDigitRegex.ReplaceAllString(strings.TrimSpace(phone), "")
	if digits == "" {
		return ""
	}

	// Tangani awalan internasional 0062 -> 62.
	if strings.HasPrefix(digits, "00") && len(digits) > 4 {
		digits = digits[2:]
	}

	// Konversi awalan lokal Indonesia 08... menjadi 628...
	if strings.HasPrefix(digits, "08") {
		digits = "62" + digits[1:]
	} else if strings.HasPrefix(digits, "8") && len(digits) >= 9 && len(digits) <= 13 {
		// Tangani input tanpa nol di depan seperti "8123456789".
		digits = "62" + digits
	}

	return digits
}

// IsGroupTarget memeriksa apakah target merupakan ID grup WhatsApp (@g.us).
func IsGroupTarget(target string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(target)), "@g.us")
}

// IsValidSessionID memastikan session_id aman untuk key map dan penyimpanan database.
func IsValidSessionID(sessionID string) bool {
	return sessionIDRegex.MatchString(strings.TrimSpace(sessionID))
}

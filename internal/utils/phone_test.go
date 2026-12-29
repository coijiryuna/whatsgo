package utils

import "testing"

func TestNormalizePhoneNumber(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "local 08 prefix", input: "08123456789", want: "628123456789"},
		{name: "formatted with spaces and dashes", input: "+62 812-3456-7890", want: "6281234567890"},
		{name: "local with parentheses", input: "(0812) 3456.7890", want: "6281234567890"},
		{name: "already international 62", input: "628987654321", want: "628987654321"},
		{name: "international 0062 prefix", input: "00628123456789", want: "628123456789"},
		{name: "missing leading zero 8xx", input: "81234567890", want: "6281234567890"},
		{name: "foreign country code preserved", input: "+65 9123 4567", want: "6591234567"},
		{name: "non-digit garbage returns empty", input: "abc-+++", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizePhoneNumber(tc.input)
			if got != tc.want {
				t.Fatalf("NormalizePhoneNumber(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestIsGroupTarget(t *testing.T) {
	if !IsGroupTarget("120363021234567890@g.us") {
		t.Fatal("diharapkan true untuk JID grup @g.us")
	}
	if IsGroupTarget("628123456789@s.whatsapp.net") {
		t.Fatal("diharapkan false untuk JID personal")
	}
}

func TestIsValidSessionID(t *testing.T) {
	if !IsValidSessionID("nomor_1") {
		t.Fatal("diharapkan valid untuk nomor_1")
	}
	if IsValidSessionID("nomor 1/bad") {
		t.Fatal("diharapkan tidak valid untuk karakter spasi/slash")
	}
}

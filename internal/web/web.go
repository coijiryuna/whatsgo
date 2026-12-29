package web

import "embed"

//go:embed login.html
var LoginHTML string

//go:embed register.html
var RegisterHTML string

//go:embed dashboard.html
var DashboardHTML string

//go:embed logo.png
var LogoPNG []byte

// Templates tetap tersedia bila diperlukan.
var Templates embed.FS

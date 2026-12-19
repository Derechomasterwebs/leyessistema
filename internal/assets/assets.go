package assets

import "embed"

// FS embeds all SSR HTML templates and static assets (CSS, JS, icons, favicon)
// directly inside the single leyesserver binary.
//
//go:embed templates/*.html static/*
var FS embed.FS

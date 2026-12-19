package edgeext

import "embed"

// FS embeds the unpacked Microsoft Edge Manifest V3 extension files so
// leyesserver can serve them directly as a .zip download from /admin.
//
//go:embed manifest.json popup.html popup.css popup.js background.js content.js README.md
var FS embed.FS

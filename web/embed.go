// Package web embeds the Vite production build for serving by the Go backend.
package web

import "embed"

// Dist contains the ignored Vite build output from web/dist/. Make targets
// build the frontend before compiling or testing any package that imports it.
//
//go:embed all:dist
var Dist embed.FS

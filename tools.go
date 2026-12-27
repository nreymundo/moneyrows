//go:build tools

// Package tools pins development and runtime tool dependencies in go.mod.
// This file is never compiled into the application binary.
package tools

import (
	// SQLite driver pinned for the database slice (ADR 0002).
	_ "modernc.org/sqlite"
)

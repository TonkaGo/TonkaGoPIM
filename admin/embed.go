// Package admin holds the files of the admin page.
package admin

import "embed"

// Files are the templates, scripts and styles.
//
//go:embed templates/*.html static/*
var Files embed.FS

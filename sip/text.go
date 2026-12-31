/*
File: text.go
Description: Validates and sanitizes text that goes into SIP URIs and headers.
Authors: liraRaphael and Claude (AI)
*/

package sip

import (
	"strings"
	"unicode"
)

const maxNameLength = 64

// isDialable reports whether s is safe as the user part of a SIP URI.
func isDialable(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
			strings.ContainsRune("*#+._-", r)) {
			return false
		}
	}
	return true
}

// sanitizeName cleans a caller name before it goes into a header. It comes
// from the phone line, so it must not be able to break or add headers.
func sanitizeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`"\<>`, r) {
			return -1
		}
		return r
	}, s)
	if runes := []rune(s); len(runes) > maxNameLength {
		s = string(runes[:maxNameLength])
	}
	return strings.TrimSpace(s)
}

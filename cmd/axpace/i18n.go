package main

import (
	"fmt"
	"os"
	"strings"
)

// isKorean reports whether user-facing CLI output should use Korean.
// English is the default. Set AXPACE_LANG=ko (or en) to override OS locale.
func isKorean() bool {
	if v := strings.TrimSpace(os.Getenv("AXPACE_LANG")); v != "" {
		return strings.HasPrefix(strings.ToLower(v), "ko")
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return strings.HasPrefix(strings.ToLower(v), "ko")
		}
	}
	return false
}

func tr(en, ko string) string {
	if isKorean() {
		return ko
	}
	return en
}

func trf(en, ko string, args ...any) string {
	return fmt.Sprintf(tr(en, ko), args...)
}

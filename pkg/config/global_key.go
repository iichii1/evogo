package config

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// Block the three previously published example values without embedding them again.
func validGlobalAPIKey(value string) bool {
	if strings.TrimSpace(value) == "" || strings.TrimSpace(value) != value {
		return false
	}
	switch fmt.Sprintf("%x", sha256.Sum256([]byte(value))) {
	case "36ef103f2686849f399dadc64b8b58adaf8862ba36648c355c255a8bcce47297",
		"52a8db81739d42fa20348b648053c582902105ae3ca05024fbc58ad7c1605a93",
		"a0910ad740b22fd2b3ab28d305c1846f942b88867a043eea6dadb2b7232f3c74":
		return false
	}
	return true
}

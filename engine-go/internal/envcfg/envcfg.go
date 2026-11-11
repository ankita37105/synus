// Package envcfg reads SYNUS_* configuration, falling back to the legacy NX_*
// names from the Nexus era (with a one-time deprecation log line).
package envcfg

import (
	"log"
	"os"
	"strings"
	"sync"
)

var warned sync.Map

// Get returns the value of the SYNUS_* variable name, or, when that is unset,
// the legacy NX_* variable with the same suffix. name must start with "SYNUS_".
func Get(name string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	legacy := "NX_" + strings.TrimPrefix(name, "SYNUS_")
	if v := os.Getenv(legacy); v != "" {
		if _, seen := warned.LoadOrStore(legacy, true); !seen {
			log.Printf("synus-hub: deprecated env var %s is set; rename it to %s", legacy, name)
		}
		return v
	}
	return ""
}

// GetDefault is Get with a default for the unset/empty case.
func GetDefault(name, def string) string {
	if v := Get(name); v != "" {
		return v
	}
	return def
}

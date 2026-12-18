package database

import (
	"testing"
	"time"
)

func TestWithConnectTimeout(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"postgres://u:p@h:5432/db?sslmode=disable":                   "postgres://u:p@h:5432/db?connect_timeout=3&sslmode=disable",
		"postgres://u:p@h:5432/db":                                   "postgres://u:p@h:5432/db?connect_timeout=3",
		"postgres://u:p@h:5432/db?connect_timeout=9&sslmode=disable": "postgres://u:p@h:5432/db?connect_timeout=9&sslmode=disable",
	}
	for in, want := range cases {
		if got := withConnectTimeout(in, 3*time.Second); got != want {
			t.Errorf("withConnectTimeout(%q) = %q, want %q", in, got, want)
		}
	}
}

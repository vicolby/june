package check_test

import (
	"os"
	"testing"
)

// TestMain makes every git the tests run, directly or through june, hermetic:
// the caller's global and system git configuration, and any config injected
// through the environment (core.hooksPath, aliases, ...), must not change a
// test's outcome. Unsetting GIT_CONFIG_COUNT is enough to disarm any
// GIT_CONFIG_KEY_<n> and GIT_CONFIG_VALUE_<n> pairs: git reads them only up to
// that count.
func TestMain(m *testing.M) {
	for _, name := range []string{"GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG"} {
		if err := os.Unsetenv(name); err != nil {
			panic(err)
		}
	}
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
	} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

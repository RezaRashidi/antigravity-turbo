package enterprise

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	_ = os.Setenv("ANTIGRAVITY_TEST", "1")
	os.Exit(m.Run())
}

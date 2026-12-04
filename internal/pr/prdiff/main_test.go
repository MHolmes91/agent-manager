package prdiff

import (
	"fmt"
	"os"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestMain(m *testing.M) {
	if err := testenv.IsolateGit(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}

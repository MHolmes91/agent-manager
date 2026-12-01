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
	os.Exit(m.Run())
}

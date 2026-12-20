package lib

import (
	"os"
	"testing"
)

// TestMain registers a flag remover that removes nothing: the fragment
// constructors read the process's argv, which in a test is the test
// binary's own flags, not an ssql command line. The real remover (the
// root command's WithoutFlag) is tested in cmd/ssql
// (TestStripGenerateFlag).
func TestMain(m *testing.M) {
	SetFlagRemover(func(args []string, _ string) ([]string, bool) { return args, false })
	os.Exit(m.Run())
}

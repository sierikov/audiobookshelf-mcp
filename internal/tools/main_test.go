package tools

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestMain runs the package's tests. A run of the whole package then fails
// unless every tool with an output schema had a successful answer checked
// against it through callOverProtocol. A run with -run or -skip, such as
// make toolsnaps, leaves this check out.
func TestMain(m *testing.M) {
	code := m.Run()
	if code == 0 && wholePackageRun() {
		if missing := answers.missing(); len(missing) > 0 {
			fmt.Fprintf(os.Stderr, "no successful answer was checked against its output schema: %s\n",
				strings.Join(missing, ", "))
			code = 1
		}
	}
	os.Exit(code)
}

// wholePackageRun reports whether the run left no test out by name.
func wholePackageRun() bool {
	for _, name := range []string{"test.run", "test.skip"} {
		if f := flag.Lookup(name); f != nil && f.Value.String() != "" {
			return false
		}
	}
	return true
}

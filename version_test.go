package alps

import (
	"regexp"
	"testing"
)

func TestVersion(t *testing.T) {
	if v := Version(); !regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9a-z.]+)?$`).MatchString(v) {
		t.Errorf("the version in the file VERSION is %q, want one such as 0.1.0 or 0.1.0-dev", v)
	}
}

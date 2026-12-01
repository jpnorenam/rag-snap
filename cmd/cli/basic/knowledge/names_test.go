package knowledge

import (
	"errors"
	"testing"
)

func TestValidateBaseName(t *testing.T) {
	for _, ok := range []string{"docs", "Team-Docs", "openstack-upstream-2026-1", "a.b"} {
		if err := ValidateBaseName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Team Docs", "a/b", "a:b", "a#b", "a,b", "-docs", "_docs", "+docs", string(make([]byte, 201))} {
		if err := ValidateBaseName(bad); !errors.Is(err, ErrInvalidBaseName) {
			t.Errorf("%q accepted (err %v)", bad, err)
		}
	}
}

package knowledge

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidBaseName is returned for a knowledge base name OpenSearch cannot
// use in an index name.
var ErrInvalidBaseName = errors.New("invalid knowledge base name")

// ValidateBaseName checks that name can name a knowledge base: its indexes
// (rag-snap-context-<name>, rag-snap-gen-<name>-…) must be valid OpenSearch
// index names. Case does not matter (names are lowercased).
func ValidateBaseName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%w: a name is required", ErrInvalidBaseName)
	case len(name) > 200:
		return fmt.Errorf("%w: %q is longer than 200 characters", ErrInvalidBaseName, name)
	case strings.ContainsAny(name, ` \/*?"<>|,#:`):
		return fmt.Errorf("%w: %q contains a space or a character from \\ / * ? \" < > | , # : (use letters, digits, - and .)", ErrInvalidBaseName, name)
	case strings.HasPrefix(name, "-") || strings.HasPrefix(name, "_") || strings.HasPrefix(name, "+"):
		return fmt.Errorf("%w: %q starts with -, _ or +", ErrInvalidBaseName, name)
	}
	return nil
}

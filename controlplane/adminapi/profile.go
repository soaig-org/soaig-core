package adminapi

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

const (
	maxPersonNameLength = 100
	maxEmailLength      = 254
)

// checkProfile cleans the values that are given, then refuses the wrong ones. An
// empty value removes what was known.
func checkProfile(p store.ProfileUpdate) error {
	for field, value := range map[string]*string{"first_name": p.FirstName, "last_name": p.LastName} {
		if value == nil {
			continue
		}
		*value = strings.TrimSpace(*value)
		if len([]rune(*value)) > maxPersonNameLength || strings.ContainsFunc(*value, unicode.IsControl) {
			return invalidField(field, fmt.Sprintf("must have %d characters at most, without control characters", maxPersonNameLength))
		}
	}
	if p.Email == nil {
		return nil
	}
	*p.Email = strings.ToLower(strings.TrimSpace(*p.Email))
	if *p.Email != "" && !validEmail(*p.Email) {
		return invalidField("email", "is not an email address")
	}
	return nil
}

func validEmail(value string) bool {
	address, err := mail.ParseAddress(value)
	return err == nil && address.Address == value && len(value) <= maxEmailLength
}

// emailProblem names the field to correct when another user has the address.
func emailProblem(err error) error {
	if errors.Is(err, store.ErrEmailTaken) {
		return invalidField("email", "belongs to another user")
	}
	return err
}

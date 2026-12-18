// Package contact holds the contact of a client or a vendor and the form its address is hashed in (LLD §2.1 item 6,
// §2.3 item 1).
package contact

import "strings"

// Contact is a named person at a client or a vendor.
type Contact struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Phone string `json:"phone,omitempty"`
	Role  string `json:"role,omitempty"`
}

// NormalizeEmail is the form a contact address is hashed and compared in (LLD §2.3 item 1).
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Without returns the contacts that do not hold the address, in order, and whether any was dropped.
func Without(list []Contact, email string) ([]Contact, bool) {
	want := NormalizeEmail(email)
	kept := make([]Contact, 0, len(list))
	for _, c := range list {
		if NormalizeEmail(c.Email) != want {
			kept = append(kept, c)
		}
	}
	return kept, len(kept) != len(list)
}

// Find returns the first contact that holds the address.
func Find(list []Contact, email string) (Contact, bool) {
	want := NormalizeEmail(email)
	for _, c := range list {
		if NormalizeEmail(c.Email) == want {
			return c, true
		}
	}
	return Contact{}, false
}

// Emails are the normalised addresses of the contacts, in contact order.
func Emails(list []Contact) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = NormalizeEmail(c.Email)
	}
	return out
}

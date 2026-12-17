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

// Emails are the normalised addresses of the contacts, in contact order.
func Emails(list []Contact) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = NormalizeEmail(c.Email)
	}
	return out
}

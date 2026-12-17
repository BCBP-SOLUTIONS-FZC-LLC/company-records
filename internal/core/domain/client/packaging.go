package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

// The limits of the Tender Service's PackagingRules schema (LLD §2.1 item 3), which consumes the rule set.
const (
	minPackageBytes    = 1 << 20
	maxRuleEntries     = 200
	maxRequiredForms   = 50
	maxFolderLevels    = 8
	maxFolderLevelRune = 100
	maxFolderRunes     = 800
	maxTemplateRunes   = 150
	maxFormTitleRunes  = 200
	forbiddenNameChars = "\\:*?\"<>|"
)

type ruleEntry struct {
	Source   string `json:"source"`
	Folder   string `json:"folder,omitempty"`
	FileName string `json:"file_name,omitempty"`
	Format   string `json:"format,omitempty"`
}

type requiredForm struct {
	FormKey string `json:"form_key"`
	Title   string `json:"title"`
	Source  string `json:"source"`
}

// rules is the PackagingRules schema. The field order fixes the stored form.
type rules struct {
	Entries         []ruleEntry    `json:"entries,omitempty"`
	MaxFileBytes    *int64         `json:"max_file_bytes,omitempty"`
	MaxPackageBytes *int64         `json:"max_package_bytes,omitempty"`
	RequiredForms   []requiredForm `json:"required_forms,omitempty"`
}

var (
	sourceShape  = regexp.MustCompile(`^(deliverable|document_role):[a-z0-9_]{1,64}$`)
	formKeyShape = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	tokenShape   = regexp.MustCompile(`\{[^{}]*\}`)
	tokens       = []string{"{tender_reference}", "{client_reference}", "{source_title}", "{original_name}", "{n}"}
	formats      = []string{"", "original", "pdf", "pdf_a"}
)

func invalidRules(path, why string) error {
	return errcode.New(errcode.PackagingRulesInvalid, why).With("path", path)
}

// ParseRules checks a rule set as the Tender Service does and returns its stored form: the fields in schema order,
// empty ones left out. The sources are checked by shape only, because the lists of Deliverable keys and document roles
// belong to the Domain Profile (Appendix B, B8), and no ceiling applies to the limits, which the Tender Service keeps
// per deployment.
func ParseRules(raw []byte) (json.RawMessage, error) {
	var r rules
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, invalidRules("rules", err.Error())
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return canonical(r), nil
}

func canonical(r rules) json.RawMessage {
	raw, _ := json.Marshal(r)
	return raw
}

// SameRules reports whether two stored rule sets are one rule set, whatever the spacing and key order a jsonb read gives.
func SameRules(a, b json.RawMessage) bool {
	return slices.Equal(readCanonical(a), readCanonical(b))
}

func readCanonical(raw json.RawMessage) []byte {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var r rules
	if json.Unmarshal(raw, &r) != nil {
		return raw
	}
	return canonical(r)
}

func (r rules) validate() error {
	if len(r.Entries) > maxRuleEntries {
		return invalidRules("rules.entries", "holds more than 200 entries")
	}
	if len(r.RequiredForms) > maxRequiredForms {
		return invalidRules("rules.required_forms", "holds more than 50 forms")
	}
	for i, e := range r.Entries {
		at := fmt.Sprintf("rules.entries[%d]", i)
		if !sourceShape.MatchString(e.Source) {
			return invalidRules(at+".source", "is not a Deliverable key or document role")
		}
		if e.Folder != "" {
			if why := folderProblem(e.Folder); why != "" {
				return invalidRules(at+".folder", why)
			}
		}
		if e.FileName != "" {
			if why := templateProblem(e.FileName); why != "" {
				return invalidRules(at+".file_name", why)
			}
		}
		if !slices.Contains(formats, e.Format) {
			return invalidRules(at+".format", "is not original, pdf or pdf_a")
		}
	}
	for field, v := range map[string]*int64{"rules.max_file_bytes": r.MaxFileBytes, "rules.max_package_bytes": r.MaxPackageBytes} {
		if v != nil && *v < minPackageBytes {
			return invalidRules(field, "is below 1 MiB")
		}
	}
	for i, f := range r.RequiredForms {
		at := fmt.Sprintf("rules.required_forms[%d]", i)
		switch {
		case !formKeyShape.MatchString(f.FormKey):
			return invalidRules(at+".form_key", "is not 1 to 64 lower-case letters, digits or underscores")
		case f.Title == "" || utf8.RuneCountInString(f.Title) > maxFormTitleRunes:
			return invalidRules(at+".title", "is not 1 to 200 characters")
		case !sourceShape.MatchString(f.Source):
			return invalidRules(at+".source", "is not a Deliverable key or document role")
		}
	}
	return nil
}

func hasForbidden(s string) bool {
	return strings.ContainsAny(s, forbiddenNameChars) || strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

func folderProblem(folder string) string {
	if utf8.RuneCountInString(folder) > maxFolderRunes {
		return "is longer than 800 characters"
	}
	if strings.HasPrefix(folder, "/") {
		return "starts with a slash"
	}
	levels := strings.Split(folder, "/")
	if len(levels) > maxFolderLevels {
		return "holds more than 8 levels"
	}
	for _, l := range levels {
		switch {
		case l == "" || utf8.RuneCountInString(l) > maxFolderLevelRune:
			return "holds a level that is not 1 to 100 characters"
		case strings.Contains(l, ".."):
			return "holds .."
		case hasForbidden(l):
			return "holds a character a file system refuses"
		}
	}
	return ""
}

func templateProblem(t string) string {
	if utf8.RuneCountInString(t) > maxTemplateRunes {
		return "is longer than 150 characters"
	}
	for _, tok := range tokenShape.FindAllString(t, -1) {
		if !slices.Contains(tokens, tok) {
			return "holds the token " + tok + ", which is not one of the five"
		}
	}
	literal := tokenShape.ReplaceAllString(t, "")
	switch {
	case strings.ContainsAny(literal, "{}"):
		return "holds an unmatched brace"
	case strings.Contains(literal, "/") || strings.Contains(literal, ".."):
		return "holds a slash or .."
	case hasForbidden(literal):
		return "holds a character a file system refuses"
	}
	return ""
}

package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

func rulesPath(t *testing.T, err error) string {
	t.Helper()
	var e *errcode.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, "PACKAGING_RULES_INVALID", e.Code.Name())
	p, _ := e.Extensions["path"].(string)
	return p
}

// folder is eight levels, the first seven of width characters and the last of lastWidth.
func folder(width, lastWidth int) string {
	return strings.Repeat(strings.Repeat("a", width)+"/", 7) + strings.Repeat("a", lastWidth)
}

func TestParseRules(t *testing.T) {
	deep := strings.Repeat("a/", 8) + "a"
	cases := []struct {
		name string
		json string
		path string
	}{
		{"an empty rule set", `{}`, ""},
		{"a full rule set", `{"entries":[{"source":"deliverable:technical_proposal","folder":"Technical/Part 1","file_name":"{client_reference}-{n}","format":"pdf_a"}],
			"max_file_bytes":1048576,"max_package_bytes":4294967296,"required_forms":[{"form_key":"form_a","title":"Form A","source":"document_role:compiled_offer"}]}`, ""},
		{"a field outside the schema", `{"entries":[],"colour":"red"}`, "rules"},
		{"a field outside the schema in an entry", `{"entries":[{"source":"deliverable:a","colour":"red"}]}`, "rules"},
		{"an array", `[]`, "rules"},
		{"a number", `5`, "rules"},
		{"a limit of the wrong type", `{"max_file_bytes":"big"}`, "rules"},
		{"a source of no known kind", `{"entries":[{"source":"file:x"}]}`, "rules.entries[0].source"},
		{"a source with upper case", `{"entries":[{"source":"deliverable:Forms"}]}`, "rules.entries[0].source"},
		{"an entry without a source", `{"entries":[{"folder":"a"}]}`, "rules.entries[0].source"},
		{"a folder with ..", `{"entries":[{"source":"deliverable:a","folder":"a/../b"}]}`, "rules.entries[0].folder"},
		{"a ninth folder level", `{"entries":[{"source":"deliverable:a","folder":"` + deep + `"}]}`, "rules.entries[0].folder"},
		{"a leading slash", `{"entries":[{"source":"deliverable:a","folder":"/a"}]}`, "rules.entries[0].folder"},
		{"an empty folder level", `{"entries":[{"source":"deliverable:a","folder":"a//b"}]}`, "rules.entries[0].folder"},
		{"a forbidden folder character", `{"entries":[{"source":"deliverable:a","folder":"a|b"}]}`, "rules.entries[0].folder"},
		{"a folder level over 100 characters", `{"entries":[{"source":"deliverable:a","folder":"` + strings.Repeat("a", 101) + `"}]}`, "rules.entries[0].folder"},
		{"a folder over 800 characters", `{"entries":[{"source":"deliverable:a","folder":"` + folder(100, 100) + `"}]}`, "rules.entries[0].folder"},
		{"an unknown template token", `{"entries":[{"source":"deliverable:a","file_name":"{title}"}]}`, "rules.entries[0].file_name"},
		{"a tender reference, which a Tender does not have", `{"entries":[{"source":"deliverable:a","file_name":"{tender_reference}-{n}"}]}`, "rules.entries[0].file_name"},
		{"a slash in a template", `{"entries":[{"source":"deliverable:a","file_name":"{n}/x"}]}`, "rules.entries[0].file_name"},
		{"an unmatched brace", `{"entries":[{"source":"deliverable:a","file_name":"{n"}]}`, "rules.entries[0].file_name"},
		{"an over-long template", `{"entries":[{"source":"deliverable:a","file_name":"` + strings.Repeat("a", 151) + `"}]}`, "rules.entries[0].file_name"},
		{"a format outside the list", `{"entries":[{"source":"deliverable:a","format":"docx"}]}`, "rules.entries[0].format"},
		{"a file limit below 1 MiB", `{"max_file_bytes":1048575}`, "rules.max_file_bytes"},
		{"a package limit below 1 MiB", `{"max_package_bytes":1}`, "rules.max_package_bytes"},
		{"a form key out of shape", `{"required_forms":[{"form_key":"Form A","title":"t","source":"deliverable:a"}]}`, "rules.required_forms[0].form_key"},
		{"a form with no title", `{"required_forms":[{"form_key":"a","source":"deliverable:a"}]}`, "rules.required_forms[0].title"},
		{"a form title over 200 characters", `{"required_forms":[{"form_key":"a","title":"` + strings.Repeat("t", 201) + `","source":"deliverable:a"}]}`, "rules.required_forms[0].title"},
		{"a form of a source out of shape", `{"required_forms":[{"form_key":"a","title":"t","source":"x"}]}`, "rules.required_forms[0].source"},
		{"over 200 entries", `{"entries":[` + strings.TrimSuffix(strings.Repeat(`{"source":"deliverable:a"},`, 201), ",") + `]}`, "rules.entries"},
		{"over 50 forms", `{"required_forms":[` + strings.TrimSuffix(strings.Repeat(`{"form_key":"a","title":"t","source":"deliverable:a"},`, 51), ",") + `]}`, "rules.required_forms"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseRules([]byte(c.json))
			if c.path == "" {
				assert.NoError(t, err)
				return
			}
			assert.Equal(t, c.path, rulesPath(t, err))
		})
	}
}

func TestParseRulesBoundariesAreAccepted(t *testing.T) {
	for _, raw := range []string{
		`{"entries":[{"source":"deliverable:a","folder":"` + folder(99, 100) + `"}]}`,
		`{"entries":[{"source":"deliverable:` + strings.Repeat("a", 64) + `","folder":"` + strings.Repeat("a", 100) + `/b","file_name":"` + strings.Repeat("é", 150) + `"}]}`,
		`{"max_file_bytes":1048576,"max_package_bytes":9223372036854775807}`,
		`{"required_forms":[{"form_key":"` + strings.Repeat("a", 64) + `","title":"` + strings.Repeat("t", 200) + `","source":"document_role:x"}]}`,
		`{"entries":null,"required_forms":null}`,
	} {
		_, err := ParseRules([]byte(raw))
		assert.NoError(t, err, raw)
	}
}

func TestCanonicalRulesAreStableAndDropEmptyFields(t *testing.T) {
	a, err := ParseRules([]byte(`{"max_file_bytes":2097152,"entries":[{"format":"pdf","source":"deliverable:forms","folder":""}]}`))
	require.NoError(t, err)
	b, err := ParseRules([]byte(`{"entries":[{"source":"deliverable:forms","format":"pdf"}],"max_file_bytes":2097152}`))
	require.NoError(t, err)

	assert.JSONEq(t, `{"entries":[{"source":"deliverable:forms","format":"pdf"}],"max_file_bytes":2097152}`, string(a))
	assert.Equal(t, string(a), string(b), "one rule set has one stored form")
	assert.True(t, SameRules(a, json.RawMessage(`{ "max_file_bytes": 2097152, "entries": [ {"source": "deliverable:forms", "format": "pdf"} ] }`)),
		"a stored form read back from jsonb is the same rule set")
	assert.False(t, SameRules(a, nil))
	assert.True(t, SameRules(nil, nil))
}

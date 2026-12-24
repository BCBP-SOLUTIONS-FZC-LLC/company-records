package tender

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

var tenant = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")

// stubTender answers a read of each version id as the test set, by the last path segment.
type stubTender struct {
	mu      sync.Mutex
	answers map[string]func(w http.ResponseWriter)
	seen    []string
	srv     *httptest.Server
}

// timedMetrics is a mock that takes the timing of every call; the test states the counts it expects.
func timedMetrics(t *testing.T) *mocks.MockMetrics {
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DependencyRequest(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	return m
}

func newStub(t *testing.T) *stubTender {
	t.Helper()
	s := &stubTender{answers: map[string]func(http.ResponseWriter){}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "iam-system", r.Header.Get("x-user-id"))
		assert.Equal(t, "iam-system", r.Header.Get("x-tenant-roles"))
		assert.Equal(t, tenant.String(), r.Header.Get("x-tenant-id"))
		prefix := "/api/v1/internal/tenants/" + tenant.String() + "/document-versions/"
		require.True(t, strings.HasPrefix(r.URL.Path, prefix), r.URL.Path)
		id := strings.TrimPrefix(r.URL.Path, prefix)
		s.mu.Lock()
		s.seen = append(s.seen, id)
		answer := s.answers[id]
		s.mu.Unlock()
		answer(w)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func version(purpose, state string, deleted bool) func(http.ResponseWriter) {
	return answer(purpose, state, deleted, `"scan_state":"clean",`)
}

// scanned is a vendor prequalification version that is otherwise fit to name, with the given scan state.
func scanned(state string) func(http.ResponseWriter) {
	return answer(port.PurposeVendorPrequalification, "indexed", false, `"scan_state":"`+state+`",`)
}

func answer(purpose, state string, deleted bool, scan string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"id":"x","tenant_purpose":"` + purpose + `","name":"n","media_type":"application/pdf","size_bytes":1,` +
			`"content_hash":"h","ingest_state":"` + state + `",` + scan + `"deleted":` + strconv.FormatBool(deleted) + `,"received_at":"2030-01-01T00:00:00Z"}`))
	}
}

func status(code int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func (s *stubTender) on(id uuid.UUID, a func(http.ResponseWriter)) uuid.UUID {
	s.answers[id.String()] = a
	return id
}

func (s *stubTender) checker(t *testing.T, m port.Metrics) *Documents {
	t.Helper()
	return NewDocuments(peer.New("tender-service", s.srv.URL, nil, peer.WithMetrics(m)), time.Second).WithMetrics(m)
}

func codeOf(t *testing.T, err error) (string, map[string]any) {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v is not a catalogue error", err)
	return e.Code.Name(), e.Extensions
}

func TestEveryVersionOfThePurposeThatIsNotDeletedOrQuarantinedPasses(t *testing.T) {
	s := newStub(t)
	ids := []uuid.UUID{
		s.on(uuid.New(), version("vendor_prequalification", "received", false)),
		s.on(uuid.New(), version("vendor_prequalification", "classified", false)),
		s.on(uuid.New(), version("vendor_prequalification", "indexed", false)),
	}

	err := s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, ids)

	require.NoError(t, err)
	assert.Len(t, s.seen, 3, "each version is read once")
}

func TestTheDocumentCheckIsTimedUnderItsOperationName(t *testing.T) {
	s := newStub(t)
	id := uuid.New()
	s.answers[id.String()] = version(string(port.PurposeVendorPrequalification), "clean", false)
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DependencyRequest("tender-service", "document_version", "success", gomock.Any())

	require.NoError(t, s.checker(t, m).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{id}))
}

func TestNoVersionMeansNoCall(t *testing.T) {
	s := newStub(t)

	require.NoError(t, s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, nil))

	assert.Empty(t, s.seen)
}

func TestAVersionThatTheTenderServiceRefusesIsListedAndCountedByReason(t *testing.T) {
	s := newStub(t)
	ok := s.on(uuid.New(), version("vendor_prequalification", "indexed", false))
	unknown := s.on(uuid.New(), status(404, `{"errorCode":"DOCUMENT_NOT_FOUND"}`))
	wrongPurpose := s.on(uuid.New(), version("library_item", "indexed", false))
	deleted := s.on(uuid.New(), version("vendor_prequalification", "indexed", true))
	quarantined := s.on(uuid.New(), version("vendor_prequalification", "quarantined", false))
	m := timedMetrics(t)
	m.EXPECT().DocumentCheckRefusal("not_found")
	m.EXPECT().DocumentCheckRefusal("purpose")
	m.EXPECT().DocumentCheckRefusal("deleted")
	m.EXPECT().DocumentCheckRefusal("quarantined")

	err := s.checker(t, m).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{ok, unknown, wrongPurpose, deleted, quarantined})

	code, ext := codeOf(t, err)
	assert.Equal(t, "DOCUMENT_REFERENCE_INVALID", code)
	assert.Equal(t, []string{unknown.String(), wrongPurpose.String(), deleted.String(), quarantined.String()}, ext["document_version_ids"], "in the order the ids were named")
}

func TestAFileTheScanBlockedIsRefused(t *testing.T) {
	for _, state := range []string{"infected", "unscannable", "failed"} {
		t.Run(state, func(t *testing.T) {
			s := newStub(t)
			id := s.on(uuid.New(), scanned(state))
			m := timedMetrics(t)
			m.EXPECT().DocumentCheckRefusal("scan_blocked")

			err := s.checker(t, m).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{id})

			code, ext := codeOf(t, err)
			assert.Equal(t, "DOCUMENT_REFERENCE_INVALID", code)
			assert.Equal(t, []string{id.String()}, ext["document_version_ids"])
		})
	}
}

func TestAFileStillBeingScannedIsPendingAndNamed(t *testing.T) {
	s := newStub(t)
	clean := s.on(uuid.New(), scanned("clean"))
	first := s.on(uuid.New(), scanned("pending"))
	second := s.on(uuid.New(), scanned("pending"))
	m := timedMetrics(t)
	m.EXPECT().DocumentCheckRefusal("scan_pending").Times(2)

	err := s.checker(t, m).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{first, clean, second})

	code, ext := codeOf(t, err)
	assert.Equal(t, "DOCUMENT_SCAN_PENDING", code)
	assert.Equal(t, []string{first.String(), second.String()}, ext["document_version_ids"])
}

func TestARefusedVersionWinsOverAPendingOne(t *testing.T) {
	s := newStub(t)
	pending := s.on(uuid.New(), scanned("pending"))
	blocked := s.on(uuid.New(), scanned("infected"))

	err := s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{pending, blocked})

	code, ext := codeOf(t, err)
	assert.Equal(t, "DOCUMENT_REFERENCE_INVALID", code)
	assert.Equal(t, []string{blocked.String()}, ext["document_version_ids"])
}

func TestAPendingVersionThatCannotBeNamedAnywayIsRefused(t *testing.T) {
	s := newStub(t)
	id := s.on(uuid.New(), answer(port.PurposeLibraryItem, "received", false, `"scan_state":"pending",`))

	err := s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{id})

	code, _ := codeOf(t, err)
	assert.Equal(t, "DOCUMENT_REFERENCE_INVALID", code)
}

func TestAnAnswerWithoutAKnownScanStateIsUnavailableAndNeverClean(t *testing.T) {
	for name, scan := range map[string]string{
		"absent":  "",
		"null":    `"scan_state":null,`,
		"empty":   `"scan_state":"",`,
		"unknown": `"scan_state":"skipped",`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newStub(t)
			broken := s.on(uuid.New(), answer(port.PurposeVendorPrequalification, "indexed", false, scan))
			refused := s.on(uuid.New(), scanned("infected"))

			err := s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{refused, broken})

			code, _ := codeOf(t, err)
			assert.Equal(t, "DOCUMENT_CHECK_UNAVAILABLE", code)
		})
	}
}

func TestATenderServiceThatDoesNotAnswerIsRetriedOnceAndThenUnavailable(t *testing.T) {
	s := newStub(t)
	var calls atomic.Int32
	id := s.on(uuid.New(), func(w http.ResponseWriter) { calls.Add(1); w.WriteHeader(http.StatusServiceUnavailable) })

	err := s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{id})

	code, _ := codeOf(t, err)
	assert.Equal(t, "DOCUMENT_CHECK_UNAVAILABLE", code)
	assert.EqualValues(t, 2, calls.Load(), "one retry")
}

func TestAnAnswerThatIsNotAVersionIsUnavailable(t *testing.T) {
	s := newStub(t)
	id := s.on(uuid.New(), func(w http.ResponseWriter) { _, _ = w.Write([]byte(`not json`)) })

	err := s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{id})

	code, _ := codeOf(t, err)
	assert.Equal(t, "DOCUMENT_CHECK_UNAVAILABLE", code)
}

func TestAnUnavailableVersionWinsOverARefusedOne(t *testing.T) {
	s := newStub(t)
	refused := s.on(uuid.New(), status(404, `{"errorCode":"DOCUMENT_NOT_FOUND"}`))
	down := s.on(uuid.New(), status(503, `{}`))

	err := s.checker(t, port.NopMetrics{}).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{refused, down})

	code, _ := codeOf(t, err)
	assert.Equal(t, "DOCUMENT_CHECK_UNAVAILABLE", code, "the caller repeats, and the refusal shows then")
}

func TestARefusalOfTheServiceIdentityIsAConfigurationFaultCountedAndUnavailable(t *testing.T) {
	for _, statusCode := range []int{401, 403} {
		s := newStub(t)
		id := s.on(uuid.New(), status(statusCode, `{"errorCode":"CALLER_NOT_ADMITTED"}`))
		m := timedMetrics(t)
		m.EXPECT().PeerUnmapped("tender-service", "CALLER_NOT_ADMITTED") // once: the client counts a 401 and the adapter a 403

		err := s.checker(t, m).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{id})

		code, _ := codeOf(t, err)
		assert.Equal(t, "DOCUMENT_CHECK_UNAVAILABLE", code, statusCode)
		assert.Len(t, s.seen, 1, "a %d is not retried", statusCode)
	}
}

func TestAnAnswerNoMappingCoversIsCountedAndAnInternalError(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"a 404 of another code": status(404, `{"errorCode":"NOT_FOUND"}`),
		"a 400":                 status(400, `{"errorCode":"VALIDATION_FAILED"}`),
	} {
		t.Run(name, func(t *testing.T) {
			s := newStub(t)
			id := s.on(uuid.New(), answer)
			m := timedMetrics(t)
			m.EXPECT().PeerUnmapped("tender-service", gomock.Any())

			err := s.checker(t, m).Check(context.Background(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{id})

			code, _ := codeOf(t, err)
			assert.Equal(t, "INTERNAL_ERROR", code)
		})
	}
}

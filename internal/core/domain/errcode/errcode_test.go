package errcode

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLookup(t *testing.T) {
	c, ok := Lookup("CLIENT_NOT_FOUND")
	require.True(t, ok)
	assert.Equal(t, 404, c.Status())
	_, ok = Lookup("NOT_A_CODE")
	assert.False(t, ok)
}

func TestCodes_HaveTheStatusOfTheCatalogue(t *testing.T) {
	want := map[Code]int{
		ClientNotFound: 404, ClientNameTaken: 409, ClientReferenceInvalid: 422, ClientArchived: 422,
		VendorNotFound: 404, VendorNameTaken: 409, TradeNotFound: 404, TradeNameTaken: 409,
		TradeReferenceInvalid: 422, TradeRetired: 409, TradeNotRetired: 409, TenantClosed: 409,
		RecordAlreadyArchived: 409, RecordNotArchived: 409, PackagingRulesInvalid: 422,
		LibraryItemNotFound: 404, LibraryValidityRequired: 422, LibraryFieldInvalid: 422,
		LibraryItemRetired: 409, LibraryItemNotRetired: 409, DocumentReferenceInvalid: 422,
		DocumentCheckUnavailable: 503, DocumentScanPending: 409, OptimisticLockConflict: 409, IdempotencyKeyInFlight: 409,
		IdempotencyKeyReused: 422, FreshAuthenticationRequired: 401, ValidationFailed: 400,
		UnsupportedMediaType: 415, EncryptionUnavailable: 503, DepartmentsUnavailable: 503, DepartmentReferenceInvalid: 422,
		ServiceUnavailable: 503, InternalError: 500, InvalidCursor: 400, IdentityMissing: 401,
		RoleInsufficient: 403, CallerNotAdmitted: 403, TenantPathMismatch: 403,
	}
	for code, status := range want {
		assert.Equal(t, status, code.Status(), code.Name())
	}
	assert.Len(t, All(), len(want), "every registered code is in the catalogue")
	assert.True(t, ServiceUnavailable.Retryable())
	assert.True(t, DocumentScanPending.Retryable(), "the caller repeats after the verdict")
	assert.False(t, ClientNotFound.Retryable())
}

func TestRegisterRefusesDuplicate(t *testing.T) {
	assert.Panics(t, func() { register("CLIENT_NOT_FOUND", 404, false) })
}

func TestErrorCarriesCodeDetailAndCause(t *testing.T) {
	cause := errors.New("pool exhausted")
	e := Wrap(ServiceUnavailable, "The service could not reach its database.", cause).
		WithRetryAfter(2*time.Second).
		With("reason", "pool").
		WithFields(FieldError{Field: "name", Message: "too_long"})

	assert.ErrorIs(t, e, cause)
	assert.ErrorIs(t, e, New(ServiceUnavailable, "other detail"))
	assert.NotErrorIs(t, e, New(ClientNotFound, ""))
	assert.Contains(t, e.Error(), "SERVICE_UNAVAILABLE")
	assert.Contains(t, e.Error(), "pool exhausted")
	assert.Equal(t, 2*time.Second, e.RetryAfter)
	assert.Equal(t, "pool", e.Extensions["reason"])
	assert.Len(t, e.Fields, 1)

	got, ok := As(errors.Join(errors.New("outer"), e))
	require.True(t, ok)
	assert.Equal(t, ServiceUnavailable, got.Code)
	_, ok = As(cause)
	assert.False(t, ok)

	plain := New(ClientNotFound, "No such client.")
	assert.Equal(t, "CLIENT_NOT_FOUND: No such client.", plain.Error())
	assert.NoError(t, plain.Unwrap())
	assert.False(t, plain.Is(errors.New("x")))
}

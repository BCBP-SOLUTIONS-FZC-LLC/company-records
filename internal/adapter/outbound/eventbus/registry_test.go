package eventbus

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apispec "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/api"
)

// registryStub answers GetSchemaByDefinition from a table keyed by schema name and records each call.
type registryStub struct {
	versions map[string]*glue.GetSchemaByDefinitionOutput
	err      error
	calls    []glue.GetSchemaByDefinitionInput
}

func (s *registryStub) GetSchemaByDefinition(_ context.Context, in *glue.GetSchemaByDefinitionInput, _ ...func(*glue.Options)) (*glue.GetSchemaByDefinitionOutput, error) {
	s.calls = append(s.calls, *in)
	if s.err != nil {
		return nil, s.err
	}
	out, ok := s.versions[aws.ToString(in.SchemaId.SchemaName)]
	if !ok {
		return nil, errors.New("EntityNotFoundException: schema version is not found")
	}
	return out, nil
}

// blockedRegistry never answers until the call's context ends.
type blockedRegistry struct{}

func (blockedRegistry) GetSchemaByDefinition(ctx context.Context, _ *glue.GetSchemaByDefinitionInput, _ ...func(*glue.Options)) (*glue.GetSchemaByDefinitionOutput, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func available(id uuid.UUID) *glue.GetSchemaByDefinitionOutput {
	return &glue.GetSchemaByDefinitionOutput{SchemaVersionId: aws.String(id.String()), Status: gluetypes.SchemaVersionStatusAvailable}
}

func TestRegistrySendsTheRegistrySchemaAndDefinitionAndReturnsTheVersionAndStatus(t *testing.T) {
	id := uuid.New()
	stub := &registryStub{versions: map[string]*glue.GetSchemaByDefinitionOutput{"CompanyClientChanged": {
		SchemaVersionId: aws.String(id.String()), Status: gluetypes.SchemaVersionStatusPending,
	}}}

	got, err := NewRegistry(stub, time.Minute).SchemaVersionByDefinition(t.Context(), "companyrecords-events", "CompanyClientChanged", `{"a":1}`)

	require.NoError(t, err)
	assert.Equal(t, events.GlueSchemaVersion{ID: id.String(), Status: "PENDING"}, got)
	require.Len(t, stub.calls, 1)
	assert.Equal(t, "companyrecords-events", aws.ToString(stub.calls[0].SchemaId.RegistryName))
	assert.Equal(t, "CompanyClientChanged", aws.ToString(stub.calls[0].SchemaId.SchemaName))
	assert.Equal(t, `{"a":1}`, aws.ToString(stub.calls[0].SchemaDefinition))
}

func TestRegistryReturnsTheClientError(t *testing.T) {
	boom := errors.New("access denied")

	_, err := NewRegistry(&registryStub{err: boom}, time.Minute).SchemaVersionByDefinition(t.Context(), "r", "S", "{}")

	assert.ErrorIs(t, err, boom)
}

func TestRegistryEndsAnUnansweredLookupAtItsTimeout(t *testing.T) {
	_, err := NewRegistry(blockedRegistry{}, time.Millisecond).SchemaVersionByDefinition(t.Context(), "r", "S", "{}")

	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestNewCodecFramesEveryProducedEventWithItsSchemaVersion(t *testing.T) {
	produced, err := apispec.Produced()
	require.NoError(t, err)
	stub := &registryStub{versions: map[string]*glue.GetSchemaByDefinitionOutput{}}
	ids := map[string]uuid.UUID{}
	for _, name := range produced {
		ids[name] = uuid.New()
		stub.versions[name] = available(ids[name])
	}

	codec, err := NewCodec(t.Context(), NewRegistry(stub, time.Minute), "companyrecords-events", produced)

	require.NoError(t, err)
	defs, err := Definitions(produced)
	require.NoError(t, err)
	for _, call := range stub.calls {
		name := aws.ToString(call.SchemaId.SchemaName)
		assert.Equal(t, defs[name], aws.ToString(call.SchemaDefinition), "%s is looked up by the definition the registry holds", name)
	}
	for _, name := range produced {
		payload := json.RawMessage(`{"client_id":"x"}`)
		framed, schemaID, err := codec.Encode(t.Context(), name, payload)
		require.NoError(t, err, name)
		assert.Equal(t, ids[name].String(), schemaID, "%s: dataschema", name)
		require.Len(t, framed, 18+len(payload))
		assert.Equal(t, []byte{0x03, 0x00}, framed[:2])
		id := ids[name]
		assert.Equal(t, id[:], framed[2:18])
		assert.JSONEq(t, string(payload), string(framed[18:]))
	}
}

func TestNewCodecNamesTheTypeThatIsNotRegistered(t *testing.T) {
	stub := &registryStub{versions: map[string]*glue.GetSchemaByDefinitionOutput{"CompanyVendorChanged": available(uuid.New())}}

	_, err := NewCodec(t.Context(), NewRegistry(stub, time.Minute), "companyrecords-events", []string{"CompanyVendorChanged", "CompanyClientChanged"})

	assert.ErrorContains(t, err, `"CompanyClientChanged"`)
	assert.ErrorContains(t, err, "companyrecords-events")
}

func TestNewCodecRefusesATypeWithoutASchemaFile(t *testing.T) {
	_, err := NewCodec(t.Context(), NewRegistry(&registryStub{}, time.Minute), "companyrecords-events", []string{"NoSuchEvent"})

	assert.ErrorContains(t, err, `"NoSuchEvent"`)
}

func TestEncodeFailsPermanentlyForATypeOutsideTheCodec(t *testing.T) {
	stub := &registryStub{versions: map[string]*glue.GetSchemaByDefinitionOutput{"CompanyVendorChanged": available(uuid.New())}}
	codec, err := NewCodec(t.Context(), NewRegistry(stub, time.Minute), "companyrecords-events", []string{"CompanyVendorChanged"})
	require.NoError(t, err)

	_, _, err = codec.Encode(t.Context(), "CompanyClientChanged", json.RawMessage(`{}`))

	assert.ErrorIs(t, err, events.ErrGlueNoSchema)
	assert.NotErrorIs(t, err, events.ErrRetryable, "the relay counts it against the attempt budget and dead-letters it (LLD §8.4)")
}

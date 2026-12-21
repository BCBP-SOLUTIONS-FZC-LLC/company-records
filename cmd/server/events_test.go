package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
)

func unreachableRegistry(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	return &config.Config{Events: config.Events{
		Region: "eu-west-1", EndpointURL: "http://127.0.0.1:1", SchemaRegistryName: "companyrecords-events",
		TopicARN: "arn:aws:sns:eu-west-1:1:companyrecords-events",
	}}
}

func TestPublishCodecStopsTheStartWhenTheRegistryDoesNotAnswer(t *testing.T) {
	_, err := publishCodec(context.Background(), unreachableRegistry(t))

	assert.ErrorContains(t, err, "publish codec")
}

// answeringRegistry stands for the Glue registry: it holds every schema it is asked for.
func answeringRegistry(t *testing.T) *config.Config {
	t.Helper()
	cfg := unreachableRegistry(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_, _ = fmt.Fprintf(w, `{"SchemaVersionId":%q,"Status":"AVAILABLE"}`, uuid.NewString())
	}))
	t.Cleanup(srv.Close)
	cfg.Events.EndpointURL = srv.URL
	return cfg
}

func TestRelayStopsTheStartWhenThePlatformLibraryRefusesTheSNSPublisher(t *testing.T) {
	cfg := answeringRegistry(t)
	cfg.Events.TopicARN = "not-a-topic-arn"

	runner, err := relay(context.Background(), cfg, nil, nil)

	assert.ErrorContains(t, err, "outbox publisher:")
	assert.Nil(t, runner)
}

func TestRelayStopsTheStartWhenTheRegistryDoesNotAnswer(t *testing.T) {
	_, err := relay(context.Background(), unreachableRegistry(t), nil, nil)

	assert.ErrorContains(t, err, "publish codec")
}

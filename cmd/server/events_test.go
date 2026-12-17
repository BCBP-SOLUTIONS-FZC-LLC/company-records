package main

import (
	"context"
	"testing"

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

func TestRelayStopsTheStartWhenTheRegistryDoesNotAnswer(t *testing.T) {
	_, err := relay(context.Background(), unreachableRegistry(t), nil, nil)

	assert.ErrorContains(t, err, "publish codec")
}

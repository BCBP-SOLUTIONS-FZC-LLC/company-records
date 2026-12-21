package main

import (
	"context"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/glue"

	apispec "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/api"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

const (
	registryLookupTimeout = 10 * time.Second
	relayBatch            = 50
)

// publishCodec resolves, once, the registry version of every produced event type. A type the registry does not hold
// stops the start with the type named (LLD §5.3).
func publishCodec(ctx context.Context, cfg *config.Config) (events.Codec, error) {
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(cfg.Events.Region)}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("aws config: %w", err)
	}
	produced, err := apispec.Produced()
	if err != nil {
		return nil, err
	}
	var glueOpts []func(*glue.Options)
	if cfg.Events.EndpointURL != "" {
		glueOpts = append(glueOpts, func(o *glue.Options) { o.BaseEndpoint = &cfg.Events.EndpointURL })
	}
	registry := eventbus.NewRegistry(glue.NewFromConfig(awsCfg, glueOpts...), registryLookupTimeout)
	codec, err := eventbus.NewCodec(ctx, registry, cfg.Events.SchemaRegistryName, produced)
	if err != nil {
		return nil, fmt.Errorf("publish codec: %w", err)
	}
	return codec, nil
}

// relay publishes the outbox to the topic in commit order per ordering key (LLD §5.2).
func relay(ctx context.Context, cfg *config.Config, pool *pgcommon.Pool, log port.Logger) (*outbox.Runner, error) {
	codec, err := publishCodec(ctx, cfg)
	if err != nil {
		return nil, err
	}
	pub, err := events.NewSNSPublisher(events.SNSConfig{
		TopicARN: cfg.Events.TopicARN, Region: cfg.Events.Region, EndpointURL: cfg.Events.EndpointURL, Logger: log,
	}, events.WithCodec(codec))
	if err != nil {
		return nil, fmt.Errorf("outbox publisher: %w", err)
	}
	return outbox.NewRunner(outbox.Config{
		Pool: pool, Publisher: pub, Logger: log, PollInterval: cfg.Events.OutboxPollInterval,
		BatchSize: relayBatch, MaxAttempts: int(cfg.Events.OutboxMaxAttempts),
	})
}

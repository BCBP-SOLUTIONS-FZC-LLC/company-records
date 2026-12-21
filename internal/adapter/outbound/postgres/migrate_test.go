package postgres

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestMigrateNamesTheStepThatCouldNotConnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	err := Migrate(ctx, "postgres://cr_migrator@127.0.0.1:1/company_records?sslmode=disable", fstest.MapFS{}, &recLog{})

	assert.ErrorContains(t, err, "outbox migrations", "the first step is the outbox schema, and it names itself")
}

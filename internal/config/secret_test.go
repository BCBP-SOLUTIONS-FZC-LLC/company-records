package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecretFileRead(t *testing.T) {
	dir := t.TempDir()
	filled := filepath.Join(dir, "filled")
	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.WriteFile(filled, []byte(" value\n"), 0o600))
	require.NoError(t, os.WriteFile(empty, []byte("\n"), 0o600))

	got, err := SecretFile(filled).Read()
	require.NoError(t, err)
	assert.Equal(t, "value", got)

	_, err = SecretFile("").Read()
	assert.ErrorIs(t, err, ErrSecretUnset)
	assert.False(t, SecretFile("").Set())
	assert.True(t, SecretFile(filled).Set())

	_, err = SecretFile(empty).Read()
	assert.ErrorContains(t, err, "is empty")

	_, err = SecretFile(filepath.Join(dir, "missing")).Read()
	assert.ErrorContains(t, err, "read secret file")
}

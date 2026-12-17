package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
)

// EventChanged is the event every change of a client publishes (LLD §5.1).
const EventChanged = "CompanyClientChanged"

// Change is what an audit entry says about a change: the fields that changed, and the SHA-256 of the new value of each
// clear one. An encrypted field is named and never hashed (LLD §2.6 item 2, Appendix A S1-11).
type Change struct {
	Fields []string
	Hashes map[string]string
}

// Changes compares two states of a client. protected names the encrypted fields that changed.
func Changes(before, after Client, protected []string) Change {
	ch := Change{Hashes: map[string]string{}}
	note := func(name string, value any, changed bool) {
		if changed {
			ch.Fields = append(ch.Fields, name)
			ch.Hashes[name] = hash(value)
		}
	}
	note(FieldName, after.Name, before.Name != after.Name)
	note(FieldKind, after.Kind, before.Kind != after.Kind)
	note(FieldSector, after.Sector, !equalText(before.Sector, after.Sector))
	note(FieldRegion, after.Region, !equalText(before.Region, after.Region))
	note(FieldPortalURL, after.PortalURL, !equalText(before.PortalURL, after.PortalURL))
	note(FieldPackagingRules, rulesOrNull(after.PackagingRules), !SameRules(before.PackagingRules, after.PackagingRules))
	ch.Fields = append(ch.Fields, protected...)
	note(FieldArchivedAt, after.ArchivedAt, !equalTime(before.ArchivedAt, after.ArchivedAt))
	return ch
}

func equalText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func rulesOrNull(raw json.RawMessage) json.RawMessage {
	if c := readCanonical(raw); c != nil {
		return c
	}
	return json.RawMessage("null")
}

func hash(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Metadata is the audit entry's own content besides its target and actor.
func (c Change) Metadata(version int64) map[string]any {
	return map[string]any{"record_version": version, "fields": slices.Clone(c.Fields), "hashes": c.Hashes}
}

// ChangedPayload is the CompanyClientChanged payload of api/asyncapi.yaml.
type ChangedPayload struct {
	ClientID       uuid.UUID       `json:"client_id"`
	RecordVersion  int64           `json:"record_version"`
	RestoreEpoch   int64           `json:"restore_epoch"`
	Name           string          `json:"name"`
	Kind           string          `json:"kind"`
	Sector         *string         `json:"sector"`
	Region         *string         `json:"region"`
	PackagingRules json.RawMessage `json:"packaging_rules"`
	ArchivedAt     *time.Time      `json:"archived_at"`
}

// Payload is the event of a client as it stands after a change. It carries no contact (LLD §2.3 item 5).
func Payload(c Client, epoch int64) ChangedPayload {
	return ChangedPayload{
		ClientID: c.ID, RecordVersion: c.RecordVersion, RestoreEpoch: epoch, Name: c.Name, Kind: c.Kind,
		Sector: c.Sector, Region: c.Region, PackagingRules: rulesOrNull(c.PackagingRules), ArchivedAt: c.ArchivedAt,
	}
}

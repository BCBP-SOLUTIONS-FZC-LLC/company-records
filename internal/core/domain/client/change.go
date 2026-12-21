package client

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
)

// EventChanged is the event every change of a client publishes (LLD §5.1).
const EventChanged = "CompanyClientChanged"

// Change is what an audit entry says about a change (LLD §2.6 item 2).
type Change = change.Change

// Changes compares two states of a client. protected names the encrypted fields that changed.
func Changes(before, after Client, protected []string) Change {
	ch := change.New()
	note := ch.Note
	note(FieldName, after.Name, before.Name != after.Name)
	note(FieldKind, after.Kind, before.Kind != after.Kind)
	note(FieldSector, after.Sector, !change.EqualText(before.Sector, after.Sector))
	note(FieldRegion, after.Region, !change.EqualText(before.Region, after.Region))
	note(FieldPortalURL, after.PortalURL, !change.EqualText(before.PortalURL, after.PortalURL))
	note(FieldPackagingRules, rulesOrNull(after.PackagingRules), !SameRules(before.PackagingRules, after.PackagingRules))
	ch.Fields = append(ch.Fields, protected...)
	note(FieldArchivedAt, after.ArchivedAt, !change.EqualTime(before.ArchivedAt, after.ArchivedAt))
	return ch
}

func rulesOrNull(raw json.RawMessage) json.RawMessage {
	if c := readCanonical(raw); c != nil {
		return c
	}
	return json.RawMessage("null")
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

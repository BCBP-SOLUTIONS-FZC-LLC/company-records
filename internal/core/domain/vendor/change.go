package vendor

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
)

// EventChanged is the event every change of a vendor publishes (LLD §5.1).
const EventChanged = "CompanyVendorChanged"

// Changes compares two states of a vendor. protected names the encrypted fields that changed. The trades are compared
// as a set of ids, and a change of them is named although the event carries none.
func Changes(before, after Vendor, protected []string) change.Change {
	ch := change.New()
	ch.Note(FieldName, after.Name, before.Name != after.Name)
	ch.Note(FieldERPReference, after.ERPReference, !change.EqualText(before.ERPReference, after.ERPReference))
	ch.Note(FieldTrades, sortedIDs(after.TradeIDs()), !sameSet(before.TradeIDs(), after.TradeIDs()))
	ch.Note(FieldClientApprovals, emptyIfNil(after.ClientApprovals), !sameApprovals(before.ClientApprovals, after.ClientApprovals))
	ch.Note(FieldPrequalifiedUntil, after.PrequalifiedUntil, !change.EqualText(before.PrequalifiedUntil, after.PrequalifiedUntil))
	ch.Note(FieldDocuments, emptyIDs(after.DocumentIDs), !slices.Equal(before.DocumentIDs, after.DocumentIDs))
	ch.Fields = append(ch.Fields, protected...)
	ch.Note(FieldArchivedAt, after.ArchivedAt, !change.EqualTime(before.ArchivedAt, after.ArchivedAt))
	return ch
}

func sortedIDs(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	slices.Sort(out)
	return out
}

func sameSet(a, b []uuid.UUID) bool { return slices.Equal(sortedIDs(a), sortedIDs(b)) }

func sameApprovals(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func emptyIfNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func emptyIDs(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// ChangedPayload is the CompanyVendorChanged payload of api/asyncapi.yaml. It carries no contact, note or trade.
type ChangedPayload struct {
	VendorID                    uuid.UUID         `json:"vendor_id"`
	RecordVersion               int64             `json:"record_version"`
	RestoreEpoch                int64             `json:"restore_epoch"`
	Name                        string            `json:"name"`
	ClientApprovals             map[string]string `json:"client_approvals"`
	PrequalifiedUntil           *string           `json:"prequalified_until"`
	PrequalificationDocumentIDs []uuid.UUID       `json:"prequalification_document_ids"`
	ArchivedAt                  *time.Time        `json:"archived_at"`
}

// Payload is the event of a vendor as it stands after a change (LLD §2.3 item 5).
func Payload(v Vendor, epoch int64) ChangedPayload {
	return ChangedPayload{
		VendorID: v.ID, RecordVersion: v.RecordVersion, RestoreEpoch: epoch, Name: v.Name, ClientApprovals: emptyIfNil(v.ClientApprovals),
		PrequalifiedUntil: v.PrequalifiedUntil, PrequalificationDocumentIDs: emptyIDs(v.DocumentIDs), ArchivedAt: v.ArchivedAt,
	}
}

// Package privacy answers the two requests about a person's contact data: erasure and access (LLD §2.3, §4.9). Each
// finds the clients and vendors that hold the address through its keyed hashes. The key service is called before a
// transaction begins and never inside it (LLD §6.2 item 5).
package privacy

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/protect"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// attempts is how many times an erasure reads a record again after another write moved it.
const attempts = 3

// The audit actions of the two requests (LLD §4.9).
const (
	ActionErasure = "privacy.contact_erasure"
	ActionAccess  = "privacy.contact_access"
)

// errMoved tells that the record changed between its read and its lock.
var errMoved = errors.New("the record changed after it was read")

type Deps struct {
	Run      *write.Runner
	Finder   port.ContactFinder
	Clients  port.ClientStore
	Vendors  port.VendorStore
	Contacts port.ContactLookup
	Epoch    port.RestoreEpoch
	Outbox   port.Outbox
	Audit    port.AuditTrail
	Crypto   port.Encrypter
	Clock    port.Clock
}

type Service struct {
	d     Deps
	newID func() uuid.UUID
}

func New(d Deps) *Service {
	return &Service{d: d, newID: func() uuid.UUID { return uuid.Must(uuid.NewV7()) }}
}

// Request is a privacy request. Reference names no person.
type Request struct {
	Email     string
	Basis     string
	Reference string
}

// Ref names a client or a vendor.
type Ref struct {
	Kind string
	ID   uuid.UUID
}

// Found is what an access request returns for one record.
type Found struct {
	Ref
	Name    string
	Contact contact.Contact
}

// Erase removes the contact from every client and vendor that holds the address. The request goes on the audit trail
// first, so a restore replay cannot lose it, then each record changes in a transaction of its own (LLD §4.9). The
// records that held the address are returned.
func (s *Service) Erase(ctx context.Context, id identity.Identity, r Request) ([]Ref, error) {
	if err := admit(id); err != nil {
		return nil, err
	}
	hashes, refs, err := s.lookup(ctx, id.TenantID, r.Email)
	if err != nil {
		return nil, err
	}
	meta := s.metadata(r, refs)
	meta["contact_hashes"] = hashes
	if err := s.requested(ctx, id, ActionErasure, meta); err != nil {
		return nil, err
	}
	var erased []Ref
	for _, ref := range refs {
		done, err := s.erase(ctx, id, ref, r.Email)
		if err != nil {
			return nil, err
		}
		if done {
			erased = append(erased, Ref{Kind: ref.Kind, ID: ref.ID})
		}
	}
	return erased, nil
}

// Access gives the contact of the address held by each client and vendor. The request goes on the audit trail before
// any contact is read (LLD §4.9).
func (s *Service) Access(ctx context.Context, id identity.Identity, r Request) ([]Found, error) {
	if err := admit(id); err != nil {
		return nil, err
	}
	_, refs, err := s.lookup(ctx, id.TenantID, r.Email)
	if err != nil {
		return nil, err
	}
	if err := s.requested(ctx, id, ActionAccess, s.metadata(r, refs)); err != nil {
		return nil, err
	}
	var out []Found
	for _, ref := range refs {
		name, contacts, err := s.contactsOf(ctx, id.TenantID, ref)
		if err != nil {
			return nil, err
		}
		if c, ok := contact.Find(contacts, r.Email); ok {
			out = append(out, Found{Ref: Ref{Kind: ref.Kind, ID: ref.ID}, Name: name, Contact: c})
		}
	}
	return out, nil
}

// admit lets a Tenant Admin or the tenant owner make a request (LLD §4.9).
func admit(id identity.Identity) error {
	if !id.IsTenantAdmin() {
		return errcode.New(errcode.RoleInsufficient, "Only a Tenant Admin makes a privacy request.")
	}
	return nil
}

// lookup hashes the address under each key version the lookup holds and reads the records that hold any of them
// (LLD §2.3 item 3). The hashes are none when the lookup holds none.
func (s *Service) lookup(ctx context.Context, tenantID uuid.UUID, email string) ([]string, []port.RecordRef, error) {
	versions, err := s.d.Finder.KeyVersions(ctx, tenantID)
	if err != nil {
		return nil, nil, err
	}
	hashes := make([]string, 0, len(versions))
	for _, v := range versions {
		h, err := s.d.Crypto.Hash(ctx, tenantID, v, contact.NormalizeEmail(email))
		if err != nil {
			return nil, nil, err
		}
		hashes = append(hashes, h)
	}
	if len(hashes) == 0 {
		return hashes, nil, nil
	}
	refs, err := s.d.Finder.Find(ctx, tenantID, hashes)
	return hashes, refs, err
}

// metadata is what both requests say on the audit trail. It holds no address.
func (s *Service) metadata(r Request, refs []port.RecordRef) map[string]any {
	records := make([]map[string]string, len(refs))
	for i, ref := range refs {
		records[i] = map[string]string{"record_kind": ref.Kind, "record_id": ref.ID.String()}
	}
	return map[string]any{"basis": r.Basis, "reference": r.Reference, "records": records}
}

// requested writes the entry of a request in a transaction of its own.
func (s *Service) requested(ctx context.Context, id identity.Identity, action string, meta map[string]any) error {
	at := s.now()
	_, _, err := s.d.Run.Local(ctx, id.TenantID, nil, func(ctx context.Context) (idempotency.Result, error) {
		epoch, err := s.d.Epoch.Current(ctx)
		if err != nil {
			return idempotency.Result{}, err
		}
		return idempotency.Result{}, s.d.Audit.Record(ctx, port.AuditEntry{
			TenantID: id.TenantID, Action: action, ActorID: id.UserID, TargetKind: "tenant", TargetID: id.TenantID.String(),
			KeyParts: []string{s.newID().String(), strconv.FormatInt(epoch, 10)}, OccurredAt: at, Metadata: meta,
		})
	})
	return err
}

// contactsOf opens the contacts of a client or a vendor, with its name.
func (s *Service) contactsOf(ctx context.Context, tenantID uuid.UUID, ref port.RecordRef) (string, []contact.Contact, error) {
	switch ref.Kind {
	case port.KindClient:
		c, err := s.d.Clients.Get(ctx, tenantID, ref.ID)
		if err != nil {
			return "", nil, err
		}
		var held client.Protected
		err = protect.Open(ctx, s.d.Crypto, tenantID, client.Table, c.ID, c.Ciphertext, &held)
		return c.Name, held.Contacts, err
	case port.KindVendor:
		v, err := s.d.Vendors.Get(ctx, tenantID, ref.ID)
		if err != nil {
			return "", nil, err
		}
		var held vendor.Protected
		err = protect.Open(ctx, s.d.Crypto, tenantID, vendor.Table, v.ID, v.Ciphertext, &held)
		return v.Name, held.Contacts, err
	}
	return "", nil, errcode.New(errcode.InternalError, "")
}

// erase removes the contact from one record. A record that changes between its read and its lock is read again.
func (s *Service) erase(ctx context.Context, id identity.Identity, ref port.RecordRef, email string) (bool, error) {
	for range attempts {
		var done bool
		var err error
		switch ref.Kind {
		case port.KindClient:
			done, err = s.eraseClient(ctx, id, ref.ID, email)
		case port.KindVendor:
			done, err = s.eraseVendor(ctx, id, ref.ID, email)
		default:
			return false, errcode.New(errcode.InternalError, "")
		}
		if !errors.Is(err, errMoved) {
			return done, err
		}
	}
	return false, errcode.New(errcode.OptimisticLockConflict, "The record kept changing while the contact was erased.")
}

func (s *Service) eraseClient(ctx context.Context, id identity.Identity, rowID uuid.UUID, email string) (bool, error) {
	cur, err := s.d.Clients.Get(ctx, id.TenantID, rowID)
	if err != nil {
		return false, err
	}
	var held client.Protected
	if err := protect.Open(ctx, s.d.Crypto, id.TenantID, client.Table, rowID, cur.Ciphertext, &held); err != nil {
		return false, err
	}
	kept, dropped := contact.Without(held.Contacts, email)
	if !dropped {
		return false, nil
	}
	held.Contacts = kept
	var raw []byte
	if !held.Empty() {
		if held.CorrespondenceAddresses == nil {
			held.CorrespondenceAddresses = []string{}
		}
		raw, _ = json.Marshal(held) // a struct of strings always encodes
	}
	sealed, err := protect.Seal(ctx, s.d.Crypto, id.TenantID, client.Table, rowID, raw, contact.Emails(kept))
	if err != nil {
		return false, err
	}
	at := s.now()
	next := cur
	next.Ciphertext, next.RecordVersion, next.UpdatedAt = sealed.Ciphertext, cur.RecordVersion+1, at

	_, _, err = s.d.Run.Local(ctx, id.TenantID, nil, func(ctx context.Context) (idempotency.Result, error) {
		locked, err := s.d.Clients.Lock(ctx, id.TenantID, rowID)
		if err != nil {
			return idempotency.Result{}, err
		}
		if locked.RecordVersion != cur.RecordVersion {
			return idempotency.Result{}, errMoved
		}
		if err := s.d.Clients.Update(ctx, next); err != nil {
			return idempotency.Result{}, err
		}
		if err := s.d.Contacts.Replace(ctx, id.TenantID, port.KindClient, rowID, sealed.Hashes); err != nil {
			return idempotency.Result{}, err
		}
		return idempotency.Result{}, s.record(ctx, id, "client.contact_erased", client.Table, client.EventChanged, rowID, next.RecordVersion,
			func(epoch int64) any { return client.Payload(next, epoch) }, at)
	})
	return err == nil, err
}

func (s *Service) eraseVendor(ctx context.Context, id identity.Identity, rowID uuid.UUID, email string) (bool, error) {
	cur, err := s.d.Vendors.Get(ctx, id.TenantID, rowID)
	if err != nil {
		return false, err
	}
	var held vendor.Protected
	if err := protect.Open(ctx, s.d.Crypto, id.TenantID, vendor.Table, rowID, cur.Ciphertext, &held); err != nil {
		return false, err
	}
	kept, dropped := contact.Without(held.Contacts, email)
	if !dropped {
		return false, nil
	}
	held.Contacts = kept
	var raw []byte
	if !held.Empty() {
		raw, _ = json.Marshal(held) // a struct of strings always encodes
	}
	sealed, err := protect.Seal(ctx, s.d.Crypto, id.TenantID, vendor.Table, rowID, raw, contact.Emails(kept))
	if err != nil {
		return false, err
	}
	at := s.now()
	next := cur
	next.Ciphertext, next.RecordVersion, next.UpdatedAt = sealed.Ciphertext, cur.RecordVersion+1, at

	_, _, err = s.d.Run.Local(ctx, id.TenantID, nil, func(ctx context.Context) (idempotency.Result, error) {
		locked, err := s.d.Vendors.Lock(ctx, id.TenantID, rowID)
		if err != nil {
			return idempotency.Result{}, err
		}
		if locked.RecordVersion != cur.RecordVersion {
			return idempotency.Result{}, errMoved
		}
		if err := s.d.Vendors.Update(ctx, next); err != nil {
			return idempotency.Result{}, err
		}
		if err := s.d.Contacts.Replace(ctx, id.TenantID, port.KindVendor, rowID, sealed.Hashes); err != nil {
			return idempotency.Result{}, err
		}
		return idempotency.Result{}, s.record(ctx, id, "vendor.contact_erased", vendor.Table, vendor.EventChanged, rowID, next.RecordVersion,
			func(epoch int64) any { return vendor.Payload(next, epoch) }, at)
	})
	return err == nil, err
}

// record writes the event and the audit entry of an erasure in the caller's transaction. The entry names the field
// and holds none of the contact (LLD §4.9 item 2).
func (s *Service) record(ctx context.Context, id identity.Identity, action, table, eventType string, rowID uuid.UUID, version int64, payload func(epoch int64) any, at time.Time) error {
	epoch, err := s.d.Epoch.Current(ctx)
	if err != nil {
		return err
	}
	if err := s.d.Outbox.Enqueue(ctx, port.Event{Type: eventType, TenantID: id.TenantID, Subject: rowID.String(), Payload: payload(epoch)}); err != nil {
		return err
	}
	ch := change.New()
	ch.Fields = []string{"contacts"}
	return s.d.Audit.Record(ctx, port.AuditEntry{
		TenantID: id.TenantID, Action: action, ActorID: id.UserID, TargetKind: table, TargetID: rowID.String(),
		KeyParts:   []string{rowID.String(), strconv.FormatInt(epoch, 10), strconv.FormatInt(version, 10)},
		OccurredAt: at, Metadata: ch.Metadata(version),
	})
}

// now is the instant of a write, cut to the microseconds the database keeps.
func (s *Service) now() time.Time { return s.d.Clock.Now().UTC().Truncate(time.Microsecond) }

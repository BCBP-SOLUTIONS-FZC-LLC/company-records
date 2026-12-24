// Package privacy answers the two requests about a person's contact data: erasure and access (LLD §2.3, §4.9). Each
// finds the clients and vendors that hold the address through its keyed hashes. The key service is called before a
// transaction begins and never inside it (LLD §6.2 item 5).
package privacy

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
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
	// ClientPages and VendorPages read the whole register for a replayed erasure the lookup cannot answer.
	ClientPages port.ClientPager
	VendorPages port.VendorPager
}

// recordsPerPart is how many records one entry of a request lists. With the reference and the hashes of every key
// version it stays well under the 8,192 bytes of metadata the audit library admits.
const recordsPerPart = 50

// replayPage is how many records one read of a replayed erasure lists.
const replayPage = 100

type Service struct {
	d     Deps
	page  int
	newID func() uuid.UUID
}

func New(d Deps) *Service {
	return &Service{d: d, page: replayPage, newID: func() uuid.UUID { return uuid.Must(uuid.NewV7()) }}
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
	hashes, refs, err := protect.Find(ctx, s.d.Finder, s.d.Crypto, id.TenantID, r.Email)
	if err != nil {
		return nil, err
	}
	// An empty lookup was not searched, and the entry still needs a hash: a restore can bring back a contact that was
	// removed before this request, and its replay has only the entry (LLD §9.1 step 5).
	if len(hashes) == 0 {
		latest, err := s.d.Crypto.LatestKeyVersion(ctx, id.TenantID)
		if err != nil {
			return nil, err
		}
		hash, err := s.d.Crypto.Hash(ctx, id.TenantID, latest, contact.NormalizeEmail(r.Email))
		if err != nil {
			return nil, err
		}
		hashes = []string{hash}
	}
	if err := s.requested(ctx, id, ActionErasure, r, refs, map[string]any{"contact_hashes": hashes}); err != nil {
		return nil, err
	}
	var erased []Ref
	// A record that will never open is passed over, so that it does not keep the address on the others for good; the
	// request still answers its failure.
	var damaged error
	for _, ref := range refs {
		done, err := s.erase(ctx, id, ref, dropEmail(r.Email))
		if errors.Is(err, port.ErrDamagedValue) {
			damaged = err
			continue
		}
		if err != nil {
			return nil, err
		}
		if done {
			erased = append(erased, Ref{Kind: ref.Kind, ID: ref.ID})
		}
	}
	if damaged != nil {
		return nil, damaged
	}
	return erased, nil
}

// Reapply runs again an erasure the audit trail recorded before a restore point, by the keyed hashes of the recorded
// request. It answers how many records changed (LLD §9.1 step 5).
func (s *Service) Reapply(ctx context.Context, tenantID uuid.UUID, hashes []string) (int, error) {
	if len(hashes) == 0 {
		return 0, nil
	}
	ctx = s.d.Run.ForTenant(ctx, tenantID)
	drop, err := s.dropHashes(tenantID, hashes)
	if err != nil {
		return 0, err
	}
	id := identity.Identity{TenantID: tenantID, System: true}
	changed := 0
	var damaged error
	err = s.recordsToReapply(ctx, tenantID, hashes, func(ref port.RecordRef) error {
		done, err := s.erase(ctx, id, ref, drop)
		if done {
			changed++
		}
		if errors.Is(err, port.ErrDamagedValue) {
			damaged = err
			return nil
		}
		return err
	})
	if err != nil {
		return changed, err
	}
	return changed, damaged
}

// recordsToReapply passes each record that may hold a recorded address to fn. The restored lookup is read only when
// every key version it holds is one the erasure recorded a hash under. Otherwise the key was rotated and the hashes
// replaced between the restore point and the erasure, a restored row would match nothing, and every client and vendor
// of the tenant is passed for its addresses to be compared (LLD §9.1 step 5, Appendix A S3-9).
func (s *Service) recordsToReapply(ctx context.Context, tenantID uuid.UUID, hashes []string, fn func(port.RecordRef) error) error {
	recorded, err := keyVersions(hashes)
	if err != nil {
		return err
	}
	held, err := s.d.Finder.KeyVersions(ctx, tenantID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(held, func(v int) bool { return !slices.Contains(recorded, v) }) {
		return s.everyRecord(ctx, tenantID, fn)
	}
	refs, err := s.d.Finder.Find(ctx, tenantID, hashes)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := fn(ref); err != nil {
			return err
		}
	}
	return nil
}

// everyRecord passes every client and then every vendor of the tenant to fn, a page at a time.
func (s *Service) everyRecord(ctx context.Context, tenantID uuid.UUID, fn func(port.RecordRef) error) error {
	clients := func(after *uuid.UUID) ([]uuid.UUID, error) {
		page, err := s.d.ClientPages.ListAfter(ctx, tenantID, after, s.page)
		ids := make([]uuid.UUID, len(page))
		for i, c := range page {
			ids[i] = c.ID
		}
		return ids, err
	}
	vendors := func(after *uuid.UUID) ([]uuid.UUID, error) {
		page, err := s.d.VendorPages.ListAfter(ctx, tenantID, after, s.page)
		ids := make([]uuid.UUID, len(page))
		for i, v := range page {
			ids[i] = v.ID
		}
		return ids, err
	}
	for _, kind := range []struct {
		name string
		page func(*uuid.UUID) ([]uuid.UUID, error)
	}{{port.KindClient, clients}, {port.KindVendor, vendors}} {
		var after *uuid.UUID
		for {
			ids, err := kind.page(after)
			if err != nil {
				return err
			}
			for _, rowID := range ids {
				if err := fn(port.RecordRef{Kind: kind.name, ID: rowID}); err != nil {
					return err
				}
			}
			if len(ids) < s.page {
				break
			}
			after = &ids[len(ids)-1]
		}
	}
	return nil
}

// dropper removes from a record's contacts those an erasure names and says whether any went. It may call the key
// service, so it runs before the record's transaction.
type dropper func(ctx context.Context, list []contact.Contact) ([]contact.Contact, bool, error)

// dropEmail names the contacts by their address.
func dropEmail(email string) dropper {
	return func(_ context.Context, list []contact.Contact) ([]contact.Contact, bool, error) {
		kept, dropped := contact.Without(list, email)
		return kept, dropped, nil
	}
}

// dropHashes names the contacts by the keyed hashes of an erasure the audit trail recorded: a contact goes when its
// address hashes under the key version of a stored hash to that hash.
func (s *Service) dropHashes(tenantID uuid.UUID, hashes []string) (dropper, error) {
	versions, err := keyVersions(hashes)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, list []contact.Contact) ([]contact.Contact, bool, error) {
		kept := make([]contact.Contact, 0, len(list))
		for _, c := range list {
			named := false
			for _, v := range versions {
				h, err := s.d.Crypto.Hash(ctx, tenantID, v, contact.NormalizeEmail(c.Email))
				if err != nil {
					return nil, false, err
				}
				named = named || slices.Contains(hashes, h)
			}
			if !named {
				kept = append(kept, c)
			}
		}
		return kept, len(kept) != len(list), nil
	}, nil
}

// keyVersions are the key versions of the stored hashes, each once.
func keyVersions(hashes []string) ([]int, error) {
	versions := make([]int, 0, len(hashes))
	for _, h := range hashes {
		v, err := keyVersionOf(h)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(versions, v) {
			versions = append(versions, v)
		}
	}
	return versions, nil
}

// keyVersionOf reads the version of a hash written "v<n>:<digest>" (LLD §6.2 item 4).
func keyVersionOf(hash string) (int, error) {
	rest, ok := strings.CutPrefix(hash, "v")
	num, _, hasDigest := strings.Cut(rest, ":")
	v, err := strconv.Atoi(num)
	if !ok || !hasDigest || err != nil || v < 1 {
		return 0, errors.New("a stored contact hash holds no key version")
	}
	return v, nil
}

// Access gives the contact of the address held by each client and vendor. The request goes on the audit trail before
// any contact is read (LLD §4.9).
func (s *Service) Access(ctx context.Context, id identity.Identity, r Request) ([]Found, error) {
	if err := admit(id); err != nil {
		return nil, err
	}
	_, refs, err := protect.Find(ctx, s.d.Finder, s.d.Crypto, id.TenantID, r.Email)
	if err != nil {
		return nil, err
	}
	if err := s.requested(ctx, id, ActionAccess, r, refs, nil); err != nil {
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

// requested writes the entry of a request in a transaction of its own. It lists the records over as many parts as the
// audit library's metadata limit needs, each with what both requests say and the members of extra, so any one part
// serves a restore replay. It holds no address.
func (s *Service) requested(ctx context.Context, id identity.Identity, action string, r Request, refs []port.RecordRef, extra map[string]any) error {
	at := s.now()
	records := make([]map[string]string, len(refs))
	for i, ref := range refs {
		records[i] = map[string]string{"record_kind": ref.Kind, "record_id": ref.ID.String()}
	}
	parts := max(1, (len(records)+recordsPerPart-1)/recordsPerPart)
	_, _, err := s.d.Run.Local(ctx, id.TenantID, nil, func(ctx context.Context) (idempotency.Result, error) {
		epoch, err := s.d.Epoch.Current(ctx)
		if err != nil {
			return idempotency.Result{}, err
		}
		requestID := s.newID().String()
		for part := 1; part <= parts; part++ {
			meta := map[string]any{
				"basis": r.Basis, "reference": r.Reference, "request_id": requestID, "part": part, "parts": parts,
				"records": records[(part-1)*recordsPerPart : min(part*recordsPerPart, len(records))],
			}
			maps.Copy(meta, extra)
			err := s.d.Audit.Record(ctx, port.AuditEntry{
				TenantID: id.TenantID, Action: action, ActorID: id.UserID, TargetKind: "tenant", TargetID: id.TenantID.String(),
				KeyParts: []string{requestID, strconv.FormatInt(epoch, 10), strconv.Itoa(part)}, OccurredAt: at, Metadata: meta,
			})
			if err != nil {
				return idempotency.Result{}, err
			}
		}
		return idempotency.Result{}, nil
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
func (s *Service) erase(ctx context.Context, id identity.Identity, ref port.RecordRef, drop dropper) (bool, error) {
	for range attempts {
		var done bool
		var err error
		switch ref.Kind {
		case port.KindClient:
			done, err = s.eraseClient(ctx, id, ref.ID, drop)
		case port.KindVendor:
			done, err = s.eraseVendor(ctx, id, ref.ID, drop)
		default:
			return false, errcode.New(errcode.InternalError, "")
		}
		if !errors.Is(err, errMoved) {
			return done, err
		}
	}
	return false, errcode.New(errcode.OptimisticLockConflict, "The record kept changing while the contact was erased.")
}

func (s *Service) eraseClient(ctx context.Context, id identity.Identity, rowID uuid.UUID, drop dropper) (bool, error) {
	cur, err := s.d.Clients.Get(ctx, id.TenantID, rowID)
	if err != nil {
		return false, err
	}
	var held client.Protected
	if err := protect.Open(ctx, s.d.Crypto, id.TenantID, client.Table, rowID, cur.Ciphertext, &held); err != nil {
		return false, err
	}
	kept, dropped, err := drop(ctx, held.Contacts)
	if err != nil {
		return false, err
	}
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

func (s *Service) eraseVendor(ctx context.Context, id identity.Identity, rowID uuid.UUID, drop dropper) (bool, error) {
	cur, err := s.d.Vendors.Get(ctx, id.TenantID, rowID)
	if err != nil {
		return false, err
	}
	var held vendor.Protected
	if err := protect.Open(ctx, s.d.Crypto, id.TenantID, vendor.Table, rowID, cur.Ciphertext, &held); err != nil {
		return false, err
	}
	kept, dropped, err := drop(ctx, held.Contacts)
	if err != nil {
		return false, err
	}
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
		TenantID: id.TenantID, Action: action, ActorID: id.UserID, System: id.System, TargetKind: table, TargetID: rowID.String(),
		KeyParts:   []string{rowID.String(), strconv.FormatInt(epoch, 10), strconv.FormatInt(version, 10)},
		OccurredAt: at, Metadata: ch.Metadata(version),
	})
}

// now is the instant of a write, cut to the microseconds the database keeps.
func (s *Service) now() time.Time { return s.d.Clock.Now().UTC().Truncate(time.Microsecond) }

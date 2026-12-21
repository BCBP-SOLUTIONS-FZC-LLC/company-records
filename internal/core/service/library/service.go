// Package library runs the operations of the content library (LLD §4.8). Each write is one transaction holding the new
// version, its CompanyLibraryItemVersioned event and its audit entry. The key service, the Tender Service and the
// client read are called before it begins and never inside it (LLD §6.2 item 5).
package library

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/protect"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// lease is how long a write holds its key while the key service, the client read and the document check run (LLD §4.3
// item 2).
const lease = 30 * time.Second

type Deps struct {
	Run         *write.Runner
	Store       port.LibraryStore
	Clients     port.ClientStore
	Epoch       port.RestoreEpoch
	Outbox      port.Outbox
	Audit       port.AuditTrail
	Crypto      port.Encrypter
	Documents   port.DocumentChecker
	Departments port.Departments
	Clock       port.Clock
}

type Service struct {
	d     Deps
	newID func() uuid.UUID
}

func New(d Deps) *Service {
	return &Service{d: d, newID: func() uuid.UUID { return uuid.Must(uuid.NewV7()) }}
}

// Shown is an item with one of its versions, shaped for its caller. Protected is empty on a list.
type Shown struct {
	Entry     library.Entry
	Protected library.Protected
	Expired   bool
}

type Result struct {
	Shown
	Replayed bool
}

type Page struct {
	Items []Shown
	Next  *uuid.UUID
}

type ExpiryPage struct {
	Items []Shown
	Next  *library.ExpiryPosition
}

type VersionShown struct {
	Version   library.Version
	Protected library.Protected
}

type VersionPage struct {
	Items []VersionShown
	Next  *int
}

// Draft is a new item and its first version.
type Draft struct {
	Kind         string
	DepartmentID uuid.UUID
	ClientID     *uuid.UUID
	Content      library.Content
}

// Promotion is an approved answer the Tender Service promotes from a Section (contract §4.1).
type Promotion struct {
	Title                  string
	Text                   string
	DepartmentID           uuid.UUID
	ValidUntil             *string
	ReviewBy               *string
	SourceContentVersionID uuid.UUID
	SourceTenderID         uuid.UUID
	RequestedBy            uuid.UUID
}

type Promoted struct {
	ItemID    uuid.UUID
	VersionID uuid.UUID
	VersionNo int
	Created   bool
	Replayed  bool
}

// List asks the store for one row more than the page, which tells whether another page follows. A list carries titles
// and no summary, so it decrypts nothing (LLD §4.8 item 2).
func (s *Service) List(ctx context.Context, id identity.Identity, q library.ListQuery) (Page, error) {
	entries, err := s.d.Store.List(ctx, id.TenantID, q)
	if err != nil {
		return Page{}, err
	}
	var page Page
	if len(entries) > q.Limit {
		entries = entries[:q.Limit]
		last := entries[len(entries)-1].Position()
		page.Next = &last
	}
	page.Items = s.listed(entries)
	return page, nil
}

func (s *Service) Get(ctx context.Context, id identity.Identity, itemID uuid.UUID) (Shown, error) {
	e, err := s.d.Store.Get(ctx, id.TenantID, itemID)
	if err != nil {
		return Shown{}, err
	}
	return s.shown(ctx, e)
}

// Versions reads the item first, so a missing item answers LIBRARY_ITEM_NOT_FOUND and not an empty page.
func (s *Service) Versions(ctx context.Context, id identity.Identity, itemID uuid.UUID, q library.VersionQuery) (VersionPage, error) {
	if _, err := s.d.Store.Get(ctx, id.TenantID, itemID); err != nil {
		return VersionPage{}, err
	}
	versions, err := s.d.Store.Versions(ctx, id.TenantID, itemID, q)
	if err != nil {
		return VersionPage{}, err
	}
	var page VersionPage
	if len(versions) > q.Limit {
		versions = versions[:q.Limit]
		last := versions[len(versions)-1].No
		page.Next = &last
	}
	held, err := s.openAll(ctx, id.TenantID, versions)
	if err != nil {
		return VersionPage{}, err
	}
	for i, v := range versions {
		page.Items = append(page.Items, VersionShown{Version: v, Protected: held[i]})
	}
	return page, nil
}

// Expiring lists the items of the departments the caller approves in; a Tenant Admin reads every department (LLD §4.8).
func (s *Service) Expiring(ctx context.Context, id identity.Identity, q library.ExpiryQuery) (ExpiryPage, error) {
	q.Departments = nil
	if !id.IsTenantAdmin() {
		if q.Departments = access.ApproverDepartments(id); len(q.Departments) == 0 {
			return ExpiryPage{}, errcode.New(errcode.RoleInsufficient, "Only a department approver or a Tenant Admin reads the expiry work list.")
		}
	}
	q.Today = s.now().Format(library.DateLayout)
	entries, err := s.d.Store.Expiring(ctx, id.TenantID, q)
	if err != nil {
		return ExpiryPage{}, err
	}
	var page ExpiryPage
	if len(entries) > q.Limit {
		entries = entries[:q.Limit]
		last := entries[len(entries)-1].ExpiryPosition()
		page.Next = &last
	}
	page.Items = s.listed(entries)
	return page, nil
}

// Create answers a repeat of its key with the version as it stands now (LLD §4.3 item 3). The key is leased because the
// route calls the key service and may call the Tender Service.
func (s *Service) Create(ctx context.Context, id identity.Identity, key write.Key, d Draft) (Result, error) {
	if !access.MaintainsLibraryItem(id, d.DepartmentID) {
		return Result{}, notMaintainer()
	}
	d.Content.DocumentIDs = library.Unique(d.Content.DocumentIDs)
	if err := library.CheckNew(d.Kind, d.ClientID, d.Content); err != nil {
		return Result{}, err
	}
	itemID, versionID, now := s.newID(), s.newID(), s.now()
	v := library.Version{
		ID: versionID, TenantID: id.TenantID, ItemID: itemID, No: 1, Title: d.Content.Title, ValidUntil: d.Content.ValidUntil,
		ReviewBy: d.Content.ReviewBy, DocumentIDs: d.Content.DocumentIDs, RecordedBy: id.UserID, CreatedAt: now,
	}
	item := library.Item{
		ID: itemID, TenantID: id.TenantID, Kind: d.Kind, OwningDepartmentID: d.DepartmentID, ClientID: d.ClientID,
		CurrentVersionNo: 1, ExpiresOn: v.ExpiresOn(), CreatedAt: now, UpdatedAt: now,
	}
	held := d.Content.Protected()

	res, replayed, err := s.d.Run.Remote(ctx, id.TenantID, key, write.Remote{
		Lease: lease,
		Call: func(ctx context.Context, _ bool) (err error) {
			if err = s.knownDepartment(ctx, id.TenantID, d.DepartmentID); err != nil {
				return err
			}
			if d.ClientID != nil {
				if err = s.activeClient(ctx, id.TenantID, *d.ClientID, s.d.Clients.Get); err != nil {
					return err
				}
			}
			v.Ciphertext, err = s.prepare(ctx, id.TenantID, v.ID, held, v.DocumentIDs)
			return err
		},
		Effect: func(ctx context.Context) (idempotency.Result, error) {
			if d.ClientID != nil {
				if err := s.activeClient(ctx, id.TenantID, *d.ClientID, s.d.Clients.LockShared); err != nil {
					return idempotency.Result{}, err
				}
			}
			if _, err := s.d.Store.Insert(ctx, item, v); err != nil {
				return idempotency.Result{}, err
			}
			ch := library.Changes(library.Version{}, v, library.ProtectedChanges(library.Protected{}, held))
			return idempotency.Result{Status: 201, ID: versionID}, s.record(ctx, id.UserID, library.ActionVersioned, item, v, ch, now)
		},
	})
	return s.answer(ctx, id.TenantID, res, replayed, err, library.Entry{Item: item, Version: v}, held)
}

// knownDepartment refuses an owning department the tenant does not have: its item would show on no department's
// expiry list (LLD §4.8 item 6). A repeat of a key never asks the Catalog.
func (s *Service) knownDepartment(ctx context.Context, tenantID, departmentID uuid.UUID) error {
	known, err := s.d.Departments.Has(ctx, tenantID, departmentID)
	if err != nil {
		return err
	}
	if !known {
		return errcode.New(errcode.DepartmentReferenceInvalid, "The owning department is not one of the tenant's departments.")
	}
	return nil
}

// NewVersion writes the next version of an item. The version read, the item's state and the content are settled before
// the transaction, which locks the item and refuses again if another request got there first.
func (s *Service) NewVersion(ctx context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int, c library.Content) (Result, error) {
	c.DocumentIDs = library.Unique(c.DocumentIDs)
	versionID, now := s.newID(), s.now()
	var cur library.Entry
	var next library.Version
	var ch change.Change
	held := c.Protected()

	res, replayed, err := s.d.Run.Remote(ctx, id.TenantID, key, write.Remote{
		Lease: lease,
		Call: func(ctx context.Context, _ bool) (err error) {
			if cur, err = s.maintained(ctx, id, itemID, expected); err != nil {
				return err
			}
			if err = cur.Item.CheckOpen(); err != nil {
				return err
			}
			if err = c.Check(cur.Item.Kind); err != nil {
				return err
			}
			next = library.Version{
				ID: versionID, TenantID: id.TenantID, ItemID: itemID, No: cur.Version.No + 1, Title: c.Title, ValidUntil: c.ValidUntil,
				ReviewBy: c.ReviewBy, DocumentIDs: c.DocumentIDs, RecordedBy: id.UserID, CreatedAt: now,
			}
			before, err := s.checkedBefore(ctx, cur.Version, library.NewDocuments(cur.Version.DocumentIDs, c.DocumentIDs))
			if err != nil {
				return err
			}
			if next.Ciphertext, err = s.seal(ctx, id.TenantID, versionID, held); err != nil {
				return err
			}
			ch = library.Changes(cur.Version, next, library.ProtectedChanges(before, held))
			return nil
		},
		Effect: func(ctx context.Context) (idempotency.Result, error) {
			if err := s.lockedAt(ctx, id.TenantID, itemID, expected, func(i library.Item) error { return i.CheckOpen() }); err != nil {
				return idempotency.Result{}, err
			}
			return s.insert(ctx, id.UserID, library.ActionVersioned, cur.Item, next, ch, now)
		},
	})
	return s.answer(ctx, id.TenantID, res, replayed, err, library.Entry{Item: cur.Item, Version: next}, held)
}

func (s *Service) Retire(ctx context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int) (Result, error) {
	return s.flip(ctx, id, key, itemID, expected, true)
}

func (s *Service) Restore(ctx context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int) (Result, error) {
	return s.flip(ctx, id, key, itemID, expected, false)
}

// flip writes the version that retires an item or returns it. The version copies the current one, and its summary and
// text are sealed again because a ciphertext is bound to its own version id (LLD §6.2 item 2); the key is therefore
// leased, which also lets a repeat with a stale expected number answer what the first request did.
func (s *Service) flip(ctx context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int, retire bool) (Result, error) {
	versionID, now := s.newID(), s.now()
	action, state := library.ActionReturned, library.Item.CheckRetired
	if retire {
		action, state = library.ActionRetired, library.Item.CheckOpen
	}
	var cur library.Entry
	var next library.Version
	var held library.Protected
	var ch change.Change

	res, replayed, err := s.d.Run.Remote(ctx, id.TenantID, key, write.Remote{
		Lease: lease,
		Call: func(ctx context.Context, _ bool) (err error) {
			if cur, err = s.maintained(ctx, id, itemID, expected); err != nil {
				return err
			}
			if err = state(cur.Item); err != nil {
				return err
			}
			if held, err = s.open(ctx, cur.Version); err != nil {
				return err
			}
			next = cur.Version.Following(versionID, id.UserID, now, retire)
			if next.Ciphertext, err = s.seal(ctx, id.TenantID, versionID, held); err != nil {
				return err
			}
			ch = library.Changes(cur.Version, next, nil)
			return nil
		},
		Effect: func(ctx context.Context) (idempotency.Result, error) {
			if err := s.lockedAt(ctx, id.TenantID, itemID, expected, state); err != nil {
				return idempotency.Result{}, err
			}
			return s.insert(ctx, id.UserID, action, cur.Item, next, ch, now)
		},
	})
	return s.answer(ctx, id.TenantID, res, replayed, err, library.Entry{Item: cur.Item, Version: next}, held)
}

// Promote creates the approved answer of a source content version, or finds the one that exists and answers its first
// version; the first title stands (LLD §2.4 item 11). The promotion calls no peer, so the key row is inserted in the
// transaction that writes the item.
func (s *Service) Promote(ctx context.Context, tenantID uuid.UUID, key write.Key, p Promotion) (Promoted, error) {
	c := library.Content{Title: p.Title, AnswerText: &p.Text, ValidUntil: p.ValidUntil, ReviewBy: p.ReviewBy, DocumentIDs: []uuid.UUID{}}
	if err := c.Check(library.KindApprovedAnswer); err != nil {
		return Promoted{}, err
	}
	itemID, versionID, now := s.newID(), s.newID(), s.now()
	held := c.Protected()
	ciphertext, err := s.seal(ctx, tenantID, versionID, held)
	if err != nil {
		return Promoted{}, err
	}
	v := library.Version{
		ID: versionID, TenantID: tenantID, ItemID: itemID, No: 1, Title: c.Title, ValidUntil: c.ValidUntil, ReviewBy: c.ReviewBy,
		DocumentIDs: c.DocumentIDs, RecordedBy: p.RequestedBy, Ciphertext: ciphertext, CreatedAt: now,
	}
	item := library.Item{
		ID: itemID, TenantID: tenantID, Kind: library.KindApprovedAnswer, OwningDepartmentID: p.DepartmentID,
		SourceContentVersionID: &p.SourceContentVersionID, SourceTenderID: &p.SourceTenderID, CurrentVersionNo: 1,
		ExpiresOn: v.ExpiresOn(), CreatedAt: now, UpdatedAt: now,
	}
	var found uuid.UUID
	res, replayed, err := s.d.Run.Local(ctx, tenantID, &key, func(ctx context.Context) (idempotency.Result, error) {
		inserted, err := s.d.Store.Insert(ctx, item, v)
		if err != nil {
			return idempotency.Result{}, err
		}
		if !inserted {
			existing, err := s.d.Store.BySource(ctx, tenantID, p.SourceContentVersionID)
			found = existing.Item.ID
			return idempotency.Result{Status: 200, ID: existing.Version.ID}, err
		}
		ch := library.Changes(library.Version{}, v, library.ProtectedChanges(library.Protected{}, held))
		return idempotency.Result{Status: 201, ID: versionID}, s.record(ctx, p.RequestedBy, library.ActionPromoted, item, v, ch, now)
	})
	if err != nil {
		return Promoted{}, err
	}
	out := Promoted{ItemID: itemID, VersionID: res.ID, VersionNo: 1, Created: res.Status == 201, Replayed: replayed}
	switch {
	case replayed:
		e, err := s.d.Store.Version(ctx, tenantID, res.ID)
		out.ItemID = e.Item.ID
		return out, err
	case !out.Created:
		out.ItemID = found
	}
	return out, nil
}

// maintained reads the item a write changes and refuses a caller who does not maintain it, then a number that is not
// the item's current one (LLD §4.8). The number comes after the caller, so a caller who may not write learns nothing
// of the item's version.
func (s *Service) maintained(ctx context.Context, id identity.Identity, itemID uuid.UUID, expected int) (library.Entry, error) {
	e, err := s.d.Store.Get(ctx, id.TenantID, itemID)
	if err != nil {
		return e, err
	}
	if !access.MaintainsLibraryItem(id, e.Item.OwningDepartmentID) {
		return e, notMaintainer()
	}
	return e, e.Item.CheckVersion(expected)
}

// lockedAt locks the item in the effect transaction and refuses it if it is no longer at the version the call read, or
// no longer in the state the operation needs.
func (s *Service) lockedAt(ctx context.Context, tenantID, itemID uuid.UUID, expected int, state func(library.Item) error) error {
	locked, err := s.d.Store.Lock(ctx, tenantID, itemID)
	if err != nil {
		return err
	}
	if err := locked.CheckVersion(expected); err != nil {
		return err
	}
	return state(locked)
}

// insert writes the next version and its event and audit entry in the caller's transaction.
func (s *Service) insert(ctx context.Context, actor uuid.UUID, action string, item library.Item, v library.Version, ch change.Change, at time.Time) (idempotency.Result, error) {
	item.CurrentVersionNo, item.Retired, item.ExpiresOn = v.No, v.Retired, v.ExpiresOn()
	if err := s.d.Store.InsertVersion(ctx, v); err != nil {
		return idempotency.Result{}, err
	}
	return idempotency.Result{Status: 201, ID: v.ID}, s.record(ctx, actor, action, item, v, ch, at)
}

// answer shapes the outcome of a keyed write: the version just written, or on a repeat the version as it stands now.
func (s *Service) answer(ctx context.Context, tenantID uuid.UUID, res idempotency.Result, replayed bool, err error, written library.Entry, held library.Protected) (Result, error) {
	if err != nil {
		return Result{}, err
	}
	if !replayed {
		written.Item.CurrentVersionNo, written.Item.Retired, written.Item.ExpiresOn = written.Version.No, written.Version.Retired, written.Version.ExpiresOn()
		return Result{Shown: s.view(written, held)}, nil
	}
	e, err := s.d.Store.Version(ctx, tenantID, res.ID)
	if err != nil {
		return Result{}, err
	}
	shown, err := s.shown(ctx, e)
	return Result{Shown: shown, Replayed: true}, err
}

// activeClient refuses a client that is not one of the tenant's or is archived. Run through the shared lock it holds the
// client until the transaction ends (LLD §2.5 item 7).
func (s *Service) activeClient(ctx context.Context, tenantID, clientID uuid.UUID, read func(context.Context, uuid.UUID, uuid.UUID) (client.Client, error)) error {
	c, err := read(ctx, tenantID, clientID)
	if e, ok := errcode.As(err); ok && e.Code == errcode.ClientNotFound {
		return errcode.New(errcode.ClientReferenceInvalid, "The client is not one of the tenant's clients.").With("client_ids", []string{clientID.String()})
	}
	if err != nil {
		return err
	}
	if c.ArchivedAt != nil {
		return errcode.New(errcode.ClientArchived, "A standing qualification cannot name an archived client.")
	}
	return nil
}

// prepare checks the documents a version names newly, then seals what it holds. Both call peers, so both run before the
// transaction.
func (s *Service) prepare(ctx context.Context, tenantID, versionID uuid.UUID, held library.Protected, newDocs []uuid.UUID) (string, error) {
	if len(newDocs) > 0 {
		if err := s.d.Documents.Check(ctx, tenantID, port.PurposeLibraryItem, newDocs); err != nil {
			return "", err
		}
	}
	return s.seal(ctx, tenantID, versionID, held)
}

// checkedBefore checks the documents a new version names and opens the version it follows, whose summary and text the
// audit entry compares with the new ones.
func (s *Service) checkedBefore(ctx context.Context, prev library.Version, newDocs []uuid.UUID) (library.Protected, error) {
	if len(newDocs) > 0 {
		if err := s.d.Documents.Check(ctx, prev.TenantID, port.PurposeLibraryItem, newDocs); err != nil {
			return library.Protected{}, err
		}
	}
	return s.open(ctx, prev)
}

// record writes the event and the audit entry of a version in the caller's transaction (LLD §2.6, §5.1).
func (s *Service) record(ctx context.Context, actor uuid.UUID, action string, item library.Item, v library.Version, ch change.Change, at time.Time) error {
	epoch, err := s.d.Epoch.Current(ctx)
	if err != nil {
		return err
	}
	ev := port.Event{Type: library.EventVersioned, TenantID: item.TenantID, Subject: item.ID.String(), Payload: library.Payload(item, v, epoch)}
	if err := s.d.Outbox.Enqueue(ctx, ev); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, port.AuditEntry{
		TenantID: item.TenantID, Action: action, ActorID: actor, TargetKind: library.ItemTable, TargetID: item.ID.String(),
		KeyParts:   []string{item.ID.String(), strconv.FormatInt(epoch, 10), strconv.Itoa(v.No)},
		OccurredAt: at, Metadata: ch.VersionMetadata(int64(v.No)),
	})
}

func (s *Service) now() time.Time { return s.d.Clock.Now().UTC().Truncate(time.Microsecond) }

func notMaintainer() error {
	return errcode.New(errcode.RoleInsufficient, "Only an approver of the item's department or a Tenant Admin changes a library item.")
}

// view shapes an entry; Expired is read at the clock of the call (LLD §2.4 item 8).
func (s *Service) view(e library.Entry, held library.Protected) Shown {
	return Shown{Entry: e, Protected: held, Expired: library.Expired(e.Item.ExpiresOn, s.d.Clock.Now())}
}

func (s *Service) listed(entries []library.Entry) []Shown {
	out := make([]Shown, len(entries))
	for i, e := range entries {
		out[i] = s.view(e, library.Protected{})
	}
	return out
}

func (s *Service) shown(ctx context.Context, e library.Entry) (Shown, error) {
	held, err := s.open(ctx, e.Version)
	if err != nil {
		return Shown{}, err
	}
	return s.view(e, held), nil
}

// open decrypts the object of a version, bound to its tenant, table and row id (LLD §6.2 item 2).
func (s *Service) open(ctx context.Context, v library.Version) (library.Protected, error) {
	var held library.Protected
	err := protect.Open(ctx, s.d.Crypto, v.TenantID, library.Table, v.ID, v.Ciphertext, &held)
	return held, err
}

// openAll decrypts the objects of a page of versions in one call to the key service.
func (s *Service) openAll(ctx context.Context, tenantID uuid.UUID, versions []library.Version) ([]library.Protected, error) {
	held := make([]library.Protected, len(versions))
	var items []port.Protected
	var at []int
	for i, v := range versions {
		if v.Ciphertext != "" {
			items = append(items, port.Protected{Table: library.Table, RowID: v.ID, Ciphertext: v.Ciphertext})
			at = append(at, i)
		}
	}
	if len(items) == 0 {
		return held, nil
	}
	plain, err := s.d.Crypto.Decrypt(ctx, tenantID, items)
	if err != nil {
		return nil, err
	}
	if len(plain) != len(items) {
		return nil, errcode.New(errcode.InternalError, "")
	}
	for i, raw := range plain {
		if err := json.Unmarshal(raw, &held[at[i]]); err != nil {
			return nil, errcode.Wrap(errcode.InternalError, "", err)
		}
	}
	return held, nil
}

// seal encrypts the object of a version under its own id. An object with nothing in it is not kept.
func (s *Service) seal(ctx context.Context, tenantID, versionID uuid.UUID, held library.Protected) (string, error) {
	if held.Empty() {
		return "", nil
	}
	raw, _ := json.Marshal(held) // a struct of optional strings always encodes
	out, err := protect.Seal(ctx, s.d.Crypto, tenantID, library.Table, versionID, raw, nil)
	return out.Ciphertext, err
}

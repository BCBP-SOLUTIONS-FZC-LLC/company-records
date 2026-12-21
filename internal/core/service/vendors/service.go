// Package vendors runs the operations of the vendor register (LLD §4.7). Each write is one transaction holding the
// vendor, its trade links, its CompanyVendorChanged event and its audit entry. The key service, the Catalog and the
// Tender Service are called before it begins and never inside it (LLD §6.2 item 5).
package vendors

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/admit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/protect"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// lease is how long a create holds its key while the document check runs (LLD §4.3 item 2).
const lease = 30 * time.Second

type Deps struct {
	Run         *write.Runner
	Store       port.VendorStore
	Trades      port.TradeStore
	Contacts    port.ContactLookup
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

// Result is a vendor shaped for its caller. Protected is nil for a caller who does not read contacts (LLD §4.7 item 1).
type Result struct {
	Vendor    vendor.Vendor
	Protected *vendor.Protected
	Replayed  bool
}

// Page is a page of the list. A list carries no contacts and no notes, so it decrypts nothing and asks the Catalog
// nothing (LLD §4.7 item 1).
type Page struct {
	Items []vendor.Vendor
	Next  *vendor.Position
}

// List asks the store for one row more than the page, which tells whether another page follows.
func (s *Service) List(ctx context.Context, id identity.Identity, q vendor.ListQuery) (Page, error) {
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
	for _, e := range entries {
		page.Items = append(page.Items, e.Vendor)
	}
	return page, nil
}

func (s *Service) Get(ctx context.Context, id identity.Identity, vendorID uuid.UUID) (Result, error) {
	v, err := s.d.Store.Get(ctx, id.TenantID, vendorID)
	if err != nil {
		return Result{}, err
	}
	return s.shaped(ctx, id, v)
}

// Create answers a repeat of its key with the vendor as it stands now (LLD §4.3 item 3). The key is leased because the
// route may call the Tender Service. A lease is live until the request completes or fails, so a concurrent repeat
// answers IDEMPOTENCY_KEY_IN_FLIGHT and never meets the name of the first request.
func (s *Service) Create(ctx context.Context, id identity.Identity, key write.Key, f vendor.Fields) (Result, error) {
	if err := s.maintainer(ctx, id); err != nil {
		return Result{}, err
	}
	f, err := canonical(f)
	if err != nil {
		return Result{}, err
	}
	rowID, now := s.newID(), s.now()
	v := f.Apply(vendor.Vendor{ID: rowID, TenantID: id.TenantID, RecordVersion: 1, CreatedAt: now, UpdatedAt: now})
	want := f.WantedTrades()
	for _, t := range want {
		v.Trades = append(v.Trades, vendor.TradeRef{ID: t})
	}
	held := f.ApplyProtected(vendor.Protected{})
	n := needs{trades: want, clients: vendor.NewClients(nil, v.ClientApprovals), documents: v.DocumentIDs}

	var sealed protect.Sealed
	res, replayed, err := s.d.Run.Remote(ctx, id.TenantID, key, write.Remote{
		Lease: lease,
		Call: func(ctx context.Context, _ bool) (err error) {
			if err = s.check(ctx, id.TenantID, nil, n); err != nil {
				return err
			}
			sealed, err = s.seal(ctx, id.TenantID, rowID, held, true)
			return err
		},
		Effect: func(ctx context.Context) (idempotency.Result, error) {
			refs, err := s.lockTrades(ctx, id.TenantID, nil, want)
			if err != nil {
				return idempotency.Result{}, err
			}
			v.Trades, v.Ciphertext = refs, sealed.Ciphertext
			if err := s.d.Store.Insert(ctx, v); err != nil {
				return idempotency.Result{}, err
			}
			if len(sealed.Hashes) > 0 {
				if err := s.d.Contacts.Replace(ctx, id.TenantID, port.KindVendor, rowID, sealed.Hashes); err != nil {
					return idempotency.Result{}, err
				}
			}
			ch := vendor.Changes(vendor.Vendor{}, v, vendor.ProtectedChanges(vendor.Protected{}, held))
			return idempotency.Result{Status: 201, ID: rowID}, s.record(ctx, id, vendor.ActionCreated, v, ch, now)
		},
	})
	if err != nil {
		return Result{}, err
	}
	if !replayed {
		return Result{Vendor: v, Protected: &held}, nil
	}
	current, err := s.d.Store.Get(ctx, id.TenantID, res.ID)
	if err != nil {
		return Result{}, err
	}
	out, err := s.shaped(ctx, id, current)
	out.Replayed = true
	return out, err
}

func (s *Service) Update(ctx context.Context, id identity.Identity, vendorID uuid.UUID, version int64, f vendor.Fields) (Result, error) {
	return s.change(ctx, id, vendorID, version, plan{
		action: vendor.ActionUpdated, body: f,
		apply: func(cur vendor.Vendor) (vendor.Vendor, error) {
			c, err := canonical(f)
			if err != nil {
				return cur, err
			}
			next := c.Apply(cur)
			if want := c.WantedTrades(); want != nil {
				next.Trades = provisional(cur.Trades, want)
			}
			return next, nil
		},
	})
}

func (s *Service) Archive(ctx context.Context, id identity.Identity, vendorID uuid.UUID, version int64) (Result, error) {
	return s.change(ctx, id, vendorID, version, plan{
		action: vendor.ActionArchived,
		check: func(v vendor.Vendor) error {
			if v.ArchivedAt != nil {
				return errcode.New(errcode.RecordAlreadyArchived, "The vendor is already archived.")
			}
			return nil
		},
		apply: func(v vendor.Vendor) (vendor.Vendor, error) {
			at := s.now()
			v.ArchivedAt = &at
			return v, nil
		},
	})
}

func (s *Service) Restore(ctx context.Context, id identity.Identity, vendorID uuid.UUID, version int64) (Result, error) {
	return s.change(ctx, id, vendorID, version, plan{
		action: vendor.ActionRestored,
		check: func(v vendor.Vendor) error {
			if v.ArchivedAt == nil {
				return errcode.New(errcode.RecordNotArchived, "The vendor is not archived.")
			}
			return nil
		},
		apply: func(v vendor.Vendor) (vendor.Vendor, error) {
			v.ArchivedAt = nil
			return v, nil
		},
	})
}

// plan is what one change does to the vendor it read. check refuses by state and may be nil.
type plan struct {
	action string
	check  func(vendor.Vendor) error
	apply  func(vendor.Vendor) (vendor.Vendor, error)
	body   vendor.Fields
}

// admit refuses a vendor that is not at the version the caller read, then one the operation does not fit. The version
// comes first, so a caller who is behind is told to read again (LLD §4.7).
func (p plan) admit(v vendor.Vendor, version int64) error {
	if v.RecordVersion != version {
		return errcode.New(errcode.OptimisticLockConflict, "The vendor changed since it was read.").
			With("current_record_version", v.RecordVersion)
	}
	if p.check != nil {
		return p.check(v)
	}
	return nil
}

// needs are the references a change names newly: only these are checked (LLD §4.7 items 2 and 4).
type needs struct {
	trades    []uuid.UUID
	clients   []uuid.UUID
	documents []uuid.UUID
}

// change reads the vendor and settles what changes outside any transaction, then locks the row and writes it if it is
// still at the version read. A change that alters nothing writes nothing (LLD §10.2).
func (s *Service) change(ctx context.Context, id identity.Identity, vendorID uuid.UUID, version int64, p plan) (Result, error) {
	if err := s.maintainer(ctx, id); err != nil {
		return Result{}, err
	}
	cur, err := s.d.Store.Get(ctx, id.TenantID, vendorID)
	if err != nil {
		return Result{}, err
	}
	if err := p.admit(cur, version); err != nil {
		return Result{}, err
	}
	next, err := p.apply(cur)
	if err != nil {
		return Result{}, err
	}
	held, err := s.open(ctx, cur)
	if err != nil {
		return Result{}, err
	}
	nextHeld := p.body.ApplyProtected(held)
	touched := vendor.ProtectedChanges(held, nextHeld)
	ch := vendor.Changes(cur, next, touched)
	if len(ch.Fields) == 0 {
		return Result{Vendor: cur, Protected: &held}, nil
	}

	n := needs{
		trades: vendor.NewTrades(cur.Trades, next.TradeIDs()), clients: vendor.NewClients(cur.ClientApprovals, next.ClientApprovals),
		documents: vendor.NewDocuments(cur.DocumentIDs, next.DocumentIDs),
	}
	if err := s.check(ctx, id.TenantID, cur.Trades, n); err != nil {
		return Result{}, err
	}
	var lookup []string
	if len(touched) > 0 {
		contacts := slices.Contains(touched, vendor.FieldContacts)
		sealed, err := s.seal(ctx, id.TenantID, vendorID, nextHeld, contacts)
		if err != nil {
			return Result{}, err
		}
		next.Ciphertext = sealed.Ciphertext
		if contacts {
			lookup = sealed.Hashes
		}
	}
	now := s.now()
	next.RecordVersion, next.UpdatedAt = version+1, now

	_, _, err = s.d.Run.Local(ctx, id.TenantID, nil, func(ctx context.Context) (idempotency.Result, error) {
		locked, err := s.d.Store.Lock(ctx, id.TenantID, vendorID)
		if err != nil {
			return idempotency.Result{}, err
		}
		if err := p.admit(locked, version); err != nil {
			return idempotency.Result{}, err
		}
		refs, err := s.lockTrades(ctx, id.TenantID, locked.Trades, next.TradeIDs())
		if err != nil {
			return idempotency.Result{}, err
		}
		next.Trades = refs
		if err := s.d.Store.Update(ctx, next); err != nil {
			return idempotency.Result{}, err
		}
		if lookup != nil {
			if err := s.d.Contacts.Replace(ctx, id.TenantID, port.KindVendor, vendorID, lookup); err != nil {
				return idempotency.Result{}, err
			}
		}
		return idempotency.Result{}, s.record(ctx, id, p.action, next, ch, now)
	})
	if err != nil {
		return Result{}, err
	}
	return Result{Vendor: next, Protected: &nextHeld}, nil
}

// check refuses what a body names that cannot be named, before the transaction: a trade that is unknown or retired, a
// client that is not one of the tenant's, and a document version the Tender Service refuses. The cheap checks run
// first. Only references the vendor did not hold are asked (LLD §4.7).
func (s *Service) check(ctx context.Context, tenantID uuid.UUID, have []vendor.TradeRef, n needs) error {
	if len(n.trades) > 0 {
		found, err := s.d.Trades.Find(ctx, tenantID, n.trades)
		if err != nil {
			return err
		}
		if _, err := resolve(have, n.trades, found); err != nil {
			return err
		}
	}
	if len(n.clients) > 0 {
		missing, err := s.d.Store.MissingClients(ctx, tenantID, n.clients)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return errcode.New(errcode.ClientReferenceInvalid, "A client is not one of the tenant's clients.").With("client_ids", idStrings(missing))
		}
	}
	if len(n.documents) > 0 {
		return s.d.Documents.Check(ctx, tenantID, port.PurposeVendorPrequalification, n.documents)
	}
	return nil
}

// lockTrades holds a shared lock on each newly named trade until the transaction ends, so a retirement waits for the
// vendor write or the vendor write sees the retirement (LLD §2.5 item 7). It returns the vendor's trades by name.
func (s *Service) lockTrades(ctx context.Context, tenantID uuid.UUID, have []vendor.TradeRef, want []uuid.UUID) ([]vendor.TradeRef, error) {
	var found []trade.Trade
	if added := vendor.NewTrades(have, want); len(added) > 0 {
		var err error
		if found, err = s.d.Trades.LockShared(ctx, tenantID, added); err != nil {
			return nil, err
		}
	}
	return resolve(have, want, found)
}

// resolve names the trades of want. A trade the vendor holds keeps its place and may be retired. A new one must be
// among found and in use; the ids that are not answer TRADE_REFERENCE_INVALID.
func resolve(have []vendor.TradeRef, want []uuid.UUID, found []trade.Trade) ([]vendor.TradeRef, error) {
	out := make([]vendor.TradeRef, 0, len(want))
	var invalid []string
	for _, id := range want {
		if i := slices.IndexFunc(have, func(t vendor.TradeRef) bool { return t.ID == id }); i >= 0 {
			out = append(out, have[i])
			continue
		}
		i := slices.IndexFunc(found, func(t trade.Trade) bool { return t.ID == id })
		if i < 0 || found[i].Retired() {
			invalid = append(invalid, id.String())
			continue
		}
		out = append(out, vendor.TradeRef{ID: id, Name: found[i].Name})
	}
	if len(invalid) > 0 {
		return nil, errcode.New(errcode.TradeReferenceInvalid, "A trade is unknown or retired.").With("trade_ids", invalid)
	}
	vendor.SortTrades(out)
	return out, nil
}

// provisional is the trades of a body before they are looked up: a held trade is as it was and a new one has its id.
func provisional(have []vendor.TradeRef, want []uuid.UUID) []vendor.TradeRef {
	out := make([]vendor.TradeRef, 0, len(want))
	for _, id := range want {
		if i := slices.IndexFunc(have, func(t vendor.TradeRef) bool { return t.ID == id }); i >= 0 {
			out = append(out, have[i])
			continue
		}
		out = append(out, vendor.TradeRef{ID: id})
	}
	return out
}

// canonical writes each client key of a body as a lower-case UUID. A key that is no UUID names no client.
func canonical(f vendor.Fields) (vendor.Fields, error) {
	if f.ClientApprovals.Value == nil {
		return f, nil
	}
	canon, _, invalid := vendor.CanonicalApprovals(*f.ClientApprovals.Value)
	if len(invalid) > 0 {
		return f, errcode.New(errcode.ClientReferenceInvalid, "A client is not one of the tenant's clients.").With("client_ids", invalid)
	}
	f.ClientApprovals.Value = &canon
	return f, nil
}

func idStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

// record writes the event and the audit entry of a change in the caller's transaction (LLD §2.6, §5.1).
func (s *Service) record(ctx context.Context, id identity.Identity, action string, v vendor.Vendor, ch change.Change, at time.Time) error {
	epoch, err := s.d.Epoch.Current(ctx)
	if err != nil {
		return err
	}
	ev := port.Event{Type: vendor.EventChanged, TenantID: id.TenantID, Subject: v.ID.String(), Payload: vendor.Payload(v, epoch)}
	if err := s.d.Outbox.Enqueue(ctx, ev); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, port.AuditEntry{
		TenantID: id.TenantID, Action: action, ActorID: id.UserID, TargetKind: vendor.Table, TargetID: v.ID.String(),
		KeyParts:   []string{v.ID.String(), strconv.FormatInt(epoch, 10), strconv.FormatInt(v.RecordVersion, 10)},
		OccurredAt: at, Metadata: ch.Metadata(v.RecordVersion),
	})
}

// now is the instant of a write, cut to the microseconds the database keeps.
func (s *Service) now() time.Time { return s.d.Clock.Now().UTC().Truncate(time.Microsecond) }

// maintainer admits a Procurement user at any level. No role writes the register (LLD §4.7).
func (s *Service) maintainer(ctx context.Context, id identity.Identity) error {
	ok, err := admit.Decide(ctx, s.d.Departments, id, nil, access.SystemDepartments.MaintainsVendors)
	if err != nil {
		return err
	}
	if !ok {
		return errcode.New(errcode.RoleInsufficient, "Only a Procurement user changes the vendor register.")
	}
	return nil
}

// shaped gives a vendor to its caller, with the contacts and notes when the caller reads them.
func (s *Service) shaped(ctx context.Context, id identity.Identity, v vendor.Vendor) (Result, error) {
	reads, err := admit.Decide(ctx, s.d.Departments, id, access.ReadsVendorContactsByRole, access.SystemDepartments.ReadsVendorContacts)
	if err != nil || !reads {
		return Result{Vendor: v}, err
	}
	held, err := s.open(ctx, v)
	if err != nil {
		return Result{}, err
	}
	return Result{Vendor: v, Protected: &held}, nil
}

// open decrypts the object of a vendor, bound to its tenant, table and row id (LLD §6.2 item 2).
func (s *Service) open(ctx context.Context, v vendor.Vendor) (vendor.Protected, error) {
	var held vendor.Protected
	err := protect.Open(ctx, s.d.Crypto, v.TenantID, vendor.Table, v.ID, v.Ciphertext, &held)
	return held, err
}

// seal encrypts the object as one and, when the contacts are written, hashes each address under the latest key
// version. An object with nothing in it is not kept, and the hashes are then empty but not nil.
func (s *Service) seal(ctx context.Context, tenantID, rowID uuid.UUID, held vendor.Protected, hashContacts bool) (protect.Sealed, error) {
	var raw []byte
	if !held.Empty() {
		if held.Contacts == nil {
			held.Contacts = []contact.Contact{}
		}
		raw, _ = json.Marshal(held) // a struct of strings always encodes
	}
	var emails []string
	if hashContacts {
		emails = held.Emails()
	}
	return protect.Seal(ctx, s.d.Crypto, tenantID, vendor.Table, rowID, raw, emails)
}

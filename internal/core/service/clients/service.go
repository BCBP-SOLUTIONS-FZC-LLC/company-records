// Package clients runs the operations of the client register (LLD §4.6). Each write is one transaction holding the
// record, its CompanyClientChanged event and its audit entry. The key service and the Catalog are called before it
// begins and never inside it (LLD §6.2 item 5).
package clients

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

type Deps struct {
	Run         *write.Runner
	Store       port.ClientStore
	Contacts    port.ContactLookup
	Epoch       port.RestoreEpoch
	Outbox      port.Outbox
	Audit       port.AuditTrail
	Crypto      port.Encrypter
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

// Result is a client shaped for its caller. Protected is nil for a caller who does not read contacts (LLD §4.6 item 1).
type Result struct {
	Client    client.Client
	Protected *client.Protected
	Replayed  bool
}

// Page is a page of the list. A list carries no contacts (LLD §4.6 item 2).
type Page struct {
	Items []client.Client
	Next  *client.Position
}

// List asks the store for one row more than the page, which tells whether another page follows.
func (s *Service) List(ctx context.Context, id identity.Identity, q client.ListQuery) (Page, error) {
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
		page.Items = append(page.Items, e.Client)
	}
	return page, nil
}

func (s *Service) Get(ctx context.Context, id identity.Identity, clientID uuid.UUID) (Result, error) {
	c, err := s.d.Store.Get(ctx, id.TenantID, clientID)
	if err != nil {
		return Result{}, err
	}
	return s.shaped(ctx, id, c)
}

// Create answers a repeat of its key with the client as it stands now (LLD §4.3 item 3).
func (s *Service) Create(ctx context.Context, id identity.Identity, key *write.Key, f client.Fields) (Result, error) {
	if err := s.maintainer(ctx, id); err != nil {
		return Result{}, err
	}
	rowID, now := s.newID(), s.now()
	c, err := f.Apply(client.Client{ID: rowID, TenantID: id.TenantID, RecordVersion: 1, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		return Result{}, err
	}
	held := f.ApplyProtected(client.Protected{})
	sealed, err := s.seal(ctx, id.TenantID, rowID, held, true)
	if err != nil {
		return Result{}, err
	}
	c.Ciphertext = sealed.ciphertext
	ch := client.Changes(client.Client{}, c, client.ProtectedChanges(client.Protected{}, held))

	effect := func(ctx context.Context) (idempotency.Result, error) {
		if err := s.d.Store.Insert(ctx, c); err != nil {
			return idempotency.Result{}, err
		}
		if len(sealed.hashes) > 0 {
			if err := s.d.Contacts.Replace(ctx, id.TenantID, port.KindClient, rowID, sealed.hashes); err != nil {
				return idempotency.Result{}, err
			}
		}
		if err := s.record(ctx, id, "client.created", c, ch, now); err != nil {
			return idempotency.Result{}, err
		}
		return idempotency.Result{Status: 201, ID: rowID}, nil
	}
	res, replayed, err := s.d.Run.Local(ctx, id.TenantID, key, effect)
	if key != nil && nameTaken(err) {
		// A request that repeats the key while the first is still running meets the first one's name before it can
		// meet its key. The first has committed by now, so the key answers (LLD §4.3 item 4).
		res, replayed, err = s.d.Run.Local(ctx, id.TenantID, key, effect)
	}
	if err != nil {
		return Result{}, err
	}
	if !replayed {
		return Result{Client: c, Protected: &held}, nil
	}
	current, err := s.d.Store.Get(ctx, id.TenantID, res.ID)
	if err != nil {
		return Result{}, err
	}
	held, err = s.open(ctx, current)
	if err != nil {
		return Result{}, err
	}
	return Result{Client: current, Protected: &held, Replayed: true}, nil
}

func nameTaken(err error) bool {
	e, ok := errcode.As(err)
	return ok && e.Code == errcode.ClientNameTaken
}

func (s *Service) Update(ctx context.Context, id identity.Identity, clientID uuid.UUID, version int64, f client.Fields) (Result, error) {
	return s.change(ctx, id, clientID, version, plan{action: "client.updated", body: f, apply: f.Apply})
}

func (s *Service) Archive(ctx context.Context, id identity.Identity, clientID uuid.UUID, version int64) (Result, error) {
	return s.change(ctx, id, clientID, version, plan{
		action: "client.archived",
		check: func(c client.Client) error {
			if c.ArchivedAt != nil {
				return errcode.New(errcode.RecordAlreadyArchived, "The client is already archived.")
			}
			return nil
		},
		apply: func(c client.Client) (client.Client, error) {
			at := s.now()
			c.ArchivedAt = &at
			return c, nil
		},
	})
}

func (s *Service) Restore(ctx context.Context, id identity.Identity, clientID uuid.UUID, version int64) (Result, error) {
	return s.change(ctx, id, clientID, version, plan{
		action: "client.restored",
		check: func(c client.Client) error {
			if c.ArchivedAt == nil {
				return errcode.New(errcode.RecordNotArchived, "The client is not archived.")
			}
			return nil
		},
		apply: func(c client.Client) (client.Client, error) {
			c.ArchivedAt = nil
			return c, nil
		},
	})
}

// plan is what one change does to the client it read. check refuses by state and may be nil.
type plan struct {
	action string
	check  func(client.Client) error
	apply  func(client.Client) (client.Client, error)
	body   client.Fields
}

// admit refuses a client that is not at the version the caller read, then one the operation does not fit. The
// version comes first, so a caller who is behind is told to read again (LLD §4.6 item 4).
func (p plan) admit(c client.Client, version int64) error {
	if c.RecordVersion != version {
		return errcode.New(errcode.OptimisticLockConflict, "The client changed since it was read.").
			With("current_record_version", c.RecordVersion)
	}
	if p.check != nil {
		return p.check(c)
	}
	return nil
}

// change reads the client and settles what changes outside any transaction, then locks the row and writes it if it is
// still at the version read. A change that alters nothing writes nothing (LLD §10.2).
func (s *Service) change(ctx context.Context, id identity.Identity, clientID uuid.UUID, version int64, p plan) (Result, error) {
	if err := s.maintainer(ctx, id); err != nil {
		return Result{}, err
	}
	cur, err := s.d.Store.Get(ctx, id.TenantID, clientID)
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
	touched := client.ProtectedChanges(held, nextHeld)
	ch := client.Changes(cur, next, touched)
	if len(ch.Fields) == 0 {
		return Result{Client: cur, Protected: &held}, nil
	}

	var lookup []string
	if len(touched) > 0 {
		contacts := touched[0] == client.FieldContacts
		sealed, err := s.seal(ctx, id.TenantID, clientID, nextHeld, contacts)
		if err != nil {
			return Result{}, err
		}
		next.Ciphertext = sealed.ciphertext
		if contacts {
			lookup = sealed.hashes
		}
	}
	now := s.now()
	next.RecordVersion, next.UpdatedAt = version+1, now

	_, _, err = s.d.Run.Local(ctx, id.TenantID, nil, func(ctx context.Context) (idempotency.Result, error) {
		locked, err := s.d.Store.Lock(ctx, id.TenantID, clientID)
		if err != nil {
			return idempotency.Result{}, err
		}
		if err := p.admit(locked, version); err != nil {
			return idempotency.Result{}, err
		}
		if err := s.d.Store.Update(ctx, next); err != nil {
			return idempotency.Result{}, err
		}
		if lookup != nil {
			if err := s.d.Contacts.Replace(ctx, id.TenantID, port.KindClient, clientID, lookup); err != nil {
				return idempotency.Result{}, err
			}
		}
		return idempotency.Result{}, s.record(ctx, id, p.action, next, ch, now)
	})
	if err != nil {
		return Result{}, err
	}
	return Result{Client: next, Protected: &nextHeld}, nil
}

// record writes the event and the audit entry of a change in the caller's transaction (LLD §2.6, §5.1).
func (s *Service) record(ctx context.Context, id identity.Identity, action string, c client.Client, ch client.Change, at time.Time) error {
	epoch, err := s.d.Epoch.Current(ctx)
	if err != nil {
		return err
	}
	ev := port.Event{Type: client.EventChanged, TenantID: id.TenantID, Subject: c.ID.String(), Payload: client.Payload(c, epoch)}
	if err := s.d.Outbox.Enqueue(ctx, ev); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, port.AuditEntry{
		TenantID: id.TenantID, Action: action, ActorID: id.UserID, TargetKind: client.Table, TargetID: c.ID.String(),
		KeyParts:   []string{c.ID.String(), strconv.FormatInt(epoch, 10), strconv.FormatInt(c.RecordVersion, 10)},
		OccurredAt: at, Metadata: ch.Metadata(c.RecordVersion),
	})
}

// now is the instant of a write, cut to the microseconds the database keeps.
func (s *Service) now() time.Time { return s.d.Clock.Now().UTC().Truncate(time.Microsecond) }

// maintainer admits a Tender/BD user or a Tender Admin (LLD §4.6 item 1).
func (s *Service) maintainer(ctx context.Context, id identity.Identity) error {
	ok, err := s.decide(ctx, id, access.MaintainsClientsByRole, access.SystemDepartments.MaintainsClients)
	if err != nil {
		return err
	}
	if !ok {
		return errcode.New(errcode.RoleInsufficient, "Only a Tender/BD user or a Tender Admin changes the client register.")
	}
	return nil
}

// shaped gives a client to its caller, with the contacts when the caller reads them. A reader of a client that holds
// none sees empty lists.
func (s *Service) shaped(ctx context.Context, id identity.Identity, c client.Client) (Result, error) {
	reads, err := s.decide(ctx, id, access.ReadsClientContactsByRole, access.SystemDepartments.ReadsClientContacts)
	if err != nil || !reads {
		return Result{Client: c}, err
	}
	held, err := s.open(ctx, c)
	if err != nil {
		return Result{}, err
	}
	return Result{Client: c, Protected: &held}, nil
}

// decide asks the role first and the Catalog only when the role does not decide (LLD §7.3).
func (s *Service) decide(ctx context.Context, id identity.Identity, byRole func(identity.Identity) bool, byDepartment func(access.SystemDepartments, identity.Identity) bool) (bool, error) {
	if byRole(id) {
		return true, nil
	}
	sys, err := s.d.Departments.Resolve(ctx, id.TenantID)
	if err != nil {
		return false, err
	}
	return byDepartment(sys, id), nil
}

// open decrypts the object of a client, bound to its tenant, table and row id (LLD §6.2 item 2).
func (s *Service) open(ctx context.Context, c client.Client) (client.Protected, error) {
	var held client.Protected
	if c.Ciphertext == "" {
		return held, nil
	}
	plain, err := s.d.Crypto.Decrypt(ctx, c.TenantID, []port.Protected{{Table: client.Table, RowID: c.ID, Ciphertext: c.Ciphertext}})
	if err != nil {
		return held, err
	}
	if len(plain) != 1 {
		return held, errcode.New(errcode.InternalError, "")
	}
	if err := json.Unmarshal(plain[0], &held); err != nil {
		return held, errcode.Wrap(errcode.InternalError, "", err)
	}
	return held, nil
}

type object struct {
	ciphertext string
	hashes     []string
}

// seal encrypts the object as one and, when the contacts are written, hashes each address under the latest key
// version. An object with nothing in it is not kept, and hashes is then empty but not nil.
func (s *Service) seal(ctx context.Context, tenantID, rowID uuid.UUID, held client.Protected, hashContacts bool) (object, error) {
	out := object{hashes: []string{}}
	if !held.Empty() {
		if held.Contacts == nil {
			held.Contacts = []client.Contact{}
		}
		if held.CorrespondenceAddresses == nil {
			held.CorrespondenceAddresses = []string{}
		}
		raw, _ := json.Marshal(held) // a struct of strings always encodes
		var err error
		if out.ciphertext, err = s.d.Crypto.Encrypt(ctx, tenantID, client.Table, rowID, raw); err != nil {
			return object{}, err
		}
	}
	if !hashContacts || len(held.Contacts) == 0 {
		return out, nil
	}
	version, err := s.d.Crypto.LatestKeyVersion(ctx, tenantID)
	if err != nil {
		return object{}, err
	}
	for _, email := range held.Emails() {
		h, err := s.d.Crypto.Hash(ctx, tenantID, version, email)
		if err != nil {
			return object{}, err
		}
		out.hashes = append(out.hashes, h)
	}
	return out, nil
}

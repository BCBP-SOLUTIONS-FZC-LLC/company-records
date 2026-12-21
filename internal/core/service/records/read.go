package records

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
)

// The kinds a records page runs through, in order (contract §4.3).
const (
	KindClient  = "client"
	KindVendor  = "vendor"
	KindLibrary = "library"
)

// Kinds lists the kinds of a page in the order it reads them.
func Kinds() []string { return []string{KindClient, KindVendor, KindLibrary} }

// Position is where a page ends: the kind and the id of its last item. The zero Position starts at the first client.
type Position struct {
	Kind  string
	After uuid.UUID
}

// Item is one record at the current restore epoch. Type is the event whose payload Payload is.
type Item struct {
	Type    string
	Payload any
}

// Page is a page of the records read. Next is nil on the last page.
type Page struct {
	Items        []Item
	Next         *Position
	RestoreEpoch int64
}

// Read gives the records of the tenant after from, in the order clients, vendors, library versions, each by id, in one
// repeatable-read transaction. The page asks for one record more than it holds, which tells whether another follows.
func (s *Service) Read(ctx context.Context, tenantID uuid.UUID, from Position) (Page, error) {
	var page Page
	err := s.d.Snapshot.RunInSnapshot(ctx, tenantID, func(ctx context.Context) error {
		epoch, err := s.d.Epoch.Current(ctx)
		if err != nil {
			return err
		}
		items, ends, err := s.collect(ctx, tenantID, from, epoch)
		if err != nil {
			return err
		}
		page = Page{Items: items, RestoreEpoch: epoch}
		if len(items) > s.d.PageSize {
			page.Items = items[:s.d.PageSize]
			page.Next = &ends[s.d.PageSize-1]
		}
		return nil
	})
	return page, err
}

// collect reads up to one page and one more record, from the kind and the id of from onward, and gives each record with
// the position it ends at.
func (s *Service) collect(ctx context.Context, tenantID uuid.UUID, from Position, epoch int64) ([]Item, []Position, error) {
	items, ends := []Item{}, []Position{}
	kinds := Kinds()
	for _, kind := range kinds[max(slices.Index(kinds, from.Kind), 0):] {
		var after *uuid.UUID
		if kind == from.Kind {
			after = &from.After
		}
		want := s.d.PageSize + 1 - len(items)
		if want == 0 {
			break
		}
		got, err := s.fetch(ctx, tenantID, kind, after, want, epoch)
		if err != nil {
			return nil, nil, err
		}
		for _, g := range got {
			items = append(items, g.item)
			ends = append(ends, Position{Kind: kind, After: g.id})
		}
	}
	return items, ends, nil
}

type fetched struct {
	id   uuid.UUID
	item Item
}

func (s *Service) fetch(ctx context.Context, tenantID uuid.UUID, kind string, after *uuid.UUID, limit int, epoch int64) ([]fetched, error) {
	switch kind {
	case KindClient:
		rows, err := s.d.ClientPages.ListAfter(ctx, tenantID, after, limit)
		out := make([]fetched, len(rows))
		for i, c := range rows {
			out[i] = fetched{id: c.ID, item: Item{Type: client.EventChanged, Payload: client.Payload(c, epoch)}}
		}
		return out, err
	case KindVendor:
		rows, err := s.d.VendorPages.ListAfter(ctx, tenantID, after, limit)
		out := make([]fetched, len(rows))
		for i, v := range rows {
			out[i] = fetched{id: v.ID, item: Item{Type: vendor.EventChanged, Payload: vendor.Payload(v, epoch)}}
		}
		return out, err
	default:
		rows, err := s.d.LibraryPages.VersionsAfter(ctx, tenantID, after, limit)
		out := make([]fetched, len(rows))
		for i, e := range rows {
			out[i] = fetched{id: e.Version.ID, item: Item{Type: library.EventVersioned, Payload: library.Payload(e.Item, e.Version, epoch)}}
		}
		return out, err
	}
}

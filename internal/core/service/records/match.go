package records

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/protect"
)

// MatchLimit is how many client ids a match lists (contract §4.2).
const MatchLimit = 2

// Match gives the active clients of the tenant that have a contact with the address, at most MatchLimit of them. The
// address is compared through the keyed hashes of the contact lookup, so the match is exact and ignores case
// (LLD §2.3 item 4).
func (s *Service) Match(ctx context.Context, tenantID uuid.UUID, address string) ([]uuid.UUID, error) {
	_, refs, err := protect.Find(ctx, s.d.Finder, s.d.Crypto, tenantID, address)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, MatchLimit)
	for _, ref := range refs {
		if ref.Kind != port.KindClient {
			continue
		}
		c, err := s.d.Clients.Get(ctx, tenantID, ref.ID)
		switch {
		case errors.Is(err, errcode.New(errcode.ClientNotFound, "")):
			continue
		case err != nil:
			return nil, err
		case c.ArchivedAt != nil:
			continue
		}
		ids = append(ids, ref.ID)
		if len(ids) == MatchLimit {
			break
		}
	}
	return ids, nil
}

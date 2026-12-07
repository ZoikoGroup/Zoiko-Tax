package app

import (
	"context"
	"strings"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/id"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/taxation"
)

// tenantOnlyScope is the seller scope of a request in a cell that knows no
// legal entity and names no seller party. The tenant is then the only seller
// there is.
const tenantOnlyScope = "tenant"

// sellerScope is the seller an idempotent request acts for, as the string its
// idempotency claim is bound to (ZTAX-INT-REQ-0001; ZTAX-EXC-2026-0017).
//
// It is resolved before the claim, from the same sources the effect posts
// for: the tenant's default legal entity, which every commit, document and
// journal is recorded against, and the document's seller party where the
// request carries one. A retry that resolves to a different seller is refused
// as a reuse of the key, so a change of default entity between an attempt and
// its retry fails closed rather than executing twice.
func (s *DeterminationService) sellerScope(ctx context.Context, doc *taxation.Document) (string, error) {
	var parts []string
	if s.fiscal != nil && s.fiscal.LegalEntities != nil {
		le, err := s.fiscal.LegalEntities.Default(ctx)
		switch {
		case errs.IsCategory(err, errs.CategoryNotFound):
			// Recording will refuse for want of an entity; the claim is
			// bound to the tenant so that refusal is replayed consistently.
		case err != nil:
			return "", err
		default:
			parts = append(parts, legalEntityScope(le.ID))
		}
	}
	if doc != nil && doc.Seller.ID != "" {
		parts = append(parts, "seller-party:"+doc.Seller.ID)
	}
	if len(parts) == 0 {
		return tenantOnlyScope, nil
	}
	return strings.Join(parts, ";"), nil
}

func legalEntityScope(le id.LegalEntityID) string { return "legal-entity:" + le.String() }

// sellerScope is a refund's seller: the legal entity the refunded decision's
// own posting was recorded for. A decision that posted nothing is refused by
// the refund itself; its claim is bound to the tenant meanwhile.
func (s *RefundService) sellerScope(ctx context.Context, decision id.DecisionID) (string, error) {
	journals, err := s.journals.BySource(ctx, SourceDecisionCommitted, decision.String())
	if err != nil {
		return "", err
	}
	if len(journals) == 0 {
		return tenantOnlyScope, nil
	}
	return legalEntityScope(journals[0].LegalEntity), nil
}

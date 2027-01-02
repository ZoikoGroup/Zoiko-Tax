package app

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/zoikogroup/zoikotax/backend/internal/domain/errs"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/identity"
	"github.com/zoikogroup/zoikotax/backend/internal/domain/security"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/canonical"
	"github.com/zoikogroup/zoikotax/backend/internal/platform/idgen"
	"github.com/zoikogroup/zoikotax/backend/internal/port"
)

// The methods in this file are operator acts on whole tenants. Like
// ProvisionTenant they check no role, because no role spans tenants, and so
// they must never be given a route in ztax-core. Two callers authorize them
// themselves: cmd/ztax-admin, by holding the cell's database credential, and
// cmd/ztax-console, by its own staff sign-in.

// OperatorAct says who did something to a tenant, and why.
type OperatorAct struct {
	Operator string
	Reason   string
	// Channel is how the act arrived, and so how far to trust Operator.
	Channel Channel
}

// Channel is the tool an operator act came through.
type Channel string

const (
	// ChannelCLI is ztax-admin: Operator is what was typed.
	ChannelCLI Channel = "cli"
	// ChannelConsole is ztax-console: Operator is a signed-in staff username.
	ChannelConsole Channel = "console"
)

const (
	maxActOperator = 100
	maxActReason   = 500
)

func (a OperatorAct) validate() error {
	if a.Channel != ChannelCLI && a.Channel != ChannelConsole {
		return errs.New(errs.CategoryInternal, errs.ReasonInternal, "An operator act names the tool it came through.")
	}
	for _, f := range []struct {
		name, value string
		limit       int
	}{{"operator", a.Operator, maxActOperator}, {"reason", a.Reason, maxActReason}} {
		if strings.TrimSpace(f.value) == "" {
			return errs.Invalid(f.name, errs.ReasonMissingField, "An operator act names its operator and its reason.")
		}
		if !utf8.ValidString(f.value) || utf8.RuneCountInString(f.value) > f.limit {
			return errs.Invalid(f.name, errs.ReasonInvalidValue, "The operator or reason is too long, or is not valid text.")
		}
	}
	return nil
}

func (a OperatorAct) fields() []canonical.Field {
	return []canonical.Field{
		canonical.F("operator", canonical.String(a.Operator)),
		canonical.F("reason", canonical.String(a.Reason)),
		canonical.F("channel", canonical.String(string(a.Channel))),
	}
}

// ListTenants returns the cell's tenants, newest first.
func (s *AdminService) ListTenants(ctx context.Context, limit int) ([]identity.Tenant, error) {
	return s.tenants.List(ctx, limit)
}

// TenantBySlug returns one tenant and the operator acts on it, newest first.
func (s *AdminService) TenantBySlug(ctx context.Context, slug string) (identity.Tenant, []port.AuditRecord, error) {
	tenant, err := s.tenants.BySlug(ctx, slug)
	if err != nil {
		return identity.Tenant{}, nil, err
	}
	history, err := s.tenants.History(ctx, tenant.ID, 0)
	return tenant, history, err
}

// SetTenantStatus suspends, reactivates or closes a tenant.
//
// No session is revoked: the tenant's status is checked on every request, so
// the change takes effect on the next one.
func (s *AdminService) SetTenantStatus(ctx context.Context, slug string, to identity.TenantStatus, by OperatorAct) (identity.Tenant, error) {
	if err := by.validate(); err != nil {
		return identity.Tenant{}, err
	}
	tenant, err := s.tenants.BySlug(ctx, slug)
	if err != nil {
		return identity.Tenant{}, err
	}
	from := tenant.Status
	if !from.CanBecome(to) {
		return identity.Tenant{}, errs.New(errs.CategoryConflict, errs.ReasonStateTransitionInvalid,
			"The tenant is "+string(from)+" and cannot become "+string(to)+".")
	}

	auditID, err := idgen.AuditID(s.ids)
	if err != nil {
		return identity.Tenant{}, errs.Wrap(err, errs.CategoryInternal, errs.ReasonInternal, "The action could not be recorded.")
	}
	detail, err := canonical.Encode(canonical.Object(append([]canonical.Field{
		canonical.F("from", canonical.String(string(from))),
		canonical.F("to", canonical.String(string(to))),
	}, by.fields()...)...))
	if err != nil {
		return identity.Tenant{}, errs.Wrap(err, errs.CategoryInternal, errs.ReasonInternal, "The action could not be recorded.")
	}

	now := s.clock.Now()
	tx, txCtx, err := s.tx.Begin(ctx)
	if err != nil {
		return identity.Tenant{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	txCtx = security.Into(txCtx, security.System(tenant.ID))

	if err := s.tenants.SetStatus(txCtx, tenant.ID, from, to, by.Reason, nil, now); err != nil {
		return identity.Tenant{}, err
	}
	// actor is nil, as at provisioning: the operator is not one of the
	// tenant's users, and the detail names them.
	if err := s.audit.Append(txCtx, port.AuditRecord{
		ID: auditID, TenantID: tenant.ID, Action: "TENANT_STATUS_CHANGED",
		SubjectType: "tenant", SubjectID: tenant.Slug, Detail: detail, RecordedAt: now,
	}); err != nil {
		return identity.Tenant{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return identity.Tenant{}, err
	}
	tenant.Status = to
	return tenant, nil
}

package cloud

import (
	"fmt"
	"math"
	"time"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// InvoiceLineItem captures a metered or base charge inside a SONA Cloud invoice.
type InvoiceLineItem struct {
	Description string `json:"description"`
	Quantity    string `json:"quantity"`
	AmountCents int64  `json:"amount_cents"`
}

// Invoice represents a persisted SONA Cloud billing statement for an organization.
type Invoice struct {
	ID            string            `json:"id"`
	OrgSlug       string            `json:"org_slug"`
	PlanID        string            `json:"plan_id"`
	PeriodStart   time.Time         `json:"period_start"`
	PeriodEnd     time.Time         `json:"period_end"`
	StorageBytes  int64             `json:"storage_bytes"`
	QueryCount    uint64            `json:"query_count"`
	LineItems     []InvoiceLineItem `json:"line_items"`
	TotalCents    int64             `json:"total_cents"`
	Status        string            `json:"status"`
	GeneratedAt   time.Time         `json:"generated_at"`
}

// GenerateInvoice computes usage-based charges for an organization's active plan
// and persists the resulting invoice in the cloud ledger.
func (m *Manager) GenerateInvoice(slug string, storageBytes int64, actor string, isAdmin bool) (Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	org, ok := m.orgs[slug]
	if !ok {
		return Invoice{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	if !isAdmin && !isMember(org, actor) {
		return Invoice{}, sonaerr.Wrap(sonaerr.CodeForbidden, fmt.Sprintf("access denied for organization %q", slug), sonaerr.ErrForbidden)
	}

	plan, ok := GetPlan(org.PlanID)
	if !ok {
		return Invoice{}, sonaerr.Wrap(sonaerr.CodeInternal, fmt.Sprintf("invalid plan %q on org", org.PlanID), sonaerr.ErrInvalidInput)
	}

	now := time.Now().UTC()
	gbUsed := float64(storageBytes) / float64(1024*1024*1024)
	storageCents := int64(math.Ceil(gbUsed * float64(plan.PricePerGBMonthCents)))
	queryBlocks := math.Ceil(float64(org.QueryCount) / 100000.0)
	queryCents := int64(queryBlocks) * plan.PricePer100KQueryCents

	if plan.MonthlyBaseCents == 0 {
		storageCents = 0
		queryCents = 0
	}

	items := []InvoiceLineItem{
		{
			Description: fmt.Sprintf("Base Subscription (%s)", plan.Name),
			Quantity:    "1 month",
			AmountCents: plan.MonthlyBaseCents,
		},
		{
			Description: "Metered Storage Usage",
			Quantity:    fmt.Sprintf("%.4f GB", gbUsed),
			AmountCents: storageCents,
		},
		{
			Description: "Metered SQL Query Execution",
			Quantity:    fmt.Sprintf("%d queries", org.QueryCount),
			AmountCents: queryCents,
		},
	}

	total := plan.MonthlyBaseCents + storageCents + queryCents
	status := "issued"
	if total == 0 {
		status = "paid"
	}

	inv := Invoice{
		ID:           fmt.Sprintf("inv_%s_%d", slug, len(m.invoices)+1),
		OrgSlug:      slug,
		PlanID:       plan.ID,
		PeriodStart:  now.Add(-30 * 24 * time.Hour),
		PeriodEnd:    now,
		StorageBytes: storageBytes,
		QueryCount:   org.QueryCount,
		LineItems:    items,
		TotalCents:   total,
		Status:       status,
		GeneratedAt:  now,
	}

	m.invoices = append(m.invoices, inv)
	if err := m.saveLocked(); err != nil {
		m.invoices = m.invoices[:len(m.invoices)-1]
		return Invoice{}, err
	}
	return inv, nil
}

// ListInvoices returns all billing statements for orgSlug sorted newest first.
func (m *Manager) ListInvoices(slug, actor string, isAdmin bool) ([]Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	org, ok := m.orgs[slug]
	if !ok {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	if !isAdmin && !isMember(org, actor) {
		return nil, sonaerr.Wrap(sonaerr.CodeForbidden, fmt.Sprintf("access denied for organization %q", slug), sonaerr.ErrForbidden)
	}

	var out []Invoice
	for i := len(m.invoices) - 1; i >= 0; i-- {
		if m.invoices[i].OrgSlug == slug {
			out = append(out, m.invoices[i])
		}
	}
	if out == nil {
		out = []Invoice{}
	}
	return out, nil
}

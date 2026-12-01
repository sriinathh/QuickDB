package cloud

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// Plan defines resource quotas and pricing for a SONA Cloud subscription tier.
type Plan struct {
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	MaxDatabases           int    `json:"max_databases"`
	StorageQuotaBytes      int64  `json:"storage_quota_bytes"`
	MonthlyBaseCents       int64  `json:"monthly_base_cents"`
	PricePerGBMonthCents   int64  `json:"price_per_gb_month_cents"`
	PricePer100KQueryCents int64  `json:"price_per_100k_query_cents"`
}

// CatalogPlans returns the built-in SONA Cloud subscription plans.
func CatalogPlans() []Plan {
	return []Plan{
		{
			ID:                     "free",
			Name:                   "Developer Free",
			MaxDatabases:           2,
			StorageQuotaBytes:      50 * 1024 * 1024, // 50 MiB
			MonthlyBaseCents:       0,
			PricePerGBMonthCents:   0,
			PricePer100KQueryCents: 0,
		},
		{
			ID:                     "pro",
			Name:                   "Pro Cloud",
			MaxDatabases:           10,
			StorageQuotaBytes:      2 * 1024 * 1024 * 1024, // 2 GiB
			MonthlyBaseCents:       2900,                   // $29/mo
			PricePerGBMonthCents:   25,
			PricePer100KQueryCents: 10,
		},
		{
			ID:                     "enterprise",
			Name:                   "Enterprise Dedicated",
			MaxDatabases:           100,
			StorageQuotaBytes:      50 * 1024 * 1024 * 1024, // 50 GiB
			MonthlyBaseCents:       19900,                   // $199/mo
			PricePerGBMonthCents:   15,
			PricePer100KQueryCents: 5,
		},
	}
}

// GetPlan looks up a subscription plan by ID.
func GetPlan(planID string) (Plan, bool) {
	norm := strings.ToLower(strings.TrimSpace(planID))
	for _, p := range CatalogPlans() {
		if p.ID == norm {
			return p, true
		}
	}
	return Plan{}, false
}

// Organization represents an isolated multi-tenant workspace in SONA Cloud.
type Organization struct {
	Slug              string    `json:"slug"`
	Name              string    `json:"name"`
	Owner             string    `json:"owner"`
	Members           []string  `json:"members"`
	PlanID            string    `json:"plan_id"`
	MaxDatabases      int       `json:"max_databases"`
	StorageQuotaBytes int64     `json:"storage_quota_bytes"`
	Databases         []string  `json:"databases"`
	QueryCount        uint64    `json:"query_count"`
	CreatedAt         time.Time `json:"created_at"`
}

// OrgUsage summarizes live tenant resource consumption against plan quotas.
type OrgUsage struct {
	OrgSlug           string  `json:"org_slug"`
	PlanID            string  `json:"plan_id"`
	DatabaseCount     int     `json:"database_count"`
	MaxDatabases      int     `json:"max_databases"`
	StorageUsedBytes  int64   `json:"storage_used_bytes"`
	StorageQuotaBytes int64   `json:"storage_quota_bytes"`
	StorageUsedPct    float64 `json:"storage_used_pct"`
	QueryCount        uint64  `json:"query_count"`
}

type cloudStore struct {
	Organizations map[string]*Organization `json:"organizations"`
	Invoices      []Invoice                `json:"invoices"`
}

// Manager manages SONA Cloud organizations, tenant database mappings, quotas, and billing records.
// It is intentionally decoupled from the core storage engine.
type Manager struct {
	mu        sync.RWMutex
	storePath string
	orgs      map[string]*Organization
	dbToOrg   map[string]string // physical database name -> org slug
	invoices  []Invoice
}

// Open initializes the Cloud Manager persisted at dataDir/cloud/cloud.json.
func Open(dataDir string) (*Manager, error) {
	dir := filepath.Join(dataDir, "cloud")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to create cloud directory", err)
	}

	m := &Manager{
		storePath: filepath.Join(dir, "cloud.json"),
		orgs:      make(map[string]*Organization),
		dbToOrg:   make(map[string]string),
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

// PhysicalDBName derives a collision-free physical database identifier scoped to orgSlug.
func PhysicalDBName(orgSlug, logicalName string) (string, error) {
	if err := validateSlug(orgSlug); err != nil {
		return "", err
	}
	if err := validateSlug(logicalName); err != nil {
		return "", err
	}
	return fmt.Sprintf("org_%s_%s", orgSlug, logicalName), nil
}

// CreateOrganization creates a new multi-tenant organization on the requested plan (default "free").
func (m *Manager) CreateOrganization(slug, name, owner, planID string) (Organization, error) {
	if err := validateSlug(slug); err != nil {
		return Organization{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = slug
	}
	if planID == "" {
		planID = "free"
	}
	plan, ok := GetPlan(planID)
	if !ok {
		return Organization{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown plan %q", planID), sonaerr.ErrInvalidInput)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.orgs[slug]; exists {
		return Organization{}, sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("organization %q already exists", slug), sonaerr.ErrAlreadyExists)
	}

	org := &Organization{
		Slug:              slug,
		Name:              name,
		Owner:             owner,
		Members:           []string{owner},
		PlanID:            plan.ID,
		MaxDatabases:      plan.MaxDatabases,
		StorageQuotaBytes: plan.StorageQuotaBytes,
		Databases:         []string{},
		CreatedAt:         time.Now().UTC(),
	}
	m.orgs[slug] = org
	if err := m.saveLocked(); err != nil {
		delete(m.orgs, slug)
		return Organization{}, err
	}
	return cloneOrg(org), nil
}

// GetOrganization returns an organization by slug if visible to actor (or admin).
func (m *Manager) GetOrganization(slug string, actor string, isAdmin bool) (Organization, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	org, ok := m.orgs[slug]
	if !ok {
		return Organization{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	if !isAdmin && !isMember(org, actor) {
		return Organization{}, sonaerr.Wrap(sonaerr.CodeForbidden, fmt.Sprintf("access denied for organization %q", slug), sonaerr.ErrForbidden)
	}
	return cloneOrg(org), nil
}

// ListOrganizations returns organizations accessible to actor (all if isAdmin).
func (m *Manager) ListOrganizations(actor string, isAdmin bool) []Organization {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]Organization, 0, len(m.orgs))
	for _, org := range m.orgs {
		if !isAdmin && !isMember(org, actor) {
			continue
		}
		out = append(out, cloneOrg(org))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// CanCreateDatabase checks org membership and MaxDatabases quota before provisioning a database.
func (m *Manager) CanCreateDatabase(slug, actor string, isAdmin bool) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	org, ok := m.orgs[slug]
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	if !isAdmin && !isMember(org, actor) {
		return sonaerr.Wrap(sonaerr.CodeForbidden, fmt.Sprintf("access denied for organization %q", slug), sonaerr.ErrForbidden)
	}
	if len(org.Databases) >= org.MaxDatabases {
		return sonaerr.Wrap(
			sonaerr.CodeQuotaExceeded,
			fmt.Sprintf("organization %q reached max databases limit (%d) on plan %q", slug, org.MaxDatabases, org.PlanID),
			sonaerr.ErrQuotaExceeded,
		)
	}
	return nil
}

// RegisterDatabase associates physicalDB with orgSlug.
func (m *Manager) RegisterDatabase(slug, physicalDB string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	org, ok := m.orgs[slug]
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	for _, existing := range org.Databases {
		if existing == physicalDB {
			return nil
		}
	}
	org.Databases = append(org.Databases, physicalDB)
	m.dbToOrg[physicalDB] = slug
	return m.saveLocked()
}

// UnregisterDatabase removes physicalDB from orgSlug.
func (m *Manager) UnregisterDatabase(slug, physicalDB string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	org, ok := m.orgs[slug]
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	filtered := org.Databases[:0]
	for _, d := range org.Databases {
		if d != physicalDB {
			filtered = append(filtered, d)
		}
	}
	org.Databases = filtered
	delete(m.dbToOrg, physicalDB)
	return m.saveLocked()
}

// CheckStorageQuota verifies whether the org owning physicalDB is still under its storage quota.
func (m *Manager) CheckStorageQuota(physicalDB string, usedBytesForOrg int64) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	slug, ok := m.dbToOrg[physicalDB]
	if !ok {
		return nil // Standalone non-cloud database
	}
	org, ok := m.orgs[slug]
	if !ok {
		return nil
	}
	if org.StorageQuotaBytes > 0 && usedBytesForOrg >= org.StorageQuotaBytes {
		return sonaerr.Wrap(
			sonaerr.CodeQuotaExceeded,
			fmt.Sprintf("organization %q exceeded storage quota (%d bytes) on plan %q", slug, org.StorageQuotaBytes, org.PlanID),
			sonaerr.ErrQuotaExceeded,
		)
	}
	return nil
}

// OrgForDatabase returns the owning organization slug for a physical database name, if any.
func (m *Manager) OrgForDatabase(physicalDB string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	slug, ok := m.dbToOrg[physicalDB]
	return slug, ok
}

// RecordQuery increments metered query count for the organization owning physicalDB.
func (m *Manager) RecordQuery(physicalDB string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	slug, ok := m.dbToOrg[physicalDB]
	if !ok {
		return
	}
	if org, ok := m.orgs[slug]; ok {
		org.QueryCount++
	}
}

// UpdateSubscription switches an organization to targetPlanID and updates its quotas.
func (m *Manager) UpdateSubscription(slug, targetPlanID, actor string, isAdmin bool) (Organization, error) {
	plan, ok := GetPlan(targetPlanID)
	if !ok {
		return Organization{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown plan %q", targetPlanID), sonaerr.ErrInvalidInput)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	org, ok := m.orgs[slug]
	if !ok {
		return Organization{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	if !isAdmin && org.Owner != actor {
		return Organization{}, sonaerr.Wrap(sonaerr.CodeForbidden, "only organization owner or admin may change subscription", sonaerr.ErrForbidden)
	}
	if len(org.Databases) > plan.MaxDatabases {
		return Organization{}, sonaerr.Wrap(
			sonaerr.CodeQuotaExceeded,
			fmt.Sprintf("cannot downgrade to %q: org currently has %d databases (limit %d)", plan.ID, len(org.Databases), plan.MaxDatabases),
			sonaerr.ErrQuotaExceeded,
		)
	}

	org.PlanID = plan.ID
	org.MaxDatabases = plan.MaxDatabases
	org.StorageQuotaBytes = plan.StorageQuotaBytes
	if err := m.saveLocked(); err != nil {
		return Organization{}, err
	}
	return cloneOrg(org), nil
}

// ComputeUsage builds an OrgUsage report given the current storage bytes used by org's databases.
func (m *Manager) ComputeUsage(slug string, storageUsedBytes int64, actor string, isAdmin bool) (OrgUsage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	org, ok := m.orgs[slug]
	if !ok {
		return OrgUsage{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("organization %q not found", slug), sonaerr.ErrNotFound)
	}
	if !isAdmin && !isMember(org, actor) {
		return OrgUsage{}, sonaerr.Wrap(sonaerr.CodeForbidden, fmt.Sprintf("access denied for organization %q", slug), sonaerr.ErrForbidden)
	}

	pct := 0.0
	if org.StorageQuotaBytes > 0 {
		pct = (float64(storageUsedBytes) / float64(org.StorageQuotaBytes)) * 100.0
	}
	return OrgUsage{
		OrgSlug:           org.Slug,
		PlanID:            org.PlanID,
		DatabaseCount:     len(org.Databases),
		MaxDatabases:      org.MaxDatabases,
		StorageUsedBytes:  storageUsedBytes,
		StorageQuotaBytes: org.StorageQuotaBytes,
		StorageUsedPct:    pct,
		QueryCount:        org.QueryCount,
	}, nil
}

func validateSlug(s string) error {
	if len(s) < 2 || len(s) > 32 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "slug/name must be 2 to 32 characters", sonaerr.ErrInvalidInput)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("slug %q must use lowercase [a-z0-9_-]", s), sonaerr.ErrInvalidInput)
		}
	}
	return nil
}

func isMember(org *Organization, actor string) bool {
	if actor == "" {
		return false
	}
	if org.Owner == actor {
		return true
	}
	for _, m := range org.Members {
		if m == actor {
			return true
		}
	}
	return false
}

func cloneOrg(org *Organization) Organization {
	cp := *org
	cp.Members = append([]string(nil), org.Members...)
	cp.Databases = append([]string(nil), org.Databases...)
	return cp
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.storePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to read cloud store", err)
	}
	var st cloudStore
	if err := json.Unmarshal(data, &st); err != nil {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, "corrupted cloud store", sonaerr.ErrCorruptedData)
	}
	if st.Organizations != nil {
		m.orgs = st.Organizations
		for slug, org := range m.orgs {
			for _, db := range org.Databases {
				m.dbToOrg[db] = slug
			}
		}
	}
	m.invoices = st.Invoices
	return nil
}

func (m *Manager) saveLocked() error {
	st := cloudStore{
		Organizations: m.orgs,
		Invoices:      m.invoices,
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to encode cloud store", err)
	}
	tmp := m.storePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write temp cloud store", err)
	}
	if err := os.Rename(tmp, m.storePath); err != nil {
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to swap cloud store", err)
	}
	return nil
}

package server

import (
	"net/http"
	"strings"

	"github.com/quickdb/quick-db/internal/auth"
	"github.com/quickdb/quick-db/internal/cloud"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
	"github.com/quickdb/quick-db/pkg/protocol"
)

type cloudRegisterRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	OrgSlug  string `json:"org_slug"`
	OrgName  string `json:"org_name"`
}

type createOrgRequest struct {
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	PlanID string `json:"plan_id,omitempty"`
}

type updateSubscriptionRequest struct {
	PlanID string `json:"plan_id"`
}

// CloudManager returns the server's QuickDB Cloud multi-tenant control plane manager.
func (s *Server) CloudManager() *cloud.Manager {
	return s.cloudMgr
}

func (s *Server) handleCloudPlans(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"plans": cloud.CatalogPlans(),
	})
}

func (s *Server) handleCloudRegister(w http.ResponseWriter, r *http.Request) {
	var req cloudRegisterRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}

	user, err := s.authMgr.CreateUser(req.Username, req.Password, auth.RoleDeveloper, []string{})
	if err != nil {
		writeError(w, err)
		return
	}

	orgSlug := strings.TrimSpace(req.OrgSlug)
	if orgSlug == "" {
		orgSlug = strings.ToLower(strings.TrimSpace(req.Username))
	}
	org, err := s.cloudMgr.CreateOrganization(orgSlug, req.OrgName, user.Username, "free")
	if err != nil {
		_ = s.authMgr.DeleteUser(user.Username)
		writeError(w, err)
		return
	}

	_, token, err := s.authMgr.AuthenticatePassword(user.Username, req.Password)
	if err != nil {
		writeError(w, err)
		return
	}

	s.auditLog(r, user.Username, "cloud.register", "", "success", org.Slug)
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":        token,
		"token_type":   "Bearer",
		"user":         user,
		"organization": org,
	})
}

func (s *Server) cloudActor(r *http.Request) (string, bool, error) {
	p, ok := principalFromContext(r.Context())
	if !ok {
		if s.cfg.AuthEnabled {
			return "", false, qdberr.Wrap(qdberr.CodeUnauthorized, "authentication required", qdberr.ErrUnauthorized)
		}
		return "local-dev", true, nil
	}
	return p.Subject, p.Role == auth.RoleAdmin, nil
}

func (s *Server) handleListOrgs(w http.ResponseWriter, r *http.Request) {
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	orgs := s.cloudMgr.ListOrganizations(actor, isAdmin)
	writeJSON(w, http.StatusOK, map[string]any{"organizations": orgs})
}

func (s *Server) handleCreateOrg(w http.ResponseWriter, r *http.Request) {
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req createOrgRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	planID := req.PlanID
	if planID != "" && planID != "free" && !isAdmin {
		planID = "free"
	}
	org, err := s.cloudMgr.CreateOrganization(req.Slug, req.Name, actor, planID)
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actor, "cloud.org.create", "", "success", org.Slug)
	writeJSON(w, http.StatusCreated, org)
}

func (s *Server) handleGetOrg(w http.ResponseWriter, r *http.Request) {
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	org, err := s.cloudMgr.GetOrganization(r.PathValue("org"), actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	usedBytes := s.computeOrgStorageBytes(org.Databases)
	usage, _ := s.cloudMgr.ComputeUsage(org.Slug, usedBytes, actor, isAdmin)
	writeJSON(w, http.StatusOK, map[string]any{
		"organization": org,
		"usage":        usage,
	})
}

func (s *Server) handleCreateOrgDatabase(w http.ResponseWriter, r *http.Request) {
	if err := s.ensureWritable(); err != nil {
		writeError(w, err)
		return
	}
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	orgSlug := r.PathValue("org")
	var req protocol.CreateDatabaseRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}

	if err := s.cloudMgr.CanCreateDatabase(orgSlug, actor, isAdmin); err != nil {
		writeError(w, err)
		return
	}
	physicalDB, err := cloud.PhysicalDBName(orgSlug, req.Name)
	if err != nil {
		writeError(w, err)
		return
	}

	org, err := s.cloudMgr.GetOrganization(orgSlug, actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.cloudMgr.CheckStorageQuota(physicalDB, s.computeOrgStorageBytes(org.Databases)); err != nil {
		writeError(w, err)
		return
	}

	if err := s.engine.CreateDatabase(physicalDB); err != nil {
		writeError(w, err)
		return
	}
	if err := s.cloudMgr.RegisterDatabase(orgSlug, physicalDB); err != nil {
		_ = s.engine.DropDatabase(physicalDB)
		writeError(w, err)
		return
	}

	// Grant DB access to org owner and caller in auth store when users exist.
	if s.authMgr.HasUsers() {
		_ = s.authMgr.GrantDatabaseAccess(org.Owner, physicalDB)
		if actor != "" && actor != org.Owner {
			_ = s.authMgr.GrantDatabaseAccess(actor, physicalDB)
		}
	}

	s.auditLog(r, actor, "cloud.db.create", physicalDB, "success", orgSlug)
	writeJSON(w, http.StatusCreated, map[string]any{
		"organization": orgSlug,
		"name":         req.Name,
		"database":     physicalDB,
	})
}

func (s *Server) handleDropOrgDatabase(w http.ResponseWriter, r *http.Request) {
	if err := s.ensureWritable(); err != nil {
		writeError(w, err)
		return
	}
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	orgSlug := r.PathValue("org")
	logicalOrPhysical := r.PathValue("db")

	org, err := s.cloudMgr.GetOrganization(orgSlug, actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	physicalDB := logicalOrPhysical
	if !strings.HasPrefix(logicalOrPhysical, "org_"+orgSlug+"_") {
		var err2 error
		physicalDB, err2 = cloud.PhysicalDBName(orgSlug, logicalOrPhysical)
		if err2 != nil {
			writeError(w, err2)
			return
		}
	}

	owned := false
	for _, d := range org.Databases {
		if d == physicalDB {
			owned = true
			break
		}
	}
	if !owned {
		writeError(w, qdberr.Wrap(qdberr.CodeNotFound, "database does not belong to organization", qdberr.ErrDatabaseNotFound))
		return
	}

	if err := s.engine.DropDatabase(physicalDB); err != nil {
		writeError(w, err)
		return
	}
	_ = s.cloudMgr.UnregisterDatabase(orgSlug, physicalDB)
	_ = s.authMgr.RevokeDatabaseAccess(physicalDB)

	s.auditLog(r, actor, "cloud.db.drop", physicalDB, "success", orgSlug)
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "deleted",
		"database": physicalDB,
	})
}

func (s *Server) handleUpdateOrgSubscription(w http.ResponseWriter, r *http.Request) {
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req updateSubscriptionRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, err)
		return
	}
	org, err := s.cloudMgr.UpdateSubscription(r.PathValue("org"), req.PlanID, actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actor, "cloud.subscription.update", "", "success", org.Slug+":"+org.PlanID)
	writeJSON(w, http.StatusOK, org)
}

func (s *Server) handleOrgUsage(w http.ResponseWriter, r *http.Request) {
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	org, err := s.cloudMgr.GetOrganization(r.PathValue("org"), actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	usedBytes := s.computeOrgStorageBytes(org.Databases)
	usage, err := s.cloudMgr.ComputeUsage(org.Slug, usedBytes, actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (s *Server) handleListOrgInvoices(w http.ResponseWriter, r *http.Request) {
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	invoices, err := s.cloudMgr.ListInvoices(r.PathValue("org"), actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoices": invoices})
}

func (s *Server) handleGenerateOrgInvoice(w http.ResponseWriter, r *http.Request) {
	actor, isAdmin, err := s.cloudActor(r)
	if err != nil {
		writeError(w, err)
		return
	}
	org, err := s.cloudMgr.GetOrganization(r.PathValue("org"), actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	usedBytes := s.computeOrgStorageBytes(org.Databases)
	inv, err := s.cloudMgr.GenerateInvoice(org.Slug, usedBytes, actor, isAdmin)
	if err != nil {
		writeError(w, err)
		return
	}
	s.auditLog(r, actor, "cloud.invoice.generate", "", "success", inv.ID)
	writeJSON(w, http.StatusCreated, inv)
}

func (s *Server) checkOrgStorageQuota(dbName string) error {
	if dbName == "" || s.cloudMgr == nil {
		return nil
	}
	slug, ok := s.cloudMgr.OrgForDatabase(dbName)
	if !ok {
		return nil
	}
	org, err := s.cloudMgr.GetOrganization(slug, "", true)
	if err != nil {
		return nil
	}
	return s.cloudMgr.CheckStorageQuota(dbName, s.computeOrgStorageBytes(org.Databases))
}

func (s *Server) computeOrgStorageBytes(orgDatabases []string) int64 {
	if len(orgDatabases) == 0 {
		return 0
	}
	report, err := s.engine.StorageUsage()
	if err != nil {
		return 0
	}
	set := make(map[string]struct{}, len(orgDatabases))
	for _, d := range orgDatabases {
		set[d] = struct{}{}
	}
	var total int64
	for _, db := range report.Databases {
		if _, ok := set[db.Name]; ok {
			total += db.TotalBytes
		}
	}
	return total
}

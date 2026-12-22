package contract

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/api/agents"
	"github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/api/demo"
	"github.com/evilgaoshu/quipu/internal/api/hooks"
	"github.com/evilgaoshu/quipu/internal/api/memories"
	"github.com/evilgaoshu/quipu/internal/api/mfa"
	"github.com/evilgaoshu/quipu/internal/api/oauthapi"
	"github.com/evilgaoshu/quipu/internal/api/projects"
	"github.com/evilgaoshu/quipu/internal/api/reviews"
	searchapi "github.com/evilgaoshu/quipu/internal/api/search"
	sessionsapi "github.com/evilgaoshu/quipu/internal/api/sessions"
	"github.com/evilgaoshu/quipu/internal/api/settings"
	"github.com/evilgaoshu/quipu/internal/api/teams"
	"github.com/evilgaoshu/quipu/internal/api/users"
	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/extract"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/oauth"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/sessions"
	"github.com/evilgaoshu/quipu/internal/store"
)

// schemaTypes maps docs/openapi.yaml component schemas to the Go types that
// are encoded for them. Their property names must match the JSON fields in
// both directions. Add an entry when adding a schema for a Go type.
var schemaTypes = map[string]any{
	// errors, health, auth
	"Error":              api.Error{},
	"ErrorResponse":      api.ErrorBody{},
	"Health":             api.HealthResponse{},
	"DemoStatus":         demo.StatusResponse{},
	"DemoBanner":         demo.Banner{},
	"DemoCredentials":    demo.Credentials{},
	"DemoTour":           demo.Tour{},
	"LocalTicketRequest": auth.LocalTicketRequest{},
	"LoginRequest":       auth.LoginRequest{},
	"LoginResponse":      auth.LoginResponse{},
	"Me":                 auth.MeResponse{},
	"PasswordChange":     auth.PasswordRequest{},
	"Principal":          domain.Principal{},
	"Actor":              domain.Actor{},

	// two-factor authentication, security settings, Web sessions & step-up
	"LoginChallenge":         auth.LoginChallenge{},
	"LoginSecondFactor":      mfa.LoginRequest{},
	"TwoFactorStatus":        service.MFAStatus{},
	"TwoFactorSetupRequest":  mfa.SetupRequest{},
	"TwoFactorSetup":         service.MFASetup{},
	"TwoFactorConfirm":       mfa.ConfirmRequest{},
	"TwoFactorVerify":        mfa.VerifyRequest{},
	"RecoveryCodes":          mfa.RecoveryCodesResponse{},
	"SecuritySettings":       service.SecuritySettings{},
	"SecuritySettingsUpdate": mfa.SecurityUpdate{},
	"WebSession":             service.WebSession{},
	"RevokeSessionsResponse": auth.RevokeSessionsResponse{},
	"ReauthRequest":          auth.ReauthRequest{},
	"ReauthResponse":         service.ReauthResult{},

	// projects
	"Project":                 domain.Project{},
	"ProjectSettingsOverride": domain.ProjectSettings{},
	"ProjectAccess":           authz.ProjectAccess{},
	"ProjectCreate":           projects.CreateRequest{},
	"ProjectUpdate":           projects.UpdateRequest{},
	"Binding":                 domain.Binding{},
	"BindingCreate":           projects.BindingRequest{},
	"ProjectSettings":         service.ProjectSettingsView{},
	"ProjectSettingsUpdate":   service.ProjectSettingsInput{},

	// memories
	"Memory":        domain.Memory{},
	"MemoryPage":    service.MemoryPage{},
	"Scope":         domain.Scope{},
	"Source":        domain.Source{},
	"PromotionRef":  domain.PromotionRef{},
	"MemoryVersion": memories.VersionView{},
	"MemoryCreate":  memories.CreateRequest{},
	"SourceInput":   memories.SourceRequest{},
	"MemoryUpdate":  memories.UpdateRequest{},
	"Reason":        memories.ReasonRequest{},
	"Restore":       memories.RestoreRequest{},
	"Promote":       service.PromoteInput{},
	"PromoteResult": service.PromoteResult{},
	"Queued":        memories.QueuedResponse{},

	// reviews
	"Review":      domain.Review{},
	"ReviewView":  service.ReviewView{},
	"ReviewCount": service.ReviewCount{},
	"Approve":     service.ApproveInput{},
	"Reject":      reviews.RejectRequest{},

	// agents
	"Agent":       domain.Agent{},
	"AgentCreate": agents.CreateRequest{},
	"AgentUpdate": service.UpdateAgentInput{},
	"APIKey":      domain.APIKey{},
	"KeyCreate":   agents.CreateKeyRequest{},
	"CreatedKey":  agents.CreateKeyResponse{},
	"Grant":       service.GrantView{},
	"GrantInput":  service.GrantInput{},
	"GrantsPut":   agents.PutGrantsRequest{},

	// search and index
	"SearchRequest":  searchapi.SearchRequest{},
	"SearchResponse": search.Result{},
	"SearchItem":     search.Item{},
	"SearchSignals":  search.Signals{},
	"IndexStatus":    searchapi.StatusResponse{},
	"EmbeddingSpace": index.Space{},
	"EmbeddingModel": provider.EmbeddingModel{},
	"RebuildRequest": searchapi.RebuildRequest{},
	"RebuildQueued":  searchapi.RebuildResponse{},

	// provider settings
	"Providers":      settings.ProvidersView{},
	"ProviderView":   provider.View{},
	"ProvidersPut":   settings.PutRequest{},
	"ProviderUpdate": settings.KindUpdate{},
	"ProviderTest":   settings.TestRequest{},

	// hooks and sessions
	"TranscriptStats":           harness.TranscriptStats{},
	"HookClientResponse":        hooks.ClientResponse{},
	"ExtractClaimRequest":       extract.ClaimInput{},
	"ExtractClaimWork":          extract.ClaimResult{},
	"ExtractClaimResponse":      hooks.ExtractClaimResponse{},
	"ExtractSubmitRequest":      extract.SubmitInput{},
	"ExtractSubmitResponse":     extract.SubmitResult{},
	"Session":                   hooks.SessionView{},
	"SessionDetail":             hooks.SessionDetail{},
	"SessionSearchRequest":      sessionsapi.SearchRequest{},
	"SessionSearchResponse":     sessions.SearchResult{},
	"SessionSearchHit":          sessions.SearchHit{},
	"SessionSummary":            sessions.Summary{},
	"SessionSummaryDecision":    store.SessionSummaryDecision{},
	"SessionSummaryPitfall":     store.SessionSummaryPitfall{},
	"SessionSkillSummary":       sessions.Skill{},
	"SessionSummaryUpdate":      sessions.UpdateSummaryInput{},
	"SessionTranscriptResponse": sessions.TranscriptSearchResult{},
	"SessionTranscriptMatch":    sessions.TranscriptMatch{},
	"SessionTranscriptEntry":    sessions.TranscriptEntry{},
	"SessionEventStats":         store.SessionEventStats{},
	"SessionEvent":              store.SessionEvent{},
	"Injection":                 hooks.InjectionView{},
	"InjectedMemory":            hooks.InjectedMemoryView{},
	"InjectionHit":              store.InjectionHit{},
	"LastExtraction":            store.LastExtraction{},
	"ExtractionRun":             store.ExtractionRun{},
	"ExtractionOutcome":         extract.Outcome{},

	// relations
	"Relation":       service.RelationView{},
	"RelatedMemory":  service.RelatedMemory{},
	"RelationCreate": service.AddRelationInput{},
	"RelationDelete": service.RemoveRelationInput{},

	// statistics
	"StatsOverview":            service.StatsOverview{},
	"MemoryBreakdown":          service.MemoryBreakdown{},
	"StaleStats":               service.StaleStats{},
	"TrendDay":                 service.TrendDay{},
	"WriterStats":              service.WriterStats{},
	"ProjectStats":             service.ProjectStats{},
	"StatsInjections":          service.StatsInjections{},
	"InjectionSummary":         service.InjectionSummary{},
	"InjectionDayStats":        service.InjectionDayStats{},
	"TopInjectedMemory":        service.TopInjectedMemory{},
	"StatsUsage":               service.StatsUsage{},
	"ExtractionStats":          service.ExtractionStats{},
	"ExtractionDay":            service.ExtractionDay{},
	"ProviderStats":            service.ProviderStats{},
	"ProviderUsage":            store.ProviderUsage{},
	"ProviderDay":              service.ProviderDay{},
	"StatsWindow":              service.StatsWindow{},
	"ReportProjectRef":         service.ReportProjectRef{},
	"TypeCount":                store.TypeCount{},
	"HarnessCaptureStats":      service.HarnessCaptureStats{},
	"HarnessHealth":            store.HarnessHealth{},
	"CaptureAlert":             store.CaptureAlert{},
	"CaptureHealth":            store.CaptureHealth{},
	"CaptureReport":            service.CaptureReport{},
	"ReasonCount":              service.ReasonCount{},
	"ExtractionOutcomesReport": service.ExtractionOutcomesReport{},
	"ExtractionPerRunAvg":      service.ExtractionPerRunAvg{},
	"ExtractionPathStats":      service.ExtractionPathStats{},
	"ExtractionReport":         service.ExtractionReport{},
	"QualityReport":            service.QualityReport{},
	"EventInjectionReport":     service.EventInjectionReport{},
	"TopMemoryPreview":         service.TopMemoryPreview{},
	"InjectionReport":          service.InjectionReport{},
	"UsageReport":              service.UsageReport{},

	// teams, invitations, users
	"Team":            service.TeamView{},
	"TeamCreate":      service.CreateTeamInput{},
	"TeamUpdate":      service.UpdateTeamInput{},
	"Member":          service.MemberView{},
	"MemberAdd":       teams.AddMemberRequest{},
	"MemberRole":      teams.RoleRequest{},
	"Invite":          service.InviteView{},
	"InviteCreate":    teams.InviteRequest{},
	"CreatedInvite":   teams.CreatedInviteResponse{},
	"InvitePreview":   service.InvitePreview{},
	"InviteAccept":    teams.AcceptRequest{},
	"Signup":          service.SignupInput{},
	"SignupResult":    teams.SignupResponse{},
	"User":            domain.User{},
	"UserCreate":      service.AdminCreateUserInput{},
	"UserUpdate":      service.UpdateUserInput{},
	"UserPassword":    users.PasswordRequest{},
	"AuditEntry":      service.AuditEntry{},
	"ImportReport":    service.ImportReport{},
	"ImportItem":      service.ImportItem{},
	"ImportedProject": service.ImportedProject{},

	// OAuth authorization server
	"OAuthError":              oauth.Error{},
	"OAuthResourceMetadata":   oauth.ProtectedResourceMetadata{},
	"OAuthServerMetadata":     oauth.ServerMetadata{},
	"OAuthClientRegistration": oauth.RegistrationRequest{},
	"OAuthClientRegistered":   oauth.RegistrationResponse{},
	"OAuthTokenResponse":      oauth.TokenResponse{},
	"OAuthAgentKeyRequest":    oauthapi.AgentKeyRequest{},
	"OAuthAgentKey":           oauth.AgentKey{},
	"OAuthGrant":              oauth.GrantView{},
}

// jsonFields returns the JSON object keys encoding/json produces for t.
func jsonFields(t reflect.Type) map[string]bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	out := map[string]bool{}
	if t.Kind() != reflect.Struct {
		return out
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			for k := range jsonFields(f.Type) {
				out[k] = true
			}
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = true
	}
	return out
}

func TestOpenAPISchemasMatchGoTypes(t *testing.T) {
	s := loadSpec(t)
	for name, v := range schemaTypes {
		sc, ok := s.Components.Schemas[name]
		if !ok {
			t.Errorf("components.schemas.%s is missing from docs/openapi.yaml", name)
			continue
		}
		goFields := jsonFields(reflect.TypeOf(v))
		var extra, missing []string
		for p := range sc.Properties {
			if !goFields[p] {
				extra = append(extra, p)
			}
		}
		for f := range goFields {
			if _, ok := sc.Properties[f]; !ok {
				missing = append(missing, f)
			}
		}
		sort.Strings(extra)
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("schema %s (%T) lacks properties %v", name, v, missing)
		}
		if len(extra) > 0 {
			t.Errorf("schema %s (%T) has properties the Go type does not encode: %v", name, v, extra)
		}
	}
	// Every object schema with properties should be checked against Go.
	for name, sc := range s.Components.Schemas {
		if _, ok := schemaTypes[name]; !ok && len(sc.Properties) > 0 && !looseSchemas[name] {
			t.Errorf("components.schemas.%s has no Go type in schemaTypes (internal/contract/schemas_test.go)", name)
		}
	}
}

// looseSchemas are documented shapes stored as raw JSON or maps, or parsed
// from harness input, without a single Go struct to compare with.
var looseSchemas = map[string]bool{
	"InjectionDetails": true, "InjectionItem": true, "ReviewProposal": true, "HookClientField": true,
	// OAuth form bodies (application/x-www-form-urlencoded), read as url.Values.
	"OAuthConsentForm": true, "OAuthTokenRequest": true, "OAuthRevokeRequest": true,
}

package oauth

import "net/http"

// ProtectedResourceMetadata is the RFC 9728 document of the MCP endpoint.
type ProtectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	ScopesSupported        []string `json:"scopes_supported"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ResourceName           string   `json:"resource_name"`
	ResourceDocumentation  string   `json:"resource_documentation,omitempty"`
}

// ServerMetadata is the RFC 8414 authorization server metadata.
type ServerMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RegistrationEndpoint                       string   `json:"registration_endpoint,omitempty"`
	RevocationEndpoint                         string   `json:"revocation_endpoint"`
	ScopesSupported                            []string `json:"scopes_supported"`
	ResponseTypesSupported                     []string `json:"response_types_supported"`
	ResponseModesSupported                     []string `json:"response_modes_supported"`
	GrantTypesSupported                        []string `json:"grant_types_supported"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported"`
	RevocationEndpointAuthMethodsSupported     []string `json:"revocation_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
	ClientIDMetadataDocumentSupported          bool     `json:"client_id_metadata_document_supported"`
	ServiceDocumentation                       string   `json:"service_documentation,omitempty"`
}

const docsURL = "https://quipumem.com/docs/harness-setup/"

// ResourceMetadata returns the protected resource metadata for r's host.
func (s *Service) ResourceMetadata(r *http.Request) ProtectedResourceMetadata {
	return ProtectedResourceMetadata{
		Resource:               s.Resource(r),
		AuthorizationServers:   []string{s.Issuer(r)},
		ScopesSupported:        Scopes(false),
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "Quipu memory (MCP)",
		ResourceDocumentation:  docsURL,
	}
}

// ServerMetadata returns the authorization server metadata for r's host.
func (s *Service) ServerMetadata(r *http.Request) ServerMetadata {
	iss := s.Issuer(r)
	m := ServerMetadata{
		Issuer:                                     iss,
		AuthorizationEndpoint:                      iss + "/oauth/authorize",
		TokenEndpoint:                              iss + "/oauth/token",
		RevocationEndpoint:                         iss + "/oauth/revoke",
		ScopesSupported:                            Scopes(true),
		ResponseTypesSupported:                     []string{"code"},
		ResponseModesSupported:                     []string{"query"},
		GrantTypesSupported:                        []string{"authorization_code", "refresh_token"},
		TokenEndpointAuthMethodsSupported:          AuthMethods,
		RevocationEndpointAuthMethodsSupported:     AuthMethods,
		CodeChallengeMethodsSupported:              []string{"S256"},
		AuthorizationResponseIssParameterSupported: true,
		ClientIDMetadataDocumentSupported:          s.cfg.OAuth.ClientMetadataDocuments,
		ServiceDocumentation:                       docsURL,
	}
	if s.cfg.OAuth.DynamicRegistration && !s.cfg.Demo.Enabled {
		m.RegistrationEndpoint = iss + "/oauth/register"
	}
	return m
}

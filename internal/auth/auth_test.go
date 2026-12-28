package auth

import "testing"

func TestConfigRejectsInvalidPublicURL(t *testing.T) {
	config := Config{OIDCIssuer: "https://oidc.example.com", OIDCClientID: "client", OIDCSecret: "secret"}
	for _, raw := range []string{"http://app.example.com", "https://app.example.com/path", "https://user@app.example.com", "https://app.example.com:"} {
		config.PublicURL = raw
		if err := config.Validate(); err == nil {
			t.Errorf("PublicURL %q accepted", raw)
		}
	}
}

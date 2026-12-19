package echo

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	domain "github.com/project-weave/weave-api/src/internal/types"
)

type testAccounts struct {
	domain.AccountService
	user    domain.User
	subject string
	hash    []byte
}

func (a *testAccounts) SignIn(_ context.Context, subject string, user domain.User, hash, _ []byte, _ time.Time) error {
	user.ID = uuid.New()
	a.subject, a.user, a.hash = subject, user, hash
	return nil
}
func (a *testAccounts) SessionUser(_ context.Context, hash []byte) (*domain.User, error) {
	if string(hash) != string(a.hash) {
		return nil, nil
	}
	return &a.user, nil
}
func (a *testAccounts) SignOut(_ context.Context, hash []byte) error {
	if string(hash) == string(a.hash) {
		a.hash = nil
	}
	return nil
}

func googleTestConfig(origin, path string) GoogleOAuthConfig {
	return GoogleOAuthConfig{ClientID: "test-client", ClientSecret: "test-secret", RedirectURI: origin + "/api" + path + "/callback", CookieKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
}

// Exercise the production verifier with a local signing key and simulated JWKS.
type testIssuer struct {
	signer jose.Signer
	keys   jose.JSONWebKeySet
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "test-key"))
	if err != nil {
		t.Fatal(err)
	}
	return &testIssuer{signer: signer, keys: jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "test-key", Algorithm: "RS256", Use: "sig"}}}}
}

func jsonReply(data any) (*http.Response, error) {
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
}

func (i *testIssuer) token(claims map[string]any) (*http.Response, error) {
	data, err := json.Marshal(claims)
	if err != nil {
		return nil, err
	}
	sig, err := i.signer.Sign(data)
	if err != nil {
		return nil, err
	}
	token, err := sig.CompactSerialize()
	if err != nil {
		return nil, err
	}
	return jsonReply(map[string]string{"id_token": token, "access_token": "test-only", "token_type": "Bearer", "scope": "openid email profile"})
}

func identityClaims(nonce, name string) map[string]any {
	return map[string]any{
		"aud": "test-client", "iss": "https://accounts.google.com", "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"email": strings.ToLower(name) + "@example.test", "email_verified": true, "sub": "subject-" + name, "given_name": name, "family_name": "Weaver",
	}
}

func apiRequest(server *Server, method, path, origin, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	server.server.ServeHTTP(rec, req)
	return rec
}

func TestGoogleLogin(t *testing.T) {
	issuer := newTestIssuer(t)
	for _, test := range []struct {
		name  string
		field string
		value any
	}{
		{"verified", "", nil},
		{"wrong audience", "aud", "other-client"},
		{"unexpected authorized party", "azp", "other-client"},
		{"wrong issuer", "iss", "https://example.com"},
		{"expired", "exp", 1},
		{"unverified email", "email_verified", false},
		{"missing subject", "sub", ""},
		{"wrong nonce", "nonce", "another-login"},
	} {
		t.Run(test.name, func(t *testing.T) {
			accounts := &testAccounts{}
			server := NewServer(log.New(io.Discard, "", 0), nil)
			if err := server.RegisterGoogleLogin(googleTestConfig(testGoogleOrigin, loginPath), accounts); err != nil {
				t.Fatal(err)
			}
			start := apiRequest(server, http.MethodGet, loginPath+"/start?return_to=%2Faccount", "", "")
			login, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			params := login.Query()
			cookie := start.Result().Cookies()[0]
			if start.Code != 303 || params.Get("scope") != "openid email profile" || params.Get("nonce") == "" || params.Get("state") == "" || cookie.Path != "/api"+loginPath || !cookie.HttpOnly || !cookie.Secure {
				t.Fatal("incorrect sign-in request")
			}
			server.login.client.Transport = googleOAuthTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case "https://www.googleapis.com/oauth2/v3/certs":
					return jsonReply(issuer.keys)
				case "https://oauth2.googleapis.com/token":
					codeHash := sha256.Sum256([]byte(req.FormValue("code_verifier")))
					if req.FormValue("code") != "one-time" || base64.RawURLEncoding.EncodeToString(codeHash[:]) != params.Get("code_challenge") {
						return nil, fmt.Errorf("invalid PKCE")
					}
					claims := identityClaims(params.Get("nonce"), "Alex")
					if test.field != "" {
						claims[test.field] = test.value
					}
					return issuer.token(claims)
				default:
					return nil, fmt.Errorf("unexpected provider request")
				}
			})
			callback := apiRequest(server, http.MethodGet, loginPath+"/callback?code=one-time&state="+params.Get("state"), "", "", cookie)
			if test.field != "" {
				if callback.Header().Get("Location") != "/account?login=failed" || accounts.subject != "" || len(callback.Result().Cookies()) != 1 {
					t.Fatal("accepted invalid identity")
				}
				return
			}
			if callback.Code != 303 || callback.Header().Get("Location") != "/account?login=success" || accounts.subject != "subject-Alex" || len(callback.Result().Cookies()) != 2 {
				t.Fatalf("login failed: %v", callback.Header())
			}
			session := callback.Result().Cookies()[1]
			if session.MaxAge <= 0 || session.Path != "/api/v1" || session.SameSite != http.SameSiteLaxMode || !session.HttpOnly || !session.Secure || string(accounts.hash) == session.Value {
				t.Fatal("bad session")
			}
			profile := apiRequest(server, http.MethodGet, "/v1/auth/session", "", "", session)
			if !strings.Contains(profile.Body.String(), "alex@example.test") || strings.Contains(profile.Body.String(), "subject-Alex") || !strings.Contains(profile.Header().Get("Cache-Control"), "no-store") {
				t.Fatal("incorrect session response")
			}
			foreign := apiRequest(server, http.MethodPost, "/v1/auth/logout", "https://other.example.com", "", session)
			if foreign.Code != 403 || accounts.hash == nil {
				t.Fatal("foreign logout accepted")
			}
			logout := apiRequest(server, http.MethodPost, "/v1/auth/logout", testGoogleOrigin, "", session)
			if logout.Code != 204 || logout.Result().Cookies()[0].MaxAge >= 0 || accounts.hash != nil {
				t.Fatal("logout did not revoke the session")
			}
			profile = apiRequest(server, http.MethodGet, "/v1/auth/session", "", "", session)
			if !strings.Contains(profile.Body.String(), `"user":null`) {
				t.Fatal("revoked session still usable")
			}
		})
	}
}

func TestGoogleLoginReturnAndCancellation(t *testing.T) {
	for _, path := range []string{"//example.test", "/\\example.test", "https://example.test", "/account?callback=x", "/../../api", "/account#test"} {
		if loginReturnPath(path) != "/" {
			t.Fatal("unexpected login redirect")
		}
	}
	server := NewServer(log.New(io.Discard, "", 0), nil)
	if err := server.RegisterGoogleLogin(googleTestConfig(testGoogleOrigin, loginPath), &testAccounts{}); err != nil {
		t.Fatal(err)
	}
	start := apiRequest(server, http.MethodGet, loginPath+"/start?return_to=/B08ZxfYJQUCM2YL-94uY9g", "", "")
	target, _ := url.Parse(start.Header().Get("Location"))
	cookie := start.Result().Cookies()[0]
	invalid := apiRequest(server, http.MethodGet, loginPath+"/callback?state=wrong&code=x", "", "", cookie)
	if invalid.Header().Get("Location") != "/?login=failed" || len(invalid.Result().Cookies()) != 0 {
		t.Fatal("wrong state accepted")
	}
	cancelled := apiRequest(server, http.MethodGet, loginPath+"/callback?error=access_denied&state="+target.Query().Get("state"), "", "", cookie)
	if cancelled.Header().Get("Location") != "/B08ZxfYJQUCM2YL-94uY9g?login=cancelled" || cancelled.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("cancellation lost event or left credentials")
	}
}

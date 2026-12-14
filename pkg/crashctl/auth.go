package crashctl

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CloudPlatformScope is the OAuth scope used for the Crashlytics API.
const CloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

const defaultTokenURI = "https://oauth2.googleapis.com/token"

// CredentialEnvVars are the environment variables (in priority order) that may
// name a Google service-account or authorized_user JSON file. PLAY_KEY_FILE is
// the name appctl uses for the same service account.
var CredentialEnvVars = []string{"GOOGLE_APPLICATION_CREDENTIALS", "PLAY_KEY_FILE"}

// TokenSource yields OAuth2 access tokens.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Credentials describes where an access token comes from. It never exposes
// key material: Source is an env var name or "adc", Path is a file path and
// Kind is the credential JSON "type".
type Credentials struct {
	Source    string `json:"source"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	ProjectID string `json:"project_id,omitempty"`
	// Principal is the service-account email (an identifier, not a secret);
	// empty for end-user credentials.
	Principal string `json:"principal,omitempty"`
	tokens    TokenSource
}

// Token returns an access token for the credentials.
func (c *Credentials) Token(ctx context.Context) (string, error) {
	if c == nil || c.tokens == nil {
		return "", errors.New("no credentials")
	}
	return c.tokens.Token(ctx)
}

// IsUser reports whether the credentials are end-user (authorized_user) ones,
// which need an explicit quota project on Google API calls.
func (c *Credentials) IsUser() bool { return c != nil && c.Kind == "authorized_user" }

// adcPath returns gcloud's application-default credentials path.
func adcPath(getenv func(string) string, home string) string {
	if d := getenv("CLOUDSDK_CONFIG"); d != "" {
		return filepath.Join(d, "application_default_credentials.json")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
}

// FindCredentials resolves credentials from CredentialEnvVars, then gcloud
// application-default credentials. It returns a *CodedError with code
// MISSING_CREDENTIALS when nothing usable is found.
func FindCredentials(getenv func(string) string, httpClient *http.Client) (*Credentials, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	var problems []string
	for _, name := range CredentialEnvVars {
		p := getenv(name)
		if p == "" {
			continue
		}
		c, err := loadCredentialsFile(p, name, httpClient)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		return c, nil
	}
	home := getenv("HOME")
	if p := adcPath(getenv, home); p != "" {
		if _, err := os.Stat(p); err == nil {
			c, err := loadCredentialsFile(p, "adc", httpClient)
			if err == nil {
				return c, nil
			}
			problems = append(problems, fmt.Sprintf("adc: %v", err))
		}
	}
	msg := "no Google credentials found (checked " + strings.Join(CredentialEnvVars, ", ") + " and gcloud application-default credentials)"
	if len(problems) > 0 {
		msg += ": " + strings.Join(problems, "; ")
	}
	return nil, &CodedError{
		Code:       CodeMissingCredentials,
		Message:    msg,
		Suggestion: "export GOOGLE_APPLICATION_CREDENTIALS=/path/to/service-account.json (a key with the Firebase Crashlytics Viewer role), or run `gcloud auth application-default login`",
	}
}

type credFile struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
	TokenURI     string `json:"token_uri"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	QuotaProject string `json:"quota_project_id"`
}

func loadCredentialsFile(path, source string, httpClient *http.Client) (*Credentials, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read credentials file %s", path)
	}
	var f credFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("credentials file %s is not JSON", path)
	}
	c := &Credentials{Source: source, Path: path, Kind: f.Type, ProjectID: f.ProjectID}
	switch f.Type {
	case "service_account":
		key, err := parseRSAKey(f.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("credentials file %s: %v", path, err)
		}
		if f.ClientEmail == "" {
			return nil, fmt.Errorf("credentials file %s has no client_email", path)
		}
		c.Principal = f.ClientEmail
		uri := f.TokenURI
		if uri == "" {
			uri = defaultTokenURI
		}
		c.tokens = &cachingSource{fetch: (&jwtSource{email: f.ClientEmail, key: key, tokenURI: uri, http: httpClient}).fetch}
	case "authorized_user":
		if f.RefreshToken == "" || f.ClientID == "" {
			return nil, fmt.Errorf("credentials file %s lacks refresh_token/client_id", path)
		}
		if f.QuotaProject != "" {
			c.ProjectID = f.QuotaProject
		}
		c.tokens = &cachingSource{fetch: (&refreshSource{clientID: f.ClientID, clientSecret: f.ClientSecret, refresh: f.RefreshToken, tokenURI: defaultTokenURI, http: httpClient}).fetch}
	default:
		return nil, fmt.Errorf("credentials file %s has unsupported type %q", path, f.Type)
	}
	return c, nil
}

func parseRSAKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, errors.New("private_key is not PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, errors.New("private_key is not RSA")
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("private_key cannot be parsed")
	}
	return k, nil
}

type tokenResp struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	Error       string `json:"error"`
	ErrorDesc   string `json:"error_description"`
}

type fetchFunc func(ctx context.Context) (string, time.Time, error)

// cachingSource caches a token until shortly before it expires.
type cachingSource struct {
	mu     sync.Mutex
	fetch  fetchFunc
	tok    string
	expiry time.Time
}

func (s *cachingSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok != "" && time.Now().Before(s.expiry.Add(-60*time.Second)) {
		return s.tok, nil
	}
	t, exp, err := s.fetch(ctx)
	if err != nil {
		return "", err
	}
	s.tok, s.expiry = t, exp
	return t, nil
}

type jwtSource struct {
	email    string
	key      *rsa.PrivateKey
	tokenURI string
	http     *http.Client
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (j *jwtSource) assertion(now time.Time) (string, error) {
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss":   j.email,
		"scope": CloudPlatformScope,
		"aud":   j.tokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	unsigned := b64(hdr) + "." + b64(claims)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, j.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + b64(sig), nil
}

func (j *jwtSource) fetch(ctx context.Context) (string, time.Time, error) {
	a, err := j.assertion(time.Now())
	if err != nil {
		return "", time.Time{}, err
	}
	return postToken(ctx, j.http, j.tokenURI, url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {a},
	})
}

type refreshSource struct {
	clientID, clientSecret, refresh, tokenURI string
	http                                      *http.Client
}

func (r *refreshSource) fetch(ctx context.Context) (string, time.Time, error) {
	return postToken(ctx, r.http, r.tokenURI, url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {r.clientID},
		"client_secret": {r.clientSecret},
		"refresh_token": {r.refresh},
	})
}

func postToken(ctx context.Context, hc *http.Client, uri string, form url.Values) (string, time.Time, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uri, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return "", time.Time{}, &CodedError{Code: CodeAuthFailed, Message: "token request failed: " + err.Error(), Suggestion: "check network access to oauth2.googleapis.com"}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tr tokenResp
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		reason := tr.Error
		if tr.ErrorDesc != "" {
			reason += ": " + tr.ErrorDesc
		}
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return "", time.Time{}, &CodedError{
			Code:       CodeAuthFailed,
			Message:    "Google token exchange rejected the credentials (" + reason + ")",
			Suggestion: "the key may be revoked or the refresh token expired; create a new service-account key or rerun `gcloud auth application-default login`",
		}
	}
	exp := time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
	if tr.ExpiresIn == 0 {
		exp = time.Now().Add(30 * time.Minute)
	}
	return tr.AccessToken, exp, nil
}

// StaticToken is a TokenSource returning a fixed token (used by tests).
type StaticToken string

// Token implements TokenSource.
func (s StaticToken) Token(context.Context) (string, error) { return string(s), nil }

// NewStaticCredentials wraps a TokenSource as Credentials (used by tests and callers
// that already hold a token).
func NewStaticCredentials(ts TokenSource, kind string) *Credentials {
	return &Credentials{Source: "static", Kind: kind, tokens: ts}
}

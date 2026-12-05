package usagearchive

import (
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultGCSAPIBase   = "https://storage.googleapis.com"
	defaultGCSTokenURI  = "https://oauth2.googleapis.com/token"
	gcsReadOnlyScope    = "https://www.googleapis.com/auth/devstorage.read_only"
	gcsMaxObjectBytes   = 512 << 20
	gcsTokenSafetySlack = 60 * time.Second
)

type GCSConfig struct {
	Bucket          string
	Prefix          string
	CredentialsJSON string
	CredentialsFile string
	APIBase         string
	TokenURI        string
	HTTPClient      *http.Client
	Now             func() time.Time
}

type serviceAccount struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

type GCSStore struct {
	bucket   string
	prefix   string
	sa       serviceAccount
	apiBase  string
	tokenURI string
	client   *http.Client
	now      func() time.Time

	mu          sync.Mutex
	accessToken string
	accessUntil time.Time
}

func NewGCSStore(config GCSConfig) (*GCSStore, error) {
	bucket := strings.TrimSpace(config.Bucket)
	if bucket == "" || strings.ContainsAny(bucket, "/?#") {
		return nil, fmt.Errorf("a valid GCS usage archive bucket is required")
	}
	prefix := strings.Trim(strings.TrimSpace(config.Prefix), "/")
	if prefix == "" {
		prefix = "v1"
	}
	raw := []byte(config.CredentialsJSON)
	if len(raw) == 0 {
		if strings.TrimSpace(config.CredentialsFile) == "" {
			return nil, fmt.Errorf("GCS service account credentials are required")
		}
		var err error
		raw, err = os.ReadFile(config.CredentialsFile)
		if err != nil {
			return nil, fmt.Errorf("read GCS service account credentials: %w", err)
		}
	}
	var sa serviceAccount
	if err := json.Unmarshal(raw, &sa); err != nil || strings.TrimSpace(sa.ClientEmail) == "" || strings.TrimSpace(sa.PrivateKey) == "" {
		return nil, fmt.Errorf("GCS service account credentials are invalid")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(config.APIBase), "/")
	if apiBase == "" {
		apiBase = defaultGCSAPIBase
	}
	tokenURI := strings.TrimSpace(sa.TokenURI)
	if strings.TrimSpace(config.TokenURI) != "" {
		tokenURI = strings.TrimSpace(config.TokenURI)
	}
	if tokenURI == "" {
		tokenURI = defaultGCSTokenURI
	}
	parsedAPI, err := url.Parse(apiBase)
	if err != nil || parsedAPI.Host == "" || parsedAPI.Scheme == "" {
		return nil, fmt.Errorf("invalid GCS API base URL")
	}
	parsedToken, err := url.Parse(tokenURI)
	if err != nil || parsedToken.Host == "" || parsedToken.Scheme == "" {
		return nil, fmt.Errorf("invalid GCS token URI")
	}
	client := config.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	return &GCSStore{bucket: bucket, prefix: prefix, sa: sa, apiBase: apiBase, tokenURI: tokenURI, client: client, now: now}, nil
}

func (s *GCSStore) ListUserMonths(ctx context.Context, userID string) ([]string, error) {
	if err := validateIdentity(userID, ""); err != nil {
		return nil, err
	}
	prefix := path.Join(s.prefix, "users", userID, "summary-")
	months := make(map[string]bool)
	pageToken := ""
	for {
		values := url.Values{
			"prefix": {prefix},
			"fields": {"items(name),nextPageToken"},
		}
		if pageToken != "" {
			values.Set("pageToken", pageToken)
		}
		raw, err := s.get(ctx, "/storage/v1/b/"+url.PathEscape(s.bucket)+"/o?"+values.Encode())
		if err != nil {
			return nil, err
		}
		var page struct {
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode GCS object list: %w", err)
		}
		for _, item := range page.Items {
			base := path.Base(item.Name)
			if !strings.HasPrefix(base, "summary-") || !strings.HasSuffix(base, ".json") {
				continue
			}
			month := strings.TrimSuffix(strings.TrimPrefix(base, "summary-"), ".json")
			if validMonth(month) {
				months[month] = true
			}
		}
		if page.NextPageToken == "" {
			break
		}
		if page.NextPageToken == pageToken {
			return nil, fmt.Errorf("GCS object list repeated a page token")
		}
		pageToken = page.NextPageToken
	}
	out := make([]string, 0, len(months))
	for month := range months {
		out = append(out, month)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

func (s *GCSStore) ReadUserMonthSummary(ctx context.Context, userID, month string) (*MonthSummary, error) {
	if err := validateIdentity(userID, month); err != nil {
		return nil, err
	}
	raw, err := s.readObject(ctx, userID, "summary-"+month+".json")
	if err != nil {
		return nil, err
	}
	var summary MonthSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return nil, fmt.Errorf("decode GCS usage archive summary: %w", err)
	}
	if summary.Month != "" && summary.Month != month || summary.UserID != "" && summary.UserID != userID {
		return nil, fmt.Errorf("GCS usage archive summary identity mismatch")
	}
	if summary.ByKey == nil {
		summary.ByKey = map[string]KeySummary{}
	}
	return &summary, nil
}

func (s *GCSStore) ReadUserMonthRecords(ctx context.Context, userID, month string) ([]Record, error) {
	records := make([]Record, 0)
	if err := s.StreamUserMonthRecords(ctx, userID, month, func(rec Record) error {
		records = append(records, rec)
		return nil
	}); err != nil {
		return nil, err
	}
	return normalizeRecords(records), nil
}

// StreamUserMonthRecords streams and decodes a monthly GCS gzipped archive CSV
// directly from the HTTP response body without buffering the full object.
func (s *GCSStore) StreamUserMonthRecords(ctx context.Context, userID, month string, emit func(Record) error) error {
	if err := validateIdentity(userID, month); err != nil {
		return err
	}
	body, err := s.openObject(ctx, userID, month+".csv.gz")
	if err != nil {
		return err
	}
	defer body.Close()
	gz, err := gzip.NewReader(body)
	if err != nil {
		return fmt.Errorf("open GCS usage archive gzip: %w", err)
	}
	defer gz.Close()
	return streamArchiveCSV(ctx, gz, emit)
}

func (s *GCSStore) objectName(userID, name string) string {
	return path.Join(s.prefix, "users", userID, name)
}

func (s *GCSStore) readObject(ctx context.Context, userID, name string) ([]byte, error) {
	body, err := s.openObject(ctx, userID, name)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, gcsMaxObjectBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > gcsMaxObjectBytes {
		return nil, fmt.Errorf("GCS usage archive object is too large")
	}
	return raw, nil
}

func (s *GCSStore) openObject(ctx context.Context, userID, name string) (io.ReadCloser, error) {
	object := s.objectName(userID, name)
	response, err := s.do(ctx, http.MethodGet, "/storage/v1/b/"+url.PathEscape(s.bucket)+"/o/"+url.PathEscape(object)+"?alt=media")
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusNotFound {
		response.Body.Close()
		return nil, ErrNotFound
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("GCS usage archive object unavailable: HTTP %d", response.StatusCode)
	}
	return response.Body, nil
}

func (s *GCSStore) get(ctx context.Context, requestPath string) ([]byte, error) {
	response, err := s.do(ctx, http.MethodGet, requestPath)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GCS usage archive request failed: HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 16<<20))
}

func (s *GCSStore) do(ctx context.Context, method, requestPath string) (*http.Response, error) {
	token, err := s.token(ctx)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, s.apiBase+requestPath, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := s.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("GCS usage archive request failed: %w", err)
	}
	return response, nil
}

func (s *GCSStore) token(ctx context.Context) (string, error) {
	s.mu.Lock()
	if s.accessToken != "" && s.accessUntil.After(s.now().Add(gcsTokenSafetySlack)) {
		token := s.accessToken
		s.mu.Unlock()
		return token, nil
	}
	s.mu.Unlock()
	token, until, err := s.fetchToken(ctx)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.accessToken, s.accessUntil = token, until
	s.mu.Unlock()
	return token, nil
}

func (s *GCSStore) fetchToken(ctx context.Context) (string, time.Time, error) {
	privateKey, err := parsePrivateKey(s.sa.PrivateKey)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now().UTC()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": s.sa.ClientEmail, "scope": gcsReadOnlyScope, "aud": s.tokenURI,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign GCS service account assertion: %w", err)
	}
	assertion := unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
	values := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURI, strings.NewReader(values.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := s.client.Do(request)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("GCS token request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", time.Time{}, fmt.Errorf("GCS token request failed: HTTP %d", response.StatusCode)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil || payload.AccessToken == "" {
		return "", time.Time{}, fmt.Errorf("GCS token response is invalid")
	}
	if payload.ExpiresIn <= 0 {
		payload.ExpiresIn = 3600
	}
	return payload.AccessToken, now.Add(time.Duration(payload.ExpiresIn) * time.Second), nil
}

func parsePrivateKey(raw string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("GCS service account private key is invalid")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("GCS service account private key is not RSA")
		}
		return rsaKey, nil
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse GCS service account private key: %w", err)
	}
	return key, nil
}

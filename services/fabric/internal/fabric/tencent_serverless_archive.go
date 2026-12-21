package fabric

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"
)

type ArchiveFact struct {
	Key, SHA256 string
	SizeBytes   int64
}

func (a ArchiveFact) Valid() bool {
	digest, err := hex.DecodeString(a.SHA256)
	return a.Key != "" && err == nil && len(digest) == sha256.Size && a.SHA256 == strings.ToLower(a.SHA256) && a.SizeBytes > 0
}

var serverlessArchiveAction = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$")

func normalizeWorkspaceArchiveAction(action string) (string, error) {
	if !serverlessArchiveAction.MatchString(action) {
		return "", ErrLaunchStageBindingConflict
	}
	normalized := strings.ReplaceAll(action, ":", "-")
	if !serverlessSegment.MatchString(normalized) {
		return "", ErrLaunchStageBindingConflict
	}
	return normalized, nil
}

func WorkspaceArchiveKey(prefix, tenant, workspace, action, extension string) (string, error) {
	normalizedAction, err := normalizeWorkspaceArchiveAction(action)
	if err != nil || !serverlessSegment.MatchString(tenant) || !serverlessSegment.MatchString(workspace) {
		return "", ErrLaunchStageBindingConflict
	}
	key := "tenants/" + tenant + "/workspaces/" + workspace + "/archives/" + normalizedAction + extension
	if prefix = strings.Trim(prefix, "/"); prefix != "" {
		if !uniqueServerlessPath(prefix) {
			return "", ErrLaunchStageBindingConflict
		}
		key = prefix + "/" + key
	}
	return key, nil
}

func ValidateWorkspaceArchiveKey(prefix, tenant, workspace, key, extension string) error {
	base, found := strings.CutSuffix(key[strings.LastIndex(key, "/")+1:], extension)
	expected, err := WorkspaceArchiveKey(prefix, tenant, workspace, base, extension)
	if err != nil || !found || expected != key {
		return ErrLaunchStageBindingConflict
	}
	return nil
}

var ErrArchiveAbsent = errors.New("workspace_archive_absent")
var ErrArchiveIntegrity = errors.New("workspace_archive_integrity_mismatch")

// ArchiveHead retains the HTTP status of the COS response alongside its metadata.
type ArchiveHead struct {
	ArchiveFact
	Status int
	ETag   string
}

// ArchiveAttempt belongs to one RPC. Only Observations survive its transaction checkpoints.
type ArchiveAttempt struct {
	Observations ArchiveObservations
	verifiedETag string
}

type ArchiveObservations struct {
	ObjectKey               string `json:"objectKey"`
	ContentSHA256           string `json:"contentSha256"`
	SizeBytes               int64  `json:"sizeBytes"`
	DiskID                  string `json:"diskId"`
	PVCUID                  string `json:"pvcUid"`
	PVName                  string `json:"pvName"`
	HeadStatus              int    `json:"headStatus"`
	HeadAtMs                int64  `json:"headAtMs"`
	VerifiedAtMs            int64  `json:"verifiedAtMs"`
	ReleaseRequestedAtMs    int64  `json:"releaseRequestedAtMs,omitempty"`
	ReleaseAcknowledgedAtMs int64  `json:"releaseAcknowledgedAtMs,omitempty"`
	DiskAbsentAtMs          int64  `json:"diskAbsentAtMs,omitempty"`
}

// First verification commits before releasing the original claim.
var ErrArchiveCheckpoint = errors.New("serverless_archive_verification_checkpoint")

type ServerlessCOS interface {
	Head(context.Context, string) (ArchiveHead, error)
	Verify(context.Context, ArchiveFact) (string, error)
	SignGET(context.Context, string, time.Duration) (string, error)
	Delete(context.Context, string) error
}

type tencentServerlessCOS struct{ client *cos.Client }

func newServerlessCOSTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func NewTencentServerlessCOS(bucket, region string, env func(string) string) (*tencentServerlessCOS, error) {
	if !serverlessSegment.MatchString(bucket) || !serverlessSegment.MatchString(region) {
		return nil, ErrProviderPlanInvalid
	}
	id, secret := env("TENCENTCLOUD_SECRET_ID"), env("TENCENTCLOUD_SECRET_KEY")
	if id == "" || secret == "" {
		return nil, ErrServerlessUnavailable
	}
	endpoint, err := url.Parse("https://" + bucket + ".cos." + region + ".myqcloud.com")
	if err != nil {
		return nil, err
	}
	client := cos.NewClient(&cos.BaseURL{BucketURL: endpoint}, &http.Client{
		Transport: &cos.AuthorizationTransport{
			SecretID:     id,
			SecretKey:    secret,
			SessionToken: env("TENCENTCLOUD_TOKEN"),
			Transport:    newServerlessCOSTransport(),
		},
	})
	return &tencentServerlessCOS{client: client}, nil
}

func (c *tencentServerlessCOS) Head(ctx context.Context, key string) (ArchiveHead, error) {
	reply, err := c.client.Object.Head(ctx, key, nil)
	if cos.IsNotFoundError(err) {
		return ArchiveHead{}, ErrArchiveAbsent
	}
	if err != nil {
		return ArchiveHead{}, ErrServerlessUnavailable
	}
	size, readErr := strconv.ParseInt(reply.Header.Get("Content-Length"), 10, 64)
	fact := ArchiveFact{Key: key, SHA256: reply.Header.Get("x-cos-meta-sha256"), SizeBytes: size}
	if reply.StatusCode != http.StatusOK || readErr != nil || !fact.Valid() || reply.Header.Get("x-cos-meta-size-bytes") != strconv.FormatInt(size, 10) {
		return ArchiveHead{}, ErrArchiveIntegrity
	}
	return ArchiveHead{ArchiveFact: fact, Status: reply.StatusCode, ETag: reply.Header.Get("ETag")}, nil
}

func (c *tencentServerlessCOS) Verify(ctx context.Context, fact ArchiveFact) (string, error) {
	return c.download(ctx, fact, io.Discard)
}

func (c *tencentServerlessCOS) download(ctx context.Context, fact ArchiveFact, destination io.Writer) (string, error) {
	reply, err := c.client.Object.Get(ctx, fact.Key, nil)
	if err != nil {
		return "", ErrServerlessUnavailable
	}
	defer reply.Body.Close()
	if err = copyVerifiedArchive(destination, reply.Body, fact); err != nil {
		return "", err
	}
	return reply.Header.Get("ETag"), nil
}

func copyVerifiedArchive(destination io.Writer, source io.Reader, fact ArchiveFact) error {
	hash := sha256.New()
	if !fact.Valid() || fact.SizeBytes == int64(^uint64(0)>>1) {
		return ErrArchiveIntegrity
	}
	size, err := io.Copy(io.MultiWriter(destination, hash), io.LimitReader(source, fact.SizeBytes+1))
	if err != nil {
		return err
	}
	if size != fact.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != fact.SHA256 {
		return ErrArchiveIntegrity
	}
	return nil
}

func (c *tencentServerlessCOS) SignGET(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > 15*time.Minute {
		return "", ErrProviderPlanInvalid
	}
	link, err := c.client.Object.GetPresignedURL2(ctx, http.MethodGet, key, ttl, nil)
	if err != nil {
		return "", ErrServerlessUnavailable
	}
	return link.String(), nil
}

func (c *tencentServerlessCOS) Delete(ctx context.Context, key string) error {
	_, err := c.Head(ctx, key)
	if errors.Is(err, ErrArchiveAbsent) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = c.client.Object.Delete(ctx, key); err != nil {
		return ErrServerlessUnavailable
	}
	if _, err = c.Head(ctx, key); !errors.Is(err, ErrArchiveAbsent) {
		return fmt.Errorf("%w: COS deletion", ErrServerlessPending)
	}
	return nil
}

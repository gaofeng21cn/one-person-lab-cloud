package build

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/services/internal/stackprofile"
)

// Runner invokes one instance-approved, isolated BuildKit builder. It receives
// immutable inputs, never a database handle or Cloud credentials. The builder's
// credential file may access only the approved registries and output namespace.
type Runner struct {
	Builder               string
	StartEphemeralBuilder func(context.Context, string) (string, func(context.Context) error, error) `json:"-"`
	RegistryPrefix        string
	// StorageURL is the object namespace base, not the site origin. It already
	// carries the /objects prefix the Capability data plane serves, so a read
	// appends only the digest.
	StorageURL                        string
	StorageToken                      string
	RegistryToken                     string
	DockerConfig                      string
	WorkDir                           string
	MaxPackageBytes, MaxExpandedBytes int64
	MaxFiles                          int
	Timeout                           time.Duration
	PathEnv                           string
	HTTP                              *http.Client
	AllowHTTP                         bool
	// InsecureHTTPHosts lists registry hosts that are reachable only over plain
	// HTTP, for example a disposable loopback registry in an isolated test. It is
	// per-host so one run can read such a fixture over HTTP while still writing
	// its immutable output to a real HTTPS registry. The declaration is
	// authoritative for that host, including for a redirect target on it. When
	// the list is empty the legacy AllowHTTP switch decides every host, so
	// production behaviour is unchanged.
	InsecureHTTPHosts []string
}

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var repositoryPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.:-]*(/[a-z0-9][a-z0-9._-]*)+$`)
var registryHostPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::[0-9]{1,5})?$`)
var repositoryComponentPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,126}[a-z0-9])?$`)
var pathPattern = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
var platformVariantPattern = regexp.MustCompile(`^v[0-9]+$`)
var relativeSourceRootPattern = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
var buildTagPattern = regexp.MustCompile(`^build_[a-f0-9]{32}$`)

func digest(b []byte) string { s := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(s[:]) }
func (r *Runner) Validate() error {
	if (r.Builder == "" && r.StartEphemeralBuilder == nil) || !repositoryPattern.MatchString(r.RegistryPrefix) || r.StorageURL == "" || r.WorkDir == "" || r.DockerConfig == "" || r.MaxPackageBytes <= 0 || r.MaxExpandedBytes <= 0 || r.MaxFiles <= 0 || r.Timeout <= 0 {
		return errors.New("isolated builder, registry, storage, credential directory and explicit worker limits are required")
	}
	u, err := url.Parse(r.StorageURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(r.StorageURL, "#") || (u.Scheme != "https" && !(r.AllowHTTP && u.Scheme == "http")) {
		return errors.New("invalid approved storage endpoint")
	}
	if strings.TrimRight(u.EscapedPath(), "/") != "/objects" {
		return errors.New("approved storage endpoint must use the /objects namespace base")
	}

	// A declared plain-HTTP host has to be an exact host name: a value the
	// runner cannot match would silently leave that host unreachable.
	for _, host := range r.InsecureHTTPHosts {
		if !registryHostPattern.MatchString(host) {
			return errors.New("an insecure registry host must be an exact host name")
		}
	}
	return nil
}

// DestinationRepository validates a confirmed User-owned output destination
// against this installation's registry host and namespace. RegistryPrefix starts
// with host/namespace; the namespace is not a repository suffix to strip.
func (r *Runner) DestinationRepository(binding *api.UserExternalBindingReadback) (string, error) {
	if binding.GetActorId() == "" || binding.GetSub2ApiUserId() == "" || binding.GetStatus() != api.UserExternalBindingReadbackStatusEnum_USER_EXTERNAL_BINDING_READBACK_STATUS_ENUM_ACTIVE || binding.GetVerification() != api.UserExternalBindingReadbackVerificationEnum_USER_EXTERNAL_BINDING_READBACK_VERIFICATION_ENUM_CONFIRMED || binding.GetVerificationEvidenceRef() == "" {
		return "", errors.New("active, verified user external binding is required")
	}
	for _, timestamp := range []*timestamppb.Timestamp{binding.GetVerifiedAt(), binding.GetDestinationVerifiedAt(), binding.GetCreatedAt(), binding.GetUpdatedAt()} {
		if timestamp == nil || timestamp.CheckValid() != nil || timestamp.AsTime().IsZero() {
			return "", errors.New("user external binding timestamps are incomplete or invalid")
		}
	}
	parts := strings.Split(r.RegistryPrefix, "/")
	if len(parts) != 2 || !registryHostPattern.MatchString(parts[0]) || strings.Contains(parts[0], "..") {
		return "", errors.New("approved registry host and namespace are required")
	}
	for _, part := range parts[1:] {
		if !repositoryComponentPattern.MatchString(part) || strings.Contains(part, "..") {
			return "", errors.New("approved registry prefix is unsafe")
		}
	}
	if !registryHostPattern.MatchString(binding.GetRegistryHost()) || !repositoryComponentPattern.MatchString(binding.GetRegistryNamespace()) || !repositoryComponentPattern.MatchString(binding.GetRepository()) || strings.Contains(binding.GetRegistryHost(), "..") || strings.Contains(binding.GetRegistryNamespace(), "..") || strings.Contains(binding.GetRepository(), "..") {
		return "", errors.New("user OCI destination has unsafe components")
	}
	if binding.GetRegistryHost() != parts[0] || binding.GetRegistryNamespace() != parts[1] {
		return "", errors.New("user OCI destination is outside the approved installation")
	}
	return binding.GetRegistryHost() + "/" + binding.GetRegistryNamespace() + "/" + binding.GetRepository(), nil
}
func platform(p *api.ImagePlatform) (string, error) {
	if p.GetOs() != api.ImagePlatformOsEnum_IMAGE_PLATFORM_OS_ENUM_LINUX {
		return "", errors.New("Linux platform required")
	}
	arch := ""
	switch p.GetArchitecture() {
	case api.ImagePlatformArchitectureEnum_IMAGE_PLATFORM_ARCHITECTURE_ENUM_AMD64:
		arch = "amd64"
	case api.ImagePlatformArchitectureEnum_IMAGE_PLATFORM_ARCHITECTURE_ENUM_ARM64:
		arch = "arm64"
	default:
		return "", errors.New("unsupported output architecture")
	}
	if p.GetVariant() != "" && !platformVariantPattern.MatchString(p.GetVariant()) {
		return "", errors.New("invalid platform variant")
	}
	if p.GetVariant() != "" {
		arch += "/" + p.GetVariant()
	}
	return "linux/" + arch, nil
}
func artifact(a *api.ArtifactReference) error {
	if !repositoryPattern.MatchString(a.GetRepository()) || !digestPattern.MatchString(a.GetDigest()) {
		return errors.New("artifact repository and immutable digest are required")
	}
	_, err := platform(a.Platform)
	return err
}
func safePath(p string) bool {
	return pathPattern.MatchString(p) && path.Clean(p) == p && !strings.Contains(p, "/../") && p != "/"
}
func (r *Runner) ValidateInput(in *api.BuildInputSnapshot) error {
	if in == nil || in.PackageId == "" || in.PackageVersionId == "" || in.RuntimeVersionId == "" || in.WebuiVersionId == "" || !digestPattern.MatchString(in.SnapshotDigest) {
		return errors.New("complete immutable Build input is required")
	}
	o := in.GetPackageObject()
	if o.GetStorageObjectId() == "" || o.GetVersionId() == "" || !digestPattern.MatchString(o.GetSha256()) || o.GetSizeBytes() <= 0 || o.GetSizeBytes() > r.MaxPackageBytes {
		return errors.New("invalid immutable source object")
	}
	for _, a := range []*api.ArtifactReference{in.RuntimeArtifact, in.WebuiArtifact, in.GetRuntimeContract().GetBuildRecipe().GetFrontend()} {
		if err := artifact(a); err != nil {
			return err
		}
	}
	if !proto.Equal(in.RuntimeArtifact, in.GetRuntimeContract().GetImage()) || !proto.Equal(in.WebuiArtifact, in.GetWebuiContract().GetImage()) {
		return errors.New("publisher image identity mismatch")
	}
	recipe := in.GetRuntimeContract().GetBuildRecipe()
	if recipe.GetVersion() != api.BuildRecipeContractVersionEnum_BUILD_RECIPE_CONTRACT_VERSION_ENUM_OPL_BUILD_RECIPE_V1 || recipe.GetNetworkPolicy() != api.BuildRecipeContractNetworkPolicyEnum_BUILD_RECIPE_CONTRACT_NETWORK_POLICY_ENUM_NONE || recipe.GetRuntimeContextName() != api.BuildRecipeContractRuntimeContextNameEnum_BUILD_RECIPE_CONTRACT_RUNTIME_CONTEXT_NAME_ENUM_RUNTIME {
		return errors.New("unsupported Build recipe")
	}
	if recipe.GetPackageInput().GetContextName() != api.PackageBuildInputContextNameEnum_PACKAGE_BUILD_INPUT_CONTEXT_NAME_ENUM_AGENT_PACKAGE || recipe.GetWebuiInput().GetContextName() != api.WebuiBuildInputContextNameEnum_WEBUI_BUILD_INPUT_CONTEXT_NAME_ENUM_WEBUI {
		return errors.New("invalid recipe contexts")
	}
	if !proto.Equal(recipe.OutputPlatform, in.RuntimeArtifact.Platform) || !proto.Equal(recipe.OutputPlatform, in.WebuiArtifact.Platform) {
		return errors.New("input platform mismatch")
	}
	if !repositoryPattern.MatchString(recipe.GetRecipe().GetRepository()) || !digestPattern.MatchString(recipe.GetRecipe().GetDigest()) || recipe.GetRecipe().GetMediaType() != api.RecipeArtifactMediaTypeEnum_RECIPE_ARTIFACT_MEDIA_TYPE_ENUM_APPLICATION_VND_OPL_BUILD_RECIPE_V1_TAR {
		return errors.New("immutable recipe artifact required")
	}
	if recipe.GetRecipe().GetDockerfilePath() != "Dockerfile" {
		return errors.New("recipe Dockerfile must be the artifact root Dockerfile")
	}
	p, w := recipe.PackageInput, recipe.WebuiInput
	if p.SourceRoot == "." || p.SourceRoot == ".." || strings.HasPrefix(p.SourceRoot, "/") || strings.HasPrefix(p.SourceRoot, "../") || path.Clean(p.SourceRoot) != p.SourceRoot || !relativeSourceRootPattern.MatchString(p.SourceRoot) {
		return errors.New("unsafe relative Package source root")
	}
	for _, v := range []string{p.TargetPath, w.SourcePath, w.TargetPath} {
		if !safePath(v) {
			return errors.New("unsafe recipe input path")
		}
	}
	if p.Uid < 0 || p.Gid < 0 || w.Uid < 0 || w.Gid < 0 || recipe.OutputImageCommand == nil || len(recipe.OutputImageCommand.Entrypoint) == 0 {
		return errors.New("recipe ownership and output entrypoint are required")
	}
	if in.RuntimeContract.ApplicationRevisionTemplate == nil || in.RuntimeContractReference == nil || in.WebuiContractReference == nil {
		return errors.New("publisher descriptor and references are required")
	}
	if err := validateCombination(in.RuntimeContract, in.WebuiContract); err != nil {
		return err
	}
	if in.ServiceStackProfileJson != nil || in.ServiceStackProfileDigest != nil {
		if _, _, _, err := stackprofile.ParseAndVerifyDigest([]byte(in.GetServiceStackProfileJson()), in.GetServiceStackProfileDigest()); err != nil {
			return err
		}
	}
	// The frozen snapshot digest is the identity every later owner readback and
	// claim binding compares against. Re-derive it from the same canonical
	// encoding the Capability owner freezes, so an assembled or edited snapshot
	// cannot carry a digest that does not describe its own bytes.
	if digest(BuildInputDigestBytes(in)) != in.SnapshotDigest {
		return errors.New("Build input snapshot digest does not describe its bytes")
	}
	return nil
}

// BuildInputDigestBytes is the canonical encoding of the three-input snapshot
// facts with the digest field itself cleared. Both the Capability owner and this
// owner recompute the frozen identity from these bytes, so the value can never
// depend on protojson's intentional cross-build whitespace instability. The
// three reference-claim IDs are this owner's coordination bookkeeping, acquired
// after the freeze; they are bound to this digest but never hashed into it.
func BuildInputDigestBytes(in *api.BuildInputSnapshot) []byte {
	probe := proto.Clone(in).(*api.BuildInputSnapshot)
	probe.SnapshotDigest = ""
	probe.PackageClaimId = ""
	probe.RuntimeClaimId = ""
	probe.WebuiClaimId = ""
	encoded, err := publicjson.Marshal(probe)
	if err != nil {
		return nil
	}
	return encoded
}

// validateCombination refuses a three-input combination whose individually
// approved parts are mutually incompatible: the Runtime Release must declare the
// Build recipe's selected Package format, and the WebUI must declare the Runtime
// Release's ABI. Build re-checks this from the frozen snapshot because Build is
// the last owner before an exporter starts.
func validateCombination(runtime *api.RuntimePublisherContract, webui *api.WebuiPublisherContract) error {
	recipe := runtime.GetBuildRecipe()
	if recipe == nil || runtime.GetImage() == nil || webui.GetImage() == nil {
		return errors.New("Runtime publisher contract is incomplete")
	}
	formats := runtime.GetPackageFormatVersions()
	format := recipe.GetPackageInput().GetFormatVersion()
	if len(formats) == 0 || format == "" {
		return errors.New("Runtime Release declares no approved Package format")
	}
	matched := false
	for _, candidate := range formats {
		matched = matched || candidate == format
	}
	if !matched {
		return errors.New("Runtime Build recipe selects an unapproved Package format")
	}
	abi := runtime.GetRuntimeAbiVersion()
	if abi == "" || len(webui.GetRuntimeAbiVersions()) == 0 {
		return errors.New("Runtime Release or WebUI declares no Runtime ABI")
	}
	supported := false
	for _, candidate := range webui.GetRuntimeAbiVersions() {
		supported = supported || candidate == abi
	}
	if !supported {
		return errors.New("selected WebUI does not support the Runtime Release ABI")
	}
	return nil
}

// FixedDockerfile is the only accepted recipe in v1. The approved recipe tar
// must contain these exact bytes; Package Dockerfiles and scripts are never read.
func FixedDockerfile(in *api.BuildInputSnapshot) []byte {
	r := in.RuntimeContract.BuildRecipe
	p, w := r.PackageInput, r.WebuiInput
	entry, _ := json.Marshal(r.OutputImageCommand.Entrypoint)
	cmd, _ := json.Marshal(r.OutputImageCommand.Cmd)
	return []byte(fmt.Sprintf("# syntax=%s@%s\nFROM runtime\nCOPY --from=agent_package --chown=%d:%d %s %s\nCOPY --from=webui --chown=%d:%d %s %s\nENTRYPOINT %s\nCMD %s\n", r.Frontend.Repository, r.Frontend.Digest, p.Uid, p.Gid, p.SourceRoot, p.TargetPath, w.Uid, w.Gid, w.SourcePath, w.TargetPath, entry, cmd))
}
func (r *Runner) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return &http.Client{Timeout: time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// A real registry serves blob bytes from a separate storage service
		// through a redirect; Tencent TCR answers a blob GET with 307 to a
		// presigned object-store URL. The worker must follow that redirect or it
		// can never confirm a pushed blob, so an unapproved redirect would leave
		// every real registry build stuck in needs_attention.
		//
		// The redirect is still bounded: only an approved scheme is followed, a
		// short chain is allowed, and Go itself drops the Authorization header
		// when a redirect leaves the original host, so a presigned storage URL is
		// never handed the registry or storage credential.
		if len(via) >= 5 {
			return errors.New("too many registry redirects")
		}
		if req.URL.Scheme != "https" && !(r.AllowHTTP && req.URL.Scheme == "http") && !r.insecureHost(req.URL.Host) {
			return errors.New("registry redirect target is not an approved scheme")
		}
		return nil
	}}
}
func (r *Runner) request(ctx context.Context, endpoint, token, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	return r.client().Do(req)
}

// scheme decides the transport for one registry host. An explicit per-host list
// is authoritative; without one the legacy AllowHTTP switch applies to every
// host.
func (r *Runner) scheme(host string) string {
	if r.insecureHost(host) {
		return "http"
	}
	if len(r.InsecureHTTPHosts) == 0 && r.AllowHTTP {
		return "http"
	}
	return "https"
}

// insecureHost reports whether one registry host is declared reachable only
// over plain HTTP. The declaration is authoritative for that host, so a
// redirect target on it is followed over plain HTTP as well.
func (r *Runner) insecureHost(host string) bool {
	for _, candidate := range r.InsecureHTTPHosts {
		if candidate == host {
			return true
		}
	}
	return false
}

// ParseInsecureHTTPHosts reads the declared plain-HTTP registry hosts. The
// value is a comma-separated list of exact host names. An absent or empty
// value declares none, which leaves the legacy AllowHTTP switch in charge of
// every host.
func ParseInsecureHTTPHosts(raw string) []string {
	var hosts []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		host := strings.TrimSpace(part)
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		hosts = append(hosts, host)
	}
	return hosts
}

func (r *Runner) registryURL(repository, kind, reference string) string {
	parts := strings.SplitN(repository, "/", 2)
	return r.scheme(parts[0]) + "://" + parts[0] + "/v2/" + parts[1] + "/" + kind + "/" + reference
}

var ErrAbsent = errors.New("registry manifest is absent")

type Manifest struct {
	Digest string
	Size   int64
	Bytes  []byte
}

func (r *Runner) ReadManifest(ctx context.Context, repository, reference string, p *api.ImagePlatform) (Manifest, error) {
	if !repositoryPattern.MatchString(repository) || (!digestPattern.MatchString(reference) && !buildTagPattern.MatchString(reference)) {
		return Manifest{}, errors.New("unsafe manifest identity")
	}
	resp, err := r.request(ctx, r.registryURL(repository, "manifests", reference), r.RegistryToken, "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json")
	if err != nil {
		return Manifest{}, errors.New("registry manifest read unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return Manifest{}, ErrAbsent
	}
	if resp.StatusCode != 200 {
		return Manifest{}, fmt.Errorf("registry manifest read status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Manifest{}, errors.New("registry manifest body unavailable")
	}
	d := digest(b)
	if strings.HasPrefix(reference, "sha256:") && reference != d {
		return Manifest{}, errors.New("registry manifest digest mismatch")
	}
	if h := resp.Header.Get("Docker-Content-Digest"); h != "" && h != d {
		return Manifest{}, errors.New("registry digest header mismatch")
	}
	var m struct {
		SchemaVersion int    `json:"schemaVersion"`
		MediaType     string `json:"mediaType"`
		Config        struct {
			Digest string `json:"digest"`
		} `json:"config"`
		Layers []struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"layers"`
	}
	if json.Unmarshal(b, &m) != nil || m.SchemaVersion != 2 || !digestPattern.MatchString(m.Config.Digest) || len(m.Layers) == 0 {
		return Manifest{}, errors.New("single-platform image manifest required")
	}
	config, err := r.readBlob(ctx, repository, m.Config.Digest, 8<<20)
	if err != nil {
		return Manifest{}, err
	}
	var c struct{ OS, Architecture, Variant string }
	if json.Unmarshal(config, &c) != nil {
		return Manifest{}, errors.New("invalid image config")
	}
	want, err := platform(p)
	if err != nil {
		return Manifest{}, err
	}
	actual := c.OS + "/" + c.Architecture
	if c.Variant != "" {
		actual += "/" + c.Variant
	}
	if actual != want {
		return Manifest{}, errors.New("output image platform mismatch")
	}
	size := int64(len(b)) + int64(len(config))
	for _, l := range m.Layers {
		if !digestPattern.MatchString(l.Digest) || l.Size < 0 {
			return Manifest{}, errors.New("invalid image layer")
		}
		size += l.Size
	}
	return Manifest{Digest: d, Size: size, Bytes: b}, nil
}
func (r *Runner) readBlob(ctx context.Context, repository, d string, max int64) ([]byte, error) {
	resp, err := r.request(ctx, r.registryURL(repository, "blobs", d), r.RegistryToken, "")
	if err != nil {
		return nil, errors.New("registry blob unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("registry blob read status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || int64(len(b)) > max || digest(b) != d {
		return nil, errors.New("registry blob digest or size mismatch")
	}
	return b, nil
}
func (r *Runner) packageBytes(ctx context.Context, o *api.SourceObjectReference) ([]byte, error) {
	// Capability's object authority keys immutable objects by the SHA-256 hex
	// digest. Both typed IDs must carry that same digest; there is no mutable
	// version URL or caller-controlled path segment.
	if o.GetStorageObjectId() != o.GetVersionId() || !digestPattern.MatchString(o.GetStorageObjectId()) {
		return nil, errors.New("source object identity is not immutable")
	}
	endpoint := strings.TrimRight(r.StorageURL, "/") + "/" + url.PathEscape(strings.TrimPrefix(o.GetStorageObjectId(), "sha256:"))
	resp, err := r.request(ctx, endpoint, r.StorageToken, "")
	if err != nil {
		return nil, errors.New("source object read unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("source object read status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, r.MaxPackageBytes+1))
	if err != nil || int64(len(b)) != o.SizeBytes || digest(b) != o.Sha256 {
		return nil, errors.New("source object digest or size mismatch")
	}
	return b, nil
}

// extractPackage consumes the ZIP bytes admitted by Capability. The approved
// build recipe remains a separate tar artifact; formats are never auto-detected.
func extractPackage(data []byte, directory string, maxBytes int64, maxFiles int) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return errors.New("package must be a valid ZIP archive")
	}
	if len(zr.File) > maxFiles {
		return errors.New("package entry limit exceeded")
	}
	seen := map[string]bool{}
	var total int64
	for _, entry := range zr.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if name == "" || name == "." || path.IsAbs(name) || strings.ContainsAny(name, "\\:") || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") || seen[name] {
			return errors.New("unsafe or duplicate package path")
		}
		seen[name] = true
		if entry.UncompressedSize64 > uint64(maxBytes-total) {
			return errors.New("package expansion limit exceeded")
		}
		total += int64(entry.UncompressedSize64)
		target := filepath.Join(directory, filepath.FromSlash(name))
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return errors.New("package links and special files are forbidden")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		reader, err := entry.Open()
		if err != nil {
			return err
		}
		// Preserve only the publisher's executable bit, never special permissions.
		mode := os.FileMode(0644)
		if entry.Mode()&0111 != 0 {
			mode = 0755
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			reader.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(reader, int64(entry.UncompressedSize64)+1))
		readErr, closeErr := reader.Close(), out.Close()
		if copyErr != nil || readErr != nil || closeErr != nil || uint64(n) != entry.UncompressedSize64 {
			return errors.New("package entry integrity failed")
		}
	}
	return nil
}

// extract admits only regular files and directories. No links, devices, duplicate
// path overwrite, absolute paths, or expansion outside the explicit resource cap.
func extract(data []byte, directory string, maxBytes int64, maxFiles int) error {
	var source io.Reader = strings.NewReader(string(data))
	if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, err := gzip.NewReader(source)
		if err != nil {
			return err
		}
		defer gz.Close()
		source = gz
	}
	tr := tar.NewReader(source)
	seen := map[string]bool{}
	var total int64
	count := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errors.New("invalid package tar")
		}
		name := strings.TrimSuffix(h.Name, "/")
		if name == "" || name == "." {
			continue
		}
		if path.IsAbs(name) || strings.Contains(name, "\\") || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") || seen[name] {
			return errors.New("unsafe or duplicate archive path")
		}
		seen[name] = true
		count++
		total += h.Size
		if count > maxFiles || h.Size < 0 || total > maxBytes {
			return errors.New("archive expansion limit exceeded")
		}
		target := filepath.Join(directory, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err = os.MkdirAll(target, 0700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, err = io.CopyN(f, tr, h.Size)
			closeErr := f.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return errors.New("archive links and special files are forbidden")
		}
	}
}

type ExecuteResult struct {
	Manifest Manifest
	Started  bool
	Err      error
}

func (r *Runner) Execute(ctx context.Context, jobID, repository string, in *api.BuildInputSnapshot, log func(string)) ExecuteResult {
	if err := r.ValidateInput(in); err != nil {
		return ExecuteResult{Err: err}
	}
	dir, err := os.MkdirTemp(r.WorkDir, "build-")
	if err != nil {
		return ExecuteResult{Err: errors.New("worker disk unavailable")}
	}
	defer os.RemoveAll(dir)
	b, err := r.packageBytes(ctx, in.PackageObject)
	if err != nil {
		return ExecuteResult{Err: err}
	}
	packageDir := filepath.Join(dir, "package")
	if err = os.Mkdir(packageDir, 0700); err != nil {
		return ExecuteResult{Err: err}
	}
	if err = extractPackage(b, packageDir, r.MaxExpandedBytes, r.MaxFiles); err != nil {
		return ExecuteResult{Err: err}
	}
	log("verified immutable package bytes and bounded archive")
	recipe := in.RuntimeContract.BuildRecipe.Recipe
	rb, err := r.readBlob(ctx, recipe.Repository, recipe.Digest, 4<<20)
	if err != nil {
		return ExecuteResult{Err: err}
	}
	recipeDir := filepath.Join(dir, "recipe")
	if err = os.Mkdir(recipeDir, 0700); err != nil {
		return ExecuteResult{Err: err}
	}
	if err = extract(rb, recipeDir, 4<<20, 10); err != nil {
		return ExecuteResult{Err: err}
	}
	var profile *ServiceStackProfile
	var stackProfileDir string
	expectedDockerfile := FixedDockerfile(in)
	if in.ServiceStackProfileJson != nil || in.ServiceStackProfileDigest != nil {
		parsedProfile, canonicalJSON, _, parseErr := stackprofile.ParseAndVerifyDigest([]byte(in.GetServiceStackProfileJson()), in.GetServiceStackProfileDigest())
		if parseErr != nil {
			return ExecuteResult{Err: parseErr}
		}
		profile = parsedProfile
		stackProfileDir = filepath.Join(dir, "stack_profile")
		if err = os.Mkdir(stackProfileDir, 0700); err != nil {
			return ExecuteResult{Err: err}
		}
		if err = os.WriteFile(filepath.Join(stackProfileDir, "stack-profile.json"), canonicalJSON, 0600); err != nil {
			return ExecuteResult{Err: err}
		}
		expectedDockerfile, err = FixedDockerfileWithProfile(in, profile, "stack-profile.json")
		if err != nil {
			return ExecuteResult{Err: err}
		}
	}
	df, err := os.ReadFile(filepath.Join(recipeDir, "Dockerfile"))
	if err != nil || string(df) != string(expectedDockerfile) {
		return ExecuteResult{Err: errors.New("approved recipe is not the fixed Package/WebUI composition recipe")}
	}
	bounded, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	pathEnv := r.PathEnv
	if pathEnv == "" {
		pathEnv = os.Getenv("PATH")
	}
	dockerConfig, builder := r.DockerConfig, r.Builder
	if r.StartEphemeralBuilder != nil {
		dockerConfig = filepath.Join(dir, "docker-config")
		if err := copyBuildDockerConfig(r.DockerConfig, dockerConfig); err != nil {
			return ExecuteResult{Err: errors.New("could not isolate the BuildKit credential directory")}
		}
		if err := bounded.Err(); err != nil {
			return ExecuteResult{Err: err}
		}
		endpoint, cleanup, err := r.StartEphemeralBuilder(bounded, jobID)
		if err != nil {
			slog.Error("ephemeral BuildKit provisioning failed", "error", err)
			return ExecuteResult{Err: errors.New("ephemeral BuildKit provisioning failed")}
		}
		// Both cleanup paths run even when the Build worker has been canceled.
		defer func() {
			if err := cleanup(ctx); err != nil {
				slog.Error("ephemeral BuildKit cleanup failed", "error", err)
			}
		}()
		builder = filepath.Base(dir)
		env := buildDockerEnv(pathEnv, dir, dockerConfig)
		defer func() {
			rmCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer done()
			rm := exec.CommandContext(rmCtx, "docker", "buildx", "rm", builder)
			rm.Env = env
			// The isolated, temporary config is removed even if buildx rm fails.
			_ = rm.Run()
		}()
		create := exec.CommandContext(bounded, "docker", "buildx", "create", "--name", builder, "--driver", "remote", endpoint)
		create.Env = env
		if err := create.Run(); err != nil {
			return ExecuteResult{Err: errors.New("ephemeral BuildKit builder could not be registered")}
		}
	}
	p, _ := platform(in.RuntimeArtifact.Platform)
	args := []string{"buildx", "build", "--builder", builder, "--network=none", "--provenance=false", "--sbom=false", "--progress=rawjson", "--platform", p, "--build-context", "runtime=docker-image://" + in.RuntimeArtifact.Repository + "@" + in.RuntimeArtifact.Digest, "--build-context", "webui=docker-image://" + in.WebuiArtifact.Repository + "@" + in.WebuiArtifact.Digest, "--build-context", "agent_package=" + packageDir}
	if stackProfileDir != "" {
		args = append(args, "--build-context", "stack_profile="+stackProfileDir)
	}
	args = append(args, "--tag", repository+":"+jobID, "--push", recipeDir)
	cmd := exec.CommandContext(bounded, "docker", args...)
	cmd.Env = buildDockerEnv(pathEnv, dir, dockerConfig)
	writer := &progressWriter{log: log}
	cmd.Stdout = writer
	cmd.Stderr = writer
	if err = cmd.Start(); err != nil {
		return ExecuteResult{Err: errors.New("BuildKit command could not start")}
	}
	log("isolated BuildKit exporter started")
	runErr := cmd.Wait()
	readCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	manifest, readErr := r.ReadManifest(readCtx, repository, jobID, in.RuntimeArtifact.Platform)
	if readErr == nil {
		manifest, readErr = r.ReadManifest(readCtx, repository, manifest.Digest, in.RuntimeArtifact.Platform)
	}
	if readErr == nil {
		return ExecuteResult{Started: true, Manifest: manifest}
	}
	if bounded.Err() != nil {
		return ExecuteResult{Started: true, Err: errors.New("BuildKit result unknown; recover the original registry identity")}
	}
	if runErr != nil && errors.Is(readErr, ErrAbsent) {
		return ExecuteResult{Started: true, Err: ErrBuildRejected}
	}
	return ExecuteResult{Started: true, Err: errors.New("registry exporter result unknown")}
}

func buildDockerEnv(pathEnv, dir, dockerConfig string) []string {
	return []string{"PATH=" + pathEnv, "HOME=" + dir, "DOCKER_CONFIG=" + dockerConfig, "BUILDX_NO_DEFAULT_ATTESTATIONS=1"}
}

func copyBuildDockerConfig(source, destination string) error {
	// Installations may mount the config as a Kubernetes Secret, where
	// config.json is a symlink. Resolve it by reading the file.
	if err := os.Mkdir(destination, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		// Buildx stores instance state here. Secret-volume bookkeeping is
		// also local to the source mount.
		if entry.Name() == "buildx" || strings.HasPrefix(entry.Name(), "..") {
			continue
		}
		name := entry.Name()
		if err := copyBuildDockerConfigEntry(filepath.Join(source, name), filepath.Join(destination, name)); err != nil {
			return err
		}
	}
	return nil
}

func copyBuildDockerConfigEntry(source, destination string) error {
	return filepath.WalkDir(source, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, file)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.Mkdir(target, 0700)
		}
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("invalid Docker configuration file")
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	})
}

var ErrBuildRejected = errors.New("BuildKit rejected the build and registry confirms no output")

// Raw BuildKit messages can include URLs, command arguments and secrets. Persist
// only typed vertex/status facts; never forward raw output, error text or logs.
type progressWriter struct {
	pending []byte
	log     func(string)
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		idx := strings.IndexByte(string(w.pending), '\n')
		if idx < 0 {
			break
		}
		line := w.pending[:idx]
		w.pending = w.pending[idx+1:]
		var v struct {
			ID             string     `json:"id"`
			Completed      *time.Time `json:"completed"`
			Error          string     `json:"error"`
			Vertex         string     `json:"vertex"`
			Current, Total int64
		}
		if json.Unmarshal(line, &v) == nil {
			if v.Error != "" {
				// Surface the exporter/provider error text; otherwise a failed push
				// is visible only as a needs_attention job with no cause.
				w.log("BuildKit error: " + v.Error)
			}
			if digestPattern.MatchString(v.ID) {
				state := "running"
				if v.Completed != nil {
					state = "completed"
				}
				if v.Error != "" {
					state = "rejected"
				}
				w.log("BuildKit vertex " + v.ID + " " + state)
			} else if digestPattern.MatchString(v.Vertex) && v.Total > 0 {
				w.log(fmt.Sprintf("BuildKit transfer %s %d/%d", v.Vertex, v.Current, v.Total))
			}
		}
	}
	if len(w.pending) > 65536 {
		w.pending = nil
	}
	return len(p), nil
}
